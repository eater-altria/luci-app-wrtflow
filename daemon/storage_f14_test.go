package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestF14Restore(t *testing.T) {
	_, c := isolatedService(t)
	source := f08Rows(t, c.history, hour, 1, [3]int64{0, 5, 777})
	original, e := os.ReadFile(source)
	checkedF01(t, e)
	a := r4boot(t, c)
	s := a.disk.store
	backup, e := s.backup("", t0+3*day)
	checkedF01(t, e)
	data, e := os.ReadFile(backup)
	checkedF01(t, e)
	fs, e := s.files()
	checkedF01(t, e)
	checkedF01(t, os.WriteFile(fs[0].path, []byte("bad"), 0600))
	s.syncDir = func(string) error { return os.ErrInvalid }
	if _, e = s.readLive(fs[0]); !errors.Is(e, os.ErrInvalid) {
		t.Fatal(e)
	}
	checkedF01(t, os.WriteFile(filepath.Join(s.dir, journal), data, 0600))
	for i := 0; i < 2; i++ {
		b := r4boot(t, c)
		if !b.disk.loaded {
			t.Fatal(b.disk.prepare())
		}
		p, e := readMigrationProof(s.migration.path)
		checkedF01(t, e)
		q := mustQuery(t, b.r.History(), Query{t0, t0 + 5, "wan"}, t0+3*day)
		if q.Total.Down != 777 || q.Covered != 5 || p.Empty || p.Isolation != "" {
			t.Fatal(p, q.Total)
		}
		t.Log(i, q.Total, q.Covered, p.Generation)
	}
	got, e := os.ReadFile(source)
	checkedF01(t, e)
	if !bytes.Equal(original, got) {
		t.Fatal("source")
	}
}
func TestF14Partial(t *testing.T) {
	_, c := isolatedService(t)
	f08Rows(t, c.history, day, 1, [3]int64{295, 305, 30})
	f08Rows(t, c.history, shardWidth, 2, [3]int64{295, 300, 10})
	f08Rows(t, c.history, shardWidth, 2, [3]int64{300, 305, 20})
	a := r4boot(t, c)
	s := a.disk.store
	if !a.disk.loaded {
		t.Fatal(a.disk.prepare())
	}
	bak, e := s.backup("", t0+3*day)
	checkedF01(t, e)
	st, e := os.Stat(bak)
	checkedF01(t, e)
	job := diskJob{op: "restore", name: "manual/" + filepath.Base(bak), ref: backupRef(s.dir, st), config: a.disk.options.Load()}
	checkedF01(t, os.WriteFile(filepath.Join(s.dir, fileName(t0, shardWidth)), []byte("bad"), 0600))
	a.server.publish(a.r, serviceFrame(t0+3*day-5), 5, true)
	for i := 0; i < 2; i++ {
		st := f11run(a.disk, "save")
		if st.LastResult != "ok" || st.Problem != "damaged" {
			t.Fatal(st)
		}
	}
	_, e = a.disk.confirm(job)
	checkedF01(t, e)
	before := r4boot(t, c)
	if !before.disk.loaded || before.r.History().last() != t0+3*day {
		t.Fatal("missing new sample before restore")
	}
	f14Check(t, before, 0, 0)
	if s.conflict == "" {
		t.Fatal("no conflict evidence")
	}
	found := false
	for _, v := range a.r.Events() {
		if v.Key == "archive_conflict" {
			found = true
		}
	}
	if !found {
		t.Fatal("no archive conflict event")
	}
	checkedF01(t, a.disk.execute(job))
	_, e = os.Stat(filepath.Join(s.dir, fileName(t0+3*day-5-(hour-5), hour)))
	checkedF01(t, e)
	b := r4boot(t, c)
	f14Check(t, b, 30, 10)
	f14Check(t, r4boot(t, c), 30, 10)
	if !b.disk.loaded || b.r.History().last() != t0+3*day {
		t.Error("latest unavailable")
	}
}

func f14Check(t *testing.T, a *service, down uint64, covered int64) {
	t.Helper()
	if !a.disk.loaded {
		t.Fatal(a.disk.prepare())
	}
	q := mustQuery(t, a.r.History(), Query{t0, t0 + 600, "wan"}, t0+3*day)
	if q.Total.Down != down || q.Covered != covered {
		t.Fatal(q.Total, q.Covered)
	}
}

