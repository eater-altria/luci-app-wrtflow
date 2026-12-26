package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"syscall"
)

func syncDirectory(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
func (s *Store) configure(h *History) {
	s.retention, s.readings, s.frames = h.retention, h.readingLimit, h.frameLimit
}

var mountUnescape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, "\\")

func (s *Store) expectedMount() string {
	if s.mountPoint != "" {
		return s.mountPoint
	}
	if strings.HasPrefix(s.dir, "/mnt/") {
		return filepath.Dir(s.dir)
	}
	return ""
}

func (s *Store) stageStore(dir string) *Store {
	return &Store{dir: dir, mountPoint: s.expectedMount(), mountID: s.mountID}
}

// Select the deepest enclosing mount, including bind mounts on the same
// device. A parent left behind after an unmount must not accept writes.
func (s *Store) checkMount(info string) error {
	best, id := "", ""
	for _, line := range strings.Split(info, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		path := mountUnescape.Replace(fields[4])
		if strings.HasPrefix(path, "/mnt/") && strings.HasPrefix(s.dir+"/", path+"/") && len(path) >= len(best) {
			best = path
			id = strings.Join([]string{fields[0], fields[2], fields[3], fields[4]}, " ")
		}
	}
	if best != s.expectedMount() || id == "" || s.mountID != "" && s.mountID != id {
		return errors.New("storage unmounted or replaced")
	}
	s.mountID = id
	return nil
}

// Reject symlink components and pin the original directory across saves.
func (s *Store) check() error {
	path := s.dir
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return errors.New("invalid storage path")
	}
	if s.mountPoint != "" && !strings.HasPrefix(path, "/mnt/") {
		return errors.New("unexpected mount setting")
	}
	if strings.HasPrefix(path, "/mnt/") {
		mounts, err := os.Open("/proc/self/mountinfo")
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(mounts, 4*MiB+1))
		mounts.Close()
		if len(data) > 4*MiB {
			return errDirectoryLimit
		}
		if err != nil {
			return err
		}
		if err = s.checkMount(string(data)); err != nil {
			return err
		}
	}
	if runtime.GOOS == "darwin" && (strings.HasPrefix(path, "/tmp/") || strings.HasPrefix(path, "/var/")) {
		path = "/private" + path
	}
	base := "/"
	for _, part := range strings.Split(path[1:], "/") {
		base = filepath.Join(base, part)
		st, err := os.Lstat(base)
		if os.IsNotExist(err) && s.identity == nil {
			if err = os.Mkdir(base, 0700); err != nil {
				return err
			}
			st, err = os.Lstat(base)
		}
		if err != nil {
			return err
		}
		if !st.IsDir() {
			return errors.New("unsafe storage directory")
		}
		if base == path {
			if s.identity != nil && !os.SameFile(st, s.identity) {
				return errors.New("storage replaced")
			}
			s.identity = st
		}
	}
	return nil
}

func (s *Store) maintain(h *History, now int64) error { return s.save(h, now, true) }

// Files are ordered by start, widest first. A daily file can coexist with
// interrupted compaction sources or independent records from another version.
func dayGroup(files []segment) []segment {
	end := (files[0].start/day + 1) * day
	i := 1
	for i < len(files) && files[i].start < end {
		i++
	}
	return files[:i]
}

var errDailyConflict = errors.New("inconsistent archive sources")
var errKeepSources = errors.New("independent daily and hourly history")

// Reconcile one daily row at a time. Only an exact reconstruction proves
// that an hourly source may be discarded. Never infer equality by prorating
// a partial overlap of an aggregate.
func walkDay(files []segment, read func(segment) (storedArchive, error), emit rowVisitor) (daily, keep bool, err error) {
	return reconcileDay(files, read, emit, nil)
}

