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
	"time"
)

func recoveryRecord(t *testing.T, dir string, start int64, version int, down uint64) string {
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
func recoveryService(t *testing.T, c serviceOptions) *service {
	a, e := newService(context.Background(), c, func() time.Time { return time.Unix(t0+3*day, 0) })
	checkedF01(t, e)
	a.startHistory()
	return a
}
func TestDelayedJournalOverlapsLiveSample(t *testing.T) {
	_, c := isolatedService(t)
	recoveryRecord(t, c.history, t0, 2, 111)
	s := Store{dir: c.history, limit: 16 * MiB}
	p, e := s.backup("", t0+30)
	checkedF01(t, e)
	checkedF01(t, os.Rename(p, filepath.Join(c.history, journal)))
	checkedF01(t, os.Rename(c.history, c.history+".off"))
	checkedF01(t, os.Symlink(c.history+".off", c.history))
	a := recoveryService(t, c)
	if a.disk.loaded {
		t.Fatal("expected unavailable")
	}
	a.server.publish(a.r, serviceFrame(t0+3), 5, true)
	a.server.publish(a.r, serviceFrame(t0+8), 5, true)
	checkedF01(t, os.Remove(c.history))
	checkedF01(t, os.Rename(c.history+".off", c.history))
	d := a.disk
	d.perform(diskJob{op: "reload", config: d.options.Load()})
	d.perform(diskJob{op: "save", config: d.options.Load()})
	b := recoveryService(t, c)
	for _, x := range []*service{a, b} {
		q := mustQuery(t, x.r.History(), Query{t0, t0 + 13, "wan"}, t0+3*day)
		if q.Total.Down != 991 || q.Covered != 13 {
			t.Error(x.disk.info().LastResult, q.Total, q.Covered)
		}
	}
}
func TestBackupOverwrittenInPlace(t *testing.T) {
	for _, op := range []string{"restore", "delete"} {
		t.Run(op, func(t *testing.T) {
			a, c := isolatedService(t)
			d := a.disk
			makeBackup := func(n uint64) []byte {
				s := tmpStore(t)
				recoveryRecord(t, s.dir, t0, 2, n)
				p, e := s.backup("", t0+30)
				checkedF01(t, e)
				b, e := os.ReadFile(p)
				checkedF01(t, e)
				return b
			}
			orig, repl := makeBackup(111), makeBackup(999)
			if len(orig) != len(repl) {
				t.Fatal("fixture")
			}
			path := filepath.Join(c.history, "wrtflow-1735732800-123.wfb")
			checkedF01(t, os.WriteFile(path, orig, 0600))
			st, e := os.Stat(path)
			checkedF01(t, e)
			d.refresh(d.options.Load(), a.r.now().Unix())
			ref := firstBackupRef(t, d)
			_, e = d.write(context.Background(), a.r, op, []byte(fmt.Sprintf(`{"name":"manual/%s","ref":%q,"confirm":%q}`, st.Name(), ref, op)))
			checkedF01(t, e)
			checkedF01(t, os.WriteFile(path, repl, 0600))
			checkedF01(t, os.Chtimes(path, st.ModTime(), st.ModTime()))
			d.perform(<-d.jobs)
			q := mustQuery(t, a.r.History(), Query{t0, t0 + 5, "wan"}, t0+1200)
			_, e = os.Stat(path)
			if d.info().LastResult != "failed" {
				t.Error("changed source accepted", op, q.Total, e)
			}
		})
	}
}
func TestStorageStatusReflectsQuota(t *testing.T) {
	a, _ := isolatedService(t)
	d := a.disk
	s := d.store
	c := *d.options.Load()
	c.LimitMiB = 1
	d.module().Apply(a.r, c)
	seedStatusArchives(t, s, 0, 257)
	d.loaded = false
	d.perform(diskJob{op: "maintain", config: d.options.Load()})
	x, err := d.read(context.Background(), a.r, "status", []byte("{}"))
	checkedF01(t, err)
	st := x.(diskStatus)
	cold := coldF(t, s, t0+1200)
	if st.EstimatedDays == nil || st.MemoryEarliest != a.r.History().first() || st.MemoryEarliest >= st.Earliest {
		t.Fatal(st)
	}
	if st.Earliest != cold.first() {
		t.Error("earliest differs from persistent history")
	}
}
func seedStatusArchives(t *testing.T, s *Store, first, last int64) {
	for i := first; i < last; i++ {
		start := t0 - i*day
		ar := storedArchive{archive: archive{Version: 2, Frames: []Frame{{start, start + 5, false, []Value{{"wan", Bytes{1, 1}}}}}}}
		b, err := encodeSegment(ar, day, MiB)
		checkedF01(t, err)
		checkedF01(t, os.WriteFile(filepath.Join(s.dir, fileName(start, day)), b.Bytes(), 0600))
	}
}
func TestScheduledBackupProblemSurvivesOrdinarySaves(t *testing.T) {
	a, c := isolatedService(t)
	d := a.disk
	a.server.publish(a.r, serviceFrame(t0), 5, true)
	cfg := *d.options.Load()
	cfg.BackupDir = filepath.Join(filepath.Dir(c.history), "drive", "wrtflow")
	cfg.BackupHours = 24
	d.module().Apply(a.r, cfg)
	run := func(op string) {
		d.perform(diskJob{op: op, config: d.options.Load()})
		st := d.info()
		t.Log(op, st.LastResult, st.Problem, st.NextBackup-t0-1200, len(st.Backups))
	}
	run("scheduled")
	checkedF01(t, os.Rename(cfg.BackupDir, cfg.BackupDir+".off"))
	run("scheduled")
	run("save")
	if d.info().Problem == "" {
		t.Error("backup failure no longer visible in storage status")
	}
	a.server.publish(a.r, serviceFrame(t0+5), 5, true)
	if d.info().BackupProblem != "scheduled" || d.info().LastBackupFailure == 0 || a.r.Signals()["system.storeFailed"] != 1 {
		t.Fatal(d.info(), a.r.Signals())
	}
	checkedF01(t, os.Rename(cfg.BackupDir+".off", cfg.BackupDir))
	run("backup")
	if d.info().BackupProblem != "scheduled" {
		t.Fatal("manual backup hid a scheduled failure")
	}
	run("scheduled")
	a.server.publish(a.r, serviceFrame(t0+10), 5, true)
	if d.info().BackupProblem != "" || d.info().Problem != "" || d.info().LastBackupSuccess == 0 || a.r.Signals()["system.storeFailed"] != 0 {
		t.Fatal(d.info(), a.r.Signals())
	}
}

func TestInventoryBudgetSeparatesHistoryFromBackups(t *testing.T) {
	if testing.Short() {
		t.Skip("wide storage directory")
	}
	a, c := isolatedService(t)
	d := a.disk
	cfg := *d.options.Load()
	cfg.BackupCount = 1
	cfg.BackupHours = 1
	d.module().Apply(a.r, cfg)
	dir := d.directories(&cfg)["scheduled"]
	checkedF01(t, os.MkdirAll(dir, 0700))
	for i := range 2 {
		checkedF01(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("wrtflow-%d-12.wfb", t0+int64(i))), []byte("test"), 0600))
	}
	// Wide histories can legitimately contain many more segments than there
	// are backups. Enumeration must remain bounded and visit later entries.
	for i := range 16385 {
		checkedF01(t, os.WriteFile(filepath.Join(c.history, fmt.Sprintf("file-%05d", i)), nil, 0600))
	}
	checkedF01(t, os.WriteFile(filepath.Join(c.history, "wrtflow-1735732800-22.wfb"), []byte("manual"), 0600))
	if err := d.rotate(&cfg); err != nil {
		t.Error(err)
	}
	list, err := d.inventory(&cfg)
	if err != nil || len(list) != 2 || list[0].Name == list[1].Name {
		t.Fatalf("got %d backups: %v", len(list), err)
	}
}
