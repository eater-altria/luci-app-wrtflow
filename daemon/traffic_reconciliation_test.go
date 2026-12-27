package main

import (
	"context"
	"testing"
)

type diagnosticResult struct {
	CommonWAN      trafficMeter
	Difference     trafficBucket
	Reconciliation *trafficReconciliation
	History        []trafficBucket
	Meters         map[string]trafficMeter
}

func readReconciliation(t *testing.T, r *Runtime, from, to int64) diagnosticResult {
	t.Helper()
	var result diagnosticResult
	if err := r.Read(context.Background(), "traffic.diagnostics", map[string]int64{"from": from, "to": to}, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func measuredFrame(start, end int64, wan, client, router, reference, clientIP, local Bytes) Frame {
	return Frame{start, end, true, []Value{
		{deviceA, client}, {"recon:clients", clientIP}, {"recon:local", local}, {"recon:wan", reference},
		{"router", router}, {"wan", wan},
	}}
}

func TestReconciliationSameWindow(t *testing.T) {
	r, _, h := deviceFixture()
	old := Frame{100, 110, true, []Value{{deviceA, Bytes{1999, 100}}, {"router", Bytes{2000, 100}}, {"wan", Bytes{2000, 100}}}}
	// A single redirected UDP exchange. Then direct, redirected and router
	// traffic together, with a direct reply bypassing the logical interface.
	redirected := measuredFrame(110, 115, Bytes{540, 156}, Bytes{554, 156}, Bytes{540, 156}, Bytes{540, 156}, Bytes{540, 156}, Bytes{540, 156})
	mixed := measuredFrame(115, 120, Bytes{1080, 468}, Bytes{1108, 312}, Bytes{1080, 312}, Bytes{1620, 468}, Bytes{1080, 312}, Bytes{540, 156})
	h.tiers[0] = []Frame{old, redirected, mixed}
	d := readReconciliation(t, r, 100, 120)
	c := d.Reconciliation
	if d.Difference.Seconds != 20 || d.Difference.Down != -3661 || d.Difference.Up != -412 || c == nil || c.Seconds != 10 {
		t.Fatalf("original or extended coverage changed: %#v", d)
	}
	if c.RawWAN != (Bytes{1620, 624}) || c.RawDevices != (Bytes{1662, 468}) || c.Router != (Bytes{1620, 468}) || c.RawDifference != (signedTraffic{-1662, -312}) ||
		c.Reference != (Bytes{2160, 624}) || c.Clients != (Bytes{1620, 468}) || c.Local != (Bytes{1080, 312}) || c.Difference != (signedTraffic{}) {
		t.Fatalf("mismatched layers: %+v", c)
	}
	if len(c.History) != len(d.History) || c.History[0].Seconds != 0 || c.History[2].Seconds != 5 || c.History[3].Down != 0 {
		t.Fatal(c.History)
	}
	if before := readReconciliation(t, r, 100, 110); before.Reconciliation != nil || before.CommonWAN.Seconds != 10 {
		t.Fatal("retroactive result", before)
	}
}

func TestReconciliationMissingAndSigned(t *testing.T) {
	r, _, h := deviceFixture()
	f := measuredFrame(100, 111, Bytes{101, 77}, Bytes{105, 82}, Bytes{37, 78}, Bytes{127, 78}, Bytes{91, 82}, Bytes{0, 100})
	h.entities[deviceA] = Entity{Key: deviceA, First: 107, Role: "device"}
	for _, key := range []string{"recon:wan", "recon:clients", "recon:local", "router", "wan", "clients"} {
		partial := Frame{Start: 100, End: 111, Clients: key != "clients"}
		for _, v := range f.Values {
			if v.Key != key {
				partial.Values = append(partial.Values, v)
			}
		}
		h.tiers[0] = []Frame{partial}
		if got := readReconciliation(t, r, 100, 111); got.Reconciliation != nil {
			t.Error("missing", key, got)
		}
	}
	h.tiers[0] = []Frame{f}
	full := readReconciliation(t, r, 100, 111)
	c := full.Reconciliation
	if c == nil || c.Difference != (signedTraffic{-1, 18}) || c.RawDifference != (signedTraffic{-41, -83}) {
		t.Fatalf("residual must stay signed even when local exceeds edges: %+v", c)
	}
	var sums signedTraffic
	for i, b := range c.History {
		got := readReconciliation(t, r, b.From, b.To)
		part := got.Reconciliation
		if part == nil || part.Seconds != b.Seconds || b.Seconds != b.To-b.From || part.Difference != (signedTraffic{b.Down, b.Up}) || part.RawDifference != (signedTraffic{full.History[i].Down, full.History[i].Up}) ||
			part.RawDevices != got.Meters["devices"].Bytes || part.RawWAN != got.CommonWAN.Bytes {
			t.Fatal("clipped", b, part)
		}
		sums.Down += b.Down
		sums.Up += b.Up
	}
	if sums != c.Difference {
		t.Fatal(sums)
	}
	h.tiers[0] = []Frame{measuredFrame(111, 116, Bytes{}, Bytes{}, Bytes{}, Bytes{}, Bytes{}, Bytes{})}
	if c := readReconciliation(t, r, 111, 116).Reconciliation; c == nil || c.Seconds != 5 || c.Difference != (signedTraffic{}) {
		t.Fatal("lost measured zero", c)
	}
}

func TestReconciliationRollupAndRestart(t *testing.T) {
	h, st := newHistory(365), tmpStore(t)
	for start := t0; start < t0+60; start += 5 {
		f := measuredFrame(start, start+5, Bytes{540, 156}, Bytes{554, 156}, Bytes{540, 156}, Bytes{539, 157}, Bytes{540, 156}, Bytes{540, 156})
		if start == t0+10 || start == t0+15 {
			f.Values = append(f.Values[:1:1], f.Values[4:]...)
		}
		o := Observation{Frame: f, Entities: map[string]Entity{}}
		for _, v := range f.Values {
			role := "diagnostic"
			switch v.Key {
			case deviceA:
				role = "device"
			case "wan":
				continue
			case "router":
				role = "router"
			}
			o.Entities[v.Key] = Entity{Key: v.Key, Role: role, Seen: f.End}
		}
		if !h.record(o) {
			t.Fatal(start)
		}
	}
	checkedF01(t, st.save(h.checkpoint(), h.last(), false))
	verify := func(h *History) {
		t.Helper()
		r := newRuntime(h.snapshot, nil)
		d := readReconciliation(t, r, t0, t0+60)
		c := d.Reconciliation
		if d.Difference.Seconds != 60 || d.Difference.Down != -554*12 || d.Difference.Up != -156*12 || c == nil || c.Seconds != 50 || c.Difference != (signedTraffic{-10, 10}) || c.RawDifference != (signedTraffic{-5540, -1560}) || c.RawDevices != (Bytes{5540, 1560}) {
			t.Fatalf("coverage changed on rollup or reload: raw=%+v reconciliation=%+v", d.Difference, c)
		}
		if readReconciliation(t, r, t0+10, t0+20).Reconciliation != nil {
			t.Error("bridged missing interval")
		}
		if len(d.Meters) != 3 {
			t.Fatalf("diagnostic columns leaked into ordinary totals: %v", d.Meters)
		}
	}
	verify(h)
	now := t0 + 100*day
	h.age(now)
	verify(h)
	cold := newHistory(365)
	st = &Store{dir: st.dir, limit: st.limit}
	checkedF01(t, st.load(cold, now))
	verify(cold)
}
