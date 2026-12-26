package main

import (
	"bytes"
	"compress/gzip"
	"container/list"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

const MiB = 1 << 20
const reserve = 12 * MiB
const shardWidth = 5 * minute

type firstObservation struct {
	path            string
	info            os.FileInfo
	cut, start, end int64
}

type Store struct {
	repackCursor                 int64
	repacked                     [64]repackObservation
	conflict                     string
	retirePending                bool
	firstRow                     firstObservation
	rebuild                      *segment
	entryCount                   int
	migration                    *migrationState
	dir                          string
	identity                     os.FileInfo
	mountID                      string
	mountPoint, backupMountPoint string
	external                     *Store
	retention                    int64
	readings, frames             int
	limit                        int64
	saved, usage, earliest       int64
	pruned, damaged              bool
	writtenBytes                 int64
	syncDir                      func(string) error
	checkSpace                   func(string, int64) error
	retry                        *renameReceipt
	replay                       *shardReplay
}

type storedArchive struct {
	archive
	Peaks map[int64][]peakRate `json:"peaks,omitempty"`
}
type archive struct {
	Version  int               `json:"version"`
	Frames   []Frame           `json:"frames"`
	Entities map[string]Entity `json:"entities"`
}

type segment struct {
	path                string
	start, width, bytes int64
}

func fileName(start, width int64) string {
	p := "h"
	if width == day {
		p = "d"
	} else if width == shardWidth {
		p = "p"
	}
	return fmt.Sprintf("%s-%010d.wfg", p, start)
}

var segmentName = regexp.MustCompile(`^[dhp]-[0-9]{10}\.wfg$`)

// Only consider our exact file names. Keep UCI, the web page and the history
// in independent locations so package removal cannot erase user history.
func (s *Store) files() ([]segment, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	var files []segment
	var total int64
	budget := maxStorageEntries
	err := scanStorage(s.dir, &budget, func(e os.DirEntry) error {
		name := e.Name()
		if s.conflict == "" && e.IsDir() && isolationName.MatchString(name) {
			if info, err := os.Lstat(filepath.Join(s.dir, name, conflictRecord)); err == nil && info.Mode().IsRegular() {
				s.noteConflict(name)
			}
		}
		if !segmentName.MatchString(name) {
			return nil
		}
		if !e.Type().IsRegular() {
			return errors.New("unsafe segment")
		}
		st, err := e.Info()
		if err != nil {
			return err
		}
		t, _ := strconv.ParseInt(name[2:12], 10, 64)
		width := hour
		if name[0] == 'd' {
			width = day
		} else if name[0] == 'p' {
			width = shardWidth
		}
		if t%width != 0 {
			return nil
		}
		if len(files) >= maxSegmentFiles {
			return errDirectoryLimit
		}
		if st.Size() < 0 || st.Size() > (1<<63-1)/maxSegmentFiles-4095 {
			return errors.New("invalid segment size")
		}
		allocated := (st.Size() + 4095) / 4096 * 4096
		total += allocated
		files = append(files, segment{filepath.Join(s.dir, name), t, width, allocated})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].start != files[j].start {
			return files[i].start < files[j].start
		}
		return files[i].width > files[j].width
	})
	s.entryCount = maxStorageEntries - budget
	s.usage = total
	return files, nil
}

// Preserve underlying read errors even if a higher-level decoder reports
// malformed JSON or a failed checksum after a short device read.
type segmentReader struct {
	*os.File
	failure error
}

