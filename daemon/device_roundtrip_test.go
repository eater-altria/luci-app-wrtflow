package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestDeviceRollbackRecovery(t *testing.T) {
	r, b, _ := deviceFixture()
	a := Value{deviceA, Bytes{5, 1}}
	for _, now := range []int64{100, 105, 50, 40, 45, 50} {
		b.sample(r, deviceTick(now, a))
	}
	d := b.records[deviceA]
	if b.prev != 50 || d.state != "online" || d.Last != 50 || d.Clock.Continuous != 5 || d.Clock.Online != 10 {
		t.Fatal(b.prev, d)
	}
	for i, e := range d.Clock.Timeline {
		if e.At > 50 || i > 0 && e.At < d.Clock.Timeline[i-1].At {
			t.Fatal(d.Clock)
		}
	}
	raw, _ := json.Marshal(b.snapshot())
	if b.restore(raw) != nil {
		t.Fatal("rollback state no longer restorable")
	}
}
func TestDeviceCalendarBoundary(t *testing.T) {
	for _, tc := range []struct{ zone, edge, period string }{
		{"America/Sao_Paulo", "2018-11-04T01:00:00-02:00", "today"},
		{"America/Havana", "2020-11-01T00:00:00-04:00", "month"},
		{"America/Sao_Paulo", "2018-11-01T00:00:00-03:00", "month"},
		{"America/Sao_Paulo", "2018-10-29T00:00:00-03:00", "week"},
	} {
		r, b, h := deviceFixture()
		at, _ := time.Parse(time.RFC3339, tc.edge)
		edge := at.Unix()
		now := edge + 3600
		if tc.zone == "America/Sao_Paulo" {
			now = time.Date(2018, 11, 4, 4, 0, 0, 0, time.UTC).Unix()
		}
		r.now = func() time.Time { return time.Unix(now, 0) }
		for _, s := range []Sample{deviceTick(edge-1800, Value{deviceA, Bytes{99, 0}}), deviceTick(edge+5, Value{deviceA, Bytes{1, 0}})} {
			h.tiers[2] = append(h.tiers[2], s.Frame)
			b.sample(r, s)
		}
		raw, _ := json.Marshal(map[string]any{"key": deviceA, "from": edge, "to": now, "zone": tc.zone})
		result, e := b.read(context.Background(), r, "detail", raw)
		if e != nil {
			t.Fatal(e)
		}
		if p := result.(map[string]any)["periods"].(map[string]*devicePeriod)[tc.period]; p.Down != 1 || p.Seconds != 5 {
			t.Errorf("%s %s %+v", tc.zone, tc.period, p)
		}
	}
}
func TestDeviceServiceEvidence(t *testing.T) {
	r, b, h := deviceFixture()
	const ip = "192.168.50.2"
	const key = "s:tcp:443:443:" + ip
	s := deviceTick(105, Value{deviceA, Bytes{1, 0}})
	s.Entities = map[string]Entity{deviceA: {IP: ip}}
	b.sample(r, s)
	h.tiers[2] = []Frame{{Start: 95, End: 100, Values: []Value{{key, Bytes{5, 0}}}}, {Start: 100, End: 105, Values: []Value{{"hairpin:" + key[2:], Bytes{5, 0}}}}}
	check := func(from, to int64, want int64) {
		raw, _ := json.Marshal(map[string]any{"key": deviceA, "from": from, "to": to, "zone": "UTC"})
		result, e := b.read(context.Background(), r, "detail", raw)
		if e != nil {
			t.Fatal(e)
		}
		if values, ok := result.(map[string]any)["serviceEvidence"].(map[string]int64); !ok || values[key] != want {
			t.Errorf("from=%d got=%v want=%d", from, values, want)
		}
	}
	check(95, 100, 0)
	check(100, 105, 105)
	s = deviceTick(110, Value{deviceB, Bytes{1, 0}})
	s.Entities = map[string]Entity{deviceB: {IP: ip}}
	b.sample(r, s)
	check(95, 110, 0)
}

