package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func fixtureReview() (intConfig, *Runtime, []intPoint) {
	r := newRuntime(nil, func() Status { return Status{DiskBytes: 23, DiskLimit: 45} })
	c := intConfig{Metrics: intGroups, MQTT: intBroker{ID: "box", Discovery: true}}
	r.latest.Valid = true
	r.latest.Clients = true
	r.latest.Seconds = 5
	for i := 0; i < 32; i++ {
		k := fmt.Sprintf("d:aa:bb:cc:dd:ee:%02x", i)
		c.Entities = append(c.Entities, k)
		r.latest.Values = append(r.latest.Values, Value{k, Bytes{10, 20}})
	}
	r.SetDevices([]DeviceInfo{{Key: c.Entities[0], State: "online"}})
	r.SetSignals("quality", map[string]float64{"rtt": 1, "jitter": 1, "lossPct": 1, "wanDown": 1, "dnsDown": 1, "ipv6Down": 1, "redials": 1})
	r.SetSignals("system", map[string]float64{"storagePct": 1, "storeFailed": 1, "collectorFailed": 1})
	r.SetSignals("nikki", map[string]float64{"down": 0, "active": 1})
	r.SetSignals("alerts", map[string]float64{"active": 1})
	return c, r, intPoints(r, c)
}
func batchReview(s *intService, c intBroker, p []intPoint, first bool, delay time.Duration) (bool, map[string]string) {
	return intBatchProgress(s, c, p, first, delay, nil)
}
func intBatchProgress(s *intService, c intBroker, p []intPoint, first bool, delay time.Duration, progress map[string]bool) (bool, map[string]string) {
	a, b := net.Pipe()
	done := make(chan struct{})
	topics := map[string]string{}
	go func() {
		defer close(done)
		defer b.Close()
		for {
			h, v := intFrameLimit(b, 65536)
			if h == 0 && v == nil {
				return
			}
			if len(v) < 4 {
				return
			}
			n := int(binary.BigEndian.Uint16(v)) + 2
			topics[string(v[2:n])] = string(v[n+2:])
			time.Sleep(delay)
			if _, err := b.Write([]byte{64, 2, v[n], v[n+1]}); err != nil {
				return
			}
		}
	}()
	ok := s.batch(&intSession{Conn: a, confirmed: progress}, c, p, first)
	a.Close()
	<-done
	return ok, topics
}
func TestIntegrationReviewSlow(t *testing.T) {
	c, _, p := fixtureReview()
	s := &intService{}
	start := time.Now()
	ok, a := batchReview(s, c.MQTT, p, true, 35*time.Millisecond)
	if !ok || len(p) != 144 || a["wrtflow/box/availability"] != "online" {
		t.Fail()
	}
	t.Log("points", len(p), "published", len(a), "ok", ok, "elapsed", time.Since(start), "availability", a["wrtflow/box/availability"])
}
func TestIntegrationReviewCleanup(t *testing.T) {
	c, _, p := fixtureReview()
	s := &intService{}
	p = p[:1]
	_, a := batchReview(s, c.MQTT, p, true, 0)
	c.MQTT.Discovery = false
	_, b := batchReview(s, c.MQTT, p, true, 0)
	if s.pending != 0 || !strings.Contains(b["wrtflow/box/metrics"], p[0].key) {
		t.Fatal("plain MQTT stopped")
	}
	for k := range a {
		if strings.HasSuffix(k, "/config") {
			if v, ok := b[k]; !ok || v != "" {
				t.Fatal("discovery retained")
			}
		}
	}
	c.MQTT.Discovery = true
	if ok, _ := batchReview(s, c.MQTT, p, true, 0); !ok {
		t.Fatal("re-enable discovery")
	}
	_, d := batchReview(s, c.MQTT, nil, false, 0)
	for k := range a {
		if strings.HasSuffix(k, "/config") {
			if v, ok := d[k]; ok && v == "" {
				t.Error("deleted unknown sensor")
			}
		}
	}
	_, state := intPaths(s.topics[0])
	if d[state+"/availability"] != "offline" {
		t.Fatal("unknown entity still available")
	}
	c.MQTT.Cleanup = true
	x, y := net.Pipe()
	y.Close()
	if s.batch(&intSession{Conn: x}, c.MQTT, p, true) || len(s.topics) == 0 || s.pending == 0 {
		t.Fatal("failed cleanup discarded manifest")
	}
	x.Close()
	ok, removed := batchReview(s, c.MQTT, p, true, 0)
	if !ok || len(s.topics) > 0 || s.pending != 0 {
		t.Fatal("cleanup retry failed")
	}
	for k := range a {
		if value, ok := removed[k]; !ok || value != "" {
			t.Fatal("retained after cleanup", k)
		}
	}
}
func TestIntegrationReviewDevices(t *testing.T) {
	c, r, _ := fixtureReview()
	a, b := c.Entities[0], c.Entities[1]
	c.Entities = []string{a}
	r.SetDevices([]DeviceInfo{{Key: a, Members: []string{a, b}, State: "online"}})
	r.latest.Values = r.latest.Values[1:2]
	if len(intPoints(r, intConfig{Metrics: []string{"traffic"}, Entities: c.Entities})) != 4 {
		t.Error("missing merged traffic")
	}
	r.latest.Values = append(r.latest.Values, Value{a, Bytes{3, 4}}, Value{b, Bytes{10, 20}})
	r.SetDevices([]DeviceInfo{{Key: a, Members: []string{a, b, b}}, {Key: b, Members: []string{b}}})
	got := intPoints(r, intConfig{Metrics: []string{"traffic"}, Entities: []string{b, a}})
	if len(got) != 4 || got[0].key != a || got[0].value != "13" || got[2].value != "24" {
		t.Fatal("overlap", got)
	}
	r.SetDevices([]DeviceInfo{{Key: b, Members: []string{b}}, {Key: a, Members: []string{a, b}}})
	reverse := intPoints(r, intConfig{Metrics: []string{"traffic"}, Entities: []string{a, b}})
	if !slices.Equal(got, reverse) {
		t.Fatal("order-dependent merge")
	}
	r.latest.Clients = false
	if len(intPoints(r, intConfig{Metrics: []string{"traffic"}, Entities: []string{b}})) != 0 {
		t.Error("missing coverage")
	}

}
func TestIntegrationReviewNikki(t *testing.T) {
	for _, body := range []string{"[" + strings.Repeat(`{"download":1,"upload":1},`, 4096) + `{"download":1,"upload":1}]`, `[{"download":1,"upload":1,"chains":["DIRECT"]},{"chains":["A"]}]`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/connections" {
				io.WriteString(w, `{"connections":`+body+"}")
			} else {
				io.WriteString(w, `{"proxies":{}}`)
			}
		}))
		v := intInspect(context.Background(), intEndpoint{URL: srv.URL})
		srv.Close()
		r := newRuntime(nil, nil)
		s := intService{status: map[string]intAttempt{}}
		s.report(context.Background(), r, nil, v)
		if v == nil || !v.Partial || r.Signals()["nikki.down"] != 0 {
			t.Fail()
		}
		if len(body) > 1000 {
			if v == nil || v.Active != 4096 || v.Issue != "limit" || !v.Unknown {
				t.Fatal("capacity not reported")
			}
		} else if v == nil || len(v.Rows) == 0 || v.Rows[0].Down != 1 {
			t.Fatal("good row lost")
		}
	}
}
func TestIntegrationReviewQueue(t *testing.T) {
	r := newRuntime(nil, nil)
	m := r.modules["integrations"]
	cfg, _ := m.Validate([]byte(`{"webhook":{"enabled":true,"url":"https://example.invalid"}}`))
	m.Apply(r, cfg)
	for range 32 {
		m.Event(r, Event{Kind: "wan.up", Level: "info"})
	}
	m.Apply(r, cfg)
	other := cfg.(intConfig)
	other.Prometheus = true
	m.Apply(r, other)
	m.Event(r, Event{Kind: "wan.up", Level: "info"})
	v, _ := m.Read(context.Background(), r, "summary", json.RawMessage("{}"))
	if v.(map[string]any)["dropped"] != uint64(1) {
		t.Fail()
	}
	other.Webhook.Token = "replacement"
	m.Apply(r, other)
	v, _ = m.Read(context.Background(), r, "summary", json.RawMessage("{}"))
	if v.(map[string]any)["dropped"] != uint64(33) {
		t.Fatal("unreported queue replacement", v)
	}
}
func TestIntegrationEventIsolation(t *testing.T) {
	blocked := make(chan struct{})
	received := make(chan struct{}, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			<-blocked
		} else {
			received <- struct{}{}
		}
		w.WriteHeader(204)
	}))
	defer srv.Close()
	defer close(blocked)
	r := newRuntime(nil, nil)
	m := r.modules["integrations"]
	c := intConfig{Webhook: intEndpoint{true, srv.URL + "/slow", ""}, Influx: intEndpoint{true, srv.URL + "/fast", ""}}
	m.Apply(r, c)
	m.Event(r, Event{Kind: "wan.down", Level: "info"})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx, r) }()
	defer func() { cancel(); <-done }()
	for i := 0; i < 40; i++ {
		if i > 0 {
			m.Event(r, Event{Kind: "wan.down", Level: "info"})
		}
		select {
		case <-received:
		case <-time.After(time.Second):
			t.Fatal("healthy destination blocked")
		}
	}
	v, _ := m.Read(context.Background(), r, "summary", json.RawMessage("{}"))
	o := v.(map[string]any)["outputs"].(map[string]any)
	if o["webhook"].(map[string]any)["dropped"].(uint64) == 0 || o["influxEvents"].(map[string]any)["dropped"].(uint64) != 0 {
		t.Fatal(o)
	}
}
func TestIntegrationAckWindow(t *testing.T) {
	for _, bad := range []bool{false, true} {
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			var ids [][]byte
			for range 16 {
				_, v := intFrame(b)
				if len(v) < 4 {
					return
				}
				n := int(binary.BigEndian.Uint16(v)) + 2
				ids = append(ids, v[n:n+2])
			}
			if bad {
				ids[1] = ids[2]
			}
			for i := 15; i >= 0; i-- {
				if _, err := b.Write(append([]byte{64, 2}, ids[i]...)); err != nil {
					return
				}
			}
		}()
		m := intSession{Conn: a}
		if m.send(make([]intMessage, 16), time.Now().Add(time.Second)) == bad {
			t.Fatal("PUBACK validation", bad)
		}
		a.Close()
	}
	a, b := net.Pipe()
	defer b.Close()
	defer a.Close()
	m := intSession{Conn: a}
	if m.send([]intMessage{{"topic", "value"}}, time.Now().Add(25*time.Millisecond)) {
		t.Fatal("unacknowledged write")
	}
}
func TestIntegrationNikkiLimits(t *testing.T) {
	for _, tc := range []struct {
		key, body string
		limit     int
	}{
		{"proxies", `{"proxies":{` + strings.Repeat(`"p":{"type":"direct"},`, 512) + `"x":{}}}`, 512},
		{"connections", `{"connections":[{"name":"` + strings.Repeat("x", 1<<20) + `"}]}`, 0},
	} {
		reader := strings.NewReader(tc.body)
		count := 0
		issue := intCollection(reader, tc.key, 512, func(string, json.RawMessage) { count++ })
		if issue != "limit" || count != tc.limit || len(tc.body)-reader.Len() > 65536 {
			t.Fatal(issue, count, reader.Len())
		}
	}
	for _, n := range []int{16, 64} {
		count := 0
		if intArray([]byte("["+strings.Repeat("0,", n)+"0]"), n, func(d *json.Decoder) bool { count++; return d.Decode(new(int)) == nil }) || count != n {
			t.Fatal("array limit", n)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer srv.Close()
	if v := intInspect(context.Background(), intEndpoint{URL: srv.URL}); v == nil || v.Issue != "auth" || !v.Unknown {
		t.Fatal("auth classified as outage")
	}
}
func TestIntegrationMissingSignals(t *testing.T) {
	c, r, p := fixtureReview()
	s := &intService{}
	if ok, _ := batchReview(s, c.MQTT, p, true, 0); !ok {
		t.Fatal("setup")
	}
	r.latest.Valid = false
	r.SetSignals("quality", nil)
	ok, out := batchReview(s, c.MQTT, intPointList(r, c, true), false, 0)
	if !ok || s.pending != 144 {
		t.Fatal(s.pending)
	}
	for _, point := range p {
		config, state := intPaths(intTopicKey(c.MQTT.ID, point))
		if _, found := out[config]; found {
			t.Fatal("discovery churn")
		}
		if point.key != "" || point.name == "wan_down" {
			if out[state+"/availability"] != "offline" {
				t.Fatal("missing offline")
			}
		}
	}
}

func TestIntegrationCleanupProtocol(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	result := make(chan bool, 1)
	go func() {
		ok := false
		defer func() { result <- ok }()
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(2 * time.Second))
		h, p := intFrame(conn)
		if h != 16 || len(p) < 10 || p[7] != 2 {
			return
		} // No retained will after clearing the availability topic.
		conn.Write([]byte{32, 2, 0, 0})
		for range 5 {
			h, p = intFrame(conn)
			if h != 0x33 || len(p) < 4 {
				return
			}
			n := 2 + int(binary.BigEndian.Uint16(p))
			if len(p) != n+2 {
				return
			}
			if _, err = conn.Write([]byte{64, 2, p[n], p[n+1]}); err != nil {
				return
			}
		}
		h, _ = intFrame(conn)
		ok = h == 0
	}()
	r := newRuntime(nil, nil)
	m := r.modules["integrations"]
	cfg, err := m.Validate([]byte(fmt.Sprintf(`{"metrics":["alerts"],"mqtt":{"enabled":true,"cleanup":true,"url":"mqtt://%s"}}`, listener.Addr())))
	if err != nil {
		t.Fatal(err)
	}
	m.Apply(r, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx, r) }()
	defer func() { cancel(); <-done }()
	select {
	case ok := <-result:
		if !ok {
			t.Fatal("cleanup protocol")
		}
	case <-ctx.Done():
		t.Fatal("timeout")
	}
	v, _ := m.Read(ctx, r, "summary", json.RawMessage("{}"))
	if v.(map[string]any)["cleaned"] != true {
		t.Fatal(v)
	}
	ref := v.(map[string]any)["reviewRef"]
	if ref == "" || ref == nil {
		t.Fatal("missing review reference")
	}
	if _, err := m.Write(ctx, r, "confirmCleanup", []byte(`{"ref":"wrong","confirm":"verified"}`)); err == nil {
		t.Fatal("wrong reference")
	}
	raw, _ := json.Marshal(map[string]any{"ref": ref, "confirm": "verified"})
	if _, err := m.Write(ctx, r, "confirmCleanup", raw); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Write(ctx, r, "confirmCleanup", raw); err == nil {
		t.Fatal("replayed review")
	}
	v, _ = m.Read(ctx, r, "summary", json.RawMessage("{}"))
	if v.(map[string]any)["cleanupPartial"] != false || v.(map[string]any)["reviewRef"] != "" {
		t.Fatal(v)
	}
}