// Only the offline quarantine audit supplies gaps. It never emits a row
// into a history, authorizes a merge, or removes a source.
func reconcileDay(files []segment, read func(segment) (storedArchive, error), emit rowVisitor, gaps *sourceGaps) (daily, keep bool, err error) {
	partial := false
	var base storedArchive
	if len(files) > 0 && files[0].width == day {
		base, err = read(files[0])
		if err != nil {
			if !errors.Is(err, errQuarantined) {
				return false, false, err
			}
			base = storedArchive{}
		} else {
			daily = true
		}
		files = files[1:]
	}
	var parts []Frame
	var origin rowSources
	peaks := map[int64][]peakRate{}
	take := func() error {
		r := base.Frames[0]
		if len(parts) > 0 {
			if !gaps.covers(parts[0].End, r.End) || !partialFits(parts[0], r) {
				return errDailyConflict
			}
			delete(peaks, r.Start)
			parts = nil
		}
		partial = false
		base.Frames = base.Frames[1:]
		return emit(base, r, rowSources{})
	}
	order := archiveOrder{emit: func(a storedArchive, r Frame, src rowSources) error {
		for len(base.Frames) > 0 && base.Frames[0].End <= r.Start {
			if e := take(); e != nil {
				return e
			}
		}
		if len(base.Frames) == 0 || r.End <= base.Frames[0].Start {
			keep = daily
			return emit(a, r, src)
		}
		for at := r.Start; at < r.End; {
			if len(base.Frames) == 0 {
				return errDailyConflict
			}
			target := base.Frames[0]
			next := target.Start
			if len(parts) > 0 {
				next = parts[0].End
				// A legacy daily row spanning multiple files cannot be
				// verified after only a subset of those files is deleted.
				if src != origin || src.shard != "" && src.hour != "" {
					keep = true
				}
			} else {
				origin = src
			}
			if at != next {
				if !gaps.covers(next, at) {
					return errDailyConflict
				}
				partial = true
				if len(parts) > 0 {
					parts[0].End = at
				}
			}
			if !sameCoverage(target, r) {
				return errDailyConflict
			}
			part := clip(r, at, min(r.End, target.End))
			parts = roll(parts, peaks, part, a.Peaks[r.Start], day)
			if len(parts) != 1 || len(parts[0].Values) > len(target.Values) {
				return errDailyConflict
			}
			at = part.End
			if at == target.End {
				if partial {
					if !partialFits(parts[0], target) {
						return errDailyConflict
					}
					parts = nil
					delete(peaks, target.Start)
					if e := take(); e != nil {
						return e
					}
					continue
				}
				if !slices.Equal(parts[0].Values, target.Values) {
					return errDailyConflict
				}
				x, y := base.Peaks[target.Start], peaks[target.Start]
				if len(y) > 0 && len(x) == 0 {
					if base.Peaks == nil {
						base.Peaks = make(map[int64][]peakRate)
					}
					base.Peaks[target.Start] = y
					keep = true
				} else if len(y) > 0 && !slices.Equal(x, y) {
					return errDailyConflict
				}
				delete(peaks, target.Start)
				parts = nil
				if e := take(); e != nil {
					return e
				}
			}
		}
		return nil
	}}
	for _, f := range files {
		if err = order.before(f); err != nil {
			return
		}
		a, e := read(f)
		if errors.Is(e, errQuarantined) {
			continue
		}
		if e != nil {
			return false, false, e
		}
		if daily {
			for k, e := range a.Entities {
				if !strings.HasPrefix(k, "d:") {
					continue
				}
				prior := base.Entities[k]
				if e.Seen > prior.Seen || e.First > 0 && (prior.First == 0 || e.First < prior.First) {
					keep = true
				}
			}
		}
		if err = order.add(f, a); err != nil {
			return
		}
	}
	if err = order.flush(); err != nil {
		return
	}
	for len(base.Frames) > 0 {
		if err = take(); err != nil {
			return
		}
	}
	return daily, keep, nil
}

func (s *Store) compactDay(files []segment, d, now int64) error {
	h := dailyHistory(d, now)
	var previous rowSources
	emit := func(a storedArchive, r Frame, src rowSources) error {
		if h.readings+len(r.Values) > 32768 || len(h.tiers[0]) >= 4096 {
			return errSegmentLimit
		}
		if r.Start < h.last() {
			return errors.New("overlapping archive sources")
		}
		for _, v := range r.Values {
			if v.Key != "wan" {
				if _, ok := h.entities[v.Key]; !ok && len(h.entities) >= maxEntities {
					return errSegmentLimit
				}
				h.entities[v.Key] = mergeEvidence(h.entities[v.Key], a.Entities[v.Key])
			}
		}
		// Keep each source independently verifiable after any unlink.
		// Duplicate rows may have peaks in only one of their two files.
		if src != previous || src.shard != "" && src.hour != "" {
			h.restoreBoundary = r.Start
		}
		previous = src
		h.insert(0, r, a.Peaks[r.Start])
		return nil
	}
	first := sort.Search(len(files), func(i int) bool { return files[i].start >= d })
	if first == len(files) || files[first].start >= d+day {
		return nil
	}
	read := func(f segment) (storedArchive, error) {
		a, err := s.readLive(f)
		if err == nil {
			err = attachSightings(h.entities, a.Entities, f.start, f.start+f.width)
		}
		return a, err
	}
	daily, keep, err := walkDay(dayGroup(files[first:]), read, emit)
	if err != nil {
		return err
	}
	if keep {
		return errKeepSources
	}
	if daily {
		return s.syncHistory()
	}
	return s.write(h, d, day)
}

func dailyHistory(d, now int64) *History {
	if d+day <= now-365*day {
		return newHistory(366)
	}
	if d+day <= now-90*day {
		return newHistory(91)
	}
	return newHistory(90)
}