func f14Sources(t *testing.T, dir string, version int) {
	f08Rows(t, dir, day, version, [3]int64{295, 305, 30})
	f08Rows(t, dir, shardWidth, 2, [3]int64{295, 300, 10})
	f08Rows(t, dir, shardWidth, 2, [3]int64{300, 305, 20})
}

func TestF14Crash(t *testing.T) {
	for _, version := range []int{1, 2} {
		for _, stop := range []int{0, 1, 2, 3, 4, 5} {
			t.Run(fmt.Sprintf("v%d-stop%d", version, stop), func(t *testing.T) {
				_, c := isolatedService(t)
				f14Sources(t, c.history, version)
				a := r4boot(t, c)
				f14Check(t, a, 30, 10)
				s := a.disk.store
				bad := filepath.Join(s.dir, fileName(t0, shardWidth))
				checkedF01(t, os.WriteFile(bad, []byte("bad"), 0600))
				fs, err := s.files()
				checkedF01(t, err)
				originals := map[string][]byte{}
				for _, f := range fs {
					raw, e := os.ReadFile(f.path)
					checkedF01(t, e)
					originals[filepath.Base(f.path)] = raw
				}
				if stop == 0 {
					if _, e := s.readLive(fs[1]); !errors.Is(e, errQuarantined) {
						t.Fatal(e)
					}
				} else {
					calls := 0
					s.syncDir = func(string) error {
						calls++
						if calls == stop {
							return os.ErrInvalid
						}
						return nil
					}
					err = s.maintain(a.r.History().checkpoint(), t0+3*day)
					if !(version == 2 && stop == 5) && !errors.Is(err, os.ErrInvalid) {
						t.Fatal("did not interrupt", calls, err)
					}
				}
				b := r4boot(t, c)
				f14Check(t, b, 0, 0)
				dir := b.disk.store.dir
				if b.disk.store.conflict == "" || b.disk.info().Problem != "damaged" {
					t.Fatal(b.disk.info())
				}
				for n, x := range originals {
					got, e := os.ReadFile(filepath.Join(dir, b.disk.store.conflict, n))
					if e != nil || !bytes.Equal(got, x) {
						t.Fatal("lost input", n, e)
					}
				}
				if _, e := os.Stat(filepath.Join(dir, conflictIntent)); !os.IsNotExist(e) {
					t.Fatal("pending", e)
				}
				b.server.publish(b.r, serviceFrame(t0+3*day-5), 5, true)
				if st := f11run(b.disk, "save"); st.LastResult != "ok" {
					t.Fatal(st)
				}
				z := r4boot(t, c)
				f14Check(t, z, 0, 0)
				if z.r.History().last() != t0+3*day {
					t.Fatal("new hour lost")
				}
			})
		}
	}
}

func TestF14Refuse(t *testing.T) {
	for _, mode := range []string{"noEvidence", "unrelated", "different", "replacement", "lost", "unknown", "redirect", "changed"} {
		t.Run(mode, func(t *testing.T) {
			_, c := isolatedService(t)
			f14Sources(t, c.history, 1)
			a := r4boot(t, c)
			s := a.disk.store
			bad := filepath.Join(s.dir, fileName(t0, shardWidth))
			daily := filepath.Join(s.dir, fileName(t0, day))
			good := filepath.Join(s.dir, fileName(t0+300, shardWidth))
			checkedF01(t, os.WriteFile(bad, []byte("bad"), 0600))
			switch mode {
			case "noEvidence", "unrelated":
				checkedF01(t, os.Remove(bad))
				if mode == "unrelated" {
					p := f08Rows(t, s.dir, shardWidth, 2, [3]int64{600, 605, 1})
					checkedF01(t, os.WriteFile(p, []byte("bad"), 0600))
				}
			case "different":
				f08Rows(t, s.dir, shardWidth, 2, [3]int64{300, 305, 31})
			case "unknown":
				r4file(t, s.dir, t0+hour, 3, 77)
			default:
				s.syncDir = func(string) error { return os.ErrInvalid }
				if e := s.maintain(a.r.History().checkpoint(), t0+3*day); !errors.Is(e, os.ErrInvalid) {
					t.Fatal(e)
				}
				switch mode {
				case "replacement":
					raw, e := os.ReadFile(good)
					checkedF01(t, e)
					checkedF01(t, os.Rename(good, good+".orig"))
					checkedF01(t, os.WriteFile(good, raw, 0600))
				case "lost":
					checkedF01(t, os.Remove(good))
				case "redirect":
					checkedF01(t, os.Rename(good, good+".orig"))
					checkedF01(t, os.Symlink(good+".orig", good))
				case "changed":
					f08Rows(t, s.dir, shardWidth, 2, [3]int64{300, 305, 19})
				}
			}
			if b := r4boot(t, c); b.disk.loaded {
				t.Fatal("accepted untrusted history")
			}
			if mode == "different" || mode == "unrelated" || mode == "unknown" || mode == "noEvidence" {
				if _, e := os.Stat(daily); e != nil {
					t.Fatal(e)
				}
			}
		})
	}
}