func TestIntegrationDiscoveryResume(t *testing.T) {
	c, _, points := fixtureReview()
	s := &intService{}
	a, b := net.Pipe()
	progress := map[string]bool{}
	go func() {
		defer b.Close()
		for range 16 {
			_, p := intFrame(b)
			if len(p) < 4 {
				return
			}
			n := 2 + int(binary.BigEndian.Uint16(p))
			if _, err := b.Write([]byte{64, 2, p[n], p[n+1]}); err != nil {
				return
			}
		}
	}()
	if s.batch(&intSession{Conn: a, confirmed: progress}, c.MQTT, points[:8], true) || len(progress) == 0 {
		t.Fatal("lost progress")
	}
	a.Close()
	x, y := net.Pipe()
	seen := make(chan map[string]bool, 1)
	go func() {
		defer y.Close()
		topics := map[string]bool{}
		defer func() { seen <- topics }()
		for {
			_, p := intFrame(y)
			if len(p) < 4 {
				return
			}
			n := 2 + int(binary.BigEndian.Uint16(p))
			topics[string(p[2:n])] = true
			if _, err := y.Write([]byte{64, 2, p[n], p[n+1]}); err != nil {
				return
			}
		}
	}()
	config, _ := intPaths(intTopicKey(c.MQTT.ID, points[0]))
	if !progress[config] {
		t.Fatal("missing acknowledged config")
	}
	ok := s.batch(&intSession{Conn: x, confirmed: progress}, c.MQTT, points[:8], true)
	x.Close()
	topics := <-seen
	if !ok || topics[config] || !topics["wrtflow/box/availability"] {
		t.Fatal("resume", topics)
	}
}
func BenchmarkIntegrationOversizedRecord(b *testing.B) {
	body := `{"connections":[{"name":"` + strings.Repeat("x", 1<<20) + `"}]}`
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if intCollection(strings.NewReader(body), "connections", 4096, func(string, json.RawMessage) { b.Fatal("unbounded") }) != "limit" {
			b.Fatal("limit")
		}
	}
}
