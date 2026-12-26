package main

import (
	"context"
	"testing"
	"time"
)

// Compare the selected period and each signed difference bucket with a
// separate dashboard query. Device meter coverage is independent of First.
func checkPhysicalDiagnostics(t *testing.T, r *Runtime, from, to int64, want Bytes) {
	t.Helper()
	ctx := context.Background()
	var d struct {
		Meters     map[string]trafficMeter
		Difference trafficBucket
		History    []trafficBucket
	}
	if err := r.Read(ctx, "traffic.diagnostics", map[string]int64{"from": from, "to": to}, &d); err != nil {
		t.Fatal(err)
	}
	graph := func(a, z int64) Bytes {
		t.Helper()
		v, err := r.dashboard(ctx, Query{a, z, "devices"})
		if err != nil || v.ClientSeconds != z-a {
			t.Fatalf("chart [%d,%d): %+v %v", a, z, v, err)
		}
		var series Bytes
		for _, point := range v.Series {
			series.add(Bytes{Down: uint64(point[2]), Up: uint64(point[3])})
		}
		if series != v.Total {
			t.Fatalf("series=%+v total=%v", v.Series, v.Total)
		}
		return v.Total
	}
	if got := graph(from, to); got != want {
		t.Fatalf("chart [%d,%d)=%v want %v", from, to, got, want)
	}
	if m := d.Meters["devices"]; m.Bytes != want || m.Seconds != to-from {
		t.Errorf("[%d,%d) devices=%+v chart=%v", from, to, m, want)
	}
	if len(d.History) == 0 {
		t.Fatal("missing history")
	}
	w, b := d.Meters["wan"], d.Meters["router"]
	down, up := int64(w.Down)-int64(b.Down)-int64(want.Down), int64(w.Up)-int64(b.Up)-int64(want.Up)
	if w.Seconds != to-from || b.Seconds != to-from || d.Difference != (trafficBucket{From: from, To: to, Seconds: to - from, Down: down, Up: up}) {
		t.Errorf("difference=%+v want %d/%d", d.Difference, down, up)
	}
	rHistory, _, err := r.View(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var sumDown, sumUp int64
	pos := from
	for _, p := range d.History {
		if p.From != pos || p.To <= p.From || p.Seconds != p.To-p.From {
			t.Fatal(p)
		}
		pos = p.To
		devices := graph(p.From, p.To)
		var expected Bytes
		rHistory.visit(p.From, p.To, func(f Frame) {
			for _, v := range f.Values {
				x := v.part(max(f.Start, p.From)-f.Start, min(f.End, p.To)-f.Start, f.End-f.Start)
				switch v.Key {
				case "wan":
					expected.add(x)
				case "router":
					devices.add(x)
				}
			}
		})
		if p.Down != int64(expected.Down)-int64(devices.Down) || p.Up != int64(expected.Up)-int64(devices.Up) {
			t.Fatalf("bucket=%+v WAN=%v devices+router=%v", p, expected, devices)
		}
		sumDown += p.Down
		sumUp += p.Up
	}
	if pos != to || sumDown != down || sumUp != up {
		t.Fatal(pos, sumDown, sumUp)
	}
}

func TestTrafficPhysicalDiagnostics(t *testing.T) {
	r, _, h := deviceFixture()
	h.entities[deviceA] = Entity{Key: deviceA, Role: "device", First: 150, Seen: 155}
	h.tiers[2] = []Frame{{100, 160, true, []Value{{deviceA, Bytes{600, 60}}, {"wan", Bytes{600, 60}}, {"router", Bytes{}}}}}
	t.Run("before", func(t *testing.T) { checkPhysicalDiagnostics(t, r, 100, 150, Bytes{}) })
	t.Run("after", func(t *testing.T) { checkPhysicalDiagnostics(t, r, 150, 160, Bytes{600, 60}) })
	t.Run("whole", func(t *testing.T) { checkPhysicalDiagnostics(t, r, 100, 160, Bytes{600, 60}) })
}

func TestTrafficPhysicalMembers(t *testing.T) {
	r, _, h := deviceFixture()
	r.SetDevices([]DeviceInfo{{Key: deviceA, Members: []string{deviceA, deviceB}, First: 100, Last: 160}})
	for _, first := range []int64{0, 100, 107, 150, 160, 161} {
		h.entities[deviceA] = Entity{Key: deviceA, Role: "device", First: first, Seen: 161}
		h.entities[deviceB] = Entity{Key: deviceB, Role: "device", First: 133, Seen: 155}
		h.tiers[2] = []Frame{{100, 160, true, []Value{{deviceA, Bytes{501, 101}}, {deviceB, Bytes{109, 83}}, {"wan", Bytes{611, 401}}, {"router", Bytes{27, 17}}}}}
		checkPhysicalDiagnostics(t, r, 100, 160, Bytes{610, 184})
		// First at the end or outside a frame cannot narrow the counting domain.
		start := int64(100)
		if first > 100 && first < 160 {
			start = first
		}
		want := Bytes{109, 83}.part(2, 21, 27)
		want.add(Bytes{501, 101}.part(max(start, 135)-start, 154-start, 160-start))
		checkPhysicalDiagnostics(t, r, 135, 154, want)
	}
}

func TestTrafficPhysicalRollupReload(t *testing.T) {
	st, h := tmpStore(t), newHistory(3000)
	for i := int64(0); i < 12; i++ {
		o := serviceFrame(t0 + 5*i)
		if i != 10 {
			o.Entities = map[string]Entity{}
			o.Values = o.Values[1:]
		}
		o.dimension("router", "router", "router", "", Bytes{})
		if !h.record(o) {
			t.Fatal(i)
		}
	}
	checkedF01(t, st.save(h, h.last(), false))
	for _, age := range []int64{4, 95, 366} {
		now := t0 + 60 + age*day
		checkedF01(t, st.maintain(h, now))
		loaded := newHistory(3000)
		checkedF01(t, st.load(loaded, now))
		r := newRuntime(loaded.snapshot, nil)
		r.now = func() time.Time { return time.Unix(now, 0) }
		if loaded.entities[f10key].First != t0+50 {
			t.Fatal("missing physical first", age)
		}
		checkPhysicalDiagnostics(t, r, t0, t0+20, Bytes{})
		checkPhysicalDiagnostics(t, r, t0+50, t0+60, Bytes{500, 100})
		checkPhysicalDiagnostics(t, r, t0, t0+60, Bytes{500, 100})
	}
}

func TestTrafficPhysicalPartialCoverage(t *testing.T) {
	r, _, h := deviceFixture()
	h.entities[deviceA] = Entity{Key: deviceA, Role: "device", First: 127, Seen: 159}
	h.tiers[2] = []Frame{
		{100, 120, true, []Value{{"wan", Bytes{60, 20}}, {"router", Bytes{20, 10}}}},
		{120, 140, true, []Value{{deviceA, Bytes{130, 65}}, {"wan", Bytes{60, 20}}}},
		{140, 160, true, []Value{{deviceA, Bytes{40, 10}}, {"router", Bytes{20, 10}}}},
		{160, 180, false, []Value{{"wan", Bytes{60, 20}}, {"router", Bytes{20, 10}}}},
	}
	var d struct {
		Meters     map[string]trafficMeter
		Difference trafficBucket
		History    []trafficBucket
	}
	if err := r.Read(context.Background(), "traffic.diagnostics", map[string]int64{"from": 115, "to": 130}, &d); err != nil {
		t.Fatal(err)
	}
	// In [115,120), WAN upload is 5 B and router upload is 10-floor(10*15/20) = 3 B.
	if d.Meters["devices"] != (trafficMeter{Bytes{30, 15}, 15}) || d.Difference != (trafficBucket{115, 130, 5, 10, 2}) {
		t.Fatalf("partial: %+v", d)
	}
	if err := r.Read(context.Background(), "traffic.diagnostics", map[string]int64{"from": 100, "to": 180}, &d); err != nil {
		t.Fatal(err)
	}
	if d.Meters["devices"] != (trafficMeter{Bytes{170, 75}, 60}) || d.Meters["wan"] != (trafficMeter{Bytes{180, 60}, 60}) || d.Meters["router"] != (trafficMeter{Bytes{60, 30}, 60}) || d.Difference != (trafficBucket{100, 180, 20, 40, 10}) {
		t.Fatalf("coverage: %+v", d)
	}
	for _, p := range d.History {
		if p.From >= 120 && (p.Seconds != 0 || p.Down != 0 || p.Up != 0) {
			t.Fatalf("no common coverage: %+v", p)
		}
	}
}
