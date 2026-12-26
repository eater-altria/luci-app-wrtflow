package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
)

// A strict conflict is never a usable day. Recognize only a demonstrable
// hole at the location of a separately confirmed damaged source. Complete
// rows, coverage and hour/shard duplicates still pass the normal checks.
type sourceGaps struct {
	bad  segment
	used bool
}

func (g *sourceGaps) covers(lo, hi int64) bool {
	if g == nil || lo >= hi || lo < g.bad.start || hi > g.bad.start+g.bad.width {
		return false
	}
	g.used = true
	return true
}

func partialFits(part, whole Frame) bool {
	values := whole.Values
	for _, v := range part.Values {
		for len(values) > 0 && values[0].Key < v.Key {
			values = values[1:]
		}
		if len(values) == 0 || values[0].Key != v.Key || v.Down > values[0].Down || v.Up > values[0].Up {
			return false
		}
		values = values[1:]
	}
	return true
}

func damagedOverlap(group []segment, bad segment) error {
	return auditDamagedOverlap(group, bad, readArchive)
}

func auditDamagedOverlap(group []segment, bad segment, read func(segment) (storedArchive, error)) error {
	if len(group) < 2 || group[0].width != day || bad.width == day || bad.start/day != group[0].start/day {
		return errDailyConflict
	}
	g := sourceGaps{bad: bad}
	_, _, err := reconcileDay(group, read, func(storedArchive, Frame, rowSources) error { return nil }, &g)
	if err != nil {
		return err
	}
	if !g.used {
		return errDailyConflict
	}
	return nil
}

const conflictIntent = ".conflict.pending"
const conflictRecord = "conflict.json"

// The evidence directory already contains the single bad input. Collect
// the other files of that UTC day there without choosing a winner.
type conflictMove struct {
	Dir      string            `json:"dir"`
	Day      int64             `json:"day"`
	Evidence map[string]string `json:"evidence"`
	Bad      string            `json:"bad"`
}

func (s *Store) conflictInputs(m conflictMove) ([]segment, error) {
	if !isolationName.MatchString(m.Dir) || m.Day <= 0 || m.Day%day != 0 || !segmentName.MatchString(m.Bad) || len(m.Evidence) > 1+int(day/hour+day/shardWidth) {
		return nil, errDailyConflict
	}
	dir := filepath.Join(s.dir, m.Dir)
	if _, err := migrationDir(dir); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(filepath.Join(dir, conflictRecord)); !os.IsNotExist(err) {
		return nil, errDailyConflict
	}
	files, err := s.files()
	if err != nil {
		return nil, err
	}
	moved, err := s.stageStore(dir).files()
	if err != nil {
		return nil, err
	}
	var bad segment
	var group []segment
	for _, f := range moved {
		if f.start/day != m.Day/day {
			return nil, errDailyConflict
		}
		if filepath.Base(f.path) == m.Bad {
			bad = f
		} else {
			group = append(group, f)
		}
	}
	if bad.path == "" {
		return nil, errDailyConflict
	}
	a, st, e := inspectArchive(bad)
	if st == nil {
		if e != nil {
			return nil, e
		}
		return nil, errDailyConflict
	}
	if s.migration == nil && a.Version != 0 && a.Version != 2 {
		return nil, errMigrationReceipt
	}
	for _, f := range files {
		if f.start/day == m.Day/day {
			group = append(group, f)
		}
	}
	if len(group)+1 != len(m.Evidence) {
		return nil, errDailyConflict
	}
	sort.Slice(group, func(i, j int) bool {
		if group[i].start == group[j].start {
			return group[i].width > group[j].width
		}
		return group[i].start < group[j].start
	})
	for i, f := range append(group, bad) {
		if i > 0 && i < len(group) && filepath.Base(f.path) == filepath.Base(group[i-1].path) {
			return nil, errDailyConflict
		}
		digest, e := s.isolationEvidence(dir, f.path, nil)
		if e != nil || digest != m.Evidence[filepath.Base(f.path)] {
			return nil, errMigrationReceipt
		}
	}
	// This includes files already moved before a crash, which are no
	// longer visible to the root inventory's version check. A committed
	// migration may contain both versions in its independent copy.
	read := func(f segment) (storedArchive, error) {
		a, e := readArchive(f)
		if e == nil && s.migration == nil && a.Version != 2 {
			return storedArchive{}, errMigrationReceipt
		}
		return a, e
	}
	if err = auditDamagedOverlap(group, bad, read); err != nil {
		return nil, err
	}
	return group, nil
}

