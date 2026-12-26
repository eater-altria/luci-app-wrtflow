package main

import (
	"os"
	"path/filepath"
	"testing"
)

func tmpStore(t *testing.T) *Store {
	t.Helper()
	return &Store{dir: t.TempDir(), limit: 16 * MiB}
}

func TestSaveAndRestore(t *testing.T) {
	s := tmpStore(t)
	h := sampleHistory()
	n := t0 + hour - 25
	for i := n; i < n+130; i += 5 {
		h.add(testFrame(i))
		if i == n+10 || i == n+35 {
			if err := s.save(h, h.last(), false); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.save(h, h.last(), true); err != nil {
		t.Fatal(err)
	}
	if s.saved != n+130 || s.usage == 0 {
		t.Fatal("no checkpoint", s.saved, s.usage)
	}
	files, err := s.files()
	if err != nil || len(files) != 2 {
		t.Fatal(files, err)
	}
	for _, file := range files {
		st, err := os.Stat(file.path)
		if err != nil || st.Mode().Perm() != 0600 {
			t.Fatal(st, err)
		}
	}
	for i := 0; i < 3; i++ {
		h2 := newHistory(90)
		if err := s.load(h2, h.last()+5); err != nil || s.damaged {
			t.Fatal("load", err)
		}
		for _, key := range []string{"wan", "devices", hostA, hostB, "i:eth0"} {
			q := Query{n, h.last(), key}
			a := mustQuery(t, h, q, h.last())
			b := mustQuery(t, h2, q, h.last())
			if a.Total != b.Total || a.Covered != b.Covered {
				t.Fatalf("round-trip %s %d: %v/%d != %v/%d", key, i, a.Total, a.Covered, b.Total, b.Covered)
			}
		}
		h = h2
		h.add(testFrame(h.last() + 10))
		if err := s.save(h, h.last(), false); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCompaction(t *testing.T) {
	s := tmpStore(t)
	h := sampleHistory()
	for t1 := t0; t1 < t0+25*hour; t1 += 5 {
		h.add(testFrame(t1))
	}
	if err := s.save(h, h.last(), false); err != nil {
		t.Fatal(err)
	}
	files, _ := s.files()
	if len(files) != 25 {
		t.Fatal("hourly snapshots", len(files))
	}
	duplicate, err := os.ReadFile(files[0].path)
	if err != nil {
		t.Fatal(err)
	}
	h.age(t0 + 4*day)
	if err := s.save(h, t0+4*day, true); err != nil {
		t.Fatal(err)
	}
	files, _ = s.files()
	if len(files) != 2 || files[0].width != day {
		t.Fatal(files)
	}
	// Simulate a crash after the daily rename but before one hour was unlinked.
	if err := os.WriteFile(filepath.Join(s.dir, fileName(t0, hour)), duplicate, 0600); err != nil {
		t.Fatal(err)
	}
	h2 := newHistory(90)
	if err := s.load(h2, t0+4*day); err != nil || s.damaged {
		t.Fatal(err)
	}
	r := mustQuery(t, h2, Query{t0, t0 + 4*day, "wan"}, t0+4*day)
	if r.Covered != 25*hour || r.Total.Down != uint64(105*25*hour/5) || r.Resolution != 900 {
		t.Fatal("rollup duplicated or lost bytes", r.Covered, r.Total, r.Resolution)
	}
}

func TestCorruptionIsolation(t *testing.T) {
	s := tmpStore(t)
	h := sampleHistory()
	h.add(testFrame(t0))
	h.add(testFrame(t0 + 2*hour))
	if err := s.save(h, h.last(), false); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(s.dir, fileName(t0, hour))
	if err := os.WriteFile(bad, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	h2 := newHistory(90)
	if err := s.load(h2, h.last()); err != nil || !s.damaged {
		t.Fatal("missing damage flag", err)
	}
	if h2.first() != t0+2*hour || h2.last() != h.last() {
		t.Fatal("valid segment not loaded")
	}
}

func TestPruningAndReservation(t *testing.T) {
	s := tmpStore(t)
	h := sampleHistory()
	for i := int64(0); i < 6; i++ {
		h.add(testFrame(t0 + i*hour))
	}
	if err := s.save(h, h.last(), false); err != nil {
		t.Fatal(err)
	}
	protected := filepath.Join(s.dir, "retain-me")
	if err := os.WriteFile(protected, []byte("important"), 0600); err != nil {
		t.Fatal(err)
	}
	s.limit = 2 * 4096
	if err := s.prune(h, h.last(), false); err != nil {
		t.Fatal(err)
	}
	files, _ := s.files()
	if s.usage > s.limit || len(files) != 2 || files[0].start != t0+4*hour || !s.pruned {
		t.Fatal("incorrect quota", files)
	}
	// A segment is physically deleted when its entire hour has expired.
	empty := newHistory(90)
	if err := s.load(empty, h.last()+90*day); err != nil || empty.first() != 0 {
		t.Fatal("expired frame restored", err)
	}
	if err := s.prune(h, h.last()+90*day+hour, false); err != nil || s.usage != 0 {
		t.Fatal(s.usage, err)
	}
	if _, err := os.Stat(protected); err != nil {
		t.Fatal(err)
	}
	if validStorage("/") || validStorage("/mnt/../wrtflow") || validStorage("/etc") || !validStorage("/usr/lib/wrtflow") || !validStorage("/mnt/disk/wrtflow") {
		t.Fatal("storage location validation")
	}
}

// PPPoE can come up after the LAN monitor starts. A partial minute must not
// make a missing 5-second reading look like a valid zero-speed measurement.
func TestCoverageChangesDuringRollup(t *testing.T) {
	h := sampleHistory()
	s := tmpStore(t)
	for i := int64(0); i < 24; i++ {
		f := testFrame(t0 + i*5)
		switch i {
		case 0, 5, 23:
			f.Values = append(f.Values[:2], f.Values[3:]...) // WAN unavailable
		case 6:
			f.Values = f.Values[1:] // one NIC replaced
		case 8:
			f.Values = f.Values[:3] // idle clients still have coverage
		case 9:
			f.Clients = false
			f.Values = f.Values[:3]
		}
		if !h.add(f) {
			t.Fatal("could not add frame", i)
		}
	}
	check := func(history *History) {
		t.Helper()
		for k, seconds := range map[string]int64{"wan": 105, "i:eth0": 115, "i:br-lan": 120, "devices": 115, hostA: 115} {
			q := Query{t0, t0 + 120, k}
			g := mustQuery(t, history, q, t0+120)
			if g.Covered != seconds {
				t.Fatalf("%s has %ds, want %ds", k, g.Covered, seconds)
			}
		}
		z := mustQuery(t, history, Query{t0, t0 + 5, "wan"}, t0+120)
		if z.Covered != 0 || z.Total != (Bytes{}) {
			t.Fatal("invented WAN sample during boot")
		}
	}
	check(h)
	if err := s.save(h, t0+120, false); err != nil {
		t.Fatal(err)
	}
	after := newHistory(90)
	if err := s.load(after, t0+150); err != nil {
		t.Fatal(err)
	}
	check(after)
	after.age(t0 + 4*day)
	check(after)
	if err := s.save(after, t0+4*day, true); err != nil {
		t.Fatal(err)
	}
	daily := newHistory(90)
	if err := s.load(daily, t0+4*day); err != nil {
		t.Fatal(err)
	}
	check(daily)
}