// Reserve two slots for today's tier transitions. Rotate through up to
// four older singleton days per maintenance or quota pass, even on failure.
// Neither the cursor nor the identity cache is required for correctness.
const repackBacklog = 4

type repackObservation struct {
	info os.FileInfo
	step int64
}

func (s *Store) repackDays(h *History, files []segment, now int64) (bool, error) {
	today := now / day * day
	hourly, daily := today-91*day, today-366*day
	index := func(d int64) int { return sort.Search(len(files), func(i int) bool { return files[i].start >= d }) }
	eligible := func(i int) bool {
		return i < len(files) && files[i].width == day && files[i].start <= hourly && (i+1 == len(files) || files[i+1].start >= files[i].start+day)
	}
	var batch []segment
	for _, d := range []int64{daily, hourly} {
		if i := index(d); eligible(i) && files[i].start == d {
			batch = append(batch, files[i])
		}
	}
	// The sorted inventory after the cutoff cannot contain any backlog.
	end := index(hourly)
	first := min(index(s.repackCursor), end)
	left := repackBacklog
	for n := 0; n < end && left > 0; n++ {
		i := (first + n) % end
		if eligible(i) && files[i].start != hourly && files[i].start != daily {
			batch = append(batch, files[i])
			left--
		}
	}
	before := s.writtenBytes
	for _, f := range batch {
		if f.start != hourly && f.start != daily {
			s.repackCursor = f.start + day
		}
		step := int64(hour)
		if f.start <= daily {
			step = day
		}
		err := s.repack(h, f, step)
		if s.retirePending {
			return false, err
		}
		if errors.Is(err, errStorageReserve) || errors.Is(err, errSegmentLimit) || errors.Is(err, errQuarantined) || errors.Is(err, errDirectoryLimit) || errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
			continue
		}
		if err != nil {
			return false, err
		}
	}
	return before != s.writtenBytes, nil
}

func repackAdjacent(a, b Frame, step int64) bool {
	return a.End == b.Start && a.Start/step == (b.End-1)/step && sameCoverage(a, b)
}

// Adjacent rows suffice to locate the first possible reduction. Overflow
// across a longer run is checked against the running sum during repacking.
func canRepack(rows []Frame, step int64) bool {
	for i := 1; i < len(rows); i++ {
		a, b := rows[i-1], rows[i]
		if repackAdjacent(a, b, step) && repackFits(a.Values, b.Values) {
			return true
		}
	}
	return false
}

// Valid archives can hold counters that fit individually but not as
// a sum. Keep the original boundary in that case. Both lists are sorted.
func repackFits(x, y []Value) bool {
	for len(x) > 0 && len(y) > 0 {
		switch {
		case x[0].Key < y[0].Key:
			x = x[1:]
		case x[0].Key > y[0].Key:
			y = y[1:]
		default:
			if x[0].Down > ^y[0].Down || x[0].Up > ^y[0].Up {
				return false
			}
			x, y = x[1:], y[1:]
		}
	}
	return true
}

type repackColumn struct {
	Bytes
	peak peakRate
}

type repackRun struct {
	cols     map[string]repackColumn
	keys     []string
	measured bool
	sum      peakRate
}

func (run *repackRun) add(f Frame, rates []peakRate) bool {
	// Check the entire frame before touching any accumulated column.
	for _, v := range f.Values {
		b := run.cols[v.Key]
		if b.Down > ^v.Down || b.Up > ^v.Up {
			return false
		}
	}
	for k, v := range f.Values {
		col, ok := run.cols[v.Key]
		if !ok {
			run.keys = append(run.keys, v.Key)
		}
		col.add(v.Bytes)
		if len(rates) > 0 {
			col.peak.take(rates[k])
		}
		run.cols[v.Key] = col
	}
	if len(rates) > 0 {
		run.measured = true
		run.sum.take(rates[len(f.Values)])
	}
	return true
}

func (run *repackRun) columns() ([]Value, []peakRate) {
	sort.Strings(run.keys)
	values := make([]Value, len(run.keys))
	var rates []peakRate
	if run.measured {
		rates = make([]peakRate, len(run.keys)+1)
		rates[len(run.keys)] = run.sum
	}
	for k, key := range run.keys {
		c := run.cols[key]
		values[k] = Value{key, c.Bytes}
		if run.measured {
			rates[k] = c.peak
		}
	}
	return values, rates
}