func (s *Store) resumeConflict() error {
	path := filepath.Join(s.dir, conflictIntent)
	data, err := readPrivate(path, 32<<10)
	if os.IsNotExist(err) {
		return s.resumeIsolation()
	}
	if err != nil {
		return err
	}
	var m conflictMove
	if !uniqueJSON(data) || decodeArgs(data, &m) != nil {
		return errDailyConflict
	}
	group, err := s.conflictInputs(m)
	if err != nil {
		return err
	}
	if err = s.resumeIsolation(); err != nil {
		return err
	}
	dir := filepath.Join(s.dir, m.Dir)
	// A visible intent whose parent sync failed is not yet durable.
	if err = syncDirectory(s.dir); err != nil {
		return err
	}
	for i, f := range group {
		if filepath.Dir(f.path) == dir {
			continue
		}
		name := filepath.Base(f.path)
		dst := filepath.Join(dir, name)
		if _, e := os.Lstat(dst); !os.IsNotExist(e) {
			return errDailyConflict
		}
		st, e := os.Lstat(f.path)
		if e != nil {
			return e
		}
		if i == len(group)-1 {
			if err = s.beginIsolation(f, dir, st); err != nil {
				return err
			}
		}
		if digest, e := s.isolationEvidence(dir, f.path, st); e != nil || digest != m.Evidence[name] {
			return errMigrationReceipt
		}
		if err = os.Rename(f.path, dst); err != nil {
			return err
		}
		if err = syncDirectory(dir); err != nil {
			return err
		}
		if err = s.syncHistory(); err != nil {
			return err
		}
		if err = s.resumeIsolation(); err != nil {
			return err
		}
	}
	// Verify the final locations as well as the bytes before retiring intent.
	done, err := s.conflictInputs(m)
	if err != nil {
		return err
	}
	for _, f := range done {
		if filepath.Dir(f.path) != dir {
			return errDailyConflict
		}
	}
	if err = syncDirectory(dir); err != nil {
		return err
	}
	if err = s.syncHistory(); err != nil {
		return err
	}
	if err = os.Rename(path, filepath.Join(dir, conflictRecord)); err != nil {
		return err
	}
	s.noteConflict(m.Dir)
	if err = syncDirectory(dir); err != nil {
		return err
	}
	return s.syncHistory()
}

func (s *Store) noteConflict(name string) {
	s.damaged = true
	s.conflict = name
	s.firstRow = firstObservation{}
}

// Older versions may already have moved the damaged input before a crash.
// An empty directory, a name alone, or an unrelated bad file proves nothing.
func (s *Store) isolateConflict(d int64) error {
	fs, err := s.files()
	if err != nil {
		return err
	}
	var group []segment
	for _, f := range fs {
		if f.start/day == d/day {
			group = append(group, f)
		}
	}
	if len(group) < 2 || group[0].width != day {
		return errDailyConflict
	}
	candidate, err := s.findDamaged(group)
	if err != nil {
		return err
	}
	dir := filepath.Dir(candidate.path)
	m := conflictMove{Dir: filepath.Base(dir), Day: d, Bad: filepath.Base(candidate.path), Evidence: map[string]string{}}
	for _, f := range append(group, candidate) {
		digest, e := s.isolationEvidence(dir, f.path, nil)
		if e != nil {
			return e
		}
		m.Evidence[filepath.Base(f.path)] = digest
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err = s.reserveBackupEntries(1, false); err != nil {
		return err
	}
	path := filepath.Join(s.dir, conflictIntent)
	if _, e := os.Lstat(path); !os.IsNotExist(e) {
		return errDailyConflict
	}
	if err = writePrivate(path, data); err != nil {
		return err
	}
	return s.resumeConflict()
}

func (s *Store) findDamaged(group []segment) (segment, error) {
	d := group[0].start
	budget := maxStorageEntries
	var candidate segment
	err := scanStorage(s.dir, &budget, func(e os.DirEntry) error {
		if !e.IsDir() || !isolationName.MatchString(e.Name()) {
			return nil
		}
		path := filepath.Join(s.dir, e.Name())
		if _, e := migrationDir(path); e != nil {
			return e
		}
		if _, e := os.Lstat(filepath.Join(path, conflictRecord)); !os.IsNotExist(e) {
			return nil
		}
		stage := s.stageStore(path)
		bad, e2 := stage.files()
		if e2 != nil {
			return e2
		}
		budget -= stage.entryCount
		if budget < 0 {
			return errDirectoryLimit
		}
		if len(bad) != 1 || bad[0].start/day != d/day || bad[0].width == day {
			return nil
		}
		for _, f := range group {
			if filepath.Base(f.path) == filepath.Base(bad[0].path) {
				return nil
			}
		}
		if _, st, _ := inspectArchive(bad[0]); st == nil {
			return nil
		}
		if err := damagedOverlap(group, bad[0]); err != nil {
			if errors.Is(err, errDailyConflict) {
				return nil
			}
			return err
		}
		if candidate.path != "" {
			return errDailyConflict
		}
		candidate = bad[0]
		return nil
	})
	if err != nil {
		return segment{}, err
	}
	if candidate.path == "" {
		return segment{}, errDailyConflict
	}
	return candidate, nil

}
