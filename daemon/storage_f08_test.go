package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func f08Rows(t *testing.T, dir string, width int64, version int, rows ...[3]int64) string {
	a := storedArchive{archive: archive{Version: version}}
	for _, r := range rows {
		a.Frames = append(a.Frames, Frame{t0 + r[0], t0 + r[1], false, []Value{{"wan", Bytes{uint64(r[2]), 0}}}})
	}
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	checkedF01(t, json.NewEncoder(gz).Encode(a.archive))
	checkedF01(t, gz.Close())
	p := filepath.Join(dir, fileName((t0+rows[0][0])/width*width, width))
	checkedF01(t, os.WriteFile(p, b.Bytes(), 0600))
	raw, err := readArchive(segment{p, (t0 + rows[0][0]) / width * width, width, 0})
	if err != nil || raw.Version != version {
		t.Fatal(err, raw.Version)
	}
	return p
}
func TestF08Interleave(t *testing.T) {
	for _, mode := range []string{"alternating", "aggregate", "same", "partial", "different", "triple"} {
		t.Run(mode, func(t *testing.T) {
			_, c := isolatedService(t)
			var want uint64
			switch mode {
			case "alternating":
				f08Rows(t, c.history, day, 1, [3]int64{5, 10, 20}, [3]int64{15, 20, 40})
				f08Rows(t, c.history, hour, 2, [3]int64{0, 5, 10}, [3]int64{10, 15, 30})
				f08Rows(t, c.history, shardWidth, 2, [3]int64{20, 25, 50})
				want = 150
			case "aggregate":
				f08Rows(t, c.history, day, 1, [3]int64{0, 10, 30})
				f08Rows(t, c.history, hour, 2, [3]int64{0, 5, 10})
				f08Rows(t, c.history, shardWidth, 2, [3]int64{5, 10, 20})
				want = 30
			default:
				if mode == "triple" {
					f08Rows(t, c.history, day, 1, [3]int64{0, 5, 10})
				}
				f08Rows(t, c.history, hour, 1, [3]int64{0, 5, 10})
				r := [3]int64{0, 5, 99}
				if mode == "partial" {
					r = [3]int64{3, 8, 99}
				}
				if mode == "same" {
					r[2] = 10
					want = 10
				}
				f08Rows(t, c.history, shardWidth, 2, r)
			}
			a := r4boot(t, c)
			d := a.disk
			if want == 0 {
				if _, err := os.Stat(filepath.Join(c.history, upgradeDir)); !os.IsNotExist(err) {
					t.Fatal("published conflict", err)
				}
				if d.info().LastResult == "ok" {
					t.Error("ambiguous migration accepted", d.store.dir)
				} else {
					return
				}
			}
			if d.info().LastResult != "ok" {
				t.Fatal("valid migration failed")
			}
			d.perform(diskJob{op: "maintain", config: d.options.Load()})
			b := r4boot(t, c)
			q := mustQuery(t, b.r.History(), Query{t0, t0 + 60, "wan"}, t0+3*day)
			t.Log("maintenance", d.info().LastResult, "restart", b.disk.info().LastResult, q.Total, q.Covered)
			if want > 0 && (d.info().LastResult != "ok" || b.disk.info().LastResult != "ok" || q.Total.Down != want) {
				t.Error("dedup/maintenance")
			}
		})
	}
}
func TestF08PartialCleanup(t *testing.T) {
	_, c := isolatedService(t)
	f08Rows(t, c.history, hour, 1, [3]int64{295, 300, 10})
	f08Rows(t, c.history, shardWidth, 2, [3]int64{300, 305, 20})
	a := r4boot(t, c)
	s := a.disk.store
	fs, e := s.files()
	checkedF01(t, e)
	if len(fs) != 2 {
		t.Fatal(fs)
	}
	checkedF01(t, s.compactDay(fs, t0, t0+3*day))
	if b := r4boot(t, c); b.disk.info().LastResult != "ok" {
		t.Fatal("before deletion")
	}
	checkedF01(t, os.Rename(fs[0].path, fs[0].path+".removed"))
	b := r4boot(t, c)
	q := mustQuery(t, b.r.History(), Query{t0, t0 + 600, "wan"}, t0+3*day)
	if b.disk.info().LastResult != "ok" || q.Total.Down != 30 || q.Covered != 10 {
		t.Error("restart", b.disk.info().LastResult, q.Total, q.Covered)
	}
	b.disk.perform(diskJob{op: "maintain", config: b.disk.options.Load()})
	if _, err := os.Stat(fs[1].path); !os.IsNotExist(err) || b.disk.info().LastResult != "ok" {
		t.Fatal("cleanup failed", err, b.disk.info())
	}
}
func TestF08ConflictRestore(t *testing.T) {
	_, c := isolatedService(t)
	f08Rows(t, c.history, hour, 1, [3]int64{0, 5, 777})
	a := r4boot(t, c)
	d := a.disk
	s := d.store
	src := tmpStore(t)
	f08Rows(t, src.dir, day, 1, [3]int64{0, 5, 111})
	f08Rows(t, src.dir, hour, 2, [3]int64{0, 5, 222})
	p, e := src.backup("", t0+60)
	checkedF01(t, e)
	data, e := os.ReadFile(p)
	checkedF01(t, e)
	checkedF01(t, os.WriteFile(filepath.Join(s.dir, filepath.Base(p)), data, 0600))
	d.refresh(d.options.Load(), a.r.now().Unix())
	ref := firstBackupRef(t, d)
	_, e = d.write(context.Background(), a.r, "restore", []byte(fmt.Sprintf(`{"name":"manual/%s","ref":%q,"confirm":"restore"}`, filepath.Base(p), ref)))
	checkedF01(t, e)
	d.perform(<-d.jobs)
	_, je := os.Stat(filepath.Join(s.dir, journal))
	if !os.IsNotExist(je) || d.info().LastResult != "failed" {
		t.Fatal(je, d.info())
	}
	b := r4boot(t, c)
	for _, app := range []*service{a, b} {
		q := mustQuery(t, app.r.History(), Query{t0, t0 + 5, "wan"}, t0+3*day)
		t.Log(app.disk.info().LastResult, q.Total, "journal missing", os.IsNotExist(je))
		if b.disk.info().LastResult != "ok" || q.Total.Down != 777 {
			t.Error("original lost from active history")
		}
	}
}
func TestF08EmptyCycle(t *testing.T) {
	_, c := isolatedService(t)
	p := f08Rows(t, c.history, hour, 1, [3]int64{0, 5, 111})
	orig, e := os.ReadFile(p)
	checkedF01(t, e)
	empty := tmpStore(t)
	backup, e := empty.backup("", t0+10)
	checkedF01(t, e)
	data, e := os.ReadFile(backup)
	checkedF01(t, e)
	checkedF01(t, os.WriteFile(filepath.Join(c.history, journal), data, 0600))
	for i := 0; i < 3; i++ {
		a := r4boot(t, c)
		d := a.disk
		if d.info().LastResult != "ok" || a.r.History().last() != 0 {
			t.Fatal(i, d.info())
		}
		pr, e := readMigrationProof(migrationTestProof(c))
		checkedF01(t, e)
		if !pr.Empty || !pr.Committed {
			t.Fatal(pr)
		}
		a.server.publish(a.r, serviceFrame(t0+3*day-5), 5, true)
		d.perform(diskJob{op: "save", config: d.options.Load()})
		b := r4boot(t, c)
		if b.r.History().last() != t0+3*day {
			t.Fatal("refill")
		}
		pr, e = readMigrationProof(migrationTestProof(c))
		checkedF01(t, e)
		if pr.Empty {
			t.Fatal("stale permission")
		}
		t.Log("round", i, pr.Generation)
		checkedF01(t, os.WriteFile(filepath.Join(b.disk.store.dir, journal), data, 0600))
	}
	b := r4boot(t, c)
	if b.disk.info().LastResult != "ok" || b.r.History().last() != 0 {
		t.Fatal("empty replay")
	}
	got, e := os.ReadFile(p)
	if e != nil || !bytes.Equal(got, orig) {
		t.Fatal("rollback changed")
	}
}
func TestF08LegacyEmpty(t *testing.T) {
	_, c := isolatedService(t)
	original := f08Rows(t, c.history, hour, 1, [3]int64{0, 5, 777})
	a := r4boot(t, c)
	s := a.disk.store
	backup, e := s.backup("", t0+10)
	checkedF01(t, e)
	key := migrationTestProof(c)
	proof, e := readMigrationProof(key)
	checkedF01(t, e)
	proof.Generation = 0
	checkedF01(t, proof.save(key))
	checkedF01(t, os.Remove(filepath.Join(s.dir, filepath.Base(original))))
	for i := 0; i < 2; i++ {
		b := r4boot(t, c)
		if b.disk.info().LastResult != "failed" || b.r.Signals()["migration.recoveryRequired"] != 1 || b.disk.prepare() != errLegacyEmpty {
			t.Fatal(b.disk.info(), b.r.Signals())
		}
		current, e := readMigrationProof(key)
		checkedF01(t, e)
		if current != proof {
			t.Fatal("proof mutated")
		}
	}
	// A deliberate offline recovery uses a copy of a chosen backup.
	data, e := os.ReadFile(backup)
	checkedF01(t, e)
	path := filepath.Join(s.dir, journal)
	checkedF01(t, os.WriteFile(path, data, 0600))
	for i := 0; i < 2; i++ {
		b := r4boot(t, c)
		q := mustQuery(t, b.r.History(), Query{t0, t0 + 5, "wan"}, t0+3*day)
		if b.disk.info().LastResult != "ok" || q.Total.Down != 777 || b.r.Signals()["migration.recoveryRequired"] != 0 {
			t.Fatal(b.disk.info(), q.Total)
		}
	}
	for _, p := range []string{original, backup} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal(err)
		}
	}
}

