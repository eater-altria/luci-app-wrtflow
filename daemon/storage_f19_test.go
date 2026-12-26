package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func f19Seed(t *testing.T, s *Store, d int64) segment {
	t.Helper()
	a := storedArchive{archive: archive{Version: 2, Entities: map[string]Entity{}}, Peaks: map[int64][]peakRate{}}
	for i := 0; i < 96; i++ {
		f := Frame{Start: d + int64(i)*quarter, End: d + int64(i+1)*quarter}
		for j := 0; j < 20; j++ {
			k := fmt.Sprintf("i:eth%02d", j)
			a.Entities[k] = Entity{Key: k, Role: "interface"}
			f.Values = append(f.Values, Value{k, Bytes{uint64(i + 1), uint64(96 - i)}})
		}
		a.Frames = append(a.Frames, f)
		a.Peaks[f.Start] = sampleRates(f, float64(quarter))
	}
	buf, e := encodeSegment(a, day, s.limit)
	checkedF01(t, e)
	path := filepath.Join(s.dir, fileName(d, day))
	checkedF01(t, os.WriteFile(path, buf.Bytes(), 0600))
	return segment{path, d, day, 0}
}

func TestF19Missed(t *testing.T) {
	for _, tc := range []struct {
		age  int64
		rows int
	}{{90, 96}, {91, 24}, {92, 24}, {365, 24}, {366, 1}, {367, 1}} {
		t.Run(fmt.Sprint(tc.age), func(t *testing.T) {
			s := tmpStore(t)
			f := f19Seed(t, s, t0)
			h := newHistory(1000)
			now := t0 + tc.age*day
			checkedF01(t, s.maintain(h, now))
			a, e := readArchive(f)
			checkedF01(t, e)
			if len(a.Frames) != tc.rows {
				t.Fatalf("got %d frames, want %d", len(a.Frames), tc.rows)
			}
			var total Bytes
			var best peakRate
			for _, r := range a.Frames {
				total.add(r.Values[0].Bytes)
				best.take(a.Peaks[r.Start][0])
			}
			if total != (Bytes{4656, 4656}) || best.DownAt != t0+95*quarter || best.UpAt != t0 {
				t.Fatal(total, best)
			}
			n := s.writtenBytes
			checkedF01(t, s.maintain(h, now))
			if s.writtenBytes != n {
				t.Fatal("repeated write")
			}
		})
	}
}

func f19Pair(t *testing.T, s *Store, offset int64) segment {
	t.Helper()
	p := f08Rows(t, s.dir, day, 2, [3]int64{offset, offset + 5, 10}, [3]int64{offset + 5, offset + 10, 20})
	return segment{p, t0 + offset, day, 0}
}

func f19Rows(t *testing.T, f segment) int {
	t.Helper()
	a, err := readArchive(f)
	checkedF01(t, err)
	var total uint64
	for _, r := range a.Frames {
		total += r.Values[0].Down
	}
	if total != 30 || a.Frames[0].Start != f.start || a.Frames[len(a.Frames)-1].End != f.start+10 {
		t.Fatal(a.Frames)
	}
	return len(a.Frames)
}

func TestF19Bounded(t *testing.T) {
	s, h := tmpStore(t), newHistory(1000)
	now := t0 + 400*day
	var old []segment
	for i := int64(0); i < 10; i++ {
		old = append(old, f19Pair(t, s, i*day))
	}
	today := []segment{f19Pair(t, s, 34*day), f19Pair(t, s, 309*day)}
	checkedF01(t, s.save(h, now, false))
	if s.writtenBytes != 0 {
		t.Fatal("ordinary save started backlog")
	}
	for _, want := range []int{4, 8, 10} {
		checkedF01(t, s.maintain(h, now))
		for _, f := range today {
			if f19Rows(t, f) != 1 {
				t.Fatal("starved due day")
			}
		}
		got := 0
		for _, f := range old {
			if f19Rows(t, f) == 1 {
				got++
			}
		}
		if got != want {
			t.Fatal(got, want)
		}
	}
	n := s.writtenBytes
	for i := 0; i < 3; i++ {
		checkedF01(t, s.maintain(h, now))
	}
	if n != s.writtenBytes {
		t.Fatal("rewrote completed days")
	}
	f19Pair(t, s, 0)
	for i := 0; i < 3; i++ {
		checkedF01(t, s.maintain(h, now))
	}
	if f19Rows(t, old[0]) != 1 {
		t.Fatal("replacement skipped")
	}
}