func (r *segmentReader) Read(p []byte) (int, error) {
	n, err := r.File.Read(p)
	if err != nil && err != io.EOF {
		r.failure = err
	}
	return n, err
}
func readArchive(f segment) (a storedArchive, err error) {
	file, err := regular(f.path)
	if err != nil {
		return a, err
	}
	defer file.Close()
	reader := &segmentReader{File: file}
	defer func() {
		if reader.failure != nil {
			err = reader.failure
		}
	}()
	gz, err := gzip.NewReader(reader)
	if err != nil {
		return a, err
	}
	defer gz.Close()
	err = decodeArchive(gz, &a)
	if err != nil {
		if a.Version == 0 {
			if _, e := file.Seek(0, io.SeekStart); e != nil {
				return a, e
			}
			// A malformed earlier field can hide the top-level version
			// from strict decoding. Retain the migration hint only; the
			// original error still invalidates every row in this file.
			version, probeErr := archiveVersion(reader)
			if errors.Is(probeErr, errUnknownVersion) {
				return a, errUnknownVersion
			}
			if probeErr == nil && (version == 1 || version == 2) {
				a.Version = version
			}
		}
		return a, err
	}
	if a.Version > 2 {
		return a, errUnknownVersion
	}
	if (a.Version != 1 && a.Version != 2) || len(a.Frames) == 0 || len(a.Entities) > maxEntities {
		return a, errors.New("invalid archive header")
	}
	for k, e := range a.Entities {
		if k == "" || e.Key != k {
			return a, errors.New("invalid entity")
		}
	}
	count := 0
	last := f.start
	for _, r := range a.Frames {
		if r.Start < last || r.Start >= r.End || r.End > f.start+f.width || r.End-r.Start > f.width || (a.Version == 1 && r.End-r.Start > quarter) || len(r.Values) > maxEntities+1 {
			return a, errors.New("invalid archive range")
		}
		if p, ok := a.Peaks[r.Start]; ok {
			count++
			if a.Version != 2 || len(p) != len(r.Values)+1 {
				return a, errors.New("invalid peak columns")
			}
			for _, v := range p {
				valid := func(t int64, b float64) bool {
					return t == 0 && b == 0 || t >= r.Start && t < r.End && b >= 0 && b <= 1<<64
				}
				if !valid(v.DownAt, v.Down) || !valid(v.UpAt, v.Up) {
					return a, errors.New("invalid peak")
				}
			}
		}
		prev := ""
		for _, v := range r.Values {
			if v.Key <= prev || (v.Key != "wan" && a.Entities[v.Key].Key != v.Key) {
				return a, errors.New("invalid archive columns")
			}
			// Legacy segments have no first timestamp. Reconstruct once
			// while validating the already ordered values, before rollup.
			if r.Clients && strings.HasPrefix(v.Key, "d:") {
				e := a.Entities[v.Key]
				if e.First == 0 {
					e.First = earlierEvidence(e.Seen, r.Start)
					a.Entities[v.Key] = e
				}
			}
			prev = v.Key
		}
		last = r.End
	}
	if count != len(a.Peaks) {
		return a, errors.New("invalid peak index")
	}
	return a, nil
}

// A sighting belongs to the interval ending at Seen. Include only
// observations inside this segment, never the full history directory.
func attachSightings(dst, src map[string]Entity, from, to int64) error {
	for k, e := range src {
		if !strings.HasPrefix(k, "d:") || e.Seen <= from || e.Seen > to {
			continue
		}
		prev, ok := dst[k]
		if !ok && len(dst) >= maxEntities {
			return errSegmentLimit
		}
		dst[k] = mergeEvidence(prev, e)
	}
	return nil
}

func (s *Store) load(h *History, now int64) error {
	s.configure(h)
	if err := s.check(); err != nil {
		return err
	}
	if err := s.resumeConflict(); err != nil {
		return err
	}
	if err := s.cleanPending(false); err != nil {
		return err
	}
	if err := s.recoverRestore(now); err != nil {
		return err
	}
	entries, err := s.files()
	if err != nil {
		return err
	}
	entries, err = s.liveOverlaps(entries)
	if err != nil {
		return err
	}
	s.earliest = 0
	cut := now - h.retention
	lower := bucketStart(cut, steps[h.ageLevel(cut, now)])
	s.firstRow = firstObservation{}
	s.rebuild = nil
	index := newRecoveryIndex(h)
	// Keep optional sightings separate so they cannot evict measured
	// columns. An archive can carry evidence without any device values.
	hints := make(map[string]Entity)
	// Rebuild a cold cursor from rows already being decoded. No checkpoint
	// file or second archive read is needed to skip completed days.
	singleton := false
	read := func(f segment) (storedArchive, error) {
		a, err := s.readLive(f)
		if err == nil {
			if singleton && s.repackCursor == 0 && f.start+day > cut && f.start+day <= now-90*day {
				step := int64(hour)
				if f.start+day <= now-365*day {
					step = day
				}
				if canRepack(a.Frames, step) {
					s.repackCursor = f.start
				}
			}
			for k, e := range a.Entities {
				if !strings.HasPrefix(k, "d:") || e.Seen <= max(cut, f.start) || e.Seen > min(now, f.start+f.width) {
					continue
				}
				if prev, ok := hints[k]; ok || len(hints) < maxEntities {
					hints[k] = mergeEvidence(prev, e)
				} else {
					h.limited = true
				}
			}
		}
		return a, err
	}
	s.saved = 0
	h.sampleDuration = 0
	h.latestTiming = sampleTiming{}
	s.retry = nil
	s.replay = nil
	h.replayEnd.Store(0)
	h.shardEnd.Store(0)
	h.uncertain.Store(0)
	emit := func(a storedArchive, r Frame, src rowSources) error {
		if r.Start < h.last() {
			return errDailyConflict
		}
		// A fully expired source can disappear at any point during quota
		// retirement. Keep it for conflict checks, never as the denominator
		// for a surviving shard. A verified daily row remains authoritative.
		width := int64(day)
		if src.hour != "" {
			width = hour
		} else if src.shard != "" {
			width = shardWidth
		}
		if r.End > now || r.End <= lower || r.Start/width*width+width <= cut {
			return nil
		}
		if r.End > cut {
			if s.earliest == 0 {
				s.earliest = max(r.Start, cut)
			}
			s.saved = r.End
		}
		for _, v := range r.Values {
			if v.Key != "wan" {
				index.observe(a.Entities[v.Key])
			}
		}
		p := a.Peaks[r.Start]
		level := h.ageLevel(r.End, now)
		h.insert(len(h.tiers)-1-level, r, p)
		h.reduce(lower)
		return nil
	}
	for len(entries) > 0 {
		group := dayGroup(entries)
		entries = entries[len(group):]
		if group[0].start > now || (group[0].start/day+1)*day <= lower {
			continue
		}
		for _, f := range group {
			if f.width == shardWidth && f.start/hour == now/hour {
				h.shardEnd.Store(f.start/hour*hour + hour)
			}
		}
		singleton = len(group) == 1 && group[0].width == day
		if _, _, err = walkDay(group, read, emit); err != nil {
			return err
		}
	}
	s.rebuild = nil
	index.finish()
	for k, e := range hints {
		prev, ok := h.entities[k]
		if !ok && (len(h.entities) >= maxEntities || index.overflow) {
			h.limited = true
			continue
		}
		e = mergeEvidence(prev, e)
		e.Present = false
		h.entities[k] = e
	}
	h.trim(now)
	h.durable.Store(s.saved)
	return nil
}