func TestDeviceMergedClockRollback(t *testing.T) {
	for _, restart := range []bool{false, true} {
		r, b, _ := deviceFixture()
		a, c := Value{deviceA, Bytes{10, 0}}, Value{deviceB, Bytes{20, 0}}
		b.sample(r, deviceTick(1995, a, c))
		deviceGroupOp(t, b, r, "merge")
		s := deviceTick(2000, a, c)
		s.Entities = map[string]Entity{deviceB: {IP: "192.0.2.7"}}
		b.sample(r, s)
		before := b.views(2000, true)[0]
		restore := func() {
			t.Helper()
			raw, err := json.Marshal(b.snapshot())
			if err != nil {
				t.Fatal(err)
			}
			b = new(deviceBook)
			if err = b.restore(raw); err != nil {
				t.Fatal(err)
			}
		}
		if restart {
			restore()
			if v := b.views(1000, true)[0]; v.First != 0 || v.Last != 0 || v.Fresh || len(v.Addresses) != 0 {
				t.Errorf("prior to first sample: %+v", v)
			}
		}
		b.sample(r, deviceTick(1000))
		b.sample(r, deviceTick(1005, a))
		v := b.views(1005, true)[0]
		if v.First != 1005 || v.Last != 1005 || v.Revision != before.Revision || len(v.Members) != 2 || len(v.Addresses) != 0 || v.Online != 5 || v.Known != 5 || v.Continuous != 0 || r.Devices()[0].Last != 1005 {
			t.Errorf("restart=%v: %+v", restart, v)
		}
		for _, clock := range []deviceClock{v.deviceClock, b.records[deviceA].Clock, b.records[deviceB].Clock} {
			for _, e := range clock.Timeline {
				if e.At > 1005 {
					t.Errorf("future transition: %+v", e)
				}
			}
		}
		restore()
		deviceGroupOp(t, b, r, "split")
		b.sample(r, deviceTick(3000))
		if d := b.records[deviceB]; d.First != 0 || d.Last != 0 || d.state != "unknown" || d.Clock.Online != 5 || len(d.Addresses) != 0 {
			t.Errorf("unobserved member: %+v", d)
		}
		b.sample(r, deviceTick(3005, c))
		if d := b.records[deviceB]; d.First != 3005 || d.Last != 3005 {
			t.Error(d)
		}
	}
}

func TestDeviceUnknownDiscoveryAfterRollback(t *testing.T) {
	r, b, h := deviceFixture()
	a := Value{deviceA, Bytes{1, 0}}
	b.sample(r, deviceTick(2000, a))
	b.sample(r, deviceTick(1000))
	h.add(deviceTick(1005).Frame)
	if v := deviceSelected(t, r, b, 1000, 1005); v.Seconds != 0 || v.Rank != 0 || v.PeakAt != 0 {
		t.Fatal(v)
	}
	if b.restore([]byte(`{"d:02:00:00:00:00:02":{}}`)) == nil {
		t.Fatal("accepted empty legacy record")
	}
	b.sample(r, deviceTick(1005, a))
	b.sample(r, deviceTick(2000, a))
	b.sample(r, deviceTick(1500))
	if d := b.records[deviceA]; d.First != 1005 || d.Last != 0 {
		t.Fatal(d)
	}
	raw, _ := json.Marshal(b.snapshot())
	if err := b.restore(raw); err != nil {
		t.Fatal(err)
	}
	b.sample(r, deviceTick(1505, a))
	if d := b.records[deviceA]; d.First != 1005 || d.Last != 1505 {
		t.Fatal(d)
	}
}

func TestDeviceRollbackBeforeSample(t *testing.T) {
	for _, merged := range []bool{false, true} {
		r, b, _ := deviceFixture()
		a, c := Value{deviceA, Bytes{10, 0}}, Value{deviceB, Bytes{20, 0}}
		b.sample(r, deviceTick(1995, a, c))
		if merged {
			deviceGroupOp(t, b, r, "merge")
		}
		b.sample(r, deviceTick(2000, a, c))
		read := func(op, raw string) deviceView {
			t.Helper()
			data, err := b.read(context.Background(), r, op, json.RawMessage(raw))
			if err != nil {
				t.Fatal(err)
			}
			m := data.(map[string]any)
			if op == "detail" {
				return m["device"].(deviceView)
			}
			return m["devices"].([]deviceView)[0]
		}
		for _, at := range []int64{1999, 1000} {
			r.now = func() time.Time { return time.Unix(at, 0) }
			for _, v := range []deviceView{read("list", `{"limit":1}`), read("detail", `{"key":"`+deviceA+`","zone":"UTC","from":900,"to":1000}`)} {
				if v.State != "unknown" || v.Continuous != 0 || v.Online != 5 || v.Known != 5 || v.First > at || v.Last > at {
					t.Errorf("merged=%v at=%d %+v", merged, at, v)
				}
			}
		}
		r.now = func() time.Time { return time.Unix(2000, 0) }
		if v := read("list", "{}"); v.State != "online" || v.Continuous != 5 || b.prev != 2000 {
			t.Fatal("read mutated sampling state", v)
		}
	}
}
