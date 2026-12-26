package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestF06R8Expired(t *testing.T) {
	_, c := isolatedService(t)
	c.days = 1
	r4file(t, c.history, t0, 1, 111)
	a := r4boot(t, c)
	d := a.disk
	d.perform(diskJob{op: "maintain", config: d.options.Load()})
	fs, e := d.store.files()
	checkedF01(t, e)
	if d.info().LastResult != "ok" || len(fs) != 0 {
		t.Fatal(d.info(), fs)
	}
	b := r4boot(t, c)
	t.Log("restart", b.disk.info().LastResult, b.r.Signals())
	b.server.publish(b.r, serviceFrame(t0+3*day-5), 5, true)
	b.disk.perform(diskJob{op: "save", config: b.disk.options.Load()})
	if b.disk.info().LastResult != "ok" {
		t.Error("save after restart failed", b.disk.info().Problem)
	}
}
func TestF06R8JournalResidual(t *testing.T) {
	_, c := isolatedService(t)
	r4file(t, c.history, t0, 1, 111)
	s := Store{dir: c.history, limit: 16 * MiB}
	p, e := s.backup("", t0+30)
	checkedF01(t, e)
	checkedF01(t, os.Rename(p, filepath.Join(c.history, journal)))
	checkedF01(t, os.WriteFile(filepath.Join(c.history, fileName(t0+hour, hour)), nil, 0600))
	a := r4boot(t, c)
	if st, e := os.Lstat(filepath.Join(c.history, fileName(t0+hour, hour))); e != nil || st.Size() != 0 {
		t.Fatal("lost residual", e)
	}
	if a.disk.info().LastResult != "ok" || a.r.History().last() != t0+5 {
		t.Error("journal blocked", a.disk.info().LastResult, a.r.History().last(), a.disk.prepare())
	}
}
func TestF06R8MixedDay(t *testing.T) {
	_, c := isolatedService(t)
	p := r4file(t, c.history, t0, 1, 111)
	checkedF01(t, os.Rename(p, filepath.Join(c.history, fileName(t0, day))))
	extra := r4file(t, c.history, t0+hour, 2, 222)
	a := r4boot(t, c)
	d := a.disk
	d.perform(diskJob{op: "maintain", config: d.options.Load()})
	_, active := os.Stat(filepath.Join(d.store.dir, filepath.Base(extra)))
	_, legacy := os.Stat(extra)
	if legacy != nil {
		t.Fatal(legacy)
	}
	t.Log("active missing", os.IsNotExist(active))
	for _, app := range []*service{a, r4boot(t, c)} {
		q := mustQuery(t, app.r.History(), Query{t0, t0 + 2*hour, "wan"}, t0+3*day)
		if app.disk.info().LastResult != "ok" || q.Total.Down != 333 || q.Covered != 10 {
			t.Error("silent partial migration", q.Total, q.Covered)
		}
	}
}

