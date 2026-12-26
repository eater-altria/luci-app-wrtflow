package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestF11Last(t *testing.T) {
	_, c := isolatedService(t)
	f08Rows(t, c.history, hour, 1, [3]int64{0, 5, 123})
	a := r4boot(t, c)
	checkedF01(t, os.WriteFile(filepath.Join(a.disk.store.dir, fileName(t0, hour)), []byte("bad"), 0600))
	b := r4boot(t, c)
	if !b.disk.loaded || !b.disk.store.damaged || !b.disk.store.migration.proof.Empty {
		t.Fatal(b.disk.info())
	}
	x := r4boot(t, c)
	x.server.publish(x.r, serviceFrame(t0+3*day-5), 5, true)
	st := f11run(x.disk, "save")
	if !x.disk.loaded || st.LastResult != "ok" {
		t.Fatal(x.disk.loaded, st.LastResult, st.Problem, x.disk.prepare())
	}
	y := r4boot(t, c)
	if !y.disk.loaded || y.r.History().last() != t0+3*day || y.disk.store.migration.proof.Empty {
		t.Fatal(y.disk.info())
	}
	fs, e := y.disk.store.files()
	checkedF01(t, e)
	if len(fs) != 1 {
		t.Fatal(fs)
	}
	checkedF01(t, os.Remove(fs[0].path))
	if z := r4boot(t, c); z.disk.loaded || !errors.Is(z.disk.prepare(), errMigrationReceipt) {
		t.Fatal("old isolation authorized later loss")
	}
}
func TestF11Live(t *testing.T) {
	_, c := isolatedService(t)
	f08Rows(t, c.history, day, 1, [3]int64{0, 5, 111})
	f08Rows(t, c.history, hour, 2, [3]int64{10, 15, 222})
	a := r4boot(t, c)
	d := a.disk
	if !d.loaded {
		t.Fatal(d.prepare())
	}
	checkedF01(t, os.WriteFile(filepath.Join(d.store.dir, fileName(t0, hour)), []byte("bad"), 0600))
	a.server.publish(a.r, serviceFrame(t0+3*day-5), 5, true)
	for i := 0; i < 2; i++ {
		st := f11run(d, "save")
		if st.LastResult != "ok" || !d.store.damaged {
			t.Fatal(st)
		}
	}
	b := r4boot(t, c)
	if !b.disk.loaded {
		t.Fatal(b.disk.info())
	}
	q := mustQuery(t, b.r.History(), Query{t0, t0 + 5, "wan"}, t0+3*day)
	if q.Total.Down != 111 || q.Covered != 5 {
		t.Fatal(q)
	}
	if b.r.History().last() != t0+3*day {
		t.Error(b.disk.loaded, b.r.History().last(), t0+3*day)
	}
}
func TestF11QuotaRestart(t *testing.T) {
	s := tmpStore(t)
	f08Rows(t, s.dir, day, 1, [3]int64{295, 305, 30})
	f08Rows(t, s.dir, shardWidth, 2, [3]int64{295, 300, 10})
	f08Rows(t, s.dir, shardWidth, 2, [3]int64{300, 305, 20})
	h := newHistory(3)
	now := t0 + 3*day + 300
	checkedF01(t, s.load(h, now))
	s.limit = 4096
	s.syncDir = func(string) error { return os.ErrInvalid }
	if err := s.save(h, now, false); err != os.ErrInvalid {
		t.Log(err)
		t.Fatal("missing error")
	}
	fs, _ := s.files()
	if len(fs) != 2 || !s.retirePending {
		t.Fatal(fs)
	}
	x := &Store{dir: s.dir, limit: 4096}
	b := newHistory(3)
	checkedF01(t, x.load(b, now))
	t.Log("cold before save", mustQuery(t, b, Query{t0, t0 + 600, "wan"}, now).Total)
	checkedF01(t, x.save(b, now, false))
	y := newHistory(3)
	checkedF01(t, (&Store{dir: s.dir, limit: 4096}).load(y, now))
	if q := mustQuery(t, y, Query{t0, t0 + 600, "wan"}, now); q.Total.Down != 20 || q.Covered != 5 {
		t.Fatal(q)
	}
	q := mustQuery(t, b, Query{t0, t0 + 600, "wan"}, now)
	if q.Total.Down != 20 || q.Covered != 5 || x.usage > 4096 {
		t.Error(q.Total, q.Covered, x.usage)
	}
}
func f11run(d *diskWorker, op string) diskStatus {
	d.perform(diskJob{op: op, config: d.options.Load()})
	return d.info()
}

