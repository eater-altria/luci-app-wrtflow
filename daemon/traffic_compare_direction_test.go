package main

import (
	"context"
	"maps"
	"testing"
	"time"
)

func b16IssueCount(d b16Diagnostics, code string) int {
	n := 0
	for _, issue := range d.Issues {
		if issue.Code == code {
			n++
		}
	}
	return n
}

func TestTrafficCompareBridgeDirection(t *testing.T) {
	f := newCarrierFixture()
	bridge := f.l["br-lan"]
	bridge.Lower = []string{"eth0.10"}
	f.l["br-lan"] = bridge
	carrier := f.l["eth0.10"]
	carrier.Role = "lan"
	f.l["eth0.10"] = carrier
	f.s.links = maps.Clone(f.l)
	for _, name := range []string{"eth0.10", "ppp0"} {
		l := f.l[name]
		l.RX, l.TX = 1000000, 1000
		f.l[name] = l
	}
	o := Observation{Frame: Frame{Start: t0, End: t0 + 5}, Entities: map[string]Entity{}}
	lans, wans := f.s.selectNetworks(&o, f.c)
	f.s.linksAt = time.Now().Add(-5 * time.Second)
	f.s.interfaces(&o, lans, wans, f.l)
	h := newHistory(7)
	if !h.record(o) {
		t.Fatal("missing frame")
	}
	r := newRuntime(h.snapshot, nil)
	r.now = func() time.Time { return time.Unix(t0+5, 0) }
	r.latest = Sample{Valid: true, Telemetry: o.Telemetry}
	r.latest.End = t0 + 5
	var d b16Diagnostics
	if err := r.Read(context.Background(), "traffic.diagnostics", map[string]int64{"from": t0, "to": t0 + 5}, &d); err != nil {
		t.Fatal(err)
	}
	if len(d.PPPoE) != 1 || d.PPPoE[0].Source != "unavailable" || d.PPPoE[0].Session != (trafficMeter{}) || d.PPPoE[0].Underlay != (trafficMeter{}) || d.gaps() != 0 || b16IssueCount(d, "pppoe_conflict") != 1 || b16IssueCount(d, "pppoe_direction") != 1 {
		t.Errorf("pairs=%+v issues=%+v", d.PPPoE, d.Issues)
	}
	for key, want := range map[string]Bytes{"i:ppp0": {1000000, 1000}, "i:eth0.10": {1000, 1000000}} {
		got := mustQuery(t, h, Query{t0, t0 + 5, key}, t0+5)
		if got.Total != want || got.Covered != 5 {
			t.Error(key, got.Total, got.Covered)
		}
	}
}

func TestTrafficCompareDirectionIsolation(t *testing.T) {
	h := newHistory(7)
	h.tiers[2] = []Frame{{100, 105, false, []Value{{"i:pppoe-wan", Bytes{0, 900000}}, {"i:eth0.35", Bytes{900000, 0}}, {"i:ppp1", Bytes{300000, 1}}, {"i:eth1", Bytes{0, 1}}}}}
	w := b16WAN()
	shared := w
	shared.Name = "other"
	good := w
	good.Name, good.Device, good.Carrier, good.CounterDevice = "independent", "ppp1", "eth1", "eth1"
	for _, key := range []string{"i:eth0.35", "i:pppoe-wan"} {
		h.entities[key] = Entity{Key: key, Role: "lan"}
		d := b16Read(t, h, []WANState{w, shared, good}, 101, 104)
		if len(d.PPPoE) != 3 || d.PPPoE[0].Source != "logical" || d.PPPoE[0].Session.Seconds != 0 || d.PPPoE[1].Underlay.Seconds != 0 || d.PPPoE[2].Session != (trafficMeter{Bytes{180000, 0}, 3}) || d.PPPoE[2].Underlay.Seconds != 3 || d.gaps() != 1 || b16IssueCount(d, "pppoe_direction") != 1 {
			t.Errorf("%s pairs=%+v issues=%+v", key, d.PPPoE, d.Issues)
		}
		delete(h.entities, key)
	}
}