// Accumulate by key and materialize sorted columns once per run. Coverage
// depends only on Clients and non-device keys, so adjacent rows suffice.
func repackRows(a storedArchive, step int64) ([]Frame, map[int64][]peakRate) {
	var rows []Frame
	peaks := map[int64][]peakRate{}
	run := repackRun{cols: map[string]repackColumn{}}
	for i := 0; i < len(a.Frames); i++ {
		row := a.Frames[i]
		rates := a.Peaks[row.Start]
		if i+1 < len(a.Frames) && repackAdjacent(row, a.Frames[i+1], step) {
			clear(run.cols)
			run = repackRun{cols: run.cols, keys: run.keys[:0]}
			run.add(row, rates)
			for i+1 < len(a.Frames) {
				next := a.Frames[i+1]
				if !repackAdjacent(a.Frames[i], next, step) || !run.add(next, a.Peaks[next.Start]) {
					break
				}
				row.End = next.End
				i++
			}
			row.Values, rates = run.columns()
		}
		rows = append(rows, row)
		if len(rates) > 0 {
			peaks[row.Start] = rates
		}
	}
	return rows, peaks
}

func (s *Store) repack(h *History, f segment, step int64) error {
	slot := &s.repacked[uint64(f.start/day)%uint64(len(s.repacked))]
	st, err := os.Lstat(f.path)
	if err != nil {
		return err
	}
	if slot.step == step && sameObservation(slot.info, st) {
		return nil
	}
	a, err := s.readLive(f)
	if err != nil {
		return err
	}
	rows, peaks := repackRows(a, step)
	if len(rows) < len(a.Frames) {
		a.Frames, a.Peaks = rows, peaks
		before := s.writtenBytes
		if err = s.publishSegment(h, f.start, day, a); err != nil {
			if before != s.writtenBytes {
				s.retirePending = true
			}
			return err
		}
		st, err = os.Lstat(f.path)
		if err != nil {
			return err
		}
	}
	*slot = repackObservation{st, step}
	return nil
}

const (
	dirBatch          = 128
	maxStorageEntries = 65536
	maxSegmentFiles   = 49152
)

var errDirectoryLimit = errors.New("storage directory limit exceeded")

// A scan either visits every entry or fails. Never treat a truncated
// inventory as a complete backup, or use it to choose quota victims.
func scanStorage(path string, budget *int, visit func(os.DirEntry) error) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		batch, err := f.ReadDir(dirBatch)
		if err != nil && err != io.EOF {
			return err
		}
		if len(batch) > *budget {
			return errDirectoryLimit
		}
		*budget -= len(batch)
		for _, e := range batch {
			if e2 := visit(e); e2 != nil {
				return e2
			}
		}
		if err == io.EOF {
			return nil
		}
	}
}

// Only reclaim private scratch names during startup. Finish enumeration
// before deleting entries so a directory cursor never skips a sibling.
func (s *Store) cleanPending(backupsOnly bool) error {
	budget := maxStorageEntries
	// A crash may leave a complete restore beside a complete live inventory.
	// Share one separate, bounded allowance across all staging directories.
	staged := maxSegmentFiles
	var remove []string
	err := scanStorage(s.dir, &budget, func(e os.DirEntry) error {
		name := e.Name()
		if (backupsOnly || !scratchName.MatchString(name)) && !abandonedBackup.MatchString(name) {
			return nil
		}
		path := filepath.Join(s.dir, name)
		if e.Type().IsRegular() && (strings.HasPrefix(name, ".pending-") || abandonedBackup.MatchString(name)) {
			remove = append(remove, path)
		}
		if e.IsDir() && strings.HasPrefix(name, ".stage-") {
			empty := true
			err := scanStorage(path, &staged, func(f os.DirEntry) error {
				if !segmentName.MatchString(f.Name()) || !f.Type().IsRegular() {
					empty = false
					return nil
				}
				remove = append(remove, filepath.Join(path, f.Name()))
				return nil
			})
			if err != nil {
				return err
			}
			if empty {
				remove = append(remove, path)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(remove) > 0 {
		if err = s.check(); err != nil {
			return err
		}
	}
	for _, path := range remove {
		if err = os.Remove(path); err != nil {
			return err
		}
	}
	return nil
}

var scratchName = regexp.MustCompile(`^\.(stage|pending)-[0-9]+$`)

var abandonedBackup = regexp.MustCompile(`^wrtflow-[0-9]+-[0-9]+\.pending$`)

// A temporary file occupies one directory entry. A new segment also needs
// a slot in the restart inventory, even for a transient daily replacement.
func (s *Store) reserveEntry(path string) error {
	budget := maxStorageEntries - 1
	count := 0
	replace := false
	name := filepath.Base(path)
	err := scanStorage(s.dir, &budget, func(e os.DirEntry) error {
		if e.Name() == name {
			if !e.Type().IsRegular() {
				return errors.New("unsafe segment")
			}
			replace = true
		}
		if segmentName.MatchString(e.Name()) {
			count++
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !replace && count >= maxSegmentFiles {
		return errDirectoryLimit
	}
	return nil
}
