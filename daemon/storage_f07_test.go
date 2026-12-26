package main

import (
	"compress/gzip"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestF07Rebuild(t *testing.T) {
	for _, mode := range []string{"normal", "idle", "reserve", "ENOSPC", "EDQUOT"} {
		t.Run(mode, func(t *testing.T) {
			s, h := tmpStore(t), newHistory(90)
			raw03(h, t0, 100)
			checkedF01(t, s.save(h.checkpoint(), h.last(), false))
			checkedF01(t, os.WriteFile(filepath.Join(s.dir, fileName(t0, hour)), []byte("bad"), 0600))
			if mode == "idle" {
				checkedF01(t, s.save(h.checkpoint(), h.last(), false))
			}
			raw03(h, t0+5, 10)
			if e := map[string]error{"reserve": errStorageReserve, "ENOSPC": syscall.ENOSPC, "EDQUOT": syscall.EDQUOT}[mode]; e != nil {
				s.checkSpace = func(string, int64) error { return e }
				if err := s.save(h.checkpoint(), h.last(), false); !errors.Is(err, e) {
					t.Fatal(err)
				}
				s.checkSpace = nil
			}
			checkedF01(t, s.save(h.checkpoint(), h.last(), false))
			c := coldF(t, s, h.last())
			r := mustQuery(t, c, Query{t0, h.last(), "wan"}, h.last())
			p, _, at, _ := c.peak(t0, h.last(), "wan")
			if r.Total.Down != 110 || r.Covered != 10 || p != 20 || at != t0 {
				t.Error("successful retry lost prefix", r.Total, r.Covered, p, at-t0)
			}
		})
	}
}
func TestF07Future(t *testing.T) {
	for _, extra := range []string{"", `,"layout":3`} {
		t.Run(fmt.Sprint(len(extra)), func(t *testing.T) {
			s, h := tmpStore(t), newHistory(90)
			raw03(h, t0, 50)
			checkedF01(t, s.save(h, h.last(), false))
			path := filepath.Join(s.dir, fileName(t0, hour))
			f, e := os.Create(path)
			checkedF01(t, e)
			g := gzip.NewWriter(f)
			fmt.Fprintf(g, `{"version":3%s,"frames":[]}`, extra)
			checkedF01(t, g.Close())
			checkedF01(t, f.Close())
			raw03(h, t0+5, 20)
			err := s.save(h, h.last(), false)
			if !errors.Is(err, errUnknownVersion) || s.damaged {
				t.Error("unsupported version", err, s.damaged, s.saved-t0)
			}
		})
	}
}
func TestF07Trim(t *testing.T) {
	for _, days := range []int{1, 2, 91, 366, 1826} {
		t.Run(fmt.Sprint(days), func(t *testing.T) {
			s, h := tmpStore(t), newHistory(days)
			for i := int64(0); i < 900; i += 5 {
				raw03(h, t0+i, uint64(i+1))
			}
			checkedF01(t, s.save(h.checkpoint(), h.last(), false))
			for _, age := range []int64{hour, day, 90 * day, 365 * day, 1825 * day} {
				if age < h.retention {
					h.age(t0 + age + 900)
				}
			}
			for i := int64(0); i <= 450; i += 5 {
				h.age(t0 + h.retention + i)
			}
			now := t0 + h.retention + 450
			c := newHistory(days)
			checkedF01(t, s.load(c, now))
			q := Query{t0, t0 + 900, "wan"}
			x, y := mustQuery(t, h, q, now), mustQuery(t, c, q, now)
			p, _, at, _ := h.peak(t0, t0+900, "wan")
			v, _, bt, _ := c.peak(t0, t0+900, "wan")
			if x.Total != y.Total || x.Covered != y.Covered || p != v || at != bt {
				t.Error(x.Total, y.Total, x.Covered, y.Covered, p, v, at, bt)
			}
		})
	}
}
func TestF07Spike(t *testing.T) {
	s, h := tmpStore(t), newHistory(1)
	for i := int64(0); i < 60; i += 5 {
		n := uint64(0)
		if i == 0 {
			n = 10000
		}
		raw03(h, t0+i, n)
	}
	checkedF01(t, s.save(h.checkpoint(), h.last(), false))
	h.age(t0 + hour + 60)
	now := t0 + day + 30
	h.age(now)
	c := newHistory(1)
	checkedF01(t, s.load(c, now))
	for _, x := range []*History{h, c} {
		r := mustQuery(t, x, Query{t0, t0 + 60, "wan"}, now)
		p, _, at, _ := x.peak(t0, t0+60, "wan")
		if r.Total.Down != 5000 || r.Covered != 30 || p != 0 || at != 0 {
			t.Fatal(r.Total, r.Covered, p, at)
		}
	}
}
func TestF07Limit(t *testing.T) {
	if maxSegmentFiles > 32 {
		t.Skip("scaled only")
	}
	s, h := tmpStore(t), newHistory(3000)
	seedF05(t, s, 1, maxSegmentFiles+1)
	raw03(h, t0, 11)
	e := s.save(h.checkpoint(), h.last(), false)
	t.Log("save", e, s.saved-t0)
	fs, _ := os.ReadDir(s.dir)
	if !errors.Is(e, errDirectoryLimit) || len(fs) != maxSegmentFiles || s.saved != 0 {
		t.Fatal(e, len(fs), s.saved)
	}
	e = s.maintain(h.checkpoint(), h.last())
	if !errors.Is(e, errDirectoryLimit) || s.saved != 0 {
		t.Fatal(e, s.saved)
	}
	c := newHistory(3000)
	if e = s.load(c, h.last()); e != nil {
		t.Error("restart", e)
	}
}

func TestF07VersionLast(t *testing.T) {
	for _, prefix := range []string{`"layout":{"version":2,"data":[1,2]},`, `"frames":{"schema":"new"},`} {
		s, h := tmpStore(t), newHistory(1)
		path := filepath.Join(s.dir, fileName(t0, hour))
		f, e := os.Create(path)
		checkedF01(t, e)
		gz := gzip.NewWriter(f)
		_, e = fmt.Fprintf(gz, `{%s"version":3}`, prefix)
		checkedF01(t, e)
		checkedF01(t, gz.Close())
		checkedF01(t, f.Close())
		for _, now := range []int64{t0 + 10, t0 + 3*day} {
			if err := s.save(h, now, false); !errors.Is(err, errUnknownVersion) || s.damaged {
				t.Fatal(err, s.damaged)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestF07RebuildIdleRetry(t *testing.T) {
	s, h := tmpStore(t), newHistory(90)
	raw03(h, t0, 100)
	checkedF01(t, s.save(h, h.last(), false))
	checkedF01(t, os.WriteFile(filepath.Join(s.dir, fileName(t0, hour)), []byte("bad"), 0600))
	s.checkSpace = func(string, int64) error { return syscall.ENOSPC }
	if err := s.save(h, h.last(), false); !errors.Is(err, syscall.ENOSPC) {
		t.Fatal(err)
	}
	s.checkSpace = nil
	s.syncDir = func(string) error { return syscall.EIO }
	if err := s.save(h, h.last(), false); !errors.Is(err, syscall.EIO) || s.rebuild == nil {
		t.Fatal(err)
	}
	s.syncDir = nil
	checkedF01(t, s.save(h, h.last(), false))
	if s.rebuild != nil || s.earliest != t0 {
		t.Fatal(s.rebuild, s.earliest)
	}
	if b := coldF(t, s, h.last()); b.last() != t0+5 {
		t.Fatal(b.last())
	}
}

func TestF07Cache(t *testing.T) {
	s, h := tmpStore(t), newHistory(1)
	raw03(h, t0, 1)
	raw03(h, t0+40, 2)
	checkedF01(t, s.save(h, h.last(), false))
	for _, offset := range []int64{2, 5, 0, 45, 0} {
		checkedF01(t, s.prune(h, t0+day+offset, false))
		want := map[int64]int64{2: t0 + 2, 5: t0 + 40, 0: t0, 45: 0}[offset]
		if s.earliest != want {
			t.Fatal(offset, s.earliest, want)
		}
	}
	f := filepath.Join(s.dir, fileName(t0, hour))
	st, e := os.Stat(f)
	checkedF01(t, e)
	checkedF01(t, os.WriteFile(f, make([]byte, st.Size()), 0600))
	checkedF01(t, os.Chtimes(f, st.ModTime(), st.ModTime()))
	checkedF01(t, s.prune(h, h.last(), false))
	if !s.damaged || s.earliest != 0 {
		t.Fatal(s.damaged, s.earliest)
	}
}

func TestF07LimitPaths(t *testing.T) {
	if maxSegmentFiles > 32 {
		t.Skip("scaled only")
	}
	s, h := tmpStore(t), newHistory(3000)
	seedF05(t, s, 1, maxSegmentFiles)
	raw03(h, t0, 1)
	checkedF01(t, s.save(h, h.last(), false))
	raw03(h, t0+5, 2)
	checkedF01(t, s.save(h, h.last(), false))
	checkedF01(t, s.maintain(h, t0+4*day))
	raw03(h, t0+shardWidth, 3)
	if e := s.saveShards(h, t0, h.last()); !errors.Is(e, errDirectoryLimit) {
		t.Fatal(e)
	}
	files, e := s.files()
	checkedF01(t, e)
	if len(files) != maxSegmentFiles || s.saved != t0+10 {
		t.Fatal(len(files), s.saved)
	}
	alt := tmpStore(t)
	seedF05(t, alt, maxSegmentFiles+2, 2*maxSegmentFiles+2)
	p, e := alt.backup("", t0)
	checkedF01(t, e)
	path := filepath.Join(s.dir, filepath.Base(p))
	checkedF01(t, os.Rename(p, path))
	b, e := s.restore(path, t0)
	checkedF01(t, e)
	if b.first() != t0-(2*maxSegmentFiles+1)*day {
		t.Fatal(b.first())
	}
}

func TestF07ExpiredDamage(t *testing.T) {
	s, h := tmpStore(t), newHistory(1)
	checkedF01(t, os.WriteFile(filepath.Join(s.dir, fileName(t0, hour)), []byte("bad"), 0600))
	raw03(h, t0+2*day, 5)
	checkedF01(t, s.save(h, h.last(), false))
	if !s.damaged || s.saved != h.last() {
		t.Fatal(s.damaged, s.saved)
	}
}

func TestF07LimitStageRestart(t *testing.T) {
	if maxStorageEntries > 64 || maxSegmentFiles > 32 {
		t.Skip("scaled only")
	}
	s := tmpStore(t)
	seedF05(t, s, 1, maxSegmentFiles+1)
	stage, e := os.MkdirTemp(s.dir, ".stage-")
	checkedF01(t, e)
	seedF05(t, s.stageStore(stage), 1, maxSegmentFiles+1)
	for i := maxSegmentFiles + 1; i < maxStorageEntries; i++ {
		checkedF01(t, os.WriteFile(filepath.Join(s.dir, fmt.Sprint(i)), nil, 0600))
	}
	checkedF01(t, s.load(newHistory(3000), t0))
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	checkedF01(t, os.WriteFile(filepath.Join(s.dir, "unrelated"), nil, 0600))
	h := newHistory(3000)
	raw03(h, t0, 1)
	if err := s.save(h, h.last(), false); !errors.Is(err, errDirectoryLimit) {
		t.Fatal(err)
	}
	checkedF01(t, s.load(newHistory(3000), t0))
}

func TestF07LimitQuotaRecovery(t *testing.T) {
	if maxSegmentFiles > 32 {
		t.Skip("scaled only")
	}
	s, h := tmpStore(t), newHistory(3000)
	seedF05(t, s, 1, maxSegmentFiles+1)
	s.limit = 4096 * (maxSegmentFiles - 1)
	raw03(h, t0, 10)
	checkedF01(t, s.maintain(h, h.last()))
	if s.usage > s.limit || s.saved != t0+5 || !s.pruned {
		t.Fatal(s.usage, s.saved, s.pruned)
	}
}
