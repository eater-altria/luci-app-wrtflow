package main

import (
	"context"
	"testing"
	"time"
)

func TestTrafficScheduledInterval(t *testing.T) {
	for _, tc := range []struct {
		previous, next, seconds int
		want                    bool
	}{
		{5, 1, 5, true}, {1, 15, 5, false}, {15, 1, 15, true}, {1, 5, 3, false},
	} {
		var c clockGuard
		start := time.Unix(t0, 0)
		c.check(start, tc.previous)
		now := start.Add(time.Duration(tc.seconds) * time.Second)
		if _, ok, stable, _ := c.check(now, tc.next); ok != tc.want || !stable {
			t.Errorf("%+v: valid=%t stable=%t", tc, ok, stable)
		}
		if _, ok, _, _ := c.check(now.Add(time.Duration(tc.next)*time.Second), tc.next); !ok {
			t.Error("next interval", tc)
		}
	}
}

func TestTrafficRoundedInterval(t *testing.T) {
	var c clockGuard
	start := time.Unix(t0, 999900000)
	c.check(start, 15)
	elapsed, ok, stable, _ := c.check(start.Add(15001*time.Millisecond), 1)
	if !ok || !stable || elapsed != 15.001 {
		t.Errorf("elapsed=%v valid=%t stable=%t", elapsed, ok, stable)
	}
	for _, tc := range []struct {
		wall     int64
		mono     float64
		interval int
	}{
		{16, 15.001, 10}, {17, 16.1, 15}, {16, 16.501, 15}, {16, 14.6, 15}, {16, 5, 15},
	} {
		var guard clockGuard
		if _, valid, _, _ := guard.elapsed(tc.wall, tc.mono, tc.interval); valid {
			t.Errorf("accepted %+v", tc)
		}
	}
	app, _ := isolatedService(t)
	o := Observation{Frame: Frame{Start: t0, End: t0 + 16, Clients: true, Values: []Value{{"wan", Bytes{15001, 0}}}}, Entities: map[string]Entity{}}
	app.server.publish(app.r, o, 15.001, true)
	sample := app.r.Latest()
	if !sample.Valid || sample.Seconds != 15.001 {
		t.Fatal(sample)
	}
	got := mustQuery(t, app.server.h, Query{t0, t0 + 16, "wan"}, t0+16)
	if got.Covered != 16 || got.Total.Down != 15001 || got.CurrentSeconds != 15.001 {
		t.Fatal(got)
	}
	if newHistory(7).add(o.Frame) {
		t.Fatal("admitted 16 seconds without monotonic evidence")
	}
}

func TestTrafficHotWidth(t *testing.T) {
	h := newHistory(7)
	r := newRuntime(h.snapshot, nil)
	r.now = func() time.Time { return time.Unix(t0+20, 0) }
	var s Sampler
	for i, rx := range []uint64{4294967286, 5, 15} {
		bits := 32
		if i == 0 {
			bits = 64
		}
		s.config = &trafficConfig{Counters: map[string]counterLimit{"a": {bits, 1000}}}
		s.linksAt = time.Now().Add(-5 * time.Second)
		end := t0 + int64(i)*5
		o := Observation{Frame: Frame{Start: end - 5, End: end, Clients: true}, Entities: map[string]Entity{}}
		s.interfaces(&o, nil, []Network{{L3: "a"}, {L3: "b"}}, map[string]Link{
			"a": {Index: "1", Up: true, Role: "wan", RX: rx},
			"b": {Index: "2", Up: true, Role: "wan", TX: uint64(i)},
		})
		if i == 0 {
			continue
		}
		if i == 1 && (!o.Telemetry.Partial || len(o.Telemetry.Issues) != 1 || o.Telemetry.Issues[0].Code != "counter_reset") {
			t.Errorf("width change: %+v", o)
		}
		o.dimension("router", "router", "router", "", Bytes{})
		if !h.record(o) {
			t.Fatal(i)
		}
	}
	for key, want := range map[string]trafficMeter{"wan": {Bytes{10, 1}, 5}, "i:a": {Bytes{10, 0}, 5}, "i:b": {Bytes{0, 2}, 10}} {
		got := mustQuery(t, h, Query{t0, t0 + 10, key}, t0+10)
		if got.Total != want.Bytes || got.Covered != want.Seconds {
			t.Errorf("%s %v/%d", key, got.Total, got.Covered)
		}
	}
	var report struct {
		CommonWAN  trafficMeter
		Difference trafficBucket
	}
	if err := r.Read(context.Background(), "traffic.diagnostics", map[string]int64{"from": t0, "to": t0 + 10}, &report); err != nil || report.CommonWAN != (trafficMeter{Bytes{10, 1}, 5}) || report.Difference.Seconds != 5 {
		t.Error(report, err)
	}
}

func TestTrafficRoundedDeviceSample(t *testing.T) {
	r, b, h := deviceFixture()
	v := Value{deviceA, Bytes{15001, 0}}
	b.sample(r, deviceTick(1984, v))
	s := deviceTick(2000, v)
	s.Start = 1984
	s.Seconds = 15.001
	b.sample(r, s)
	h.sampleDuration = s.Seconds
	if !h.add(s.Frame) {
		t.Fatal("rounded frame dropped")
	}
	r.latest = s
	p, _ := deviceDashboardDetail(t, r, b, 1984, 2000)
	if c := p["current"]; c == nil || c.RateSeconds != s.Seconds || c.Down != 15001 {
		t.Errorf("current=%+v", c)
	}
	if d := b.records[deviceA].Clock.Online; d != 16 {
		t.Errorf("online=%d", d)
	}
}
