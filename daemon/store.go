package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

type Store struct {
	dir             string
	limit           int64
	saved, usage    int64
	pruned, damaged bool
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
	}
	return fmt.Sprintf("%s-%010d.wfg", p, start)
}

var segmentName = regexp.MustCompile(`^[dh]-[0-9]{10}\.wfg$`)

// Only consider our exact file names. Keep UCI, the web page and the history
// in independent locations so package removal cannot erase user history.
func (s *Store) files() ([]segment, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var files []segment
	var total int64
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !segmentName.MatchString(name) {
			continue
		}
		st, err := e.Info()
		if err != nil {
			return nil, err
		}
		t, _ := strconv.ParseInt(name[2:12], 10, 64)
		width := hour
		if name[0] == 'd' {
			width = day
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

func readArchive(f segment) (archive, error) {
	var a archive
	file, err := os.Open(f.path)
	if err != nil {
		return a, err
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		return a, err
	}
	defer gz.Close()
	buf, err := io.ReadAll(io.LimitReader(gz, 16*MiB+1))
	if err != nil {
		return a, err
	}
	if len(buf) > 16*MiB {
		return a, errors.New("archive too large")
	}
	if err = json.Unmarshal(buf, &a); err != nil {
		return a, err
	}
	if a.Version != 1 || len(a.Frames) == 0 || len(a.Entities) > maxEntities {
		return a, errors.New("invalid archive header")
	}
	last := f.start
	for _, r := range a.Frames {
		if r.Start < last || r.Start >= r.End || r.End > f.start+f.width || r.End-r.Start > quarter || len(r.Values) > maxEntities+1 {
			return a, errors.New("invalid archive range")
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
	return a, nil
}

func (s *Store) load(h *History, now int64) error {
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	entries, err := s.files()
	if err != nil {
		return err
	}
	compactBefore := (now - 2*day) / day * day
	// A completed daily snapshot supersedes the hours even if power failed
	// before they were unlinked. Never replay any interval twice.
	days := map[int64]bool{}
	for _, f := range entries {
		if f.start+f.width <= now-h.retention || days[f.start/day] {
			continue
		}
		if f.start > now {
			continue
		}
		a, err := readArchive(f)
		if err != nil {
			s.damaged = true
			logErr("archive "+filepath.Base(f.path), err)
			continue
		}
		if f.width == day {
			days[f.start/day] = true
		}
		for _, r := range a.Frames {
			if r.Start < h.last() || r.End > now || r.End <= now-h.retention {
				continue
			}
			values := r.Values[:0]
			for _, v := range r.Values {
				if v.Key != "wan" {
					e := a.Entities[v.Key]
					prev, ok := h.entities[v.Key]
					if !ok && len(h.entities) >= maxEntities {
						h.limited = true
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
			if r.End <= compactBefore || f.width == day {
				h.push(0, r)
			} else {
				h.push(1, r)
			}
			h.trim(now)
			s.saved = r.End
		}
	}
	return nil
}

func (s *Store) write(h *History, start, width int64) error {
	step := minute
	if width == day {
		step = quarter
	}
	a := archive{Version: 1, Entities: map[string]Entity{}}
	h.visit(start, start+width, func(f Frame) {
		from, to := max(start, f.Start), min(start+width, f.End)
		if from != f.Start || to != f.End {
			values := make([]Value, len(f.Values))
			for i, v := range f.Values {
				values[i] = Value{v.Key, v.part(from-f.Start, to-f.Start, f.End-f.Start)}
			}
			f = Frame{from, to, f.Clients, values}
		}
		a.Frames = combine(a.Frames, f, step)
		for _, v := range f.Values {
			if v.Key != "wan" {
				a.Entities[v.Key] = h.entities[v.Key]
			}
		}
	})
	if len(a.Frames) == 0 {
		return nil
	}
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err := json.NewEncoder(gz).Encode(a); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(s.dir, &fs); err != nil {
		return err
	}
	if uint64(fs.Bavail)*uint64(fs.Bsize) < uint64(buf.Len()+reserve) || int64(buf.Len()) > s.limit {
		return errors.New("storage reserve reached")
	}
	path := filepath.Join(s.dir, fileName(start, width))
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
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	if dir, err := os.Open(s.dir); err == nil {
		dir.Sync()
		dir.Close()
	}
	return nil
}

func (s *Store) prune(h *History, now int64, compact bool) error {
	files, err := s.files()
	if err != nil {
		return err
	}
	// Compact old hour files once per UTC day. The replacement is durable
	// before any source file is removed.
	if compact && !s.damaged {
		before := (now - 2*day) / day * day
		done := map[int64]bool{}
		for _, f := range files {
			d := f.start / day * day
			if f.width != hour || d >= before || d+day <= now-h.retention || d+day <= h.first() {
				continue
			}
			if !done[d] {
				if err := s.write(h, d, day); err != nil {
					return err
				}
				done[d] = true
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
		if err := os.Remove(f.path); err != nil {
			return err
		}
		s.usage -= f.bytes
	}
	return nil
}

func (s *Store) save(h *History, now int64, compact bool) error {
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	last := h.last()
	if last > s.saved {
		start := max(h.first(), s.saved) / hour * hour
		for ; start < last; start += hour {
			if err := s.write(h, start, hour); err != nil {
				return err
			}
			s.saved = min(last, start+hour)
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
	if filepath.Clean(path) != path {
		return false
	}
	for _, prefix := range []string{"/etc/", "/mnt/", "/tmp/", "/usr/lib/"} {
		if strings.HasPrefix(path, prefix) && strings.HasSuffix(path, "/wrtflow") {
			return true
		}
	}
	return false
}
