package main

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestQualityProtocolSwitchAlerts(t *testing.T) {
	up := func(proto string, age int64) WANState {
		return WANState{Name: "wan", Known: true, Up: true, Protocol: proto, Uptime: age}
	}
	down := func(proto string) WANState { return WANState{Name: "wan", Known: true, Protocol: proto} }
	gap := WANState{Name: "wan"}
	p, d := up("pppoe", 100), up("dhcp", 100)
	for _, tc := range []struct {
		name   string
		before []WANState
		kind   string
	}{
		{"dhcp", []WANState{d}, "other"},
		{"pppoe", []WANState{p}, "pppoe"},
		{"unknown_online", []WANState{up("", 100)}, ""},
		{"dhcp_down", []WANState{d, down("")}, "other"},
		{"dhcp_switch_during_outage", []WANState{d, down("pppoe"), down("pppoe")}, "other"},
		{"pppoe_down", []WANState{p, down(""), down("")}, "pppoe"},
		{"pppoe_gap", []WANState{p, gap, down(""), gap}, "pppoe"},
		{"pppoe_initial_down", []WANState{down("pppoe"), down("")}, "pppoe"},
		{"pppoe_identified_while_down", []WANState{down(""), down("pppoe")}, "pppoe"},
		{"unknown_down", []WANState{down("")}, ""},
		{"outage_changed_protocol", []WANState{p, down("dhcp"), down("")}, "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule := alertTestRule()
			rule.Conditions[0].Metric = "quality.pppoeRedials"
			r, a, now := alertFixture(t, alertConfig{Rules: []alertRule{rule}})
			r.order = slices.DeleteFunc(r.order, func(k string) bool { return k != "quality" && k != "alerts" })
			sample := func(w WANState) {
				*now += 5
				s := Sample{Valid: true, Seconds: 5, Telemetry: Telemetry{WANs: []WANState{w}, Partial: !w.Known || !w.Up}}
				s.Start, s.End = *now-5, *now
				r.observe(s)
			}
			for _, w := range tc.before {
				sample(w)
			}
			sample(up("pppoe", 1))
			want := 0
			if tc.kind == "pppoe" {
				want = 1
			}
			check := func(all, count int, kind string) {
				t.Helper()
				sig := r.Signals()
				n, ok := sig["quality.pppoeRedials"]
				snap := a.Snapshot().(alertSnapshot)
				active := min(1, count)
				if !ok || n != float64(count) || sig["quality.redials"] != float64(all) || snap.Active != active || len(snap.Alerts) != active || sig["alerts.active"] != float64(active) {
					t.Fatalf("want redials=%d PPPoE=%d active=%d, got %v alerts=%d", all, count, active, sig, len(snap.Alerts))
				}
				h := r.modules["quality"].Snapshot().(qualityHistory)
				if len(h.Redials) != all || len(h.Changes) == 0 || h.Changes[len(h.Changes)-1].Kind != "wan.redial" || h.Changes[len(h.Changes)-1].RedialType != kind {
					t.Fatal(h.Redials, h.Changes)
				}
				events := 0
				for _, e := range r.Events() {
					if e.Kind == "wan.redial" {
						events++
					}
				}
				if events != all {
					t.Fatal(events)
				}
			}
			check(1, want, tc.kind)
			// A new PPPoE baseline must immediately support a subsequent confirmed reset.
			sample(up("pppoe", 6))
			sample(up("pppoe", 1))
			check(2, want+1, "pppoe")
			sample(up("pppoe", 6))
			sample(up("dhcp", 1))
			check(3, want+1, "other")
			raw, err := json.Marshal(r.modules["quality"].Snapshot())
			restored := new(qualityState)
			if err != nil || restored.restore(raw) != nil {
				t.Fatal("restore failed")
			}
			m, _ := restored.analysis(*now)
			if m["redials"] != 3 || m["pppoeRedials"] != float64(want+1) {
				t.Fatal(m)
			}
		})
	}
}
