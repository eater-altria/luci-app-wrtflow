package main

import (
	"errors"
	"slices"
)

// Rows sharing this exact set of source files disappear together when
// compacted inputs are unlinked. Never aggregate across changes in this set.
type rowSources struct {
	hour, shard string
}

type rowVisitor func(storedArchive, Frame, rowSources) error

// Keep only the hour prefix and the current shard in memory. Merge them
// before comparing with a daily row, including when all three overlap.
type archiveOrder struct {
	prefix storedArchive
	path   string
	emit   rowVisitor
}

func (o *archiveOrder) pop() {
	o.prefix.Frames = o.prefix.Frames[1:]
	if len(o.prefix.Frames) == 0 {
		o.prefix = storedArchive{}
	}
}
func (o *archiveOrder) take() error {
	if err := o.emit(o.prefix, o.prefix.Frames[0], rowSources{hour: o.path}); err != nil {
		return err
	}
	o.pop()
	return nil
}
func (o *archiveOrder) flush() error {
	for len(o.prefix.Frames) > 0 {
		if err := o.take(); err != nil {
			return err
		}
	}
	return nil
}
func (o *archiveOrder) before(f segment) error {
	if rows := o.prefix.Frames; len(rows) > 0 && rows[len(rows)-1].End <= f.start {
		return o.flush()
	}
	return nil
}
func (o *archiveOrder) add(f segment, a storedArchive) error {
	if f.width == hour {
		if err := o.flush(); err != nil {
			return err
		}
		o.prefix = a
		o.path = f.path
		return nil
	}
	for _, r := range a.Frames {
		for len(o.prefix.Frames) > 0 && o.prefix.Frames[0].End <= r.Start {
			if err := o.take(); err != nil {
				return err
			}
		}
		source := rowSources{shard: f.path}
		chosen := a
		if len(o.prefix.Frames) > 0 && o.prefix.Frames[0].Start < r.End {
			prior := o.prefix.Frames[0]
			x, y := o.prefix.Peaks[prior.Start], a.Peaks[r.Start]
			if prior.Start != r.Start || prior.End != r.End || prior.Clients != r.Clients ||
				!slices.Equal(prior.Values, r.Values) || len(x) > 0 && len(y) > 0 && !slices.Equal(x, y) {
				return errDailyConflict
			}
			if len(x) > 0 {
				chosen = o.prefix
			}
			source.hour = o.path
			o.pop()
		}
		if err := o.emit(chosen, r, source); err != nil {
			return err
		}
	}
	return nil
}

// Read-only preflight, including files outside the current retention window.
func validateSources(files []segment, check func(storedArchive) error) error {
	read := func(f segment) (storedArchive, error) {
		a, err := readArchive(f)
		if err == nil && check != nil {
			err = check(a)
		}
		return a, err
	}
	return validateInventory(files, read)
}

func validateInventory(files []segment, read func(segment) (storedArchive, error)) error {
	for len(files) > 0 {
		group := dayGroup(files)
		files = files[len(group):]
		if _, _, err := walkDay(group, read, func(storedArchive, Frame, rowSources) error { return nil }); err != nil {
			return err
		}
	}
	return nil
}

// Single-file days and disjoint hours cannot have cross-file conflicts.
// Only open overlapping ranges before maintenance or final installation.
func validateOverlaps(files []segment) error {
	return checkOverlapGroups(files, func(group []segment) error { return validateInventory(group, readArchive) })
}

// Live preflight may quarantine repeatably damaged files. Re-plan from
// disk after a move, including quota and the remaining overlap topology.
// Restore staging and backup verification always use the strict reader.
func (s *Store) liveOverlaps(files []segment) ([]segment, error) {
	moved := false
	err := checkOverlapGroups(files, func(group []segment) error {
		err := validateInventory(group, func(f segment) (storedArchive, error) {
			a, e := s.readLive(f)
			if errors.Is(e, errQuarantined) {
				moved = true
			}
			return a, e
		})
		if errors.Is(err, errDailyConflict) && group[0].width == day {
			moved = true
			return s.isolateConflict(group[0].start)
		}
		return err
	})
	if err != nil || !moved {
		return files, err
	}
	files, err = s.files()
	if err != nil {
		return nil, err
	}
	return files, validateOverlaps(files)
}

func checkOverlapGroups(files []segment, check func([]segment) error) error {
	for len(files) > 0 {
		group := dayGroup(files)
		files = files[len(group):]
		for i := 1; i < len(group); i++ {
			prev := group[i-1]
			if group[i].start < prev.start+prev.width {
				if err := check(group); err != nil {
					return err
				}
				break
			}
		}
	}
	return nil
}
