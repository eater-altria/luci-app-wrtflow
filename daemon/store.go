package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"slices"

	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

const MiB = 1 << 20
const reserve = 12 * MiB
const shardWidth = 5 * minute

type Store struct {
	dir                          string
	identity                     os.FileInfo
	mountID                      string
	mountPoint, backupMountPoint string
	external                     *Store
	retention                    int64
	readings, frames             int
	limit                        int64
	saved, usage                 int64
	pruned, damaged              bool
	writtenBytes                 int64
	syncDir                      func(string) error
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
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var files []segment
	var total int64
	for _, e := range entries {
		name := e.Name()
		if !segmentName.MatchString(name) {
			continue
		}
		if !e.Type().IsRegular() {
			return nil, errors.New("unsafe segment")
		}
		st, err := e.Info()
		if err != nil {
			return nil, err
		}
		t, _ := strconv.ParseInt(name[2:12], 10, 64)
		width := hour
		if name[0] == 'd' {
			width = day
		} else if name[0] == 'p' {
			width = shardWidth
		}
		if t%width != 0 {
			continue
		}
		allocated := (st.Size() + 4095) / 4096 * 4096
		total += allocated
		files = append(files, segment{filepath.Join(s.dir, name), t, width, allocated})
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].start != files[j].start {
			return files[i].start < files[j].start
		}
		return files[i].width > files[j].width
	})
	s.usage = total
	return files, nil
}

func readArchive(f segment) (storedArchive, error) {
	var a storedArchive
	file, err := os.OpenFile(f.path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return a, err
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return a, err
	}
	defer gz.Close()
	err = decodeArchive(gz, &a)
	if err != nil {
		return a, err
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
			prev = v.Key
		}
		last = r.End
	}
	if count != len(a.Peaks) {
		return a, errors.New("invalid peak index")
	}
	return a, nil
}

