package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestDeviceLocalOUI(t *testing.T) {
	r, b, _ := deviceFixture()
	b.sample(r, deviceTick(100, Value{deviceA, Bytes{1, 0}}, Value{deviceB, Bytes{1, 0}}))
	dir := t.TempDir()
	path := filepath.Join(dir, "oui")
	var cache deviceOUICache
	uid := uint32(os.Getuid())
	check := func(want string) {
		t.Helper()
		b.refreshOUI(&cache, path, uid)
		if got := b.vendors["b8:27:eb"]; got != want {
			t.Fatalf("got %q want %q", got, want)
		}
		for _, v := range b.views(100, true) {
			if v.Key == deviceB && v.Vendor != "私有地址" {
				t.Fatal(v)
			}
			if v.Key == deviceA && (want != "" && v.Vendor != want || want == "" && v.Vendor != "Raspberry Pi") {
				t.Fatal(v)
			}
		}
	}
	write := func(data string) {
		t.Helper()
		tmp := filepath.Join(dir, "temp")
		if e := os.WriteFile(tmp, []byte(data), 0644); e != nil {
			t.Fatal(e)
		}
		if e := os.Rename(tmp, path); e != nil {
			t.Fatal(e)
		}
	}
	check("")
	write("# test\nB8-27-EB   (hex)\t Local Vendor\nb827eb duplicate\n020000 Private\n001122 Other\n")
	check("Local Vendor")
	check("Local Vendor")
	if len(b.vendors) != 1 {
		t.Fatal(b.vendors)
	}
	data, _ := json.Marshal(b.snapshot())
	if strings.Contains(string(data), "Local Vendor") {
		t.Fatal("vendor in snapshot")
	}
	b.refreshOUI(&cache, path, uid+1)
	if len(b.vendors) > 0 {
		t.Fatal("wrong owner")
	}
	write("b827eb (base 16) 示例厂商\n")
	check("示例厂商")
	if err := os.Chmod(path, 0666); err != nil {
		t.Fatal(err)
	}
	check("")
	write("b8:27:eb bad\u202ename\nb8:27:eb Safe\n")
	check("Safe")
	write("B827EB good\n" + strings.Repeat("X", 4096))
	check("")
	write("B827EB good\n")
	if err := os.Truncate(path, deviceOUILimit+1); err != nil {
		t.Fatal(err)
	}
	check("")
	write("b827eb linked\n")
	target := path + ".real"
	if err := os.Rename(path, target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	check("")
	path = filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	check("")
}