type renameReceipt struct {
	path   string
	end    int64
	digest [sha256.Size]byte
}

func (s *Store) syncHistory() error {
	if s.syncDir != nil {
		return s.syncDir(s.dir)
	}
	return syncDirectory(s.dir)
}

func (s *Store) confirmRename(h *History) error {
	receipt := s.retry
	if receipt == nil {
		return nil
	}
	f, err := regular(receipt.path)
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, f); err != nil {
		return err
	}
	if !bytes.Equal(hash.Sum(nil), receipt.digest[:]) {
		return errors.New("checkpoint replaced before sync")
	}
	if err = s.syncHistory(); err != nil {
		return err
	}
	if err = s.setMigrationEmpty(false); err != nil {
		return err
	}
	s.completeRepair(receipt.path)
	s.saved = receipt.end
	h.durable.Store(s.saved)
	h.uncertain.Store(0)
	s.retry = nil
	return nil
}

func (s *Store) completeRepair(path string) {
	if s.rebuild != nil && s.rebuild.path == path {
		s.rebuild = nil
	}
}

func (s *Store) write(h *History, start, width int64) error {
	a := storedArchive{archive: archive{Version: 2, Entities: map[string]Entity{}}, Peaks: map[int64][]peakRate{}}
	path := filepath.Join(s.dir, fileName(start, width))
	from := start
	// Keep the durable prefix even if memory pressure evicted it.
	if width != day {
		from = max(start, s.saved)
		if _, err := os.Lstat(path); err == nil {
			old, err := s.readLive(segment{path, start, width, 0})
			if errors.Is(err, errQuarantined) {
				// Reconstitute an unsharded hour from the retained live rows when possible.
				if s.rebuild != nil && s.rebuild.path == path {
					from = start
				}
			} else if err != nil {
				return err
			}
			if err == nil {
				a = old
			}
			a.Version = 2
			if a.Peaks == nil {
				a.Peaks = map[int64][]peakRate{}
			}
			if a.Entities == nil {
				a.Entities = map[string]Entity{}
			}

		} else if !os.IsNotExist(err) {
			return err
		} else if s.rebuild != nil && s.rebuild.path == path {
			from = start
		}
	}
	// compactDay and repack already produced the intended daily rows.
	// Re-rolling them here would erase the boundaries between source files.
	oldFrames := a.Frames
	matched := false
	changed := false
	conflict := false
	h.visit(from, start+width, func(f Frame) {
		if from >= start+width {
			return
		}
		if width != day && f.Start < from && from > start {
			conflict = true
			return
		}
		r := clip(f, max(from, f.Start), min(start+width, f.End))
		i := sort.Search(len(oldFrames), func(i int) bool { return oldFrames[i].End > r.Start })
		if i < len(oldFrames) && oldFrames[i].Start < r.End {
			old := oldFrames[i]
			if old.Start != r.Start || old.End != r.End || old.Clients != r.Clients || !slices.Equal(old.Values, r.Values) || !slices.Equal(a.Peaks[r.Start], within(h.peaks[f.Start], r)) {
				conflict = true
			}
			matched = true
			return
		}
		changed = true
		a.Frames = roll(a.Frames, a.Peaks, r, h.peaks[f.Start], 0)
		for _, v := range r.Values {
			if v.Key != "wan" {
				a.Entities[v.Key] = mergeEvidence(a.Entities[v.Key], h.entities[v.Key])
			}
		}
	})
	if conflict {
		return errors.New("checkpoint spans durable boundary")
	}
	if !changed {
		if matched {
			return s.syncHistory()
		}
		return nil
	}
	if width != day {
		// A late sample can fill an unobserved interval in a day that
		// already has an archive. Empty checkpoint hours need no write.
		d := start / day * day
		daily := filepath.Join(s.dir, fileName(d, day))
		if _, err := os.Lstat(daily); err == nil {
			existing, e := s.readLive(segment{daily, d, day, 0})
			if e != nil && !errors.Is(e, errQuarantined) {
				return e
			}
			if e == nil {
				for _, r := range a.Frames[len(oldFrames):] {
					i := sort.Search(len(existing.Frames), func(i int) bool { return existing.Frames[i].End > r.Start })
					if i < len(existing.Frames) && existing.Frames[i].Start < r.End {
						return errDailyConflict
					}
				}
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		sort.Slice(a.Frames, func(i, j int) bool { return a.Frames[i].Start < a.Frames[j].Start })
		for i := 1; i < len(a.Frames); i++ {
			if a.Frames[i].Start < a.Frames[i-1].End {
				return errors.New("overlapping history")
			}
		}
	}
	if err := attachSightings(a.Entities, h.entities, max(start, h.first()), min(start+width, h.last())); err != nil {
		return err
	}
	if len(a.Entities) > maxEntities {
		return errSegmentLimit
	}
	for k, v := range a.Entities {
		if v.Key != k {
			return errors.New("missing archive entity")
		}
	}
	return s.publishSegment(h, start, width, a)
}

func (s *Store) publishSegment(h *History, start, width int64, a storedArchive) error {
	path := filepath.Join(s.dir, fileName(start, width))
	buf, err := encodeSegment(a, width, s.limit)
	if err != nil {
		return err
	}
	space := s.checkSpace
	if space == nil {
		space = freeSpace
	}
	if err = space(s.dir, int64(buf.Len())); err != nil {
		if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
			return errors.Join(errStorageReserve, err)
		}
		return err
	}
	if err := s.check(); err != nil {
		return err
	}
	if err = s.reserveEntry(path); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(buf.Bytes()); err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = s.check(); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	s.writtenBytes += int64(buf.Len())
	err = s.syncHistory()
	if err == nil {
		err = s.setMigrationEmpty(false)
	}
	if err == nil {
		s.completeRepair(path)
		if s.firstRow.path == path || s.firstRow.info == nil {
			if st, e := os.Lstat(path); e == nil {
				row := a.Frames[0]
				s.firstRow = firstObservation{path, st, 0, row.Start, row.End}
			}
		}
	}
	if err != nil && width != day {
		end := min(h.last(), start+width)
		s.retry = &renameReceipt{path, end, sha256.Sum256(buf.Bytes())}
		h.uncertain.Store(end)
	}
	return err
}

func (s *Store) prune(h *History, now int64, compact bool) error {
	files, err := s.files()
	if err != nil {
		return err
	}
	return s.pruneFiles(h, now, compact, files)
}

func (s *Store) pruneFiles(h *History, now int64, compact bool, files []segment) error {
	var err error
	files, err = s.discard(files, now-h.retention, false)
	if err != nil {
		return err
	}
	// Compact old hour files once per UTC day. The replacement is durable
	// before any source file is removed.
	if compact || s.usage > s.limit {
		before := (now - day) / day * day
		if s.usage > s.limit {
			before = now / day * day
		}
		done := map[int64]bool{}
		deferred := map[int64]bool{}
		changed, err := s.repackDays(h, files, now)
		if err != nil {
			return err
		}
		for _, f := range files {
			d := f.start / day * day
			if f.width == day || d >= before || d+day <= now-h.retention {
				continue
			}
			if deferred[d] {
				continue
			}
			if !done[d] {
				if err := s.compactDay(files, d, now); err != nil {
					if errors.Is(err, errSegmentLimit) || errors.Is(err, errStorageReserve) || errors.Is(err, errDirectoryLimit) || errors.Is(err, errKeepSources) {
						deferred[d] = true
						continue
					}
					return err
				}
				done[d] = true
			}
			if err := s.check(); err != nil {
				return err
			}
			if err := os.Remove(f.path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		if changed || len(done) > 0 || s.damaged {
			files, err = s.files()
			if err != nil {
				return err
			}
		}
	}
	return s.enforceQuota(files, now-h.retention, now)
}

// Remove only expired files before a write. At quota enforcement time
// remove the oldest remaining files until the footprint is within budget.
func (s *Store) discard(files []segment, cut int64, quota bool) ([]segment, error) {
	// The daily unlink can be visible after a failed directory sync.
	// Never treat that absence as permission to remove its sources.
	if s.retirePending {
		if err := s.check(); err != nil {
			return nil, err
		}
		if err := s.syncHistory(); err != nil {
			return nil, err
		}
		s.retirePending = false
	}
	// Plan against the original inventory before unlinking anything.
	// The daily file sorts first. While it remains, its older inputs may
	// still be needed to verify a row straddling the retention cutoff.
	needsCheck := quota && s.usage > s.limit
	for _, f := range files {
		if needsCheck || f.start >= cut {
			break
		}
		needsCheck = f.start+f.width <= cut
	}
	if needsCheck {
		var err error
		files, err = s.liveOverlaps(files)
		if err != nil {
			return nil, err
		}
	}
	remaining := s.usage
	var remove []bool
	for off := 0; off < len(files) && (files[off].start < cut || quota && remaining > s.limit); {
		group := dayGroup(files[off:])
		daily := group[0].width == day
		if daily && group[0].start+day > cut && (!quota || remaining <= s.limit) {
			off += len(group)
			continue
		}
		removing := false
		for i, f := range group {
			if f.start+f.width <= cut || quota && remaining > s.limit {
				if remove == nil {
					remove = make([]bool, len(files))
				}
				remove[off+i] = true
				remaining -= f.bytes
				removing = true
			}
		}
		if removing && daily && len(group) > 1 {
			// Once the day is retired, all intermediate suffixes of
			// the sorted hour/shard stream must be independently valid.
			if err := validateOverlaps(group[1:]); err != nil {
				return nil, err
			}
		}
		off += len(group)
	}
	if remove == nil {
		return files, nil
	}
	keep := files[:0]
	for i, f := range files {
		if !remove[i] {
			keep = append(keep, f)
			continue
		}
		expired := f.start+f.width <= cut
		if err := s.check(); err != nil {
			return nil, err
		}
		in, err := regular(f.path)
		if err != nil {
			return nil, err
		}
		_, err = archiveVersion(in)
		in.Close()
		if err != nil {
			if errors.Is(err, errUnknownVersion) {
				return nil, err
			}
			if _, e := s.readLive(f); errors.Is(e, errQuarantined) {
				continue
			} else if e != nil {
				return nil, e
			}
		}
		last := i == len(files)-1 && len(keep) == 0
		if last {
			if err := s.setMigrationEmpty(true); err != nil {
				return nil, err
			}
		}
		if err := os.Remove(f.path); err != nil {
			if last {
				return nil, errors.Join(err, s.setMigrationEmpty(false))
			}
			return nil, err
		}
		// Persist retirement of a mixed daily file before removing
		// any of the source files it depends on, even on a quota pass.
		if f.width == day && i+1 < len(files) && files[i+1].start < f.start+day {
			if err := s.syncHistory(); err != nil {
				s.retirePending = true
				return nil, err
			}
		}
		if !expired {
			s.pruned = true
		}
		s.usage -= f.bytes
	}
	return keep, nil
}

func (s *Store) enforceQuota(files []segment, cut, now int64) error {
	kept, err := s.discard(files, cut, true)
	if err != nil {
		return err
	}
	// File starts are bucket boundaries, not observations. A rewind may
	// also place an earlier row in a shard sorted after the hour prefix.
	s.earliest = 0
	cached := s.firstRow
	s.firstRow = firstObservation{}
	for _, f := range kept {
		if f.start > now || s.earliest != 0 && f.start >= s.earliest {
			break
		}
		st, e := os.Lstat(f.path)
		if e != nil {
			return e
		}
		row := cached
		if row.path != f.path || cut < row.cut || cut >= row.end || now < row.end || !sameObservation(row.info, st) {
			a, err := s.readLive(f)
			if errors.Is(err, errQuarantined) {
				continue
			}
			if err != nil {
				return err
			}
			i := sort.Search(len(a.Frames), func(i int) bool { return a.Frames[i].End > cut })
			if i == len(a.Frames) || a.Frames[i].End > now {
				continue
			}
			r := a.Frames[i]
			row = firstObservation{f.path, st, cut, r.Start, r.End}
		}
		if first := max(cut, row.start); s.earliest == 0 || first < s.earliest {
			s.earliest = first
			s.firstRow = row
		}
	}
	return nil
}

// Include inode change time to invalidate even an in-place edit with the
// original length and mtime. Extra invalidations (e.g. atime) are harmless.
func sameObservation(a, b os.FileInfo) bool {
	if a == nil || !os.SameFile(a, b) {
		return false
	}
	x, ok := a.Sys().(*syscall.Stat_t)
	y, valid := b.Sys().(*syscall.Stat_t)
	return ok && valid && *x == *y
}

func (s *Store) save(h *History, now int64, compact bool) error {
	defer h.cancelCheckpoint()
	s.configure(h)
	if err := s.check(); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(s.dir, journal)); !os.IsNotExist(err) {
		return errors.New("restore pending")
	}
	if err := s.resumeConflict(); err != nil {
		return err
	}
	if err := s.confirmRename(h); err != nil {
		return err
	}
	// Validate independent sources before maintenance can remove even an
	// expired file. The ordinary single-file checkpoint stays on its fast path.
	files, err := s.files()
	if err != nil {
		return err
	}
	files, err = s.liveOverlaps(files)
	if err != nil {
		return err
	}
	if h.last() <= s.saved && s.replay == nil {
		if err := s.pruneFiles(h, now, compact, files); err != nil || s.rebuild == nil {
			return err
		}
		// The earliest-row scan may itself have quarantined the live hour.
		f := *s.rebuild
		if f.start+hour <= now-h.retention || h.first() >= f.start+hour {
			s.rebuild = nil
			return nil
		}
		if err := s.write(h, f.start, hour); err != nil {
			return err
		}
		return s.prune(h, now, false)
	}
	files, err = s.discard(files, now-h.retention, false)
	if err != nil {
		return err
	}
	err = s.saveNext(h, now, compact, files)
	if err == nil || s.retry != nil {
		return err
	}
	if !errors.Is(err, errDirectoryLimit) && !errors.Is(err, errStorageReserve) && !errors.Is(err, syscall.ENOSPC) && !errors.Is(err, syscall.EDQUOT) {
		return err
	}
	// A full directory or low space can block a checkpoint. Quota cleanup
	// must remain possible without another write or a successful rollup.
	current, scanErr := s.files()
	if scanErr != nil {
		return errors.Join(err, scanErr)
	}
	before := s.usage
	if e := s.enforceQuota(current, now-h.retention, now); e != nil {
		return errors.Join(err, e)
	}
	if s.usage >= before {
		return err
	}
	remaining, e := s.files()
	if e != nil {
		return e
	}
	return s.saveNext(h, now, compact, remaining)
}

// An empty interval between samples is not a successful checkpoint.
// In particular a rejected new file must not advance the watermark.
func (s *Store) acknowledge(h *History, start, end int64) {
	h.visit(max(start, s.saved), end, func(f Frame) { s.saved = max(s.saved, min(end, f.End)) })
	h.durable.Store(s.saved)
}

func (s *Store) saveNext(h *History, now int64, compact bool, files []segment) error {
	if r := s.replay; r != nil {
		if s.saved < r.end {
			if err := s.writeShards(r.history, r.start, r.end); err != nil {
				return err
			}
		}
		s.replay = nil
		h.replayEnd.Store(0)
	}
	last := h.last()
	if last > s.saved {
		var err error
		split := map[int64]bool{}
		for _, f := range files {
			if f.width == shardWidth {
				split[f.start/hour*hour] = true
			}
		}
		for start := max(h.first(), s.saved, now-h.retention) / hour * hour; start < last; start += hour {
			if !split[start] {
				err = s.write(h, start, hour)
				if err == nil {
					s.acknowledge(h, start, start+hour)
					continue
				}
				if !errors.Is(err, errSegmentLimit) || s.rebuild != nil && s.rebuild.start == start {
					return err
				}
			}
			if err = s.saveShards(h, start, last); err != nil {
				return err
			}
		}
	}
	return s.prune(h, now, compact)
}

func (s *Store) status(st *Status, err error) {
	st.Saved = s.saved
	st.DiskLimit = s.limit
	st.DiskBytes = s.usage
	switch {
	case err != nil:
		st.StoreError = "write"
	case s.damaged || s.conflict != "":
		st.StoreError = "damaged"
	case s.pruned:
		st.StoreError = "pruned"
	default:
		st.StoreError = ""
	}
}

func validStorage(path string) bool {
	if filepath.Clean(path) != path || strings.ContainsAny(path, "\\\x00\r\n") {
		return false
	}
	for _, prefix := range []string{"/etc/", "/mnt/", "/tmp/", "/usr/lib/"} {
		if strings.HasPrefix(path, prefix) && strings.HasSuffix(path, "/wrtflow") {
			return true
		}
	}
	return false
}

// Bound the encoder's scratch memory before marshaling dense device histories.
// A small quota can require a coarser checkpoint even within the first hour.
func encodeSegment(a storedArchive, width, limit int64) (bytes.Buffer, error) {
	var buf bytes.Buffer
	for _, step := range []int64{0, minute, quarter, hour, day} {
		if step > width || width == day && step > 0 {
			break
		}
		if step > 0 {
			old := a
			a.Frames = nil
			a.Peaks = map[int64][]peakRate{}
			for _, f := range old.Frames {
				if f.End-f.Start > step {
					a = old
					break
				}
				a.Frames = roll(a.Frames, a.Peaks, f, old.Peaks[f.Start], step)
			}
			if len(a.Frames) >= len(old.Frames) {
				a = old
				continue
			}
		}
		for k, v := range a.Peaks {
			if len(v) == 0 {
				delete(a.Peaks, k)
			}
		}
		buf.Reset()
		gz, _ := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
		err := encodeArchive(gz, a)
		closeErr := gz.Close()
		if errors.Is(err, errSegmentLimit) {
			continue
		}
		if err != nil {
			return buf, err
		}
		if closeErr != nil {
			return buf, closeErr
		}
		if int64(buf.Len()+4095)/4096*4096 <= limit {
			return buf, nil
		}
	}
	return buf, errSegmentLimit
}

// If only a prefix reached disk, retry with the exact original frame
// denominators. A later live rollup can otherwise change integer prefixes.
type shardReplay struct {
	history    *History
	start, end int64
}

func (s *Store) saveShards(h *History, start, last int64) error {
	h.shardEnd.Store(start + hour)
	initial := s.saved
	end := min(last, start+hour)
	err := s.writeShards(h, start, end)
	if err != nil && (s.saved > initial || s.retry != nil) {
		cut := s.saved
		if s.retry != nil {
			cut = s.retry.end
		}
		if cut < end {
			frozen := newHistory(1)
			frozen.durable = h.durable
			frozen.uncertain = h.uncertain
			h.visit(cut, end, func(f Frame) {
				// Retain only headers and immutable arrays from the incomplete hour.
				frozen.tiers[2] = append(frozen.tiers[2], f)
				frozen.peaks[f.Start] = h.peaks[f.Start]
				for _, v := range f.Values {
					if v.Key != "wan" {
						frozen.entities[v.Key] = h.entities[v.Key]
					}
				}
			})
			if e := attachSightings(frozen.entities, h.entities, cut, end); e != nil {
				return e
			}
			h.replayEnd.Store(end)
			s.replay = &shardReplay{frozen, start, end}
		}
	}
	return err
}

// A full hourly file remains an immutable prefix. Subsequent writes in that
// hour use independently synced five-minute shards, including after restart.
func (s *Store) writeShards(h *History, start, last int64) error {
	prefix := filepath.Join(s.dir, fileName(start, hour))
	if _, err := os.Lstat(prefix); err == nil {
		a, err := s.readLive(segment{prefix, start, hour, 0})
		if err != nil && !errors.Is(err, errQuarantined) {
			return err
		}
		// The prefix may contain future measurements after a clock reset.
		// Test actual half-open intervals, not the end of the whole file.
		from := max(s.saved, start)
		to := from
		if err == nil {
			to = min(last, a.Frames[len(a.Frames)-1].End)
		}
		conflict := false
		if from < to {
			h.visit(from, to, func(r Frame) {
				lo, hi := max(from, r.Start), min(to, r.End)
				i := sort.Search(len(a.Frames), func(i int) bool { return a.Frames[i].End > lo })
				if i < len(a.Frames) && a.Frames[i].Start < hi {
					conflict = true
				}
			})
		}
		if conflict {
			return errors.New("shard prefix conflict")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	end := min(last, start+hour)
	for t := max(start, s.saved) / shardWidth * shardWidth; t < end; t += shardWidth {
		if err := s.write(h, t, shardWidth); err != nil {
			return err
		}
		s.acknowledge(h, t, min(end, t+shardWidth))
	}
	return nil
}

// Only the index is bounded by entity count during recovery. Choose keys
// in chronological order, then filter the retained rows once, so a new MAC
// cannot force a scan of the entire history on each observation.
type recoveryIndex struct {
	h            *History
	positions    map[string]*list.Element
	recent, base list.List
	overflow     bool
}

func newRecoveryIndex(h *History) *recoveryIndex {
	idx := &recoveryIndex{h: h, positions: make(map[string]*list.Element)}
	for _, e := range h.entities {
		idx.observe(e)
	}
	return idx
}

func (idx *recoveryIndex) observe(e Entity) {
	key := e.Key
	queue := &idx.recent
	if strings.HasPrefix(key, "i:") || key == "router" || key == "devices" || key == "ipv4" || key == "ipv6" || key == "lan" || key == "unattributed" {
		queue = &idx.base
	}
	if pos := idx.positions[key]; pos != nil {
		queue.MoveToBack(pos)
		e = mergeEvidence(idx.h.entities[key], e)
	} else {
		if len(idx.positions) >= maxEntities {
			idx.overflow = true
			victim := &idx.recent
			if victim.Len() == 0 {
				if queue == victim {
					return
				}
				victim = &idx.base
			}
			dropped := victim.Remove(victim.Front()).(string)
			delete(idx.positions, dropped)
			delete(idx.h.entities, dropped)
		}
		idx.positions[key] = queue.PushBack(key)
	}
	e.Present = false
	idx.h.entities[key] = e
}

func (idx *recoveryIndex) finish() {
	if !idx.overflow {
		return
	}
	h := idx.h
	h.limited = true
	for _, rows := range h.orderedTiers() {
		for i, f := range rows {
			missing, partial := false, false
			for _, v := range f.Values {
				if v.Key != "wan" && idx.positions[v.Key] == nil {
					missing = true
					if strings.HasPrefix(v.Key, "d:") {
						partial = true
						break
					}
				}
			}
			if !missing {
				continue
			}
			// A sparse device row is only meaningful with complete client coverage.
			// Do not let a subset appear as a measured aggregate or as idle clients.
			values := make([]Value, 0, min(len(f.Values), maxEntities+1))
			p := h.peaks[f.Start]
			var rates []peakRate
			if len(p) > 0 {
				rates = make([]peakRate, 0, cap(values)+1)
			}
			for j, v := range f.Values {
				if v.Key != "wan" && idx.positions[v.Key] == nil || partial && (strings.HasPrefix(v.Key, "d:") || v.Key == "devices") {
					continue
				}
				values = append(values, v)
				if len(p) > 0 {
					rates = append(rates, p[j])
				}
			}
			if len(p) > 0 {
				var sum peakRate
				if !partial {
					sum = p[len(f.Values)]
				}
				h.peaks[f.Start] = append(rates, sum)
			}
			h.readings -= len(f.Values) - len(values)
			rows[i].Values = values
			rows[i].Clients = f.Clients && !partial
		}
	}
}

var errQuarantined = errors.New("damaged segment quarantined")
var errUnknownVersion = errors.New("unsupported archive version")

// Classification and live quarantine require the same repeatable
// format failure. A read-only caller receives the file identity as
// evidence of confirmed damage, without touching rollback sources.
func inspectArchive(f segment) (storedArchive, os.FileInfo, error) {
	a, err := readArchive(f)
	if err == nil {
		return a, nil, nil
	}
	var pathErr *os.PathError
	if errors.As(err, &pathErr) || errors.Is(err, errUnknownVersion) || errors.Is(err, invalidBackup) {
		return storedArchive{}, nil, err
	}
	before, e := os.Lstat(f.path)
	if e != nil {
		return storedArchive{}, nil, e
	}
	if !before.Mode().IsRegular() {
		return storedArchive{}, nil, invalidBackup
	}
	again, e := readArchive(f)
	if e == nil {
		return again, nil, nil
	}
	if errors.As(e, &pathErr) || e.Error() != err.Error() {
		return storedArchive{}, nil, e
	}
	current, e := os.Lstat(f.path)
	if e != nil {
		return storedArchive{}, nil, e
	}
	if !os.SameFile(before, current) || before.Size() != current.Size() || !before.ModTime().Equal(current.ModTime()) {
		return storedArchive{}, nil, errors.New("segment changed during validation")
	}
	// Preserve only the decoded version as a rollback-protection hint.
	// A damaged legacy row must never reach the timeline.
	return storedArchive{archive: archive{Version: again.Version}}, before, err
}

func (s *Store) readLive(f segment) (storedArchive, error) {
	a, before, err := inspectArchive(f)
	if before == nil {
		return a, err
	}
	if e := s.check(); e != nil {
		return storedArchive{}, e
	}
	if e := s.reserveEntry(f.path); e != nil {
		return storedArchive{}, e
	}
	dir, e := os.MkdirTemp(s.dir, ".damaged-")
	if e != nil {
		return storedArchive{}, e
	}
	if e = s.beginIsolation(f, dir, before); e != nil {
		if s.migration == nil || s.migration.proof.Isolation == "" {
			_ = os.Remove(dir)
		}
		return storedArchive{}, e
	}
	current, e := os.Lstat(f.path)
	if e != nil || !os.SameFile(current, before) || current.Size() != before.Size() || !current.ModTime().Equal(before.ModTime()) {
		if s.migration == nil || s.migration.proof.Isolation == "" {
			_ = os.Remove(dir)
		}
		return storedArchive{}, errors.New("segment changed during validation")
	}
	if e = os.Rename(f.path, filepath.Join(dir, filepath.Base(f.path))); e != nil {
		if s.migration == nil || s.migration.proof.Isolation == "" {
			_ = os.Remove(dir)
		}
		return storedArchive{}, e
	}
	s.damaged = true
	if f.width == hour && f.start < s.saved && s.saved <= f.start+hour {
		// A sharded hour has an independent prefix. Do not replay
		// samples already held in sibling files into that prefix.
		_, dailyErr := os.Lstat(filepath.Join(s.dir, fileName(f.start/day*day, day)))
		split := !os.IsNotExist(dailyErr)
		for t := f.start; t < f.start+hour; t += shardWidth {
			if _, err := os.Lstat(filepath.Join(s.dir, fileName(t, shardWidth))); !os.IsNotExist(err) {
				split = true
				break
			}
		}
		if !split {
			s.rebuild = &f
		}
	}
	s.usage = max(0, s.usage-f.bytes)
	logErr("archive "+filepath.Base(f.path), err)
	if s.migration != nil && s.migration.proof.Isolation != "" {
		if e = s.resumeIsolation(); e != nil {
			return storedArchive{}, e
		}
		return storedArchive{}, errQuarantined
	}
	if e = syncDirectory(dir); e != nil {
		return storedArchive{}, e
	}
	if e = syncDirectory(s.dir); e != nil {
		return storedArchive{}, e
	}
	return storedArchive{}, errQuarantined
}
