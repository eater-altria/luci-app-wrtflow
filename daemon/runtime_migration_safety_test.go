package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func r4file(t *testing.T, dir string, start int64, version int, down uint64) string {
	t.Helper()
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.NoCompression)
	f := serviceFrame(start)
	f.Values[1].Down = down
	checkedF01(t, json.NewEncoder(gz).Encode(archive{Version: version, Frames: []Frame{f.Frame}, Entities: f.Entities}))
	checkedF01(t, gz.Close())
	p := filepath.Join(dir, fileName(start, hour))
	checkedF01(t, os.WriteFile(p+".new", buf.Bytes(), 0600))
	checkedF01(t, os.Rename(p+".new", p))
	return p
}
func r4boot(t *testing.T, c serviceOptions) *service {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	a, e := newService(ctx, c, func() time.Time { return time.Unix(t0+3*day, 0) })
	checkedF01(t, e)
	a.startHistory()
	return a
}
func TestR4Mixed(t *testing.T) {
	_, c := isolatedService(t)
	p := r4file(t, c.history, t0, 1, 111)
	r4file(t, c.history, t0+hour, 2, 222)
	a := r4boot(t, c)
	d := a.disk
	d.perform(diskJob{op: "maintain", config: d.options.Load()})
	if _, e := os.Stat(p); e != nil {
		t.Errorf("v1 removed: %s status=%+v", e, d.info())
	}
}
func TestR4Receipt(t *testing.T) {
	_, c := isolatedService(t)
	r4file(t, c.history, t0, 1, 111)
	dst := filepath.Join(c.history, upgradeDir)
	checkedF01(t, os.MkdirAll(filepath.Join(dst, "wrtflow"), 0700))
	checkedF01(t, os.WriteFile(filepath.Join(dst, "origin.json"), []byte(fmt.Sprintf(`{"version":1,"source":%q,"bytes":-1}`, strings.Repeat("x", 64))), 0600))
	a := r4boot(t, c)
	if a.disk.info().LastResult == "ok" && a.r.History().last() == 0 {
		t.Error("invalid receipt accepted", a.disk.info())
	}
}
func TestR4Change(t *testing.T) {
	_, c := isolatedService(t)
	p := r4file(t, c.history, t0, 1, 111)
	st, e := os.Stat(p)
	checkedF01(t, e)
	a := r4boot(t, c)
	if a.disk.info().LastResult != "ok" {
		t.Fatal(a.disk.info())
	}
	r4file(t, c.history, t0, 1, 999)
	checkedF01(t, os.Chtimes(p, st.ModTime(), st.ModTime()))
	b := r4boot(t, c)
	if !b.disk.info().LegacyChanged {
		t.Errorf("missed same-sized legacy replacement: live %v", mustQuery(t, b.r.History(), Query{t0, t0 + 5, "wan"}, t0+3*day).Total)
	}
}
func TestR4Journal(t *testing.T) {
	_, c := isolatedService(t)
	r4file(t, c.history, t0, 1, 111)
	s := Store{dir: c.history, limit: 16 * MiB}
	path, e := s.backup("", t0+30)
	checkedF01(t, e)
	r4file(t, c.history, t0+hour, 1, 222)
	j := filepath.Join(c.history, journal)
	checkedF01(t, os.Rename(path, j))
	a := r4boot(t, c)
	if a.r.History().last() != t0+5 {
		_, e := os.Stat(j)
		t.Errorf("journal stat %v result %s last %d", e, a.disk.info().LastResult, a.r.History().last()-t0)
	}
}
func TestR4Paths(t *testing.T) {
	for _, kind := range []string{"receipt", "active", "segment", "parent"} {
		t.Run(kind, func(t *testing.T) {
			_, c := isolatedService(t)
			p := r4file(t, c.history, t0, 1, 111)
			dst := filepath.Join(c.history, upgradeDir)
			target := t.TempDir()
			switch kind {
			case "receipt":
				checkedF01(t, os.MkdirAll(filepath.Join(dst, "wrtflow"), 0700))
				p = filepath.Join(dst, "origin.json")
			case "active":
				checkedF01(t, os.Mkdir(dst, 0700))
				p = filepath.Join(dst, "wrtflow")
			case "segment":
				checkedF01(t, os.Rename(p, p+".old"))
			case "parent":
				p = dst
			}
			checkedF01(t, os.Symlink(target, p))
			a := r4boot(t, c)
			if a.disk.info().LastResult != "failed" {
				t.Fatal("accepted")
			}
			files, e := os.ReadDir(target)
			if e != nil || len(files) > 0 {
				t.Fatal(e, files)
			}
		})
	}
}
func TestR4Shard(t *testing.T) {
	for _, offset := range []int64{0, 2, 4} {
		s, h := tmpStore(t), newHistory(3000)
		checkedF01(t, s.check())
		raw03(h, t0, 10)
		checkedF01(t, s.saveShards(h, t0, h.last()))
		h.setBudget(1, 1)
		want := uint64(10)
		n := int64(1)
		add := func(a, b int64) {
			for i := a; i < b; i += 5 {
				v := uint64(i%19 + 1)
				raw03(h, t0+i+offset, v)
				want += v
				n++
			}
		}
		add(5, 895)
		for i := 0; i < 2; i++ {
			calls := 0
			s.syncDir = func(string) error {
				calls++
				if calls == i+1 {
					return os.ErrInvalid
				}
				return nil
			}
			if err := s.save(h.checkpoint(), h.last(), false); err == nil {
				t.Fatal("fault missed")
			}
			add(895+int64(i)*15, 910+int64(i)*15)
		}
		s.syncDir = nil
		checkedF01(t, s.save(h.checkpoint(), h.last(), false))
		b := coldF(t, s, h.last())
		q := mustQuery(t, b, Query{t0, h.last(), "wan"}, h.last())
		if q.Total.Down != want || q.Covered != 5*n {
			t.Errorf("offset=%d got %v/%d want %d/%d", offset, q.Total, q.Covered, want, 5*n)
		}
	}
}
func TestR4MixedTotals(t *testing.T) {
	_, c := isolatedService(t)
	r4file(t, c.history, t0, 1, 111)
	r4file(t, c.history, t0+hour, 2, 222)
	a := r4boot(t, c)
	d := a.disk
	d.perform(diskJob{op: "maintain", config: d.options.Load()})
	b := r4boot(t, c)
	q := mustQuery(t, b.r.History(), Query{t0, t0 + 2*hour, "wan"}, t0+3*day)
	if q.Total.Down != 333 || q.Covered != 10 {
		t.Fatal(q.Total, q.Covered)
	}
}

