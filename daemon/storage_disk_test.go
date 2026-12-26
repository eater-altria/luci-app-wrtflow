package main

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestStorageDurablePrefix(t *testing.T) {
	h, s := sampleHistory(), tmpStore(t)
	for i := t0; i < t0+120; i += 5 {
		f := testFrame(i)
		if i == t0+15 {
			f.Values[2].Up = 1000
		}
		h.add(f)
	}
	if err := s.save(h, h.last(), false); err != nil {
		t.Fatal(err)
	}
	h.setBudget(5, 1)
	h.add(testFrame(t0 + 120))
	if err := s.maintain(h, t0+4*day); err != nil {
		t.Fatal(err)
	}
	h = newHistory(90)
	if err := s.load(h, t0+4*day); err != nil {
		t.Fatal(err)
	}
	if _, u, _, a := h.peak(t0, t0+125, "wan"); a != t0+15 || u != 200 {
		t.Fatal(a, u)
	}
	if r := mustQuery(t, h, Query{t0, t0 + 125, "wan"}, t0+4*day); r.Covered != 125 {
		t.Fatal(r)
	}
}
func TestStorageLegacyPeak(t *testing.T) {
	h, s := sampleHistory(), tmpStore(t)
	h.add(testFrame(t0))
	file, err := os.Create(filepath.Join(s.dir, fileName(t0, hour)))
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	if err = json.NewEncoder(gz).Encode(archive{Version: 1, Frames: h.tiers[2], Entities: h.entities}); err != nil {
		t.Fatal(err)
	}
	if gz.Close() != nil || file.Close() != nil {
		t.Fatal("close")
	}
	h = newHistory(3000)
	if err = s.load(h, t0+10); err != nil {
		t.Fatal(err)
	}
	if _, _, a, _ := h.peak(t0, t0+10, "wan"); a != 0 {
		t.Fatal(a)
	}
	h.add(testFrame(t0 + 10))
	if err = s.maintain(h, t0+400*day); err != nil {
		t.Fatal(err)
	}
	h = newHistory(3000)
	if err = s.load(h, t0+400*day); err != nil {
		t.Fatal(err)
	}
	if _, _, a, _ := h.peak(t0, t0+20, "wan"); a != t0+10 {
		t.Fatal(a)
	}
	if r := mustQuery(t, h, Query{t0, t0 + 20, "wan"}, t0+400*day); r.Total.Down != 210 || r.Covered != 10 {
		t.Fatal(r)
	}
}
func TestStorageDirectory(t *testing.T) {
	s := tmpStore(t)
	if err := s.check(); err != nil {
		t.Fatal(err)
	}
	old := s.dir
	s.dir = t.TempDir()
	if s.check() == nil {
		t.Fatal("replaced directory accepted")
	}
	s.dir = filepath.Join(old, "link")
	if err := os.Symlink(t.TempDir(), s.dir); err != nil {
		t.Fatal(err)
	}
	s.identity = nil
	if s.check() == nil {
		t.Fatal("symlink accepted")
	}
}
