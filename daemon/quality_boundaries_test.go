package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestQualityPartial(t *testing.T) {
	for _, name := range []string{"wan", strings.Repeat("a", 32)} {
		r := newRuntime(nil, nil)
		m := newQuality()
		s := Sample{Valid: true, Telemetry: Telemetry{Partial: true, WANs: []WANState{{Name: name, Known: true, IPv4: "192.168.1.10", IPv6: "fd00::1"}}}}
		for i, up := range []bool{true, false, false, true, true} {
			s.End = 100 + int64(i)*5
			r.now = func() time.Time { return time.Unix(s.End, 0) }

			s.Telemetry.WANs[0].Up = up
			m.Sample(r, s)
			if i == 0 && len(r.Events()) != 0 {
				t.Error("initial IP change", r.Events())
			}
			if !up && r.Signals()["quality.wanDown"] != 1 {
				t.Error(name, "missing down")
			}
		}
		h := m.Snapshot().(qualityHistory)
		if len(h.Spans) != 3 || !h.Spans[1].Down || h.Spans[1].End-h.Spans[1].Start != 10 {
			t.Error(h.Spans)
		}
		raw, _ := json.Marshal(h)
		if m.Restore(raw) != nil {
			t.Error("restore")
		}
		s.End += 5
		s.Telemetry.WANs[0].IPv4 = "192.168.1.11"
		m.Sample(r, s)
		events := r.Events()
		if len(events) == 0 || events[len(events)-1].Kind != "wan.ip" {
			t.Error("missing change")
		}
		s.End += 5
		s.Telemetry.WANs[0].Up = false
		s.Telemetry.WANs = append(s.Telemetry.WANs, WANState{Name: "wan2"})
		m.Sample(r, s)
		if _, ok := r.Signals()["quality.wanDown"]; ok {
			t.Error("unknown uplink")
		}
	}
}
func TestQualityRollback(t *testing.T) {
	r := newRuntime(nil, nil)
	q := &qualityState{}
	s := Sample{Valid: true, Telemetry: Telemetry{WANs: []WANState{{Name: "wan", Known: true}}}}
	for _, at := range []int64{9995, 10000, 5000, 5005} {
		s.End = at
		s.Telemetry.WANs[0].Up = at < 6000
		q.sample(r, s)
	}
	if q.at != 5005 || q.wan != "up" || len(q.Spans) != 1 || q.Spans[0].Start != 5000 {
		t.Error(q.at, q.wan, q.Spans)
	}
}
func TestQualityDSTBoundary(t *testing.T) {
	loc, e := time.LoadLocation("America/Sao_Paulo")
	if e != nil {
		t.Fatal(e)
	}
	start := time.Date(2018, 11, 3, 0, 0, 0, 0, loc).Unix()
	raw := fmt.Sprintf(`{"from":%d,"to":%d,"zone":"America/Sao_Paulo"}`, start, start+47*3600)
	d, e := newQuality().Read(context.Background(), newRuntime(nil, nil), "summary", []byte(raw))
	if e != nil || len(d.(map[string]any)["days"].([]qualityDay)) != 2 {
		t.Error(e)
	}
}
func TestQualityExtraDNS(t *testing.T) {
	b := make([]byte, 12)
	b[7] = 1
	b[11] = 1
	b = append(b, 1, 'a', 0, 0, 1, 0, 1, 192, 12, 0, 1, 0, 1, 0, 0, 0, 1, 0, 4, 127, 0, 0, 1)
	if qualityAnswers(b, 19, "a") {
		t.Error("missing additional record")
	}
	b = append(b, 0, 0, 41, 2, 0, 0, 0, 0, 0, 0, 0)
	if !qualityAnswers(b, 19, "a") {
		t.Error("OPT")
	}
}
func TestQualityConfigurationIsolation(t *testing.T) {
	started := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "HEAD" {
			started <- struct{}{}
			<-r.Context().Done()
			return
		}
		w.WriteHeader(404)
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := newRuntime(nil, nil)
	m := newQuality()
	c := qualityConfig{Enabled: true, Interval: 3600, Timeout: 2, Fail: 1, Recover: 1, Targets: []qualityTarget{{Kind: "http", ID: "a", URL: srv.URL}}}
	c.Speed.Enabled = true
	c.Speed.Download.URL = srv.URL
	c.Speed.Upload.URL = srv.URL
	m.Apply(r, c)
	go m.Run(ctx, r)
	wait := func(fn func() bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for !fn() {
			if time.Now().After(deadline) {
				t.Fatal("timeout")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	wait(func() bool { return r.Signals()["quality.lossPct"] == 100 })
	c.Speed.Minutes = 0
	c.Speed.Upload.URL += "/new"
	m.Apply(r, c)
	if r.Signals()["quality.lossPct"] != 100 {
		t.Error("speed change cleared probes")
	}
	if _, e := m.Write(ctx, r, "speed", []byte("{}")); e != nil {
		t.Fatal(e)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("HEAD")
	}
	raw, _ := json.Marshal(m.Snapshot())
	restored := &qualityState{}
	if restored.restore(raw) != nil || restored.lastSpeed == 0 {
		t.Error("missing cooldown")
	}
	c.Speed.Enabled = false
	m.Apply(r, c)
	wait(func() bool {
		d, _ := m.Read(ctx, r, "summary", []byte("{}"))
		return !d.(map[string]any)["running"].(bool)
	})
	if len(m.Snapshot().(qualityHistory).Speeds) != 0 {
		t.Error("cancelled result")
	}
	for _, e := range r.Events() {
		if e.Kind == "speed.complete" {
			t.Error("cancelled notification")
		}
	}
	c.Targets = []qualityTarget{{ID: "b", Kind: "http", URL: srv.URL}}
	m.Apply(r, c)
	wait(func() bool { return r.Signals()["quality.lossPct"] == 100 })
}

func TestQualityPathCheck(t *testing.T) {
	const target = "http://127.0.0.1/private"
	config := func(proxy, secret string) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{"targets": []qualityTarget{{ID: "a", Kind: "http", URL: target, Secret: secret, Proxy: qualityEndpoint{proxy}}}})
		return raw
	}
	const one = "http://127.0.0.1:10"
	const two = "http://127.0.0.1:20"
	for _, pair := range [][2]string{{"", one}, {one, two}, {one, ""}} {
		m := newQuality()
		old, e := m.Validate(config(pair[0], ""))
		if e != nil {
			t.Fatal(e)
		}
		m.Apply(newRuntime(nil, nil), old)
		if _, e := m.Validate(config(pair[0], "")); e != nil {
			t.Fatal("unchanged")
		}
		if _, e := m.Validate(config(pair[1], "")); e == nil {
			t.Fatal("retained")
		}
		v, e := m.Validate(config(pair[1], target))
		if e != nil {
			t.Fatal(e)
		}
		b, _ := json.Marshal(v)
		if strings.Contains(string(b), "secret") {
			t.Fatal("confirmation persisted")
		}
	}
}

func TestQualityProbeRollback(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	r := newRuntime(nil, nil)
	q := qualityState{cfg: qualityConfig{Enabled: true, Timeout: 1, Interval: 3600, Fail: 2, Targets: []qualityTarget{{ID: "a", Kind: "http", URL: srv.URL}}}}
	for _, at := range []int64{10000, 5000} {
		r.now = func() time.Time { return time.Unix(at, 0) }
		q.tick(context.Background(), r)
		if len(q.probes) != 1 || q.probes[0].At != at || q.probes[0].Samples != 1 {
			t.Fatal(q.probes)
		}
	}
}
func TestQualitySpeedCooldown(t *testing.T) {
	for _, raw := range []string{`{"speeds":[{"at":800}]}`, `{"lastSpeed":800}`} {
		q := qualityState{}
		if q.restore([]byte(raw)) != nil || q.startSpeed(context.Background(), newRuntime(nil, nil), 1099) {
			t.Error("cooldown bypass")
		}
	}
}