func TestMigrationJournalIsAppliedOnce(t *testing.T) {
	_, c := isolatedService(t)
	p := r4file(t, c.history, t0, 1, 111)
	s := Store{dir: c.history, limit: 16 * MiB}
	path, err := s.backup("", t0+10)
	checkedF01(t, err)
	j := filepath.Join(c.history, journal)
	checkedF01(t, os.Rename(path, j))
	extra := r4file(t, c.history, t0+hour, 2, 222)
	original, err := os.ReadFile(p)
	checkedF01(t, err)
	app := r4boot(t, c)
	if app.r.History().last() != t0+5 || app.disk.store.dir == c.history {
		t.Fatal(app.disk.info())
	}
	app.server.publish(app.r, serviceFrame(t0+5), 5, true)
	app.disk.perform(diskJob{op: "save", config: app.disk.options.Load()})
	if app.disk.info().LastResult != "ok" {
		t.Fatal(app.disk.info())
	}
	again := r4boot(t, c)
	if again.r.History().last() != t0+10 || again.disk.info().LegacyChanged {
		t.Fatal(again.disk.info())
	}
	if b, e := os.ReadFile(p); e != nil || !bytes.Equal(b, original) {
		t.Fatal("source modified")
	}
	if _, err = os.Stat(extra); err != nil {
		t.Fatal(err)
	}
	checkedF01(t, os.WriteFile(j, []byte("another restore"), 0600))
	if r4boot(t, c).disk.info().LastResult != "failed" {
		t.Fatal("ignored new journal")
	}
}
func TestMigrationRejectsUntrustedState(t *testing.T) {
	for _, kind := range []string{"unknown", "invalid-journal", "root-mode", "parent-mode", "active-mode", "lost-active", "forged-receipt", "empty", "receipt-change", "linked-journal"} {
		t.Run(kind, func(t *testing.T) {
			_, c := isolatedService(t)
			p := r4file(t, c.history, t0, 1, 111)
			orig, err := os.ReadFile(p)
			checkedF01(t, err)
			dst := filepath.Join(c.history, upgradeDir)
			active := filepath.Join(dst, "wrtflow")
			receipt := filepath.Join(dst, "origin.json")
			switch kind {
			case "unknown":
				r4file(t, c.history, t0+hour, 3, 222)
			case "invalid-journal":
				checkedF01(t, os.WriteFile(filepath.Join(c.history, journal), []byte("bad"), 0600))
			case "linked-journal":
				checkedF01(t, os.Symlink(p, filepath.Join(c.history, journal)))
			case "root-mode":
				checkedF01(t, os.Chmod(c.history, 0777))
			case "forged-receipt":
				checkedF01(t, os.MkdirAll(active, 0700))
				checkedF01(t, os.WriteFile(receipt, []byte(fmt.Sprintf(`{"version":1,"source":%q,"bytes":4096}`, strings.Repeat("1", 64))), 0600))
			default:
				if a := r4boot(t, c); a.disk.info().LastResult != "ok" {
					t.Fatal(a.disk.info())
				}
				switch kind {
				case "parent-mode":
					checkedF01(t, os.Chmod(dst, 0777))
				case "active-mode":
					checkedF01(t, os.Chmod(active, 0777))
				case "lost-active":
					checkedF01(t, os.Rename(dst, dst+".old"))
				case "empty":
					checkedF01(t, os.Remove(filepath.Join(active, filepath.Base(p))))
				case "receipt-change":
					b, e := os.ReadFile(receipt)
					checkedF01(t, e)
					checkedF01(t, os.WriteFile(receipt, append(b, ' '), 0600))
				}
			}
			if a := r4boot(t, c); a.disk.info().LastResult != "failed" {
				t.Error("unsafe upgrade accepted", a.disk.info())
			}
			if b, e := os.ReadFile(p); e != nil || !bytes.Equal(orig, b) {
				t.Error("source modified")
			}
		})
	}
}

