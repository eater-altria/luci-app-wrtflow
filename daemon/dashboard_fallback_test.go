package main

import (
	"context"
	"fmt"
	"testing"
)

func TestDashboardSeenWithoutCatalog(t *testing.T) {
	a, c := isolatedService(t)
	const k = "d:02:00:00:00:00:01"
	start := t0 + 1185
	// Keep the entity in the archive with an earlier counter outside the
	// query window. No client counter is measured inside this interval.
	a.server.h.entities[k] = Entity{Key: k, Role: "device", Seen: start - 5}
	a.server.h.add(Frame{start - 10, start - 5, true, []Value{{k, Bytes{1, 0}}}})
	for i := int64(0); i < 3; i++ {
		o := serviceFrame(start + i*5)
		if i == 1 {
			o.Clients = false
		} else {
			o.Values = o.Values[1:]
			o.Entities = nil
		}
		a.server.publish(a.r, o, 5, true)
	}
	check := func(tag string, a *service, liveSeconds float64) {
		v, e := a.r.dashboard(context.Background(), Query{start, start + 15, k})
		t.Log(tag, "catalog", len(a.r.Devices()), "seen", a.r.History().entities[k].Seen, "cov", v.Covered, "points", v.Series, "current", v.CurrentSeconds, e)
		if e != nil || v.Covered != 5 || v.Series[0][4] != 0 || v.CurrentSeconds != liveSeconds {
			t.Errorf("seen-only covered=%d want 5", v.Covered)
		}
		if e == nil {
			p := analyticsFixture(t, a.r, analyticsArgs{analyticsRange: analyticsRange{start, start + 15}, Zone: "UTC", BillDay: 1, Keys: []string{k}})
			if len(p.Devices) > 0 && p.Devices[0].Covered != v.Covered {
				t.Fatal("analytics coverage mismatch")
			}
			if len(p.Devices) > 0 {
				t.Log("analytics", p.Devices[0].Covered, p.Lines[1].Points)
			}
		}
	}
	check("first", a, 5)
	a.disk.perform(diskJob{op: "save", config: a.disk.options.Load()})
	b, err := newService(context.Background(), c, a.r.now)
	if err != nil {
		t.Fatal(err)
	}
	b.startHistory()
	check("restart", b, 0)
}
func TestDashboardCatalogOverflow(t *testing.T) {
	a, c := isolatedService(t)
	start := t0 + 1185
	blank := func(x int64) Observation {
		return Observation{Frame: Frame{x, x + 5, true, []Value{{"wan", Bytes{100, 0}}}}}
	}
	a.server.publish(a.r, blank(start), 5, true)
	o := blank(start + 5)
	o.Entities = map[string]Entity{}
	var last string
	for i := 0; i < 513; i++ {
		k := fmt.Sprintf("d:02:00:00:00:%02x:%02x", i/256, i%256)
		o.Entities[k] = Entity{Key: k, Role: "device", Seen: start + 10, Present: true}
		o.Values = append(o.Values, Value{k, Bytes{10, 0}})
		last = k
	}
	a.server.publish(a.r, o, 5, true)
	a.server.publish(a.r, blank(start+10), 5, true)
	check := func(stage string, a *service, liveSeconds float64) {
		known := map[string]bool{}
		for _, v := range a.r.Devices() {
			known[v.Key] = true
		}
		for k := range o.Entities {
			if !known[k] {
				last = k
				break
			}
		}
		q, e := a.r.dashboard(context.Background(), Query{start, start + 15, last})
		p := analyticsFixture(t, a.r, analyticsArgs{analyticsRange: analyticsRange{start, start + 15}, BillDay: 1, Zone: "UTC", Keys: []string{last}})
		before, err := a.r.dashboard(context.Background(), Query{start, start + 5, "devices"})
		if err != nil || len(p.Lines) != 2 || len(p.Lines[1].Points) != 3 || p.Lines[1].Points[0][4] != 0 {
			t.Fatal(err, p.Lines)
		}
		if e != nil || q.Covered != 10 || len(before.Rows) > 0 || q.Total.Down != 10 || q.CurrentSeconds != liveSeconds {
			t.Errorf("%s covered=%d want 10; early rows=%d want 0", stage, q.Covered, len(before.Rows))
		}
		t.Log(stage, "known", len(known), "fallback", last, "main", q.Covered, q.Series, "analysis", p.Lines[1].Points, "early rows", len(before.Rows), "current", q.CurrentSeconds, e)
	}
	check("live", a, 5)
	a.disk.perform(diskJob{op: "save", config: a.disk.options.Load()})
	b, e := newService(context.Background(), c, a.r.now)
	if e != nil {
		t.Fatal(e)
	}
	b.startHistory()
	b.r.modules["devices"].Run(context.Background(), b.r)
	check("restart", b, 0)
}