func TestF06EmptyRestoreAndRefill(t *testing.T) {
	_, c := isolatedService(t)
	r4file(t, c.history, t0, 1, 111)
	a := r4boot(t, c)
	s := a.disk.store
	empty := tmpStore(t)
	backup, err := empty.backup("", t0+10)
	checkedF01(t, err)
	data, err := os.ReadFile(backup)
	checkedF01(t, err)
	path := filepath.Join(s.dir, filepath.Base(backup))
	checkedF01(t, os.WriteFile(path, data, 0600))
	_, err = s.restore(path, t0+3*day)
	checkedF01(t, err)
	b := r4boot(t, c)
	if b.disk.info().LastResult != "ok" || b.r.History().last() != 0 {
		t.Fatal(b.disk.info())
	}
	b.server.publish(b.r, serviceFrame(t0+3*day-5), 5, true)
	b.disk.perform(diskJob{op: "save", config: b.disk.options.Load()})
	if b.disk.info().LastResult != "ok" {
		t.Fatal(b.disk.info())
	}
	fs, err := b.disk.store.files()
	checkedF01(t, err)
	if len(fs) != 1 {
		t.Fatal(fs)
	}
	checkedF01(t, os.Remove(fs[0].path))
	if r4boot(t, c).disk.info().LastResult != "failed" {
		t.Fatal("stale empty authorization")
	}
}
func TestF06DailyOverlap(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start int64
		down  uint64
		ok    bool
	}{
		{"duplicate", t0, 111, true}, {"different", t0, 112, false}, {"partial", t0 + 1, 111, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, c := isolatedService(t)
			p := r4file(t, c.history, t0, 1, 111)
			checkedF01(t, os.Rename(p, filepath.Join(c.history, fileName(t0, day))))
			late := r4file(t, c.history, t0, 2, tc.down)
			if tc.start != t0 {
				other := r4file(t, t.TempDir(), tc.start, 2, tc.down)
				checkedF01(t, os.Rename(other, late))
			}
			a := r4boot(t, c)
			if !tc.ok {
				if a.disk.info().LastResult != "failed" {
					t.Fatal("silent conflict", a.disk.info())
				}
				if _, err := os.Stat(late); err != nil {
					t.Fatal(err)
				}
				return
			}
			if a.disk.info().LastResult != "ok" {
				t.Fatal(a.disk.info())
			}
			a.disk.perform(diskJob{op: "maintain", config: a.disk.options.Load()})
			b := r4boot(t, c)
			if r := mustQuery(t, b.r.History(), Query{t0, t0 + day, "wan"}, t0+3*day); r.Total.Down != 111 || r.Covered != 5 {
				t.Fatal(r)
			}
		})
	}
}

func TestF06MixedDayAppend(t *testing.T) {
	_, c := isolatedService(t)
	p := r4file(t, c.history, t0+hour, 1, 111)
	checkedF01(t, os.Rename(p, filepath.Join(c.history, fileName(t0, day))))
	p = r4file(t, c.history, t0, 2, 222)
	checkedF01(t, os.Rename(p, filepath.Join(c.history, fileName(t0, shardWidth))))
	a := r4boot(t, c)
	d := a.disk
	d.perform(diskJob{op: "maintain", config: d.options.Load()})
	if d.store.earliest != t0 || d.info().LastResult != "ok" {
		t.Fatal(d.info(), d.store.earliest)
	}
	a.server.publish(a.r, serviceFrame(t0+3*day-5), 5, true)
	d.perform(diskJob{op: "save", config: d.options.Load()})
	if d.info().LastResult != "ok" {
		t.Fatal(d.info())
	}
	b := r4boot(t, c)
	if b.r.History().last() != t0+3*day {
		t.Fatal(b.disk.info())
	}
	q := mustQuery(t, b.r.History(), Query{t0, t0 + day, "wan"}, t0+3*day)
	if q.Total.Down != 333 || q.Covered != 10 {
		t.Fatal(q)
	}
}

func TestF06EmptyProofFailure(t *testing.T) {
	_, c := isolatedService(t)
	c.days = 1
	r4file(t, c.history, t0, 1, 111)
	a := r4boot(t, c)
	key := migrationTestProof(c)
	checkedF01(t, os.Rename(key, key+".old"))
	d := a.disk
	d.perform(diskJob{op: "maintain", config: d.options.Load()})
	fs, err := d.store.files()
	checkedF01(t, err)
	if len(fs) != 1 || d.info().LastResult != "failed" {
		t.Fatal(d.info(), fs)
	}
}

func TestF06ProofSyncRetry(t *testing.T) {
	_, c := isolatedService(t)
	c.days = 1
	r4file(t, c.history, t0, 1, 111)
	d := r4boot(t, c).disk
	key := migrationTestProof(c)
	proof, err := readMigrationProof(key)
	checkedF01(t, err)
	// The private rename completed, but its parent sync failed.
	proof.Generation++
	proof.Empty = true
	checkedF01(t, proof.save(key))
	d.perform(diskJob{op: "maintain", config: d.options.Load()})
	if d.info().LastResult != "ok" {
		t.Fatal(d.info())
	}
	fs, err := d.store.files()
	checkedF01(t, err)
	if len(fs) != 0 {
		t.Fatal(fs)
	}
	if b := r4boot(t, c); b.disk.info().LastResult != "ok" {
		t.Fatal(b.disk.info())
	}
}