func migrationTestProof(c serviceOptions) string {
	return filepath.Join(c.config, "state", "migration-"+migrationHash([]byte(c.history))+".json")
}

func TestMigrationRecoverPublication(t *testing.T) {
	for _, alter := range []bool{false, true} {
		_, c := isolatedService(t)
		r4file(t, c.history, t0, 1, 111)
		app := r4boot(t, c)
		key := migrationTestProof(c)
		proof, err := readMigrationProof(key)
		checkedF01(t, err)
		if !proof.Committed {
			t.Fatal("missing commit")
		}
		proof.Committed = false
		checkedF01(t, proof.save(key))
		if alter {
			r4file(t, app.disk.store.dir, t0, 1, 222)
		}
		next := r4boot(t, c)
		if alter {
			if next.disk.info().LastResult != "failed" {
				t.Fatal("accepted altered publication")
			}
		} else {
			proof, err = readMigrationProof(key)
			checkedF01(t, err)
			if !proof.Committed || next.r.History().last() != t0+5 {
				t.Fatal(next.disk.info())
			}
		}
	}
}

func TestMigrationAbandonedCopies(t *testing.T) {
	for _, kind := range []string{"valid", "other", "link"} {
		t.Run(kind, func(t *testing.T) {
			_, c := isolatedService(t)
			original := r4file(t, c.history, t0, 1, 111)
			proof := migrationProof{ID: strings.Repeat("a", 64)}
			checkedF01(t, proof.save(migrationTestProof(c)))
			stage := filepath.Join(c.history, ".upgrade-"+proof.ID)
			active := filepath.Join(stage, "wrtflow")
			checkedF01(t, os.MkdirAll(active, 0700))
			r4file(t, active, t0, 1, 111)
			checkedF01(t, os.WriteFile(filepath.Join(stage, ".wrtflow-write-1234"), nil, 0600))
			unrelated := filepath.Join(c.history, ".upgrade-1234")
			checkedF01(t, os.Mkdir(unrelated, 0700))
			switch kind {
			case "other":
				checkedF01(t, os.WriteFile(filepath.Join(active, "other"), nil, 0600))
			case "link":
				checkedF01(t, os.Symlink(original, filepath.Join(stage, "origin.json")))
			}
			app := r4boot(t, c)
			if _, err := os.Stat(unrelated); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(original); err != nil {
				t.Fatal(err)
			}
			_, err := os.Lstat(stage)
			if kind == "valid" {
				if !os.IsNotExist(err) || app.disk.info().LastResult != "ok" {
					t.Fatal(err, app.disk.info())
				}
			} else if err != nil || app.disk.info().LastResult != "failed" {
				t.Fatal("unsafe cleanup", err)
			}
		})
	}
}

func TestMigrationSourceAndActiveIndependent(t *testing.T) {
	_, c := isolatedService(t)
	path := r4file(t, c.history, t0, 1, 111)
	a := r4boot(t, c)
	active := filepath.Join(a.disk.store.dir, filepath.Base(path))
	original, err := os.Stat(path)
	checkedF01(t, err)
	target, err := os.Stat(active)
	checkedF01(t, err)
	if os.SameFile(original, target) {
		t.Fatal("rollback source shares active inode")
	}
	backup := r4file(t, t.TempDir(), t0, 1, 333)
	data, err := os.ReadFile(backup)
	checkedF01(t, err)
	checkedF01(t, os.WriteFile(path, data, 0600))
	b := r4boot(t, c)
	if r := mustQuery(t, b.r.History(), Query{t0, t0 + 5, "wan"}, t0+3*day); r.Total.Down != 111 || !b.disk.info().LegacyChanged {
		t.Fatal(r.Total, b.disk.info())
	}
	checkedF01(t, os.Remove(migrationTestProof(c)))
	if r4boot(t, c).disk.info().LastResult != "failed" {
		t.Fatal("external receipt alone trusted")
	}
}
