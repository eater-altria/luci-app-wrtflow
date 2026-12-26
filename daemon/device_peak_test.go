package main

import (
	"context"
	"encoding/json"
	"testing"
)

func deviceSelected(t *testing.T, r *Runtime, b *deviceBook, from, to int64) *devicePeriod {
	t.Helper()
	raw, _ := json.Marshal(map[string]any{"key": deviceA, "zone": "UTC", "from": from, "to": to})
	result, e := b.read(context.Background(), r, "detail", raw)
	if e != nil {
		t.Fatal(e)
	}
	return result.(map[string]any)["periods"].(map[string]*devicePeriod)["selected"]
}
func TestDeviceMeasuredPeaks(t *testing.T) {
	r, b, h := deviceFixture()
	for i, v := range []Bytes{{500, 5}, {10, 300}} {
		s := deviceTick(125+int64(i)*5, Value{deviceA, v})
		b.sample(r, s)
		if !h.add(s.Frame) {
			t.Fatal("frame")
		}
	}
	h.age(180 + hour)
	p := deviceSelected(t, r, b, 120, 130)
	if p.FrameDown == nil || *p.FrameDown != (devicePeak{51, 120, 10}) || p.FrameUp.Rate != 30.5 || p.Peak != 81.5 {
		t.Fatalf("frame %+v", p)
	}
	if _, ok := any(h).(devicePeakIndex); ok {
		if p.MeasuredDown == nil || p.MeasuredUp == nil || *p.MeasuredDown != (devicePeak{100, 120, 0}) || *p.MeasuredUp != (devicePeak{60, 125, 0}) {
			t.Fatalf("sample %+v", p)
		}
		p = deviceSelected(t, r, b, 125, 130)
		if p.MeasuredDown != nil || p.MeasuredUp == nil || p.MeasuredUp.At != 125 {
			t.Fatalf("partial %+v", p)
		}
		p = deviceSelected(t, r, b, 120, 125)
		if p.MeasuredUp != nil || p.MeasuredDown == nil {
			t.Fatal("end must be exclusive")
		}
		t.Log("F01 directional peaks verified")
	} else if p.MeasuredDown != nil || p.MeasuredUp != nil {
		t.Fatal("legacy history")
	}
}
func TestDeviceLegacyPeak(t *testing.T) {
	r, b, h := deviceFixture()
	s := deviceTick(125, Value{deviceA, Bytes{15, 5}})
	b.sample(r, s)
	h.tiers[2] = []Frame{s.Frame}
	p := deviceSelected(t, r, b, 120, 125)
	if p.MeasuredDown != nil || p.MeasuredUp != nil || p.FrameDown.Rate != 3 || p.FrameUp.Rate != 1 {
		t.Fatal(p)
	}
	p = deviceSelected(t, r, b, 125, 130)
	if p.FrameDown != nil || p.FrameUp != nil || p.PeakAt != 0 {
		t.Fatal("empty")
	}
}
func TestDeviceMergedPeak(t *testing.T) {
	r, b, h := deviceFixture()
	for i, row := range [][]Value{{{deviceA, Bytes{500, 0}}, {deviceB, Bytes{50, 10}}}, {{deviceA, Bytes{5, 50}}, {deviceB, Bytes{400, 30}}}} {
		s := deviceTick(125+int64(i)*5, row...)
		b.sample(r, s)
		if !h.add(s.Frame) {
			t.Fatal("frame")
		}
	}
	deviceGroupOp(t, b, r, "merge")
	p := deviceSelected(t, r, b, 120, 130)
	if p.MeasuredDown != nil || p.MeasuredUp != nil || *p.FrameDown != (devicePeak{110, 120, 5}) || *p.FrameUp != (devicePeak{16, 125, 5}) || p.Peak != 112 {
		t.Fatal(p)
	}
	h.age(180 + hour)
	p = deviceSelected(t, r, b, 120, 130)
	if p.MeasuredDown != nil || p.MeasuredUp != nil || p.FrameDown.Rate != 95.5 || p.FrameUp.Rate != 9 || p.Peak != 104.5 {
		t.Fatal(p)
	}
}
