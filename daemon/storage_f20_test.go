package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"syscall"
	"testing"
)

func TestF20Cold(t *testing.T) {
	s := tmpStore(t)
	var backlog []segment
	for i := int64(0); i < 8; i++ {
		backlog = append(backlog, f19Pair(t, s, i*day))
	}
	now := t0 + 400*day
	h := newHistory(1000)
	count := func() int {
		n := 0
		for _, f := range backlog {
			if f19Rows(t, f) == 1 {
				n++
			}
		}
		return n
	}
	checkedF01(t, s.maintain(h, now))
	if n := count(); n != 4 {
		t.Fatal(n)
	}
	s.checkSpace = func(string, int64) error { return syscall.ENOSPC }
	checkedF01(t, s.maintain(h, now))
	if n := count(); n != 4 {
		t.Fatal(n)
	}
	for i := 1; i <= 5; i++ {
		now += day
		s = &Store{dir: s.dir, limit: s.limit}
		h = newHistory(1000)
		checkedF01(t, s.load(h, now))
		checkedF01(t, s.maintain(h, now))
		t.Logf("restart %d completed=%d bytesWritten=%d", i, count(), s.writtenBytes)
		if count() != 8 || i > 1 && s.writtenBytes != 0 {
			t.Fatal("cold cursor stalled or rewrote a completed day")
		}
	}
	if n := count(); n != 8 {
		t.Fatalf("completed %d/8", n)
	}
	files, err := os.ReadDir(s.dir)
	checkedF01(t, err)
	if len(files) != 8 {
		t.Fatal("unexpected progress files")
	}
}

func TestF20Alloc(t *testing.T) {
	for _, n := range []int{1, 512} {
		s := tmpStore(t)
		a := storedArchive{archive: archive{Version: 2, Entities: map[string]Entity{}}, Peaks: map[int64][]peakRate{}}
		for i := 0; i < 4096; i++ {
			k := fmt.Sprintf("d:02:00:00:00:%02x:%02x", i%n/256, i%n%256)
			a.Entities[k] = Entity{Key: k, Role: "device", First: t0, Seen: t0 + 4096*5}
			at := t0 + int64(i)*5
			f := Frame{at, at + 5, true, []Value{{k, Bytes{uint64(i + 1), uint64(4096 - i)}}}}
			a.Frames = append(a.Frames, f)
			a.Peaks[at] = sampleRates(f, 5)
		}
		buf, err := encodeSegment(a, day, s.limit)
		checkedF01(t, err)
		path := filepath.Join(s.dir, fileName(t0, day))
		checkedF01(t, os.WriteFile(path, buf.Bytes(), 0600))
		f := segment{path, t0, day, 0}
		_, err = readArchive(f)
		checkedF01(t, err)
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		checkedF01(t, s.maintain(newHistory(1000), t0+400*day))
		runtime.ReadMemStats(&after)
		alloc := after.TotalAlloc - before.TotalAlloc
		t.Logf("devices=%d allocated=%d GC=%d", n, alloc, after.NumGC-before.NumGC)
		if alloc > 48*MiB {
			t.Errorf("excess cumulative allocation %d", alloc)
		}
		b, err := readArchive(f)
		checkedF01(t, err)
		if len(b.Frames) != 1 || len(b.Frames[0].Values) != n || len(b.Peaks[t0]) != n+1 {
			t.Fatal("lost columns")
		}
		for j, v := range b.Frames[0].Values {
			var sum Bytes
			var peak peakRate
			for i := j; i < 4096; i += n {
				sum.add(a.Frames[i].Values[0].Bytes)
				peak.take(a.Peaks[a.Frames[i].Start][0])
			}
			if v.Bytes != sum || v.Key != a.Frames[j].Values[0].Key || b.Peaks[t0][j] != peak {
				t.Fatal(j, v, peak)
			}
		}
		if p := b.Peaks[t0][n]; p.DownAt != t0+4095*5 || p.UpAt != t0 || p.Down != 4096.0/5 || p.Up != 4096.0/5 {
			t.Fatal(p)
		}
	}
}

// Older days can be irreducible even with multiple rows. Repeated restarts
// within the same day must still make progress past those and completed rows.
func TestF20SameDay(t *testing.T) {
	s := tmpStore(t)
	var backlog []segment
	for i := int64(0); i < 6; i++ {
		d := i * day
		f08Rows(t, s.dir, day, 2, [3]int64{d, d + 5, 10}, [3]int64{d + 6, d + 10, 20})
	}
	for i := int64(6); i < 15; i++ {
		backlog = append(backlog, f19Pair(t, s, i*day))
	}
	now := t0 + 120*day
	for _, want := range []int{4, 8, 9} {
		s = &Store{dir: s.dir, limit: s.limit}
		h := newHistory(1000)
		checkedF01(t, s.load(h, now))
		checkedF01(t, s.maintain(h, now))
		got := 0
		for _, f := range backlog {
			if f19Rows(t, f) == 1 {
				got++
			}
		}
		if got != want {
			t.Fatalf("got %d completed, want %d", got, want)
		}
	}
}

// Compare with the original pairwise roll on mixed measured and legacy rows.
func TestF20Columns(t *testing.T) {
	a := storedArchive{Peaks: map[int64][]peakRate{}}
	at := int64(t0)
	for i := 0; i < 500; i++ {
		if i%61 == 0 {
			at += 5
		}
		f := Frame{Start: at, End: at + 15, Clients: i%37 < 33}
		if f.Clients {
			f.Values = append(f.Values, Value{fmt.Sprintf("d:%02d", i%13), Bytes{uint64(i % 7), uint64(i % 5)}})
		}
		if i%25 < 20 {
			f.Values = append(f.Values, Value{"i:wan", Bytes{1, 2}})
		}
		b := Bytes{2, 1}
		if i%101 == 4 {
			b.Up = ^uint64(0) - 3
		}
		f.Values = append(f.Values, Value{"wan", b})
		if i%7 != 0 {
			a.Peaks[at] = sampleRates(f, 15)
		}
		a.Frames = append(a.Frames, f)
		at = f.End
	}
	for _, step := range []int64{hour, day} {
		var want []Frame
		peaks := map[int64][]peakRate{}
		for _, r := range a.Frames {
			if len(want) > 0 {
				prev := want[len(want)-1]
				if prev.End == r.Start && prev.Start/step == (r.End-1)/step && repackFits(prev.Values, r.Values) {
					want = roll(want, peaks, r, a.Peaks[r.Start], step)
					continue
				}
			}
			want = append(want, r)
			peaks[r.Start] = a.Peaks[r.Start]
		}
		got, rates := repackRows(a, step)
		if !reflect.DeepEqual(got, want) {
			t.Fatal("coverage or values changed", step)
		}
		for _, r := range want {
			if !reflect.DeepEqual(rates[r.Start], peaks[r.Start]) {
				t.Fatal("peak changed", step, r.Start)
			}
		}
	}
}
