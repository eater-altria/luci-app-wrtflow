package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func raw03(h *History, a int64, v uint64) {
	if !h.add(Frame{a, a + 5, false, []Value{{"wan", Bytes{v, 1}}}}) {
		panic("add")
	}
}
func TestF03RetryShard(t *testing.T) {
	for _, last := range []uint64{1220, 0} {
		s, h := tmpStore(t), newHistory(90)
		checkedF01(t, s.check())
		raw03(h, t0, 10)
		checkedF01(t, s.saveShards(h, t0, h.last()))
		h.setBudget(1, 1)
		for i := int64(5); i < 605; i += 5 {
			raw03(h, t0+i, 10)
		}
		s.syncDir = func(string) error { return os.ErrInvalid }
		if e := s.save(h.checkpoint(), h.last(), false); e == nil || s.retry == nil {
			t.Fatal(e)
		}
		t.Log("retryAt", s.retry.end-t0)
		raw03(h, t0+605, last)
		s.syncDir = nil
		checkedF01(t, s.save(h.checkpoint(), h.last(), false))
		b := coldF(t, s, h.last())
		q := mustQuery(t, b, Query{t0, t0 + 610, "wan"}, h.last())
		v, _, at, _ := b.peak(t0, t0+610, "wan")
		if q.Total.Down != 1210+last || q.Covered != 610 {
			t.Errorf("got %v want %d seconds %d peak %v at %d", q.Total, 1210+last, q.Covered, v, at-t0)
		}
	}
}
func TestF03DailySync(t *testing.T) {
	s, h := tmpStore(t), newHistory(90)
	raw03(h, t0, 999)
	checkedF01(t, s.save(h.checkpoint(), h.last(), false))
	count := 0
	s.syncDir = func(string) error { count++; return os.ErrInvalid }
	if e := s.maintain(h.checkpoint(), t0+3*day); e == nil {
		t.Fatal("first")
	}
	e := s.maintain(h.checkpoint(), t0+3*day)
	_, stat := os.Stat(filepath.Join(s.dir, fileName(t0, hour)))
	if e == nil || stat != nil {
		t.Errorf("second error %v sync calls %d source %v", e, count, stat)
	}
}
func TestF03ShardBoundary(t *testing.T) {
	h, s := newHistory(90), tmpStore(t)
	checkedF01(t, s.check())
	raw03(h, t0, 10)
	checkedF01(t, s.saveShards(h, t0, h.last()))
	h.setBudget(1, 1)
	for i := int64(5); i < 605; i += 5 {
		v := uint64(1)
		if i == 300 {
			v = 6001
		}
		raw03(h, t0+i, v)
	}
	checkedF01(t, s.save(h.checkpoint(), h.last(), false))
	b := coldF(t, s, h.last())
	q := mustQuery(t, b, Query{t0, t0 + 605, "wan"}, h.last())
	v, _, at, _ := b.peak(t0, t0+605, "wan")
	p := mustQuery(t, b, Query{t0, t0 + 300, "wan"}, h.last())
	if q.Total.Down != 6130 || q.Covered != 605 || v != 1200.2 || at != t0+300 {
		t.Fatal(q.Total, q.Covered, v, at)
	}
	t.Log("prefix", p.Total.Down, "raw prefix", 69)
}
func TestF03Nonaligned(t *testing.T) {
	s, h := tmpStore(t), newHistory(90)
	checkedF01(t, s.check())
	raw03(h, t0+298, 11)
	raw03(h, t0+303, 12)
	checkedF01(t, s.saveShards(h, t0, h.last()))
	b := coldF(t, s, h.last())
	q := mustQuery(t, b, Query{t0, t0 + 308, "wan"}, h.last())
	v, _, at, _ := b.peak(t0, t0+308, "wan")
	if q.Total.Down != 23 || q.Covered != 10 || v != 2.4 || at != t0+303 {
		t.Fatal(q.Total, q.Covered, v, at)
	}
}
func TestF03AutoShardRetry(t *testing.T) {
	h, s := newHistory(90), tmpStore(t)
	var vals []Value
	for i := 0; i < 320; i++ {
		k := fmt.Sprintf("d:02:00:00:00:%02x:%02x", i/256, i%256)
		h.entities[k] = Entity{Key: k}
		vals = append(vals, Value{k, Bytes{1, 2}})
	}
	for a := t0; a < t0+2700; a += 5 {
		h.add(Frame{a, a + 5, a%10 == 0, vals})
		if a == t0+895 {
			checkedF01(t, s.save(h.checkpoint(), h.last(), false))
		}
	}
	checkedF01(t, s.save(h.checkpoint(), h.last(), false))
	fs, e := s.files()
	checkedF01(t, e)
	if len(fs) < 2 || fs[1].width != shardWidth {
		t.Fatal(fs)
	}
	t.Log("files", len(fs))
	b := newHistory(90)
	s = &Store{dir: s.dir, limit: s.limit}
	checkedF01(t, s.load(b, t0+2700))
	b.setBudget(1, 1)
	for a := t0 + 2700; a < t0+3300; a += 5 {
		raw03(b, a, 10)
	}
	s.syncDir = func(string) error { return os.ErrInvalid }
	if e := s.save(b.checkpoint(), b.last(), false); e == nil || s.retry == nil {
		t.Fatal(e)
	}
	raw03(b, t0+3300, 1210)
	s.syncDir = nil
	checkedF01(t, s.save(b.checkpoint(), b.last(), false))
	cold := coldF(t, s, b.last())
	q := mustQuery(t, cold, Query{t0 + 2700, t0 + 3305, "wan"}, b.last())
	if q.Total.Down != 2410 || q.Covered != 605 {
		t.Errorf("got %d/2410 %ds", q.Total.Down, q.Covered)
	}
}
func TestF03Rewind(t *testing.T) {
	s, h := tmpStore(t), newHistory(90)
	raw03(h, t0+605, 30)
	checkedF01(t, s.save(h.checkpoint(), h.last(), false))
	raw03(h, t0+910, 80)
	checkedF01(t, s.saveShards(h, t0, h.last()))
	s = &Store{dir: s.dir, limit: s.limit}
	b := newHistory(90)
	checkedF01(t, s.load(b, t0+10))
	raw03(b, t0+15, 10)
	checkedF01(t, s.save(b.checkpoint(), b.last(), false))
}