func TestF14ColdInitial(t *testing.T) {
	for _, offset := range []int64{0, 300} {
		_, c := isolatedService(t)
		f14Sources(t, c.history, 1)
		p := filepath.Join(c.history, fileName(t0+offset, shardWidth))
		checkedF01(t, os.WriteFile(p, []byte("bad"), 0600))
		a := r4boot(t, c)
		f14Check(t, a, 0, 0)
		if a.disk.store.dir == c.history || a.disk.store.conflict == "" {
			t.Fatal(a.disk.info())
		}
		if data, e := os.ReadFile(p); e != nil || string(data) != "bad" {
			t.Fatal("lost rollback")
		}
		f14Check(t, r4boot(t, c), 0, 0)
	}
}

func TestF14QueuedRestore(t *testing.T) {
	_, c := isolatedService(t)
	f14Sources(t, c.history, 1)
	a := r4boot(t, c)
	d := a.disk
	s := d.store
	now := t0 + 3*day
	bak, e := s.backup("", now)
	checkedF01(t, e)
	st, e := os.Stat(bak)
	checkedF01(t, e)
	checkedF01(t, os.WriteFile(filepath.Join(s.dir, fileName(t0, shardWidth)), []byte("bad"), 0600))
	a.server.publish(a.r, serviceFrame(now-10), 5, true)
	if info := f11run(d, "save"); info.LastResult != "ok" {
		t.Fatal(info)
	}
	checkedF01(t, d.enqueue(diskJob{id: "recovery", op: "restore", at: now, name: "manual/" + filepath.Base(bak), ref: backupRef(s.dir, st)}))
	a.server.publish(a.r, serviceFrame(now-5), 5, true)
	d.perform(<-d.jobs)
	if info := d.info(); info.LastResult != "ok" {
		t.Fatal(info)
	}
	b := r4boot(t, c)
	f14Check(t, b, 30, 10)
	q := mustQuery(t, b.r.History(), Query{now - 10, now, "wan"}, now)
	if q.Covered != 5 || q.Total.Down != 550 {
		t.Fatal("post-submission tail", q.Total, q.Covered)
	}
	// Both live samples are in the pre-restore rollback. It must be a
	// complete readable backup independent of the preserved evidence.
	backups, e := filepath.Glob(filepath.Join(s.dir, "*.wfb"))
	checkedF01(t, e)
	if len(backups) != 2 {
		t.Fatal(backups)
	}
	for _, p := range backups {
		if p == bak {
			continue
		}
		tmp := tmpStore(t)
		checkedF01(t, s.unpack(p, tmp.dir, now))
		h := newHistory(30)
		checkedF01(t, tmp.load(h, now))
		q = mustQuery(t, h, Query{now - 10, now, "wan"}, now)
		if q.Covered != 10 || q.Total.Down != 1100 {
			t.Fatal("rollback missing samples", q.Total, q.Covered)
		}
	}
}

func TestF14ConcurrentConflict(t *testing.T) {
	s := tmpStore(t)
	f14Sources(t, s.dir, 2)
	d := f08Rows(t, s.dir, day, 2, [3]int64{295, 305, 30}, [3]int64{600, 605, 12})
	extra := f08Rows(t, s.dir, shardWidth, 2, [3]int64{600, 605, 42})
	checkedF01(t, os.WriteFile(filepath.Join(s.dir, fileName(t0, shardWidth)), []byte("bad"), 0600))
	for i := 0; i < 2; i++ {
		if e := s.load(newHistory(30), t0+3*day); !errors.Is(e, errDailyConflict) {
			t.Fatal(e)
		}
		for _, p := range []string{d, extra} {
			_, e := os.Stat(p)
			checkedF01(t, e)
		}
	}
}
