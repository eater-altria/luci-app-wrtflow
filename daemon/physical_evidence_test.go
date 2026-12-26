package main

import (
	"context"
	"testing"
)

func TestPhysicalIdleAfterDiscovery(t *testing.T) {
	r, b, h := deviceFixture()
	h.entities[deviceA] = Entity{Key: deviceA, Role: "device", Seen: 105}
	h.add(Frame{110, 115, true, nil})
	b.records[deviceA] = &deviceRecord{First: 105, Last: 105}
	b.publish(r)
	checkPhysicalWindow(t, r, b, 110, 115, Bytes{}, 5)
}

func TestPhysicalEvidenceSlices(t *testing.T) {
	for _, merged := range []bool{false, true} {
		r, b, h := deviceFixture()
		h.entities[deviceA] = Entity{Key: deviceA, Role: "device", First: 150, Seen: 155}
		b.records[deviceA] = &deviceRecord{First: 150, Last: 155}
		f := Frame{100, 160, true, []Value{{deviceA, Bytes{501, 101}}}}
		if merged {
			h.entities[deviceB] = Entity{Key: deviceB, Role: "device", First: 140, Seen: 155}
			b.records[deviceB] = &deviceRecord{First: 140, Last: 155, Parent: deviceA}
			f.Values = append(f.Values, Value{deviceB, Bytes{207, 47}})
		}
		h.tiers[2] = []Frame{f}
		b.publish(r)
		checkPhysicalWindow(t, r, b, 100, 140, Bytes{}, 0)
		if merged {
			alias, err := r.dashboard(context.Background(), Query{100, 150, deviceB})
			if err != nil || alias.Total != (Bytes{103, 23}) || alias.Covered != 10 {
				t.Fatal(alias, err)
			}
			checkPhysicalWindow(t, r, b, 100, 150, Bytes{103, 23}, 10)
			checkPhysicalWindow(t, r, b, 150, 160, Bytes{605, 125}, 10)
			checkPhysicalWindow(t, r, b, 100, 160, Bytes{708, 148}, 20)
		} else {
			checkPhysicalWindow(t, r, b, 100, 153, Bytes{150, 30}, 3)
			checkPhysicalWindow(t, r, b, 153, 160, Bytes{351, 71}, 7)
		}
		raw, err := h.query(Query{100, 120, deviceA}, Status{}, 2000)
		if err != nil || raw.Total != (Bytes{167, 33}) {
			t.Fatal("legacy", raw.Total, err)
		}
	}
}

func checkPhysicalWindow(t *testing.T, r *Runtime, b *deviceBook, from, to int64, want Bytes, seconds int64) {
	t.Helper()
	ctx := context.Background()
	q, err := r.dashboard(ctx, Query{from, to, deviceA})
	if err != nil || q.Covered != seconds || q.Total != want {
		t.Errorf("dashboard %d-%d: %v %d %v", from, to, q.Total, q.Covered, err)
	}
	var sum [3]int64
	for _, pt := range q.Series {
		for i := range sum {
			sum[i] += pt[i+2]
		}
	}
	if sum != [3]int64{int64(want.Down), int64(want.Up), seconds} {
		t.Errorf("series %v", sum)
	}
	p := analyticsFixture(t, r, analyticsArgs{analyticsRange: analyticsRange{from, to}, Zone: "UTC", BillDay: 1, Keys: []string{deviceA}})
	if seconds == 0 {
		if len(p.Devices) != 0 || len(p.Lines) != 1 {
			t.Error("early identity")
		}
	} else if len(p.Devices) != 1 || len(p.Lines) != 2 || p.Devices[0].Covered != seconds || p.Groups[0].Covered != seconds || p.Devices[0].sum != want || p.Groups[0].sum != want || p.Lines[1].Points[0] != [5]uint64{uint64(from), uint64(to), want.Down, want.Up, uint64(seconds)} {
		t.Errorf("analytics %d-%d devices %d lines %d", from, to, len(p.Devices), len(p.Lines))
	}
	d := deviceSelected(t, r, b, from, to)
	if seconds > 0 && len(p.Lines) == 2 && d.Peak != p.Lines[1].Peak.Total {
		t.Errorf("peak %v vs %v", d.Peak, p.Lines[1].Peak.Total)
	}
	if d.Bytes != want || d.Seconds != seconds {
		t.Errorf("detail %v %d", d.Bytes, d.Seconds)
	}
	e := alertEval{ctx: ctx, h: r.History(), devices: r.Devices(), meters: map[string]alertMeter{deviceA: alertMembers(deviceA, r.Devices())}, cache: map[alertSpan]alertBin{}}
	got := e.bin(deviceA, from, to)
	if got.b != want || got.seconds != seconds {
		t.Errorf("alerts %v", got)
	}
}

func TestPhysicalCounterLegacyAndFrameEnd(t *testing.T) {
	for _, first := range []int64{0, 160} {
		r, b, h := deviceFixture()
		h.entities[deviceA] = Entity{Key: deviceA, Role: "device", First: first, Seen: 160}
		h.tiers[2] = []Frame{{100, 160, true, []Value{{deviceA, Bytes{501, 101}}}}}
		b.records[deviceA] = &deviceRecord{First: 160, Last: 160}
		b.publish(r)
		checkPhysicalWindow(t, r, b, 100, 120, Bytes{167, 33}, 20)
	}
}

func TestPhysicalIdleRestart(t *testing.T) {
	a, c := isolatedService(t)
	s := t0 + 1180
	for i := int64(0); i < 4; i++ {
		o := serviceFrame(s + i*5)
		if i == 0 {
			o.Clients = false
		} else {
			o.Entities = nil
			o.Values = o.Values[1:]
		}
		a.server.publish(a.r, o, 5, true)
	}
	check := func(app *service) { checkF10(t, app, f10key, s+10, s+15, 5, 0, 1) }
	check(a)
	next := restartF10(t, a, c)
	check(next)
	next.r.modules["devices"].Run(context.Background(), next.r)
	check(next)
}

func TestPhysicalRollupRestart(t *testing.T) {
	st, h := tmpStore(t), newHistory(3000)
	for i := int64(0); i < 12; i++ {
		o := serviceFrame(t0 + i*5)
		if i != 10 {
			o.Entities = nil
			o.Values = o.Values[1:]
		}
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
		if loaded.entities[f10key].First != t0+50 {
			t.Fatal("physical evidence missing", age)
		}
		for _, key := range []string{f10key, "devices"} {
			q, err := r.dashboard(context.Background(), Query{t0, t0 + 20, key})
			if err != nil || q.Total != (Bytes{}) || len(q.Rows) != 0 || key == f10key && q.Covered != 0 {
				t.Fatal(age, key, q, err)
			}
		}
		p := analyticsFixture(t, r, analyticsArgs{analyticsRange: analyticsRange{t0, t0 + 20}, Zone: "UTC", BillDay: 1, Keys: []string{f10key}})
		if len(p.Devices) != 0 || len(p.Lines) != 1 {
			t.Fatal("early identity", age)
		}
		q, err := r.dashboard(context.Background(), Query{t0, t0 + 60, f10key})
		if err != nil || q.Total != (Bytes{500, 100}) || q.Covered != 10 {
			t.Fatal(age, q, err)
		}
	}
}