func TestF11IsolationRecovery(t *testing.T) {
	for _, mode := range []string{"before", "after", "sameProcess", "lost", "replace", "edit", "swapDir", "fake"} {
		t.Run(mode, func(t *testing.T) {
			_, c := isolatedService(t)
			src := f08Rows(t, c.history, hour, 1, [3]int64{0, 5, 123})
			original, err := os.ReadFile(src)
			checkedF01(t, err)
			a := r4boot(t, c)
			s := a.disk.store
			fs, err := s.files()
			checkedF01(t, err)
			f := fs[0]
			checkedF01(t, os.WriteFile(f.path, []byte("bad"), 0600))
			if mode == "before" || mode == "fake" {
				_, st, _ := inspectArchive(f)
				dir, e := os.MkdirTemp(s.dir, ".damaged-")
				checkedF01(t, e)
				if mode == "before" {
					checkedF01(t, s.beginIsolation(f, dir, st))
				} else {
					checkedF01(t, os.Rename(f.path, filepath.Join(dir, filepath.Base(f.path))))
				}
			} else {
				s.syncDir = func(string) error { return os.ErrInvalid }
				if _, e := s.readLive(f); !errors.Is(e, os.ErrInvalid) {
					t.Fatal(e)
				}
				p, e := readMigrationProof(s.migration.path)
				checkedF01(t, e)
				if p.Isolation == "" || p.Empty {
					t.Fatal(p)
				}
				dir := filepath.Join(s.dir, p.Isolation)
				dst := filepath.Join(dir, p.Segment)
				st, e := os.Lstat(dst)
				checkedF01(t, e)
				switch mode {
				case "lost":
					checkedF01(t, os.Remove(dst))
				case "replace", "edit":
					data := "BAD"
					if mode == "replace" {
						checkedF01(t, os.Rename(dst, dst+".prev"))
						data = "bad"
					}
					checkedF01(t, os.WriteFile(dst, []byte(data), 0600))
					checkedF01(t, os.Chtimes(dst, st.ModTime(), st.ModTime()))
				case "swapDir":
					checkedF01(t, os.Rename(dir, dir+".prev"))
					checkedF01(t, os.Mkdir(dir, 0700))
					checkedF01(t, os.Rename(filepath.Join(dir+".prev", p.Segment), dst))
				case "sameProcess":
					s.syncDir = nil
					checkedF01(t, s.save(a.r.History().checkpoint(), t0+3*day, false))
				}
			}
			b := r4boot(t, c)
			switch mode {
			case "before", "after", "sameProcess":
				if !b.disk.loaded || b.disk.store.migration.proof.Isolation != "" {
					t.Fatal(b.disk.info())
				}
				if mode != "sameProcess" && !b.disk.store.migration.proof.Empty {
					t.Fatal("no empty receipt")
				}
				if !r4boot(t, c).disk.loaded {
					t.Fatal("second restart")
				}
			default:
				if b.disk.loaded || !errors.Is(b.disk.prepare(), errMigrationReceipt) {
					t.Fatal("unauthorized empty", b.disk.info())
				}
			}
			got, e := os.ReadFile(src)
			checkedF01(t, e)
			if !bytes.Equal(original, got) {
				t.Fatal("rollback changed")
			}
		})
	}
}

func TestF11MixedPreflight(t *testing.T) {
	for _, mode := range []string{"maintenance", "idle", "quota", "expiry", "conflict", "future"} {
		t.Run(mode, func(t *testing.T) {
			s := tmpStore(t)
			d := f08Rows(t, s.dir, day, 1, [3]int64{0, 5, 111})
			p := f08Rows(t, s.dir, hour, 2, [3]int64{10, 15, 222})
			now := t0 + 3*day
			h := newHistory(7)
			checkedF01(t, s.load(h, now))
			switch mode {
			case "future":
				r4file(t, s.dir, t0, 3, 222)
			case "conflict":
				f08Rows(t, s.dir, hour, 2, [3]int64{0, 5, 222})
			default:
				checkedF01(t, os.WriteFile(p, []byte("bad"), 0600))
			}
			var err error
			switch mode {
			case "quota":
				s.limit = 4096
				fs, e := s.files()
				checkedF01(t, e)
				err = s.enforceQuota(fs, t0, now)
			case "idle":
				err = s.save(h, now, false)
			case "expiry":
				err = s.save(h, now+8*day, false)
			default:
				err = s.maintain(h, now)
			}
			if mode == "future" || mode == "conflict" {
				want := errDailyConflict
				if mode == "future" {
					want = errUnknownVersion
				}
				if !errors.Is(err, want) || s.damaged {
					t.Fatal(err, s.damaged)
				}
				_, e := os.Stat(p)
				checkedF01(t, e)
			} else {
				checkedF01(t, err)
				if !s.damaged {
					t.Fatal("missing isolation")
				}
			}
			if mode != "expiry" {
				_, e := os.Stat(d)
				checkedF01(t, e)
			}
		})
	}
}

func TestF11InitialLast(t *testing.T) {
	_, c := isolatedService(t)
	p := f08Rows(t, c.history, hour, 1, [3]int64{0, 5, 123})
	bad, err := os.ReadFile(p)
	checkedF01(t, err)
	bad[len(bad)-8] ^= 1
	checkedF01(t, os.WriteFile(p, bad, 0600))
	for i := 0; i < 2; i++ {
		a := r4boot(t, c)
		if !a.disk.loaded || a.disk.store.dir == c.history || !a.disk.store.migration.proof.Empty {
			t.Fatal(i, a.disk.info())
		}
	}
	got, err := os.ReadFile(p)
	checkedF01(t, err)
	if !bytes.Equal(got, bad) {
		t.Fatal("initial migration altered damaged rollback source")
	}
}
