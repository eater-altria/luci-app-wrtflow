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
