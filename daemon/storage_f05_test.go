package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestStorageF05Cap(t *testing.T) {
	s, h := tmpStore(t), newHistory(90)
	var v []Value
	for i := 0; i < maxEntities; i++ {
		k := fmt.Sprintf("d:02:00:00:00:%02x:%02x", i/256, i%256)
		h.entities[k] = Entity{Key: k, Seen: t0 + 5}
		v = append(v, Value{k, Bytes{1, 1}})
	}
	h.add(Frame{t0, t0 + 5, true, v})
	checkedF01(t, s.save(h, h.last(), false))
	b := sampleHistory()
	start := t0 + hour
	b.add(testFrame(start))
	checkedF01(t, s.save(b, b.last(), false))
	c := coldF(t, s, b.last())
	for _, x := range []*History{b, c} {
		r := mustQuery(t, x, Query{start, start + 5, "devices"}, b.last())
		p, _, _, _ := x.peak(start, start+5, "wan")
		t.Log(len(x.entities), x.limited, r.Total, r.Covered, r.ClientSeconds, p)
		if r.Covered > 0 && r.Total.Down != 104 || p != 21 {
			t.Error("false client coverage or lost WAN peak")
		}
	}
	s.limit = MiB
	seedF05(t, s, 1, 257)
	err := s.maintain(b, t0+3*day)
	t.Log("compact", err, s.usage, s.limit)
	if err != nil || s.usage > s.limit {
		t.Error("maintenance did not enforce quota")
	}
	b.retention = 3000 * day
	seedF05(t, s, 1, 257)
	checkedF01(t, s.maintain(b, t0+3*day))
	if !s.pruned || s.usage > MiB {
		t.Fatal(s.usage)
	}
	for _, at := range []int64{t0, t0 + hour} {
		if _, err := os.Stat(filepath.Join(s.dir, fileName(at, hour))); err != nil {
			t.Fatal(err)
		}
	}
}
func TestStorageF05Age(t *testing.T) {
	s, h := tmpStore(t), newHistory(2)
	for i := int64(0); i < 900; i += 5 {
		raw03(h, t0+i, 10)
	}
	checkedF01(t, s.save(h, h.last(), false))
	now := t0 + 2*day + 450
	h.age(t0 + day + 900)
	h.age(now)
	c := newHistory(2)
	checkedF01(t, s.load(c, now))
	for _, x := range []*History{h, c} {
		r := mustQuery(t, x, Query{t0, t0 + 900, "wan"}, now)
		t.Log(x.first()-t0, r.Total, r.Covered)
		if r.Covered != 450 || r.Total.Down != 900 {
			t.Error("expired bytes returned")
		}
	}
}
func TestStorageF05Damage(t *testing.T) {
	s, h := tmpStore(t), newHistory(90)
	raw03(h, t0, 10)
	checkedF01(t, s.save(h, h.last(), false))
	checkedF01(t, os.WriteFile(filepath.Join(s.dir, fileName(t0, hour)), []byte("bad"), 0600))
	for _, a := range []int64{5, hour, 2 * hour} {
		raw03(h, t0+a, 10)
		checkedF01(t, s.maintain(h.checkpoint(), h.last()))
		if s.saved != h.last() {
			t.Fatal(a, s.saved)
		}
	}
	files, _ := s.files()
	cold := coldF(t, s, h.last())
	t.Log("segments", len(files), "RAM", h.last()-t0, "cold", cold.last())
	bad, err := filepath.Glob(filepath.Join(s.dir, ".damaged-*", fileName(t0, hour)))
	checkedF01(t, err)
	if !s.damaged || len(bad) != 1 {
		t.Fatal(s.damaged, bad)
	}
	data, err := os.ReadFile(bad[0])
	if err != nil || string(data) != "bad" {
		t.Fatal(err, string(data))
	}
	if r := mustQuery(t, cold, Query{t0, h.last(), "wan"}, h.last()); r.Total.Down != 40 || r.Covered != 20 {
		t.Fatal(r)
	}
	if cold.last() != h.last() {
		t.Error("later hours missing")
	}
}
func seedF05(t *testing.T, s *Store, first, last int64) {
	for i := first; i < last; i++ {
		start := t0 - i*day
		ar := storedArchive{archive: archive{Version: 2, Frames: []Frame{{start, start + 5, false, []Value{{"wan", Bytes{1, 1}}}}}}}
		b, err := encodeSegment(ar, day, MiB)
		checkedF01(t, err)
		checkedF01(t, os.WriteFile(filepath.Join(s.dir, fileName(start, day)), b.Bytes(), 0600))
	}
}

