package main

import (
	"context"
	"encoding/json"
	"testing"
)

func deviceDashboardDetail(t *testing.T, r *Runtime, b *deviceBook, from, to int64) (map[string]*devicePeriod, []*float64) {
	t.Helper()
	args, _ := json.Marshal(map[string]any{"key": deviceA, "from": from, "to": to, "zone": "UTC"})
	data, err := b.read(context.Background(), r, "detail", args)
	if err != nil {
		t.Fatal(err)
	}
	m := data.(map[string]any)
	return m["periods"].(map[string]*devicePeriod), m["series"].([]*float64)
}

func TestDeviceBeforeDiscovery(t *testing.T) {
	r, b, h := deviceFixture()
	h.add(deviceTick(105, Value{deviceB, Bytes{80, 0}}).Frame)
	s := deviceTick(200, Value{deviceA, Bytes{100, 0}})
	b.sample(r, s)
	h.add(s.Frame)
	p, series := deviceDashboardDetail(t, r, b, 100, 105)
	if v := p["selected"]; v.Seconds != 0 || v.PeakAt != 0 || v.FrameDown != nil || v.FrameUp != nil || v.Rank != 0 || v.Share != nil {
		t.Errorf("before discovery: %+v", v)
	}
	for _, x := range series {
		if x != nil {
			t.Error("pre-discovery bin has a rate")
			break
		}
	}
	for _, k := range []string{"today", "week", "month", "history"} {
		if p[k].Seconds != 5 || p[k].Down != 100 {
			t.Errorf("%s: %+v", k, p[k])
		}
	}
	h.add(deviceTick(205, Value{deviceB, Bytes{12, 0}}).Frame)
	if v := deviceSelected(t, r, b, 195, 205); v.Seconds != 10 || v.Down != 100 {
		t.Errorf("explicit first frame and idle: %+v", v)
	}
}

func TestDeviceCurrentDuration(t *testing.T) {
	r, b, h := deviceFixture()
	s := deviceTick(2000, Value{deviceA, Bytes{100, 0}})
	s.Seconds = 4.875
	b.sample(r, s)
	h.add(s.Frame)
	r.latest = s
	p, _ := deviceDashboardDetail(t, r, b, 1995, 2000)
	raw, _ := json.Marshal(p["current"])
	var v struct{ RateSeconds float64 }
	if json.Unmarshal(raw, &v) != nil || v.RateSeconds != 4.875 || p["current"].Seconds != 5 || p["current"].Down != 100 {
		t.Errorf("current: %s", raw)
	}
	for _, mutate := range []func(*Sample){
		func(x *Sample) { x.Valid = false }, func(x *Sample) { x.Clients = false }, func(x *Sample) { x.Start-- }, func(x *Sample) { x.Seconds = 0 },
	} {
		r.latest = s
		mutate(&r.latest)
		p, _ = deviceDashboardDetail(t, r, b, 1995, 2000)
		if p["current"].Seconds != 0 || p["selected"].Seconds != 5 {
			t.Errorf("untrusted current: %+v", p["current"])
		}
	}
}
