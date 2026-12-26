package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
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

func mounted(path string) bool {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 5 && strings.HasPrefix(fields[4], "/mnt/") && strings.HasPrefix(path+"/", fields[4]+"/") {
			return true
		}
	}
	return false
}

// Reject symlink components and pin the original directory across saves.
func (s *Store) check() error {
	path := s.dir
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return errors.New("invalid storage path")
	}
	if strings.HasPrefix(path, "/mnt/") && !mounted(path) {
		return errors.New("storage unmounted")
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

func (s *Store) compactDay(files []segment, d, now int64) error {
	h := dailyHistory(d, now)
	for _, f := range files {
		if f.start < d || f.start >= d+day {
			continue
		}
		a, err := readArchive(f)
		if err != nil {
			return err
		}
		if f.width == day {
			return nil
		}
		for k, e := range a.Entities {
			h.entities[k] = e
		}
		for _, r := range a.Frames {
			if h.readings+len(r.Values) > 32768 || len(h.tiers[0]) >= 4096 {
				return errSegmentLimit
			}
			h.insert(0, r, a.Peaks[r.Start])
		}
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
func (s *Store) repack(f segment, now int64) error {
	a, err := readArchive(f)
	if err != nil {
		return err
	}
	h := dailyHistory(f.start, now)
	h.entities = a.Entities
	for _, r := range a.Frames {
		h.insert(0, r, a.Peaks[r.Start])
	}
	if len(h.tiers[0]) >= len(a.Frames) {
		return nil
	}
	return s.write(h, f.start, day)
}

// Only reclaim private scratch names during startup, before the first writer.
func (s *Store) cleanPending() error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if !scratchName.MatchString(name) {
			continue
		}
		path := filepath.Join(s.dir, name)
		if e.Type().IsRegular() && strings.HasPrefix(name, ".pending-") {
			if err = os.Remove(path); err != nil {
				return err
			}
		}
		if e.IsDir() && strings.HasPrefix(name, ".stage-") {
			files, err := os.ReadDir(path)
			if err != nil {
				return err
			}
			empty := true
			for _, f := range files {
				if !segmentName.MatchString(f.Name()) || !f.Type().IsRegular() {
					empty = false
					continue
				}
				if err = os.Remove(filepath.Join(path, f.Name())); err != nil {
					return err
				}
			}
			if empty {
				if err = os.Remove(path); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

var scratchName = regexp.MustCompile(`^\.(stage|pending)-[0-9]+$`)
