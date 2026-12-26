package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Run via tools/test-storage-limits.py. The same directory may hold archives,
// unrelated files, backup containers and the in-progress recovery journal.
func TestBackupLimit(t *testing.T) {
	if maxStorageEntries > 64 {
		t.Skip("use the directory limit overlay")
	}
	for _, mode := range []string{"manual", "external", "stage", "replacement", "recovery", "exact"} {
		t.Run(mode, func(t *testing.T) {
			s := tmpStore(t)
			seedF05(t, s, 1, 2)
			dest := s.dir
			var path string
			spare := 0
			switch mode {
			case "external":
				base, err := os.MkdirTemp("/tmp", "wrtflow-limit-")
				checkedF01(t, err)
				t.Cleanup(func() { os.RemoveAll(base) })
				target := &Store{dir: filepath.Join(base, "wrtflow")}
				checkedF01(t, target.check())
				dest = target.dir
			case "stage", "replacement", "exact", "recovery":
				source := tmpStore(t)
				seedF05(t, source, 2, 5)
				tmp, err := source.backup("", t0)
				checkedF01(t, err)
				path = filepath.Join(s.dir, filepath.Base(tmp))
				if mode == "recovery" {
					path = filepath.Join(s.dir, journal)
				}
				data, err := os.ReadFile(tmp)
				checkedF01(t, err)
				checkedF01(t, os.WriteFile(path, data, 0600))
				if mode == "stage" {
					spare = 1
				}
				if mode == "replacement" {
					spare = 4
				}
				if mode == "exact" {
					spare = 5
				}
			}
			entries, err := os.ReadDir(dest)
			checkedF01(t, err)
			for i := len(entries); i < maxStorageEntries-spare; i++ {
				checkedF01(t, os.WriteFile(filepath.Join(dest, fmt.Sprintf("other-%d", i)), nil, 0600))
			}
			switch mode {
			case "external", "manual":
				_, err = s.backup(dest, t0)
			case "recovery":
				err = s.recoverRestore(t0)
			default:
				_, err = s.restore(path, t0)
			}
			if mode == "exact" {
				checkedF01(t, err)
				fs, err := s.files()
				checkedF01(t, err)
				if len(fs) != 3 {
					t.Fatalf("restore returned %d segments", len(fs))
				}
				return
			}
			if !errors.Is(err, errDirectoryLimit) {
				t.Errorf("expected directory bound, got %v", err)
			}
			entries, err = os.ReadDir(dest)
			checkedF01(t, err)
			if len(entries) != maxStorageEntries-spare {
				t.Fatalf("inventory changed from %d to %d", maxStorageEntries-spare, len(entries))
			}
			fs, err := s.files()
			checkedF01(t, err)
			if len(fs) != 1 || fs[0].start != t0-day {
				t.Fatal("active data changed")
			}
			if mode != "recovery" {
				if _, e := os.Lstat(filepath.Join(s.dir, journal)); !os.IsNotExist(e) {
					t.Fatal("unexpected journal")
				}
			}
		})
	}
}

func backupWorkerRun(d *diskWorker, op string) diskStatus {
	d.perform(diskJob{op: op, config: d.options.Load()})
	return d.info()
}
func fillForBackup(t *testing.T, dir string, slots int) {
	files, e := os.ReadDir(dir)
	checkedF01(t, e)
	for i := len(files); i < maxStorageEntries-slots; i++ {
		checkedF01(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("pad-%d", i)), nil, 0600))
	}
}
func TestBackupLimitWorker(t *testing.T) {
	if maxStorageEntries > 32 {
		t.Skip("use tools/test-storage-limits.py")
	}
	for _, mode := range []string{"scheduled", "scheduled-last", "manual-last", "nested", "external", "external-scheduled", "external-full"} {
		t.Run(mode, func(t *testing.T) {
			a, c := isolatedService(t)
			d := a.disk
			cfg := *d.options.Load()
			cfg.BackupHours = 1
			dir := c.history
			if strings.HasPrefix(mode, "external") {
				dir = filepath.Join(filepath.Dir(c.history), "disk", "wrtflow")
				checkedF01(t, os.MkdirAll(dir, 0700))
				cfg.BackupDir = dir
			}
			if mode == "nested" {
				cfg.BackupDir = filepath.Join(dir, "archive", "wrtflow")
			}
			d.module().Apply(a.r, cfg)
			a.server.publish(a.r, serviceFrame(t0), 5, true)
			if backupWorkerRun(d, "save").LastResult != "ok" {
				t.Fatal("save")
			}
			spare := 0
			if mode == "manual-last" || mode == "scheduled-last" || mode == "nested" || mode == "external" {
				spare = 1
			}
			fillForBackup(t, dir, spare)
			op := "backup"
			if strings.HasPrefix(mode, "scheduled") || mode == "external-scheduled" {
				op = "scheduled"
			}
			st := backupWorkerRun(d, op)
			files, e := os.ReadDir(dir)
			checkedF01(t, e)
			if mode == "scheduled" {
				checkedF01(t, os.Remove(filepath.Join(dir, fmt.Sprintf("pad-%d", maxStorageEntries-1))))
			}
			a.server.publish(a.r, serviceFrame(t0+5), 5, true)
			st2 := backupWorkerRun(d, "save")
			b, restartErr := newService(context.Background(), c, a.r.now)
			checkedF01(t, restartErr)
			b.startHistory()
			q := mustQuery(t, b.r.History(), Query{t0, t0 + 10, "wan"}, t0+3*day)
			t.Log("backup", st.LastResult, st.BackupProblem, "entries", len(files), "next save", st2.LastResult, "boot", b.disk.loaded, "down", q.Total.Down)
			if mode == "scheduled" && !b.disk.loaded {
				t.Fatal("new directory prevented startup")
			}
			if len(files) > maxStorageEntries || !b.disk.loaded || q.Total.Down != 1100 || st2.LastResult != "ok" {
				t.Error("unsafe capacity transition")
			}
			if mode == "external" && st.LastResult != "ok" {
				t.Error("last external slot should be usable")
			}
			if mode != "external" && (len(files) != maxStorageEntries-spare || st.LastResult != "failed") {
				t.Error("full destination accepted")
			}
		})
	}
}
