//go:build wrtflow_integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestQualitySamplerAlerts(t *testing.T) {
	r := newRuntime(func() *History { return newHistory(1) }, func() Status { return Status{} })
	openSettings(t.TempDir(), r)
	a := r.modules["alerts"]
	v, e := a.Validate([]byte(`{"rules":[{"id":"a","name":"wan","target":"wan","level":"critical","count":1,"enabled":true,"conditions":[{"metric":"quality.wanDown","threshold":1}]}]}`))
	if e != nil {
		t.Fatal(e)
	}
	a.Apply(r, v)
	for i, up := range []bool{true, false, false, true, true} {
		now := int64(1700000000 + i*5)
		r.now = func() time.Time { return time.Unix(now, 0) }
		sampler := Sampler{wanName: "wan", networks: map[string]Network{"wan": {Up: up, L3: "eth1"}}}
		o := Observation{}
		o.End = now
		o.Start = now - 5
		sampler.selectNetworks(&o, trafficConfig{})
		r.observe(Sample{Valid: true, Seconds: 5, Observation: o, Telemetry: o.Telemetry})
		if !up && !o.Telemetry.Partial {
			t.Fatal("expected partial WAN telemetry")
		}
		if !up && (r.Signals()["quality.wanDown"] != 1 || r.Signals()["alerts.active"] != 1) {
			t.Error(r.Signals())
		}
	}
	spans := r.modules["quality"].Snapshot().(qualityHistory).Spans
	if len(spans) != 3 || !spans[1].Down || spans[1].End-spans[1].Start != 10 {
		t.Fatal(spans)
	}
	if r.Signals()["alerts.active"] != 0 || r.Signals()["quality.redials"] != 1 {
		t.Error(r.Signals())
	}
}
func TestQualityGatewayRoutes(t *testing.T) {
	r := newRuntime(nil, nil)
	s := openSettings(t.TempDir(), r)
	save := func(target, proxy string) error {
		targetConfig := qualityTarget{ID: "a", Kind: "http", URL: target, Proxy: qualityEndpoint{proxy}}
		if target != "********" {
			targetConfig.Secret = target
		}
		raw, _ := json.Marshal(map[string]any{"module": "quality", "config": qualityConfig{Interval: 10, Fail: 1, Recover: 1, Timeout: 1, Targets: []qualityTarget{targetConfig}}})
		_, e := s.handle(true, raw)
		return e
	}
	for _, pair := range [][2]string{{"", "http://127.0.0.1:10"}, {"http://127.0.0.1:10", "http://127.0.0.1:20"}, {"http://127.0.0.1:20", ""}} {
		if e := save("http://127.0.0.1/private", pair[0]); e != nil {
			t.Fatal(e)
		}
		if save("********", pair[1]) == nil {
			t.Error("masked route accepted", pair)
		}
		if e := save("http://127.0.0.1/private", pair[1]); e != nil {
			t.Fatal(e)
		}
	}
}

