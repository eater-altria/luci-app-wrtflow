package main

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestQualityCarrierEvidence(t *testing.T) {
	for _, tc := range []struct {
		name                string
		fresh               int64
		protocol            string
		direct, logicalDown bool
		want                int
	}{
		{"cached_continuation", 105, "pppoe", false, false, 0},
		{"long_carrier_loss", 170, "pppoe", false, false, 0},
		{"cached_reset", 3, "pppoe", false, false, 1},
		{"immediate_continuation", 102, "pppoe", true, false, 0},
		{"immediate_reset", 1, "pppoe", true, false, 1},
		{"missing_uptime", 0, "pppoe", false, false, 0},
		{"switch", 2, "dhcp", false, false, 0},
		{"logical_outage", 0, "pppoe", true, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule := alertTestRule()
			rule.Conditions[0].Metric = "quality.pppoeRedials"
			r, a, now := alertFixture(t, alertConfig{Rules: []alertRule{rule}})
			r.order = slices.DeleteFunc(r.order, func(k string) bool { return k != "quality" && k != "alerts" })
			s := Sampler{wanName: "wan", networks: map[string]Network{}}
			set := func(up bool, protocol string, age int64) {
				s.networks["wan"] = Network{Up: up, Protocol: protocol, L3: "eth1", Uptime: age}
			}
			step := func(carrier bool, all, ppp int) {
				t.Helper()
				*now++
				o := Observation{Entities: map[string]Entity{}}
				o.Start, o.End = *now-1, *now
				lans, wans := s.selectNetworks(&o, trafficConfig{})
				s.interfaces(&o, lans, wans, map[string]Link{"eth1": {Up: carrier, Index: "1", Role: "wan"}})
				r.observe(Sample{Observation: o, Telemetry: o.Telemetry, Valid: true, Seconds: 1})
				sig := r.Signals()
				active := min(ppp, 1)
				snap := a.Snapshot().(alertSnapshot)
				if sig["quality.redials"] != float64(all) || sig["quality.pppoeRedials"] != float64(ppp) || sig["alerts.active"] != float64(active) || snap.Active != active || len(snap.Alerts) != active {
					t.Fatalf("uptime=%d want interface=%d PPPoE=%d active=%d, got %v alerts=%d", o.Telemetry.WANs[0].Uptime, all, ppp, active, sig, len(snap.Alerts))
				}
			}
			set(true, "pppoe", 100)
			step(true, 0, 0)
			step(false, 0, 0)
			if tc.name == "long_carrier_loss" {
				for i := 0; i < 65; i++ {
					step(false, 0, 0)
				}
			}
			if tc.logicalDown {
				set(false, "", 0)
				step(false, 0, 0)
			}
			recovery := *now + 1
			if !tc.direct {
				for i := 0; i < 3; i++ {
					step(true, 1, 0)
				}
			}
			set(true, tc.protocol, tc.fresh)
			step(true, 1, tc.want)
			step(true, 1, tc.want)
			h := r.modules["quality"].Snapshot().(qualityHistory)
			if tc.want == 0 && (len(h.Changes) != 3 || h.Changes[2].RedialType != "other") {
				t.Fatal(h.Changes)
			}
			if len(h.Redials) != 1 || h.Redials[0].At != recovery || h.Redials[0].Count != 1 || h.Redials[0].PPPoE != tc.want || len(h.Changes) != 3 || h.Changes[2].Kind != "wan.redial" || (h.Changes[2].RedialType == "pppoe") != (tc.want == 1) {
				t.Fatal(h.Redials, h.Changes)
			}
			events := 0
			for _, e := range r.Events() {
				if e.Kind == "wan.redial" {
					events++
				}
			}
			if events != 1 {
				t.Fatal(events)
			}
			raw, err := json.Marshal(h)
			restored := new(qualityState)
			if err != nil || restored.restore(raw) != nil {
				t.Fatal("restore")
			}
			before, _ := restored.analysis(recovery + 3599)
			after, _ := restored.analysis(recovery + 3600)
			if before["pppoeRedials"] != float64(tc.want) || after["pppoeRedials"] != 0 || after["redials"] != 0 {
				t.Fatal(before, after)
			}
			if tc.protocol == "pppoe" {
				set(true, "pppoe", max(120, tc.fresh+15))
				step(true, 1, tc.want)
				set(true, "pppoe", 1)
				step(true, 2, tc.want+1)
			}
		})
	}
}

// Same-second recoveries share one hourly bucket but not session evidence.
func TestQualityCarrierConfirmationWindow(t *testing.T) {
	rule := alertTestRule()
	rule.Conditions[0].Metric = "quality.pppoeRedials"
	rule.Conditions[0].Threshold = 2
	r, a, now := alertFixture(t, alertConfig{Rules: []alertRule{rule}})
	r.order = slices.DeleteFunc(r.order, func(k string) bool { return k != "quality" && k != "alerts" })
	cfg := trafficConfig{WANs: []string{"wan", "backup"}}
	s := Sampler{networks: map[string]Network{}}
	step := func(up bool, first, second int64, want int) {
		t.Helper()
		*now++
		for i, name := range cfg.WANs {
			if age := []int64{first, second}[i]; age > 0 {
				s.networks[name] = Network{Up: true, L3: name, Protocol: "pppoe", Uptime: age}
			}
		}
		o := Observation{Entities: map[string]Entity{}}
		o.Start, o.End = *now-1, *now
		lans, wans := s.selectNetworks(&o, cfg)
		s.interfaces(&o, lans, wans, map[string]Link{"wan": {Index: "1", Up: up, Role: "wan"}, "backup": {Index: "2", Up: up, Role: "wan"}})
		r.observe(Sample{Observation: o, Telemetry: o.Telemetry, Valid: true, Seconds: 1})
		if r.Signals()["quality.pppoeRedials"] != float64(want) || len(a.Snapshot().(alertSnapshot).Alerts) != 0 {
			t.Fatal(r.Signals())
		}
	}
	step(true, 100, 200, 0)
	step(false, 0, 0, 0)
	step(true, 0, 0, 0)
	for i := 1; i < 60; i++ {
		step(true, 0, 0, 0)
	}
	step(true, 3, 0, 1)
	step(true, 4, 2, 1)
	h := r.modules["quality"].Snapshot().(qualityHistory)
	if len(h.Redials) != 1 || h.Redials[0].Count != 2 || h.Redials[0].PPPoE != 1 {
		t.Fatal(h.Redials)
	}
	var confirmed []string
	for _, e := range h.Changes {
		if e.RedialType == "pppoe" {
			confirmed = append(confirmed, e.Name)
		}
	}
	if !slices.Equal(confirmed, []string{"wan"}) {
		t.Fatal(h.Changes)
	}
}
