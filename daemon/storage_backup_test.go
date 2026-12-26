package main

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStorageBackup(t *testing.T) {
	s, h := tmpStore(t), sampleHistory()
	h.add(testFrame(t0))
	if err := s.save(h, h.last(), false); err != nil {
		t.Fatal(err)
	}
	path, err := s.backup("", h.last())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	h.add(testFrame(t0 + hour))
	now := h.last()
	if err = s.save(h, now, false); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{s.dir + "/../" + filepath.Base(path), filepath.Join(s.dir, "x"), path + "/."} {
		if _, err = s.restore(v, now); err == nil {
			t.Fatal("unsafe restore", v)
		}
	}
	bad := filepath.Join(s.dir, "wrtflow-1-1.wfb")
	for _, data := range [][]byte{raw[:len(raw)-1], append([]byte(nil), raw...)} {
		if len(data) == len(raw) {
			copy(data[8:], "../outside")
			sum := sha256.Sum256(data[:len(data)-32])
			copy(data[len(data)-32:], sum[:])
		}
		if err = os.WriteFile(bad, data, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = s.restore(bad, now); err == nil {
			t.Fatal("accepted corruption")
		}
		if files, _ := s.files(); len(files) != 2 {
			t.Fatal(files)
		}
	}
	restored, err := s.restore(path, now)
	if err != nil || restored.last() != t0+5 {
		t.Fatal(err)
	}
	backups, _ := filepath.Glob(filepath.Join(s.dir, "wrtflow-*.wfb"))
	rollback := ""
	for _, b := range backups {
		if strings.Contains(b, "wrtflow-1788483605-") {
			rollback = b
		}
	}
	if rollback == "" {
		t.Fatal(backups)
	}
	bytes, err := os.ReadFile(rollback)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(s.dir, journal), bytes, 0600); err != nil {
		t.Fatal(err)
	}
	if err = s.save(restored, now, false); err == nil {
		t.Fatal("pending journal overwritten")
	}
	fresh := newHistory(90)
	if err = s.load(fresh, now); err != nil || fresh.last() != now {
		t.Fatal(err, fresh.last())
	}
	if _, err = os.Stat(filepath.Join(s.dir, journal)); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestStorageExternalBackup(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "wrtflow-f01-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	dest := filepath.Join(root, "wrtflow")
	s, h := tmpStore(t), sampleHistory()
	h.add(testFrame(t0))
	if err = s.save(h, h.last(), false); err != nil {
		t.Fatal(err)
	}
	path, err := s.backup(dest, h.last())
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	if _, err = s.restore(path, h.last()); err != nil {
		t.Fatal(err)
	}
	if _, err = s.backup(root+"/../wrtflow", h.last()); err == nil {
		t.Fatal("accepted traversal")
	}
	if err = os.Rename(dest, dest+"-old"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(dest+"-old", dest); err != nil {
		t.Fatal(err)
	}
	if _, err = s.restore(path, h.last()); err == nil {
		t.Fatal("accepted linked directory")
	}
	if _, err = s.backup(dest, h.last()); err == nil {
		t.Fatal("wrote through linked directory")
	}
}

func TestAbandonedBackup(t *testing.T) {
	s := tmpStore(t)
	for _, name := range []string{"wrtflow-123-456.pending", "wrtflow-123-private.pending", "wrtflow-123-456.wfb"} {
		if err := os.WriteFile(filepath.Join(s.dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	checkedF01(t, s.load(newHistory(90), t0))
	entries, err := os.ReadDir(s.dir)
	checkedF01(t, err)
	if len(entries) != 2 || entries[0].Name() != "wrtflow-123-456.wfb" {
		t.Fatal(entries)
	}
}

func TestMountReplacement(t *testing.T) {
	parent := "1 0 1:2 / /mnt/data rw - ext4 /dev/a rw\n"
	child := "2 1 1:2 / /mnt/data/unraid\\040disk rw - ext4 /dev/b rw\n"
	s := Store{dir: "/mnt/data/unraid disk/wrtflow"}
	checkedF01(t, s.checkMount(parent+child))
	if s.checkMount(parent) == nil || s.checkMount(parent+"3"+child) == nil {
		t.Fatal("nested mount replacement allowed")
	}
	checkedF01(t, s.checkMount(child+parent))
	if s.checkMount("") == nil {
		t.Fatal("unmounted path accepted")
	}
}

func TestConfiguredParentMount(t *testing.T) {
	parent := "1 0 1:2 / /mnt/data rw - ext4 /dev/a rw\n"
	child := "2 1 1:3 / /mnt/data/usb rw - ext4 /dev/b rw\n"
	s := Store{dir: "/mnt/data/usb/wrtflow", mountPoint: "/mnt/data"}
	checkedF01(t, s.checkMount(parent))
	stage := s.stageStore(filepath.Join(s.dir, ".stage-123"))
	checkedF01(t, stage.checkMount(parent))
	if stage.checkMount(parent+child) == nil || s.checkMount(parent+child) == nil {
		t.Fatal("unexpected deeper mount")
	}
	cold := Store{dir: s.dir}
	checkedF01(t, cold.checkMount(parent+child))
	if cold.checkMount(parent) == nil {
		t.Fatal("unexpected parent")
	}
}