func TestQualityProbeAlertOrder(t *testing.T) {
	app, _ := isolatedService(t)
	r := app.r
	a := r.modules["alerts"]
	config, err := a.Validate([]byte(`{"rules":[{"id":"drop","name":"loss","target":"wan","level":"warning","count":1,"enabled":true,"conditions":[{"metric":"quality.lossPct","threshold":90}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	a.Apply(r, config)
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	q := &qualityState{cfg: qualityConfig{Enabled: true, Interval: 10, Timeout: 2, Fail: 1, Targets: []qualityTarget{{ID: "a", Kind: "http", URL: srv.URL}}}}
	module := r.modules["quality"]
	module.Sample = q.sample
	r.modules["quality"] = module
	q.tick(context.Background(), r)
	app.server.publish(r, serviceFrame(r.now().Unix()-6), 5, true)
	points := map[string]string{}
	for _, point := range intPoints(r, intConfig{Metrics: []string{"quality", "alerts"}}) {
		points[point.name] = point.value
	}
	if points["loss_percent"] != "100" || points["active_alerts"] != "1" {
		t.Fatal(points)
	}
}

func TestQualityDelayedAlertExpiry(t *testing.T) {
	for _, tc := range []struct {
		metric string
		age    int64
	}{{"quality.redials", 1}, {"quality.wanDown", 1195}} {
		t.Run(tc.metric, func(t *testing.T) {
			app, _ := isolatedService(t)
			r := app.r
			now := t0 + 3600
			r.now = func() time.Time { return time.Unix(now, 0) }
			a := r.modules["alerts"]
			raw, _ := json.Marshal(alertConfig{Rules: []alertRule{{ID: "late", Name: "late", Target: "wan", Level: "critical", Count: 1, Enabled: true, Conditions: []alertCondition{{Metric: tc.metric, Threshold: 1}}}}})
			v, err := a.Validate(raw)
			if err != nil {
				t.Fatal(err)
			}
			a.Apply(r, v)
			snap, _ := json.Marshal(qualityHistory{Redials: []qualityRedial{{At: t0, Count: 1}}})
			if err := r.modules["quality"].Restore(snap); err != nil {
				t.Fatal(err)
			}
			frame := serviceFrame(now - tc.age - 5)
			frame.Telemetry.WANs[0].Up = false
			app.server.publish(r, frame, 5, true)
			signals := r.Signals()
			if n, ok := signals["alerts.active"]; !ok || n != 0 {
				t.Fatal(signals)
			}
			if n, ok := signals[tc.metric]; n != 0 || ok != (tc.age <= 300) {
				t.Fatal(signals)
			}
		})
	}
}

func TestQualityRedialAlertAcrossUnknown(t *testing.T) {
	r := newRuntime(nil, nil)
	a := r.modules["alerts"]
	rule, err := a.Validate([]byte(`{"rules":[{"id":"twice","name":"redials","target":"wan","level":"critical","count":2,"enabled":true,"conditions":[{"metric":"quality.redials","threshold":1}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	a.Apply(r, rule)
	now := int64(10000)
	r.now = func() time.Time { return time.Unix(now, 0) }
	for _, tc := range []struct {
		at              int64
		state           int
		redials, active float64
	}{
		{10000, 0, 0, 0},
		{10005, 1, 1, 0},
		{10010, -1, 1, 1},
		{13604, -1, 1, 1},
		{13605, -1, 0, 0},
	} {
		now = tc.at
		state := tc.state
		s := Sample{Valid: true, Telemetry: Telemetry{WANs: []WANState{{Name: "wan", Known: state >= 0, Up: state > 0}}}}
		s.End = now
		r.modules["quality"].Sample(r, s)
		a.Sample(r, s)
		sig := r.Signals()
		if _, known := sig["quality.wanDown"]; known != (state >= 0) {
			t.Errorf("wan at %d: %v", now, sig)
		}
		if n, ok := sig["quality.redials"]; !ok || n != tc.redials || sig["alerts.active"] != tc.active {
			t.Errorf("at %d: %v", now, sig)
		}
	}
}

func TestQualityOutletSelection(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after []string
		count         int64
	}{
		{"remove only online outlet", []string{"primary", "backup"}, []string{"backup"}, 0},
		{"replace all outlets", []string{"primary"}, []string{"backup"}, 0},
		{"retained outlet fails", []string{"primary", "backup"}, []string{"primary", "backup"}, 1},
		{"reorder and fail", []string{"primary", "backup"}, []string{"backup", "primary"}, 1},
		{"add offline outlet while primary fails", []string{"primary"}, []string{"primary", "backup"}, 1},
		{"remove offline outlet while primary fails", []string{"primary", "backup"}, []string{"primary"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _ := isolatedService(t)
			r := app.r
			s := Sampler{lanName: "lan", networks: map[string]Network{"lan": relayLAN(), "backup": {Up: false}}}
			for i := 0; i < 3; i++ {
				now := t0 + int64(i)*5
				r.now = func() time.Time { return time.Unix(now, 0) }
				names := tc.after
				if i == 0 {
					names = tc.before
				}
				s.networks["primary"] = Network{Up: i == 0, L3: "eth1"}
				o := Observation{Frame: Frame{Start: now - 5, End: now}, Entities: map[string]Entity{}}
				lans, wans := s.selectNetworks(&o, trafficConfig{WANs: names})
				s.interfaces(&o, lans, wans, map[string]Link{"eth1": {Index: "2", Up: i == 0, Role: "wan"}, "br-lan": {Index: "1", Up: true, Role: "lan"}})
				app.server.publish(r, o, 5, true)
				if !r.Latest().Valid {
					t.Fatal("invalid sample")
				}
			}
			var v struct {
				Days    []qualityDay
				Changes []qualityChange
			}
			if err := r.Read(context.Background(), "quality.summary", map[string]int64{"from": t0, "to": t0 + 10}, &v); err != nil {
				t.Fatal(err)
			}
			if len(v.Days) != 1 {
				t.Fatal(v)
			}
			d := v.Days[0]
			if d.Count != tc.count || d.Covered != 10 || d.Offline != 5 || d.Longest != 5 || r.Signals()["quality.wanDown"] != 1 || r.Signals()["quality.redials"] != 0 {
				t.Errorf("summary=%+v signals=%v", v, r.Signals())
			}
			if len(v.Changes) != int(tc.count) || tc.count == 1 && v.Changes[0] != (qualityChange{At: t0 + 5, Name: "primary", Kind: "wan.down"}) {
				t.Errorf("unexpected changes: %+v", v.Changes)
			}
		})
	}
}
