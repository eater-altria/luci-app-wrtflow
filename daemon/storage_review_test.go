package main

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"testing"
	"time"
)

func checkedF01(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func TestReviewPrefix(t *testing.T) {
	h, s := sampleHistory(), tmpStore(t)
	h.setBudget(10, 2)
	for i := int64(0); i < 3; i++ {
		f := testFrame(t0 + i*5)
		if i == 1 {
			f.Values[2].Down = 1005
		}
		h.add(f)
		if i == 0 {
			checkedF01(t, s.save(h, h.last(), false))
		}
	}
	checkedF01(t, s.save(h, h.last(), false))
	b := newHistory(90)
	checkedF01(t, s.load(b, h.last()))
	q := Query{t0, t0 + 15, "wan"}
	x, y := mustQuery(t, h, q, h.last()), mustQuery(t, b, q, h.last())
	if x.Total != y.Total {
		t.Errorf("live=%v loaded=%v", x.Total, y.Total)
	}
}
func TestReviewClock(t *testing.T) {
	h, s := sampleHistory(), tmpStore(t)
	h.add(testFrame(t0 + 600))
	checkedF01(t, s.save(h, h.last(), false))
	b := newHistory(90)
	checkedF01(t, s.load(b, t0+5))
	b.entities = h.entities
	b.add(testFrame(t0 + 10))
	checkedF01(t, s.save(b, b.last(), false))
	c := newHistory(90)
	checkedF01(t, s.load(c, t0+700))
	if c.first() != t0+10 {
		t.Errorf("saved=%d first=%d", b.last(), c.first())
	}
}
func TestReviewDense(t *testing.T) {
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(56 * MiB))
	h, s := newHistory(90), tmpStore(t)
	var vs []Value
	for i := 0; i < 65; i++ {
		k := fmt.Sprintf("d:02:01:02:03:04:%02x", i)
		h.entities[k] = Entity{Key: k}
		vs = append(vs, Value{k, Bytes{123, 45}})
	}
	for i := int64(0); i < 9*hour; i += 10 {
		h.add(Frame{t0 + i, t0 + i + 5, true, vs})
	}
	checkedF01(t, s.save(h, h.last(), false))
	err := s.maintain(h, t0+3*day)
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	t.Log("heap sys MiB", m.HeapSys/MiB, "usage", s.usage)
	if err != nil {
		t.Error(err)
	}
}
func TestReviewMonthly(t *testing.T) {
	h := newHistory(3000)
	for i := t0; i < t0+3*day; i += day {
		h.insert(0, Frame{i, i + day, false, []Value{{"wan", Bytes{5, 0}}}}, nil)
	}
	r := mustQuery(t, h, Query{t0, t0 + 3*day, "wan"}, t0+2000*day)
	if r.Step < r.Resolution {
		t.Error(r.Step, r.Resolution)
	}
}
func TestReviewPeak(t *testing.T) {
	h, s := sampleHistory(), tmpStore(t)
	h.setBudget(10, 2)
	for i := int64(0); i < 3; i++ {
		f := testFrame(t0 + i*5)
		if i == 0 {
			f.Values[2].Down = 1005
		}
		if i == 1 {
			f.Values[2].Down = 505
		}
		h.add(f)
		if i == 0 {
			checkedF01(t, s.save(h, h.last(), false))
		}
	}
	checkedF01(t, s.save(h, h.last(), false))
	b := newHistory(90)
	checkedF01(t, s.load(b, h.last()))
	d, _, _, _ := b.peak(t0+5, t0+15, "wan")
	if d != 101 {
		t.Error("peak", d)
	}
}
func TestReviewRAM(t *testing.T) {
	done := make(chan struct{})
	peak := make(chan uint64)
	go func() {
		var m runtime.MemStats
		var hi uint64
		for {
			select {
			case <-done:
				peak <- hi
				return
			default:
				runtime.ReadMemStats(&m)
				hi = max(hi, m.HeapAlloc)
				time.Sleep(time.Millisecond)
			}
		}
	}()
	defer func() { close(done); t.Log("peak HeapAlloc MiB", <-peak/MiB) }()
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(56 * MiB))
	h, s := newHistory(90), tmpStore(t)
	var vs []Value
	for i := 0; i < 150; i++ {
		k := fmt.Sprintf("d:02:01:02:03:04:%02x", i)
		h.entities[k] = Entity{Key: k}
		vs = append(vs, Value{k, Bytes{123, 45}})
	}
	for i := int64(0); i < 250*hour; i += 5 {
		h.add(Frame{t0 + i, t0 + i + 5, true, vs})
	}
	checkedF01(t, s.save(h, h.last(), false))
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	t.Log("readings", h.readings, "heap sys MiB", m.HeapSys/MiB, "usage", s.usage)
}
