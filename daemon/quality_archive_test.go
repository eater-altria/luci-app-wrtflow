package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestQualityRuntimeWindow(t *testing.T) {
	r := newRuntime(nil, nil)
	now := int64(10000)
	r.now = func() time.Time { return time.Unix(now, 0) }
	m := newQuality()
	if err := m.Restore([]byte(`{"redials":[{"at":6400,"count":1}]}`)); err != nil {
		t.Fatal(err)
	}
	s := Sample{Valid: true, Telemetry: Telemetry{WANs: []WANState{{Name: "wan", Known: true}}}}
	s.End = now - 1
	m.Sample(r, s)
	if n, ok := r.Signals()["quality.redials"]; !ok || n != 0 {
		t.Error(r.Signals())
	}
	now += 302
	s.End++
	m.Sample(r, s)
	if _, ok := r.Signals()["quality.wanDown"]; ok {
		t.Error(r.Signals())
	}
}
func TestQualityFutureBaseline(t *testing.T) {
	r := newRuntime(nil, nil)
	m := newQuality()
	if err := m.Restore([]byte(`{"changes":[{"at":1500,"name":"wan","kind":"wan.ip","address":"192.0.2.1"}]}`)); err != nil {
		t.Fatal(err)
	}
	s := Sample{Valid: true, Telemetry: Telemetry{WANs: []WANState{{Name: "wan", Known: true, Up: true, IPv4: "192.0.2.2"}}}}
	s.End = 1000
	m.Sample(r, s)
	if len(r.Events()) != 0 || len(m.Snapshot().(qualityHistory).Changes) != 1 {
		t.Error(r.Events())
	}
}
func TestQualityShortDownload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("x")) }))
	defer srv.Close()
	var c qualityConfig
	c.Speed.Download.URL = srv.URL
	s := qualitySpeed{}
	qualityTransfer(context.Background(), c, &s, false)
	if s.Down != nil || s.DownBytes != 1 {
		t.Error(s)
	}
}
func TestQualityArchive(t *testing.T) {
	var healthy atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !healthy.Load() {
			w.WriteHeader(503)
		}
	}))
	defer srv.Close()
	r := newRuntime(nil, nil)
	now := int64(10000)
	r.now = func() time.Time { return time.Unix(now, 0) }
	q := qualityState{cfg: qualityConfig{Enabled: true, Interval: 10, Timeout: 1, Fail: 1, Recover: 1, Targets: []qualityTarget{{Kind: "http", ID: "telemetry", URL: srv.URL + "/secret"}}}}
	q.tick(context.Background(), r)
	healthy.Store(true)
	for range 2 {
		now += 10
		q.tick(context.Background(), r)
	}
	raw, _ := json.Marshal(q.qualityHistory)
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "127.0.0.1") {
		t.Fatal("private endpoint")
	}
	m := newQuality()
	if e := m.Restore(raw); e != nil {
		t.Fatal(e)
	}
	v, e := m.Read(context.Background(), r, "summary", []byte(`{"from":10000,"to":10010}`))
	if e != nil {
		t.Fatal(e)
	}
	data, _ := json.Marshal(v)
	if !strings.Contains(string(data), `"state":"down"`) || strings.Contains(string(data), `"state":"up"`) {
		t.Fatal(string(data))
	}
}

func TestQualityArchiveMetrics(t *testing.T) {
	k := qualitySeries{"telemetry", "dns", "direct", 0}
	points := []qualityPoint{
		{qualitySeries: k, At: 1000, Micros: 10000, State: "up"},
		{qualitySeries: k, At: 1010, Micros: 14000, State: "up", Prior: "up"},
		{qualitySeries: k, At: 1020, Micros: -1, State: "down", Prior: "up", Evidence: 2},
		{qualitySeries: k, At: 1030, Micros: 20000, State: "up", Prior: "down"},
	}
	bins, events, old := qualityArchive(points, 1000, 10000)
	if old != 1000 || len(bins) != 1 || bins[0].Samples != 4 || *bins[0].Jitter != 4 || *bins[0].RTT != 44.0/3 || bins[0].LossPct != 25 || len(events) != 2 || events[0].Event != "down" || events[0].Issues[0] != "dns" || events[1].Event != "recovered" {
		t.Fatal(bins, events)
	}
	bins, events, _ = qualityArchive(points, 1020, 1030)
	if len(bins) != 1 || bins[0].RTT != nil || bins[0].Jitter != nil || bins[0].LossPct != 100 || len(events) != 1 {
		t.Fatal(bins, events)
	}
}
func TestQualityArchiveBudget(t *testing.T) {
	var h qualityHistory
	const base int64 = 250000000000
	for i := int64(0); i < 4096; i++ {
		h.Spans = append(h.Spans, qualitySpan{base + i, base + i + 1, false, false})
	}
	for i := int64(0); i < 3600; i++ {
		h.addRedial(base + i)
	}
	for i := int64(0); i < 512; i++ {
		h.Changes = append(h.Changes, qualityChange{base + i, strings.Repeat("w", 32), "wan.ip", "2001:db8:ffff:ffff:ffff:ffff:ffff:ffff", ""})
	}
	v := qualityFloat(100000.1111111111)
	for i := int64(0); i < 64; i++ {
		h.Speeds = append(h.Speeds, qualitySpeed{base + i, qualityLimit, qualityLimit, v, v, v, v, true})
	}
	for i := int64(0); i < qualityPointLimit; i++ {
		h.Points = append(h.Points, qualityPoint{qualitySeries{strings.Repeat("d", 24), "http", "direct", 0}, base + i, 8000000, "down", "down", 255, false, ""})
	}
	b, e := json.Marshal(h)
	t.Log("snapshot bytes", len(b))
	if e != nil || len(b) > 1<<20 || newQuality().Restore(b) != nil {
		t.Fatal(e, len(b))
	}
	for _, p := range []qualityPoint{{qualitySeries: qualitySeries{"x", "http", "secret", 0}, At: 1}, {qualitySeries: qualitySeries{"x", "dns", "direct", 0}, At: 1, Micros: -2}} {
		b, _ := json.Marshal(qualityHistory{Points: []qualityPoint{p}})
		if newQuality().Restore(b) == nil {
			t.Fatal("unsafe archive")
		}
	}
}

func TestQualityArchiveRetention(t *testing.T) {
	q := new(qualityState)
	for at := int64(1); at < 700; at++ {
		q.probes = nil
		for _, id := range []string{"a", "b", "c"} {
			q.probes = append(q.probes, qualityProbe{At: at, ID: id, Kind: "dns", Path: "direct", State: "down", window: []float64{-1}})
		}
		q.archiveRound(at, nil, []string{"dns:a,b,c"})
	}
	if len(q.Points) != 2046 || q.Points[0].ID != "a" || q.Points[0].Evidence != 2 || !validQualityPoints(q.Points) {
		t.Fatal(len(q.Points))
	}
	q.trimPoints(620)
	if q.Points[len(q.Points)-1].At != 620 {
		t.Fatal("future probe after clock rollback")
	}
}
