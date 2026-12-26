//go:build wrtflow_integration

package main

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

// Exercise actual link admission, server publication, quality history and
// alert evaluation. Only the router inputs and the sample clock are fixtures.
func TestQualityVLANReconfirmation(t *testing.T) {
	for _, step := range []int64{1, 5, 15} {
		for _, dual := range []bool{false, true} {
			t.Run(fmt.Sprintf("%ds/dual=%t", step, dual), func(t *testing.T) {
				app, _ := isolatedService(t)
				r := app.r
				sys := r.modules["system"]
				settings, err := sys.Validate([]byte(fmt.Sprintf(`{"interval":%d}`, step)))
				if err != nil {
					t.Fatal(err)
				}
				sys.Apply(r, settings)
				alerts := r.modules["alerts"]
				rule, err := alerts.Validate([]byte(`{"rules":[{"id":"rapid","name":"redials","target":"wan","level":"critical","count":1,"enabled":true,"conditions":[{"metric":"quality.redials","threshold":2}]}]}`))
				if err != nil {
					t.Fatal(err)
				}
				alerts.Apply(r, rule)
				cfg := &trafficConfig{WANs: []string{"wan2"}, LANs: []string{"lan"}}
				if dual {
					cfg.WANs = append(cfg.WANs, "wan")
				}
				s := Sampler{prev: t0 - step, config: cfg, settings: &trafficSettings{}, networks: map[string]Network{"wan": {Up: true, L3: "eth2"}, "lan": relayLAN()}, software: true, nextNetwork: time.Now().Add(time.Minute)}
				s.settings.current.Store(cfg)
				s.meter.edge.run = func(string, string, ...string) ([]byte, error) { return nil, errors.New("fixture") }
				s.meter.inet.run = s.meter.edge.run
				now := t0 - step
				r.now = func() time.Time { return time.Unix(now, 0) }
				expectedAlerts := 0.0
				sample := func(logical bool, index string, uptime int64) {
					t.Helper()
					now += step
					s.nextNetwork = time.Now().Add(time.Minute)
					s.networks["wan2"] = Network{Up: logical, L3: "eth3.44", Uptime: uptime}
					s.readDevices = func([]Network, []Network) (map[string]Link, error) {
						links := map[string]Link{"eth2": {Up: true, Index: "2", Role: "wan"}, "br-lan": {Up: true, Index: "3", Role: "lan"}}
						if index != "" {
							links["eth3.44"] = Link{Up: true, Index: index, Role: "wan"}
						}
						return links, nil
					}
					o, e := s.observe(now)
					if e != nil {
						t.Fatal(e)
					}
					app.server.publish(r, o, float64(step), true)
					if !r.Latest().Valid {
						t.Fatal("invalid frame")
					}
					sig := r.Signals()
					if n, exists := sig["alerts.active"]; !exists || n != expectedAlerts {
						t.Fatal("unexpected rapid-redial alert state", sig)
					}
					down, known := sig["quality.wanDown"]
					if logical && index == "" {
						if o.Telemetry.WANs[0].Known || known != dual || down != 0 {
							t.Fatal("incorrect coverage while VLAN missing", o.Telemetry.WANs, sig)
						}
					} else if !known || (down == 1) != (!dual && !logical) {
						t.Fatal("incorrect confirmed status", sig)
					}
				}
				sample(true, "44", 100)
				for delay := int64(0); delay < 27; delay += step {
					sample(true, "", 100)
				}
				sample(false, "", 0)
				downAt := now
				sample(false, "", 0)
				sample(true, "", 0)
				sample(true, "55", 1)
				upAt := now
				sample(true, "55", step+1)
				h := r.modules["quality"].Snapshot().(qualityHistory)
				want := []qualityChange{{downAt, "wan2", "wan.down", "", ""}, {upAt, "wan2", "wan.up", "", ""}, {upAt, "wan2", "wan.redial", "", ""}}
				if !slices.Equal(h.Changes, want) || r.Signals()["quality.redials"] != 1 {
					t.Errorf("changes=%+v signals=%v", h.Changes, r.Signals())
				}
				var emitted []qualityChange
				for _, e := range r.Events() {
					switch e.Kind {
					case "wan.down", "wan.up", "wan.redial":
						emitted = append(emitted, qualityChange{e.At, e.Key, e.Kind, "", ""})
					}
				}
				if !slices.Equal(emitted, want) {
					t.Errorf("events=%+v want=%+v", emitted, want)
				}
				spans := []qualitySpan{{Start: t0, End: now}}
				if !dual {
					spans = []qualitySpan{{Start: t0, End: t0 + step}, {Start: downAt, End: downAt + 2*step, Down: true, Incident: true}, {Start: upAt, End: now}}
				}
				if !slices.Equal(h.Spans, spans) {
					t.Errorf("coverage=%+v want=%+v", h.Spans, spans)
				}
				// A second genuine outage must still satisfy the configured threshold.
				sample(false, "", 0)
				expectedAlerts = 1
				sample(true, "56", 1)
				if r.Signals()["quality.redials"] != 2 {
					t.Fatal(r.Signals())
				}
			})
		}
	}
}

func TestQualityUnknownTransitionBounds(t *testing.T) {
	for _, tc := range []struct {
		name           string
		startUp, endUp bool
		delay          int64
		want           int
	}{
		{"same state new uptime", true, true, 30, 0},
		{"within bound", false, true, 60, 1},
		{"no extension by unknown samples", false, true, 61, 0},
		{"long outage", true, false, 360, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRuntime(nil, nil)
			m := newQuality()
			observe := func(offset int64, known, up bool, uptime int64) {
				now := t0 + offset
				r.now = func() time.Time { return time.Unix(now, 0) }
				s := Sample{Valid: true, Telemetry: Telemetry{WANs: []WANState{{Name: "wan2", Known: known, Up: up, Uptime: uptime}}}}
				s.End = now
				m.Sample(r, s)
			}
			observe(0, true, tc.startUp, 100)
			for i := int64(1); i < tc.delay; i++ {
				observe(i, false, false, 0)
			}
			observe(tc.delay, true, tc.endUp, 1)
			h := m.Snapshot().(qualityHistory)
			if len(h.Redials) != tc.want || len(h.Changes) != 2*tc.want || len(h.Spans) != 1 || h.Spans[0].End != t0+1 {
				t.Fatal(h)
			}
		})
	}
}

func TestQualityTransitionBreaks(t *testing.T) {
	for _, reason := range []string{"missing sample", "different interface", "invalid sample", "clock rollback", "restart"} {
		t.Run(reason, func(t *testing.T) {
			m := newQuality()
			r := newRuntime(nil, nil)
			observe := func(at int64, name string, valid, known, up bool) {
				r.now = func() time.Time { return time.Unix(at, 0) }
				s := Sample{Valid: valid, Telemetry: Telemetry{WANs: []WANState{{Name: name, Known: known, Up: up}}}}
				s.End = at
				m.Sample(r, s)
			}
			observe(t0, "wan2", true, true, false)
			observe(t0+5, "wan2", true, false, false)
			at := t0 + 15
			switch reason {
			case "missing sample":
				at = t0 + 400
			case "different interface":
				observe(t0+10, "guest", true, false, false)
			case "invalid sample":
				observe(t0+10, "wan2", false, false, false)
			case "clock rollback":
				at = t0 - 5
			case "restart":
				m = newQuality()
			}
			observe(at, "wan2", true, true, true)
			if r.Signals()["quality.redials"] != 0 || len(r.Events()) != 0 {
				t.Fatal(r.Signals(), r.Events())
			}
		})
	}
}
