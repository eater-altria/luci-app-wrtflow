package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
