package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Only an explicit null at the connections field denotes an idle controller.
// It must not short-circuit validation of the rest of the response.
func TestIntegrationIdleCollection(t *testing.T) {
	for _, tc := range []struct{ key, body, issue string }{
		{"connections", `{"connections":null}`, ""},
		{"connections", `{"downloadTotal":8,"connections":null,"uploadTotal":3}`, ""},
		{"connections", `{"connections":[]}`, ""},
		{"connections", `{}`, "invalid"},
		{"connections", `null`, "invalid"},
		{"connections", `{"connections":null,"connections":[]}`, "invalid"},
		{"connections", `{"connections":null} {}`, "invalid"},
		{"connections", `{"connections":null,"other":`, "invalid"},
		{"connections", `{"connections":"null"}`, "invalid"},
		{"connections", `{"connections":false}`, "invalid"},
		{"connections", `{"connections":0}`, "invalid"},
		{"connections", `{"connections":{}}`, "invalid"},
		{"proxies", `{"proxies":null}`, "invalid"},
	} {
		got := intCollection(strings.NewReader(tc.body), tc.key, 4096, func(string, json.RawMessage) { t.Fatal("unexpected record", tc.body) })
		if got != tc.issue {
			t.Errorf("%s: got %q want %q", tc.body, got, tc.issue)
		}
	}
}

func TestIntegrationIdleExports(t *testing.T) {
	ctx := context.Background()
	r := newRuntime(nil, nil)
	cfg := intConfig{Metrics: []string{"nikki"}, Prometheus: true}
	r.modules["integrations"].Apply(r, cfg)
	s := &intService{status: map[string]intAttempt{}}
	bodies := make(chan string, 1)
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		bodies <- string(b)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer sink.Close()
	cfg.Influx = intEndpoint{Enabled: true, URL: sink.URL}
	const one = `{"connections":[{"chains":["DIRECT"],"download":12,"upload":1}]}`
	for i, tc := range []struct{ name, body, want string }{
		{"busy", one, "1"},
		{"missing", `{"uploadTotal":9}`, ""},
		{"idleAfterMissing", `{"connections":null,"uploadTotal":9}`, "0"},
		{"badElement", `{"connections":[null]}`, ""},
		{"idleAfterBadElement", `{"connections":[]}`, "0"},
		{"badType", `{"connections":{}}`, ""},
		{"busyAgain", one, "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/proxies" {
					io.WriteString(w, `{"proxies":{}}`)
					return
				}
				io.WriteString(w, tc.body)
			}))
			defer controller.Close()
			v := intInspect(ctx, intEndpoint{URL: controller.URL})
			if v == nil {
				t.Fatal("reachable controller reported down")
			}
			s.report(ctx, r, nil, v)
			if tc.want == "" {
				if !v.Unknown || !v.Partial || v.Issue != "invalid" || v.Active != 0 || len(v.Rows) != 0 {
					t.Errorf("bad unknown view: %+v", v)
				}
			} else if v.Unknown || v.Partial || v.Issue != "" || tc.want == "0" && (v.Active != 0 || len(v.Rows) != 0) {
				t.Errorf("bad known view: %+v", v)
			}
			checkEvidencePoint(t, r, s, "nikki", "nikki_connections", tc.want, i == 0)
			var prom string
			if err := r.Read(ctx, "integrations.metrics", nil, &prom); err != nil {
				t.Fatal(err)
			}
			s.sendMetrics(ctx, r, cfg)
			if !s.status["influx"].OK {
				t.Fatal("Influx delivery failed")
			}
			influx := <-bodies
			if !strings.Contains(prom, "wrtflow_nikki_down 0\n") || !strings.Contains(influx, "metric=nikki_down value=0\n") {
				t.Fatal("reachability lost", prom, influx)
			}
			if tc.want == "" {
				if strings.Contains(prom+influx, "nikki_connections") {
					t.Error("stale count", prom, influx)
				}
			} else if !strings.Contains(prom, "wrtflow_nikki_connections "+tc.want+"\n") || !strings.Contains(influx, "metric=nikki_connections value="+tc.want+"\n") {
				t.Error("missing count", prom, influx)
			}
		})
	}
}