func (s *Store) load(h *History, now int64) error {
	s.configure(h)
	if err := s.check(); err != nil {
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
	s.saved = 0
	h.sampleDuration = 0
	h.latestTiming = sampleTiming{}
	s.retry = nil
	s.replay = nil
	h.replayEnd.Store(0)
	h.shardEnd.Store(0)
	h.uncertain.Store(0)
	// A completed daily snapshot supersedes the hours even if power failed
	// before they were unlinked. Never replay any interval twice.
	order := archiveOrder{emit: func(a storedArchive, r Frame) error {
		if r.Start < h.last() || r.End > now || r.End <= now-h.retention {
			return nil
		}
		p := a.Peaks[r.Start]
		values := r.Values[:0]
		for _, v := range r.Values {
			if v.Key != "wan" {
				e := a.Entities[v.Key]
				prev, ok := h.entities[v.Key]
				if !ok && len(h.entities) >= maxEntities {
					h.limited = true
					p = nil
					continue
				}
				if e.Seen >= prev.Seen {
					e.Present = false
					h.entities[v.Key] = e
				}
			}
			values = append(values, v)
		}
		r.Values = values
		level := 0
		for level < len(h.tiers)-1 && r.End <= now-ages[level] {
			level++
		}
		h.insert(len(h.tiers)-1-level, r, p)
		h.trim(now)
		s.saved = r.End
		return nil
	}}
	days := map[int64]bool{}
	for _, f := range entries {
		if f.start+f.width <= now-h.retention || days[f.start/day] {
			continue
		}
		if f.width == shardWidth && f.start/hour == now/hour {
			h.shardEnd.Store(f.start/hour*hour + hour)
		}
		if f.start > now {
			continue
		}
		if err := order.before(f); err != nil {
			return err
		}
		a, err := readArchive(f)
		if err != nil {
			s.damaged = true
			logErr("archive "+filepath.Base(f.path), err)
			var ioErr *os.PathError
			if !errors.As(err, &ioErr) {
				quarantine, err := os.MkdirTemp(s.dir, ".damaged-")
				if err != nil {
					return err
				}
				if err = os.Rename(f.path, filepath.Join(quarantine, filepath.Base(f.path))); err != nil {
					return err
				}
				if err = syncDirectory(s.dir); err != nil {
					return err
				}
			}
			continue
		}
		if f.width == day {
			days[f.start/day] = true
		}
		if err = order.add(f, a); err != nil {
			return err
		}
	}
	if err = order.flush(); err != nil {
		return err
	}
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
	s.saved = receipt.end
	h.durable.Store(s.saved)
	h.uncertain.Store(0)
	s.retry = nil
	return nil
}

func (s *Store) write(h *History, start, width int64) error {
	a := storedArchive{archive: archive{Version: 2, Entities: map[string]Entity{}}, Peaks: map[int64][]peakRate{}}
	path := filepath.Join(s.dir, fileName(start, width))
	from := start
	// Keep the durable prefix even if memory pressure evicted it.
	if width != day {
		from = max(start, s.saved)
		if _, err := os.Lstat(filepath.Join(s.dir, fileName(start/day*day, day))); err == nil {
			return errors.New("daily history conflict")
		} else if !os.IsNotExist(err) {
			return err
		}
		if _, err := os.Lstat(path); err == nil {
			old, err := readArchive(segment{path, start, width, 0})
			if err != nil {
				return err
			}
			a = old
			a.Version = 2
			if a.Peaks == nil {
				a.Peaks = map[int64][]peakRate{}
			}
			if a.Entities == nil {
				a.Entities = map[string]Entity{}
			}

		} else if !os.IsNotExist(err) {
			return err
		}
	}
	step := int64(0)
	if width == day {
		step = steps[len(h.tiers)-1]
	}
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
		a.Frames = roll(a.Frames, a.Peaks, r, h.peaks[f.Start], step)
		for _, v := range r.Values {
			if v.Key != "wan" {
				a.Entities[v.Key] = h.entities[v.Key]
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
		sort.Slice(a.Frames, func(i, j int) bool { return a.Frames[i].Start < a.Frames[j].Start })
		for i := 1; i < len(a.Frames); i++ {
			if a.Frames[i].Start < a.Frames[i-1].End {
				return errors.New("overlapping history")
			}
		}
	}
	if len(a.Entities) > maxEntities {
		return errors.New("too many archive entities")
	}
	for k, v := range a.Entities {
		if v.Key != k {
			return errors.New("missing archive entity")
		}
	}
	buf, err := encodeSegment(a, width, s.limit)
	if err != nil {
		return err
	}
	if err = freeSpace(s.dir, int64(buf.Len())); err != nil {
		return err
	}
	if err := s.check(); err != nil {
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
	if err = s.syncHistory(); err != nil && width != day {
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
	// Compact old hour files once per UTC day. The replacement is durable
	// before any source file is removed.
	if compact || s.usage > s.limit {
		before := (now - day) / day * day
		if s.usage > s.limit {
			before = now / day * day
		}
		done := map[int64]bool{}
		deferred := map[int64]bool{}
		for _, f := range files {
			if f.width == day && compact && (f.start+day == (now/day-90)*day || f.start+day == (now/day-365)*day) {
				if err := s.repack(f, now); err != nil {
					return err
				}
				done[f.start] = true
			}
			d := f.start / day * day
			if f.width == day || d >= before || d+day <= now-h.retention {
				continue
			}
			if deferred[d] {
				continue
			}
			if !done[d] {
				if err := s.compactDay(files, d, now); err != nil {
					if errors.Is(err, errSegmentLimit) {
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
			if err := os.Remove(f.path); err != nil {
				return err
			}
		}
		if len(done) > 0 {
			files, err = s.files()
			if err != nil {
				return err
			}
		}
	}
	for _, f := range files {
		outdated := f.start+f.width <= now-h.retention
		if !outdated && s.usage <= s.limit {
			continue
		}
		if !outdated {
			s.pruned = true
		}
		if err := s.check(); err != nil {
			return err
		}
		if err := os.Remove(f.path); err != nil {
			return err
		}
		s.usage -= f.bytes
	}
	return nil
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
	if err := s.confirmRename(h); err != nil {
		return err
	}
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
		files, err := s.files()
		if err != nil {
			return err
		}
		split := map[int64]bool{}
		for _, f := range files {
			if f.width == shardWidth {
				split[f.start/hour*hour] = true
			}
		}
		for start := max(h.first(), s.saved) / hour * hour; start < last; start += hour {
			if !split[start] {
				err = s.write(h, start, hour)
				if err == nil {
					s.saved = min(last, start+hour)
					h.durable.Store(s.saved)
					continue
				}
				if !errors.Is(err, errSegmentLimit) {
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
	case s.damaged:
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
		if step > width {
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
		a, err := readArchive(segment{prefix, start, hour, 0})
		if err != nil {
			return err
		}
		// The prefix may contain future measurements after a clock reset.
		// Test actual half-open intervals, not the end of the whole file.
		from := max(s.saved, start)
		to := min(last, a.Frames[len(a.Frames)-1].End)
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
		s.saved = min(end, t+shardWidth)
		h.durable.Store(s.saved)
	}
	return nil
}