func TestF19Retry(t *testing.T) {
	s, h := tmpStore(t), newHistory(1000)
	now := t0 + 400*day
	first, last := f19Pair(t, s, 0), f19Pair(t, s, day)
	s.limit = 4096
	tries := 0
	s.checkSpace = func(string, int64) error { tries++; return syscall.ENOSPC }
	checkedF01(t, s.save(h, now, false))
	if tries != 2 || s.usage != 4096 || f19Rows(t, last) != 2 {
		t.Fatal(tries, s.usage)
	}
	if _, err := os.Stat(first.path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	s.checkSpace = nil
	s.syncDir = func(string) error { return syscall.ENOSPC }
	if err := s.maintain(h, now); err != syscall.ENOSPC {
		t.Fatal(err)
	}
	n := s.writtenBytes
	if n == 0 || f19Rows(t, last) != 1 {
		t.Fatal("rename missing")
	}
	if err := s.maintain(h, now); err != syscall.ENOSPC {
		t.Fatal(err)
	}
	s.syncDir = nil
	checkedF01(t, s.maintain(h, now))
	if s.writtenBytes != n || s.retirePending {
		t.Fatal("sync not retried independently")
	}
}

func TestF19Transition(t *testing.T) {
	s, h := tmpStore(t), newHistory(1000)
	f := f19Seed(t, s, t0)
	for _, age := range []int64{92, 367} {
		checkedF01(t, s.maintain(h, t0+age*day))
		a, err := readArchive(f)
		checkedF01(t, err)
		if age == 92 && len(a.Frames) != 24 {
			t.Fatal(len(a.Frames))
		}
		if age == 367 && (len(a.Frames) != 1 || a.Frames[0].Values[0].Bytes != (Bytes{4656, 4656}) || a.Peaks[t0][0].DownAt != t0+95*quarter) {
			t.Fatal("wrong daily aggregate")
		}
	}
}

func TestF19CoarseAndGaps(t *testing.T) {
	s := tmpStore(t)
	p := f08Rows(t, s.dir, day, 2, [3]int64{0, 2 * hour, 100}, [3]int64{2 * hour, 2*hour + 5, 10}, [3]int64{2*hour + 5, 2*hour + 10, 20}, [3]int64{2*hour + 20, 2*hour + 30, 40})
	checkedF01(t, s.maintain(newHistory(1000), t0+92*day))
	a, err := readArchive(segment{p, t0, day, 0})
	checkedF01(t, err)
	if len(a.Frames) != 3 || a.Frames[0].End != t0+2*hour || a.Frames[1].Values[0].Down != 30 || a.Frames[2].Start != t0+2*hour+20 {
		t.Fatal(a.Frames)
	}
}

func TestF19OverflowAndCoverage(t *testing.T) {
	s := tmpStore(t)
	p := f08Rows(t, s.dir, day, 2, [3]int64{0, 5, -1}, [3]int64{5, 10, 10}, [3]int64{10, 15, 20}, [3]int64{15, 20, 30})
	f := segment{p, t0, day, 0}
	a, err := readArchive(f)
	checkedF01(t, err)
	a.Frames[3].Clients = true
	a.Entities = map[string]Entity{"d:idle": {Key: "d:idle", Seen: t0 + 16}}
	buf, err := encodeSegment(a, day, s.limit)
	checkedF01(t, err)
	checkedF01(t, os.WriteFile(p, buf.Bytes(), 0600))
	checkedF01(t, s.maintain(newHistory(1000), t0+400*day))
	b, err := readArchive(f)
	checkedF01(t, err)
	if len(b.Frames) != 3 || b.Frames[0].Values[0].Down != ^uint64(0) || b.Frames[1].Values[0].Down != 30 || !b.Frames[2].Clients || b.Entities["d:idle"].Seen != t0+16 {
		t.Fatal(b)
	}
}