func TestF08ConflictJournal(t *testing.T) {
	src, s := tmpStore(t), tmpStore(t)
	f08Rows(t, src.dir, hour, 2, [3]int64{0, 5, 100})
	f08Rows(t, src.dir, shardWidth, 2, [3]int64{1, 6, 100})
	p, e := src.backup("", t0+10)
	checkedF01(t, e)
	tx := filepath.Join(s.dir, journal)
	checkedF01(t, os.Rename(p, tx))
	orig := f08Rows(t, s.dir, hour, 2, [3]int64{0, 5, 777})
	old, e := os.ReadFile(orig)
	checkedF01(t, e)
	for i := 0; i < 2; i++ {
		if err := s.load(newHistory(1), t0+5*day); err != errDailyConflict {
			t.Fatal(err)
		}
		after, e := os.ReadFile(orig)
		checkedF01(t, e)
		if !bytes.Equal(old, after) {
			t.Fatal("active changed")
		}
		if _, e = os.Stat(tx); e != nil {
			t.Fatal(e)
		}
	}
}

func TestF08PartialTamper(t *testing.T) {
	s := tmpStore(t)
	p := f08Rows(t, s.dir, hour, 1, [3]int64{295, 300, 10})
	f08Rows(t, s.dir, shardWidth, 2, [3]int64{300, 305, 20})
	files, e := s.files()
	checkedF01(t, e)
	checkedF01(t, s.compactDay(files, t0, t0+3*day))
	checkedF01(t, os.Remove(p))
	f08Rows(t, s.dir, shardWidth, 2, [3]int64{300, 305, 21})
	if err := s.load(newHistory(90), t0+3*day); err != errDailyConflict {
		t.Fatal(err)
	}
}

func TestF08MaintainConflict(t *testing.T) {
	s := tmpStore(t)
	a := f08Rows(t, s.dir, hour, 2, [3]int64{0, 5, 10})
	b := f08Rows(t, s.dir, shardWidth, 2, [3]int64{0, 5, 11})
	for _, now := range []int64{t0 + 10, t0 + 3*day} {
		if err := s.maintain(newHistory(1), now); err != errDailyConflict {
			t.Errorf("unreported conflict %v", err)
		}
		for _, p := range []string{a, b} {
			if _, err := os.Stat(p); err != nil {
				t.Fatal(err)
			}
		}
	}
}
