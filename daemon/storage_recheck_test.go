package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func coldF(t *testing.T, s *Store, now int64) *History {
	b := newHistory(3000)
	fresh := Store{dir: s.dir, limit: s.limit}
	checkedF01(t, fresh.load(b, now))
	return b
}
func TestRecheckBoundary(t *testing.T) {
	for _, offset := range []int64{hour, day} {
		h, s := newHistory(3000), tmpStore(t)
		h.setBudget(1, 1)
		start := t0 + offset - 30
		var want uint64
		for i := int64(0); i < 12; i++ {
			v := uint64(5 + i)
			if i == 6 {
				v = 5000
			}
			want += v
			h.add(Frame{start + i*5, start + i*5 + 5, false, []Value{{"wan", Bytes{v, 0}}}})
		}
		checkedF01(t, s.save(h.checkpoint(), h.last(), false))
		b := coldF(t, s, h.last())
		q := Query{start, start + 60, "wan"}
		r := mustQuery(t, b, q, h.last())
		d, _, at, _ := b.peak(start, start+60, "wan")
		t.Log(offset, r.Total, r.Covered, d, at, "first", h.first()-start)
		if r.Total.Down != want || r.Covered != 60 || d != 1000 || at != start+30 {
			t.Error("loss", want)
		}
		before := mustQuery(t, b, Query{start, start + 30, "wan"}, h.last())
		if before.Total.Down != 45 {
			t.Errorf("before %d want 45", before.Total.Down)
		}
	}
}
func TestRecheckFailedSave(t *testing.T) {
	h, s := newHistory(90), tmpStore(t)
	h.setBudget(1, 1)
	add := func(x int64) { h.add(Frame{t0 + x, t0 + x + 5, false, []Value{{"wan", Bytes{10, 0}}}}) }
	add(0)
	s.limit = 1
	if s.save(h.checkpoint(), h.last(), false) == nil {
		t.Fatal("expected failure")
	}
	s.limit = 16 * MiB
	add(5)
	checkedF01(t, s.save(h.checkpoint(), h.last(), false))
	b := coldF(t, s, h.last())
	r := mustQuery(t, b, Query{t0, t0 + 10, "wan"}, h.last())
	if r.Total.Down != 20 {
		t.Errorf("got %v %ds", r.Total, r.Covered)
	}
}
func TestRecheckSyncRetry(t *testing.T) {
	h, s := sampleHistory(), tmpStore(t)
	h.add(testFrame(t0))
	checkedF01(t, s.check())
	checkedF01(t, s.write(h.checkpoint(), t0, hour))
	h.add(testFrame(t0 + 5))
	checkedF01(t, s.save(h.checkpoint(), h.last(), false))
}
func TestRecheckPower(t *testing.T) {
	h, s := sampleHistory(), tmpStore(t)
	for i := int64(0); i < 12; i++ {
		h.add(testFrame(t0 + i*5))
	}
	checkedF01(t, s.save(h.checkpoint(), h.last(), false))
	fs, e := s.files()
	checkedF01(t, e)
	checkedF01(t, s.compactDay(fs, t0, t0+3*day))
	checkedF01(t, os.WriteFile(filepath.Join(s.dir, ".pending-9988"), []byte("partial"), 0600))
	b := coldF(t, s, t0+3*day)
	r := mustQuery(t, b, Query{t0, t0 + 60, "wan"}, t0+3*day)
	if r.Total.Down != 1260 || r.Covered != 60 {
		t.Fatal(r)
	}
}
func TestRecheckColdMount(t *testing.T) {
	s := Store{dir: "/mnt/data/usb/wrtflow"}
	if s.checkMount("1 0 1:2 / /mnt/data rw - ext4 /dev/a rw\n") == nil {
		t.Error("cold start accepted parent only")
	}
}
func TestRecheckUnmergeable(t *testing.T) {
	h, s := newHistory(90), tmpStore(t)
	vs := []Value{}
	for _, k := range []string{"i:eth0", "i:eth5"} {
		h.entities[k] = Entity{Key: k}
	}
	for i := 0; i < 168; i++ {
		k := fmt.Sprintf("d:02:01:02:03:04:%02x", i)
		vs = append(vs, Value{k, Bytes{1, 2}})
		h.entities[k] = Entity{Key: k}
	}
	for i := int64(0); i < hour; i += 5 {
		h.add(Frame{t0 + i, t0 + i + 5, true, append(vs, Value{"i:eth" + fmt.Sprint(i%10), Bytes{1, 2}})})
		if (i+5)%quarter == 0 && i+5 < hour {
			checkedF01(t, s.save(h.checkpoint(), h.last(), false))
		}
	}
	var buf bytes.Buffer
	checkedF01(t, encodeArchive(&buf, storedArchive{archive{2, h.tiers[2], h.entities}, h.peaks}))
	t.Log("raw", buf.Len(), "readings", h.readings)
	checkedF01(t, s.save(h.checkpoint(), h.last(), false))
}
func TestRecheckCrashPartialHour(t *testing.T) {
	h, s := newHistory(3000), tmpStore(t)
	h.setBudget(1, 1)
	start := t0 + hour - 30
	for i := int64(0); i < 12; i++ {
		v := uint64(5 + i)
		if i == 6 {
			v = 5000
		}
		h.add(Frame{start + i*5, start + i*5 + 5, false, []Value{{"wan", Bytes{v, 0}}}})
	}
	checkedF01(t, s.check())
	checkedF01(t, s.write(h.checkpoint(), t0, hour))
	b := coldF(t, s, h.last())
	r := mustQuery(t, b, Query{start, start + 30, "wan"}, h.last())
	if r.Total.Down != 45 {
		t.Errorf("crash prefix got %d want 45", r.Total.Down)
	}
}
func TestRecheckExtremeRepeated(t *testing.T) {
	h, s := newHistory(3000), tmpStore(t)
	h.setBudget(1, 1)
	start := t0 + day - 900
	var want uint64
	for i := int64(0); i < 360; i++ {
		v := uint64(1 + i)
		want += v
		h.add(Frame{start + i*5, start + i*5 + 5, false, []Value{{"wan", Bytes{v, 0}}}})
		if i%180 == 179 {
			checkedF01(t, s.save(h.checkpoint(), h.last(), false))
		}
	}
	checkedF01(t, s.maintain(h.checkpoint(), h.last()+3*day))
	b := coldF(t, s, h.last()+3*day)
	r := mustQuery(t, b, Query{start, start + 1800, "wan"}, h.last()+3*day)
	d, _, at, _ := b.peak(start, start+1800, "wan")
	if r.Total.Down != want || d != 72 || at != start+1795 || r.Covered != 1800 {
		t.Error(r.Total, d, at, r.Covered)
	}
}