func TestStorageF05RepeatedTrim(t *testing.T) {
	h := newHistory(2)
	raw03(h, t0, 1)
	raw03(h, t0+5, 6)
	h.age(t0 + day + minute)
	frozen := h.snapshot()
	for i := int64(1); i < 10; i++ {
		h.age(t0 + 2*day + i)
		r := mustQuery(t, h, Query{t0, t0 + 10, "wan"}, t0+2*day+i)
		if r.Covered != 10-i || r.Total.Down != uint64(7-7*i/10) || h.first() != t0+i {
			t.Fatal(i, h.first(), r.Total, r.Covered)
		}
		_, _, at, _ := h.peak(t0, t0+10, "wan")
		if i <= 5 && at != t0+5 || i > 5 && at != 0 {
			t.Fatal(i, at)
		}
	}
	if frozen.first() != t0 {
		t.Fatal("modified snapshot")
	}
}

func TestStorageF05CapPriority(t *testing.T) {
	s, h := tmpStore(t), newHistory(90)
	h.entities["i:old"] = Entity{Key: "i:old"}
	v := []Value{{"wan", Bytes{20, 40}}, {"i:old", Bytes{35, 25}}}
	for i := 0; i < maxEntities-1; i++ {
		k := fmt.Sprintf("d:old%04d", i)
		h.entities[k] = Entity{Key: k}
		v = append(v, Value{k, Bytes{10, 20}})
	}
	h.add(Frame{t0, t0 + 5, true, v})
	checkedF01(t, s.save(h, h.last(), false))
	recent := sampleHistory()
	recent.add(testFrame(t0 + hour))
	checkedF01(t, s.save(recent, recent.last(), false))
	loaded := coldF(t, s, recent.last())
	if !loaded.limited || len(loaded.entities) > maxEntities {
		t.Fatal("budget")
	}
	old := mustQuery(t, loaded, Query{t0, t0 + 5, "devices"}, recent.last())
	if old.Covered != 0 || old.ClientSeconds != 0 {
		t.Fatal("partial clients marked complete", old.Covered)
	}
	if d, u, _, _ := loaded.peak(t0, t0+5, "i:old"); d != 7 || u != 5 {
		t.Fatal(d, u)
	}
	if d, _, _, _ := loaded.peak(t0, t0+5, "devices"); d != 0 {
		t.Fatal("partial peak")
	}
	last := mustQuery(t, loaded, Query{t0 + hour, t0 + hour + 5, "devices"}, recent.last())
	if last.Total != (Bytes{104, 20}) || last.Covered != 5 {
		t.Fatal(last.Total, last.Covered)
	}
}

func TestStorageF05Earliest(t *testing.T) {
	s, h := tmpStore(t), newHistory(3000)
	seedF05(t, s, 0, 257)
	checkedF01(t, s.load(h, t0+1200))
	if s.earliest != t0-256*day {
		t.Fatal(s.earliest)
	}
	s.limit = MiB
	checkedF01(t, s.maintain(h, t0+1200))
	if s.earliest != t0-255*day || s.earliest != coldF(t, s, t0+1200).first() {
		t.Fatal(s.earliest)
	}
	checkedF01(t, s.prune(h, t0+3001*day, false))
	if s.earliest != 0 {
		t.Fatal(s.earliest)
	}
}

