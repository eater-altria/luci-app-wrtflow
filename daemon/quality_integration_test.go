//go:build wrtflow_integration

package main

import (
	"encoding/json"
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
