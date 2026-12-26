package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func checkEvidencePoint(t *testing.T, r *Runtime, s *intService, group, name, want string, first bool) {
	t.Helper()
	c := intConfig{Metrics: []string{group}, MQTT: intBroker{ID: "box", Discovery: true}}
	public := intProm(intPoints(r, c))
	if want == "" && strings.Contains(public, "wrtflow_"+name) || want != "" && !strings.Contains(public, "wrtflow_"+name+" "+want+"\n") {
		t.Errorf("want %q, got %s", want, public)
	}
	points := intPointList(r, c, true)
	ok, topics := batchReview(s, c.MQTT, points, first, 0)
	config, state := intPaths(intTopicKey(c.MQTT.ID, intPoint{name: name}))
	_, published := topics[config]
	if !ok || published != first || first && topics[config] == "" {
		t.Fatal("MQTT discovery", ok, topics)
	}
	summary := topics["wrtflow/box/metrics"]
	if want == "" {
		if topics[state+"/availability"] != "offline" || strings.Contains(summary, name) {
			t.Errorf("unknown advertised: %s %s", topics[state+"/availability"], summary)
		}
	} else if topics[state+"/availability"] != "online" || topics[state] != want {
		t.Errorf("missing value %s", want)
	} else {
		var metrics []struct {
			Name  string
			Value json.Number
		}
		if err := json.Unmarshal([]byte(summary), &metrics); err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, m := range metrics {
			if m.Name == name && m.Value.String() == want {
				found++
			}
		}
		if found != 1 {
			t.Errorf("MQTT aggregate missing %s=%s: %s", name, want, summary)
		}
	}
}

func TestIntegrationClockEvidence(t *testing.T) {
	r := newRuntime(nil, nil)
	r.now = func() time.Time { return time.Unix(100, 0) }
	r.latest.Valid, r.latest.Clients = true, true
	s := &intService{}
	for i, tc := range []struct {
		end, at     int64
		state, want string
	}{
		{100, 100, "online", "1"}, {101, 100, "online", ""}, {100, 101, "online", ""}, {101, 101, "online", ""}, {100, 100, "offline", "0"}, {100, 100, "online", "1"}, {100, 100, "", ""},
	} {
		r.latest.End = tc.end
		var devices []DeviceInfo
		if tc.state != "" {
			devices = []DeviceInfo{{State: tc.state}}
		}
		r.setDevicesAt(devices, tc.at)
		t.Run(fmt.Sprint(i), func(t *testing.T) { checkEvidencePoint(t, r, s, "devices", "online_devices", tc.want, i == 0) })
	}
}

func TestIntegrationConnectionEvidence(t *testing.T) {
	const good = `{"download":9,"upload":3,"chains":["DIRECT"]}`
	ctx := context.Background()
	r := newRuntime(nil, nil)
	s := &intService{status: map[string]intAttempt{}}
	for i, tc := range []struct {
		body    string
		active  int
		unknown bool
	}{
		{"[" + good + "]", 1, false}, {"[null]", 0, true}, {"[null," + good + ",false,{}]", 1, true},
		{`[{"download":1}]`, 0, true}, {`[{"download":null,"upload":0}]`, 0, true},
		{`[{"download":1,"upload":0,"upload":2}]`, 0, true},
		// A nil collection is a known zero, unlike the invalid [null] record above.
		{"null", 0, false}, {"[]", 0, false}, {`[{"download":0,"upload":0}]`, 1, false}, {"[" + good + "]", 1, false},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/proxies" {
					io.WriteString(w, `{"proxies":{}}`)
					return
				}
				io.WriteString(w, `{"connections":`+tc.body+`}`)
			}))
			defer srv.Close()
			v := intInspect(ctx, intEndpoint{URL: srv.URL})
			if v == nil {
				t.Fatal("misclassified as outage")
			}
			s.report(ctx, r, nil, v)
			signals := r.Signals()
			value, known := signals["nikki.active"]
			if v.Active != tc.active || v.Unknown != tc.unknown || tc.unknown && (!v.Partial || v.Issue != "invalid") || known == tc.unknown || known && value != float64(tc.active) || signals["nikki.down"] != 0 {
				t.Errorf("%+v %v", v, signals)
			}
			if strings.Contains(tc.body, good) && (len(v.Rows) == 0 || v.Rows[0].Down != 9 || v.Rows[0].Active != 1) {
				t.Error("valid row lost")
			}
			want := fmt.Sprint(tc.active)
			if tc.unknown {
				want = ""
			}
			checkEvidencePoint(t, r, s, "nikki", "nikki_connections", want, i == 0)
		})
	}
}

func TestIntegrationClockSummaryAndInflux(t *testing.T) {
	app, _ := isolatedService(t)
	r := app.r
	ctx := context.Background()
	end := t0 + 1200
	now := end
	r.now = func() time.Time { return time.Unix(now, 0) }
	for _, at := range []int64{end - 10, end - 5} {
		app.server.publish(r, serviceFrame(at), 5, true)
	}
	bodies := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		bodies <- string(b)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	s := &intService{status: map[string]intAttempt{}}
	cfg := intConfig{Prometheus: true, Metrics: []string{"devices", "alerts"}, Influx: intEndpoint{Enabled: true, URL: srv.URL}}
	r.SetSignals("alerts", map[string]float64{"active": 2})
	m := r.modules["integrations"]
	m.Apply(r, intConfig{Prometheus: true, Metrics: cfg.Metrics})
	for _, at := range []int64{end, end - 1, end} {
		now = at
		var summary struct{ Online *int }
		if err := r.Read(ctx, "system.summary", map[string]string{"zone": "UTC"}, &summary); err != nil {
			t.Fatal(err)
		}
		var prom string
		if err := r.Read(ctx, "integrations.metrics", nil, &prom); err != nil {
			t.Fatal(err)
		}
		s.sendMetrics(ctx, r, cfg)
		if !s.status["influx"].OK {
			t.Fatal("Influx delivery failed")
		}
		body := <-bodies
		if !strings.Contains(body, "active_alerts value=2") {
			t.Fatal(body)
		}
		if now < end {
			if summary.Online != nil || strings.Contains(prom, "online_devices") || strings.Contains(body, "online_devices") {
				t.Fatal("future evidence exported", summary, prom, body)
			}
		} else if summary.Online == nil || *summary.Online != 1 || !strings.Contains(prom, "online_devices 1") || !strings.Contains(body, "online_devices value=1") {
			t.Fatal("online count not restored", summary, prom, body)
		}
	}
}