func TestStorageF05ReserveCleanup(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		s, h := tmpStore(t), newHistory(10)
		s.limit = 8192
		seedF05(t, s, 1, 4)
		seedF05(t, s, 15, 16)
		expired := filepath.Join(s.dir, fileName(t0-15*day, day))
		protected := filepath.Join(s.dir, "unrelated")
		checkedF01(t, os.WriteFile(protected, []byte("keep"), 0600))
		calls := 0
		s.checkSpace = func(string, int64) error {
			calls++
			if _, err := os.Stat(expired); !os.IsNotExist(err) {
				t.Fatal("expired segment present during allocation")
			}
			if blocked || calls == 1 {
				return errStorageReserve
			}
			return nil
		}
		raw03(h, t0+7, 50)
		err := s.maintain(h.checkpoint(), h.last())
		if calls != 2 || s.usage > s.limit || !s.pruned {
			t.Fatal(calls, s.usage, s.pruned)
		}
		if blocked {
			if !errors.Is(err, errStorageReserve) || s.saved != 0 || s.earliest != t0-2*day {
				t.Fatal(err, s.saved, s.earliest)
			}
			s.checkSpace = nil
			checkedF01(t, s.save(h.checkpoint(), h.last(), false))
		} else {
			checkedF01(t, err)
		}
		if s.saved != t0+12 || s.earliest != t0-day || s.usage > s.limit {
			t.Fatal(s.saved, s.earliest, s.usage)
		}
		if b, e := os.ReadFile(protected); e != nil || string(b) != "keep" {
			t.Fatal(e)
		}
	}
}

func TestStorageF05BoundedScan(t *testing.T) {
	s := tmpStore(t)
	for i := 0; i < dirBatch+2; i++ {
		checkedF01(t, os.WriteFile(filepath.Join(s.dir, fmt.Sprintf("note-%d", i)), nil, 0600))
	}
	budget, seen := dirBatch+1, 0
	visit := func(os.DirEntry) error { seen++; return nil }
	if err := scanStorage(s.dir, &budget, visit); !errors.Is(err, errDirectoryLimit) || seen > dirBatch+1 {
		t.Fatal(err, seen)
	}
	budget, seen = dirBatch+2, 0
	checkedF01(t, scanStorage(s.dir, &budget, visit))
	if seen != dirBatch+2 || budget != 0 {
		t.Fatal(seen, budget)
	}
}

func TestStorageF05AvoidFalseQuarantine(t *testing.T) {
	s := tmpStore(t)
	path := filepath.Join(s.dir, fileName(t0, hour))
	f := segment{path, t0, hour, 4096}
	if _, err := s.readLive(f); !os.IsNotExist(err) || s.damaged {
		t.Fatal(err)
	}
	checkedF01(t, os.Mkdir(path, 0700))
	if _, err := s.readLive(f); err == nil || s.damaged {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		t.Fatal(err)
	}
}

func TestStorageF05EarliestOffsets(t *testing.T) {
	s, h := tmpStore(t), newHistory(2)
	raw03(h, t0+607, 1)
	checkedF01(t, s.save(h, h.last(), false))
	if s.earliest != t0+607 {
		t.Fatal(s.earliest)
	}
	checkedF01(t, s.prune(h, t0+2*day+609, false))
	if s.earliest != t0+609 {
		t.Fatal(s.earliest)
	}
	loaded := newHistory(2)
	checkedF01(t, s.load(loaded, t0+2*day+609))
	if s.earliest != loaded.first() {
		t.Fatal(s.earliest, loaded.first())
	}
	checkedF01(t, s.prune(h, t0+2*day+612, false))
	if s.earliest != 0 {
		t.Fatal(s.earliest)
	}
}
