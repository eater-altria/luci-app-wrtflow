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
		data, err := os.ReadFile("/proc/self/mountinfo")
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

func (s *Store) compactDay(files []segment, d, now int64) error {
	h := dailyHistory(d, now)
	order := archiveOrder{emit: func(a storedArchive, r Frame) error {
		if h.readings+len(r.Values) > 32768 || len(h.tiers[0]) >= 4096 {
			return errSegmentLimit
		}
		if r.Start < h.last() {
			return errors.New("overlapping archive sources")
		}
		for _, v := range r.Values {
			if v.Key != "wan" {
				h.entities[v.Key] = a.Entities[v.Key]
			}
		}
		h.insert(0, r, a.Peaks[r.Start])
		return nil
	}}
	for _, f := range files {
		if f.start < d || f.start >= d+day {
			continue
		}
		if err := order.before(f); err != nil {
			return err
		}
		a, err := readArchive(f)
		if err != nil {
			return err
		}
		if f.width == day {
			// The rename may be visible after an unsuccessful directory sync.
			// Never unlink the source segments until the verified replacement is durable.
			return s.syncHistory()
		}
		if err = order.add(f, a); err != nil {
			return err
		}
	}
	if err := order.flush(); err != nil {
		return err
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
		return s.syncHistory()
	}
	return s.write(h, f.start, day)
}

// Only reclaim private scratch names during startup, before the first writer.
func (s *Store) cleanPending(backupsOnly bool) error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if (backupsOnly || !scratchName.MatchString(name)) && !abandonedBackup.MatchString(name) {
			continue
		}
		path := filepath.Join(s.dir, name)
		if e.Type().IsRegular() && (strings.HasPrefix(name, ".pending-") || abandonedBackup.MatchString(name)) {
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

var abandonedBackup = regexp.MustCompile(`^wrtflow-[0-9]+-[0-9]+\.pending$`)
