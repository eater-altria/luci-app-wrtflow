package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestIntegrationMetrics(t *testing.T) {
	r := newRuntime(nil, func() Status { return Status{DiskBytes: 99} })
	m := r.modules["integrations"]
	ctx := context.Background()
	for _, bad := range []string{`{"mqtt":{"password":null}}`, `{"prometheus":true,"prometheus":false}`, `{"webhook":{"Token":"secret"}}`, `{"metrics":[]}`, `{"metrics":["bad"]}`, `{"entities":["wan","wan"]}`, `{"entities":["i:a\""]}`, `{"nikki":{"enabled":true}}`, `{"mqtt":{"url":"mqtt://a:65536"}}`, `{"webhook":{"url":"https://u:p@test"}}`, `{"unexpected":true}`} {
		if _, e := m.Validate([]byte(bad)); e == nil {
			t.Fatal(bad)
		}
	}
	c, e := m.Validate([]byte("{}"))
	if e != nil {
		t.Fatal(e)
	}
	m.Apply(r, c)
	if _, e = m.Read(ctx, r, "metrics", []byte("{}")); e == nil || e.Error() != "disabled" {
		t.Fatal(e)
	}
	v := c.(intConfig)
	v.Prometheus = true
	v.Entities = []string{"wan", "i:eth0", "d:11:22:33:44:55:66"}
	m.Apply(r, v)
	r.SetSignals("quality", map[string]float64{"lossPct": 2, "bogus": 1})
	r.SetSignals("alerts", map[string]float64{"active": 4})
	r.SetDevices([]DeviceInfo{{State: "online"}})
	r.latest = Sample{Valid: true, Seconds: 2, Observation: Observation{Frame: Frame{Clients: true, Values: []Value{{"wan", Bytes{10, 4}}, {"i:eth0", Bytes{8, 4}}, {v.Entities[2], Bytes{8, 4}}, {"i:hidden", Bytes{1, 1}}}}}}
	a, e := m.Read(ctx, r, "metrics", []byte("{}"))
	if e != nil {
		t.Fatal(e)
	}
	out := a.(string)
	for _, s := range []string{`download_bytes_per_second{entity="wan"} 5`, "i:eth0", v.Entities[2], "loss_percent 2", "online_devices 1", "active_alerts 4", "storage_bytes 99"} {
		if !strings.Contains(out, s) {
			t.Fatal(s, out)
		}
	}
	if strings.Contains(out, "hidden") || strings.Contains(out, "bogus") || strings.Count(out, "# TYPE wrtflow_download_bytes_per_second ") != 1 {
		t.Fatal(out)
	}
}
func TestIntegrationController(t *testing.T) {
	if intRunning([]byte("{}")) != nil {
		t.Fatal("missing instance")
	}
	running := intRunning([]byte(`{"nikki":{"instances":{"nikki":{"running":false,"env":{"token":"private"}}}}}`))
	if running == nil || *running {
		t.Fatal("stopped instance")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer empty" && r.Header.Get("Authorization") != "Bearer private" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/connections":
			if r.Header.Get("Authorization") == "Bearer empty" {
				io.WriteString(w, `{"connections":null}`)
				return
			}
			io.WriteString(w, `{"connections":[{"chains":["DIRECT"],"download":9,"upload":3},{"chains":["A","G","G"],"download":2,"upload":7,"metadata":{"host":"private"}}]}`)
		case "/proxies":
			io.WriteString(w, `{"proxies":{"A":{"type":"Shadowsocks","history":[{"delay":50}]},"G":{"all":["A"]}}}`)
		case "/large":
			io.WriteString(w, strings.Repeat("x", 1<<20+1))
		case "/redirect":
			http.Redirect(w, r, "/connections", 302)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	h := intEndpoint{true, srv.URL, "private"}
	ctx := context.Background()
	if intRequest(ctx, h, "/large", nil, false, nil) || intRequest(ctx, h, "/redirect", nil, false, nil) {
		t.Fatal("unsafe HTTP")
	}
	empty := h
	empty.Token = "empty"
	if result := intInspect(ctx, empty); result == nil || result.Active != 0 {
		t.Fatal("empty controller")
	}
	v := intInspect(ctx, h)
	if v == nil || v.Active != 2 || v.Partial || len(v.Rows) != 5 {
		t.Fatalf("%+v", v)
	}
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), "private") || !strings.Contains(string(b), `"delay":50`) {
		t.Fatal("metadata")
	}
	for _, row := range v.Rows {
		if row.Active != 1 {
			t.Fatal("duplicate group")
		}
	}
}
func TestIntegrationHTTPOutputs(t *testing.T) {
	got := make(chan string, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- r.Header.Get("Authorization") + " " + string(b)
		w.WriteHeader(204)
	}))
	defer srv.Close()
	h := intEndpoint{true, srv.URL, "credential"}
	c := intConfig{Webhook: h, Influx: h, Metrics: []string{"alerts"}}
	r := newRuntime(nil, nil)
	r.SetSignals("alerts", map[string]float64{"active": 3})
	m := r.modules["integrations"]
	m.Apply(r, c)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { m.Run(ctx, r); close(done) }()
	m.Event(r, Event{Kind: "wan.down", Level: "warning", Message: "private"})
	var out string
	for range 3 {
		select {
		case x := <-got:
			out += x
		case <-ctx.Done():
			t.Fatal("output timeout")
		}
	}
	cancel()
	<-done
	if !strings.Contains(out, "Token credential wrtflow_event,kind=wan.down") || !strings.Contains(out, "active_alerts value=3") || !strings.Contains(out, "Bearer credential {") || strings.Contains(out, "private") {
		t.Fatal("unexpected event payload")
	}
}
func intFrame(c net.Conn) (byte, []byte) { return intFrameLimit(c, 4096) }
func intFrameLimit(c net.Conn, limit int) (byte, []byte) {
	var h [1]byte
	if _, err := io.ReadFull(c, h[:]); err != nil {
		return 0, nil
	}
	n := 0
	for i := 0; i < 4; i++ {
		var b [1]byte
		if _, err := io.ReadFull(c, b[:]); err != nil {
			return 0, nil
		}
		n += int(b[0]&127) << (7 * i)
		if b[0] < 128 {
			break
		}
	}
	if n > limit {
		return 0, nil
	}
	p := make([]byte, n)
	if _, e := io.ReadFull(c, p); e != nil {
		return 0, nil
	}
	return h[0], p
}
func TestIntegrationMQTT(t *testing.T) {
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	result := make(chan map[string]string, 1)
	go func() {
		c, e := l.Accept()
		if e != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(3 * time.Second))
		h, p := intFrame(c)
		if h != 16 || !strings.Contains(string(p), "offline") || p[7] != 0xee {
			return
		}
		c.Write([]byte{32, 2, 0, 0})
		seen := map[string]string{}
		for {
			h, p = intFrame(c)
			if h == 0 {
				break
			}
			if h != 0x33 || len(p) < 4 {
				return
			}
			n := int(binary.BigEndian.Uint16(p)) + 2
			if n+2 > len(p) {
				return
			}
			topic := string(p[2:n])
			seen[topic] += "|" + string(p[n+2:])
			c.Write([]byte{64, 2, p[n], p[n+1]})
		}
		result <- seen
	}()
	c := intBroker{true, "mqtt://" + l.Addr().String(), "alice", "credential", "router", true, false}
	m := intConnect(context.Background(), c)
	if m == nil {
		t.Fatal("connect")
	}
	defer m.Close()
	s := &intService{}
	points := []intPoint{{"loss_percent", "", "3", "%", false}, {"wan_down", "", "1", "bool", true}}
	if !s.batch(m, c, points, true) {
		t.Fatal("publish")
	}
	snapshot, _ := json.Marshal(s.snapshot())
	if strings.Contains(string(snapshot), "credential") || s.restore(snapshot) != nil || s.restore([]byte(`{"topics":["#"]}`)) == nil {
		t.Fatal("snapshot")
	}
	if !s.batch(m, c, points[:1], false) {
		t.Fatal("update")
	}
	c.Discovery = false
	if !s.batch(m, c, points[:1], true) || s.pending != 0 {
		t.Fatal("cleanup")
	}
	m.Close()
	select {
	case data := <-result:
		if !strings.Contains(data["wrtflow/router/metrics"], "loss_percent") {
			t.Fatal("missing named metrics")
		}
		if data["wrtflow/router/availability"] != "|online|online|online" {
			t.Fatal("availability")
		}
		count := 0
		for k, v := range data {
			if strings.HasSuffix(k, "/config") {
				count++
				if !strings.Contains(v, "unique_id") || !strings.HasSuffix(v, "|") {
					t.Fatal("retained cleanup")
				}
			}
		}
		if count != 2 {
			t.Fatal(count)
		}
	case <-time.After(time.Second):
		t.Fatal("broker timeout")
	}
}
func TestIntegrationControllerTransitions(t *testing.T) {
	r := newRuntime(nil, nil)
	s := intService{status: map[string]intAttempt{}}
	ctx := context.Background()
	running := true
	s.report(ctx, r, &running, nil)
	s.report(ctx, r, nil, nil)
	if r.Signals()["nikki.down"] != 1 || len(r.Events()) != 1 {
		t.Fatal("down transition")
	}
	stopped := false
	s.report(ctx, r, &stopped, &intView{Active: 8})
	if r.Signals()["nikki.down"] != 0 || r.Signals()["nikki.active"] != 8 || len(r.Events()) != 2 || r.Events()[1].Kind != "nikki.up" {
		t.Fatal("external controller recovery")
	}
}
func TestIntegrationDisabledAndOverflow(t *testing.T) {
	r := newRuntime(nil, nil)
	m := r.modules["integrations"]
	for _, raw := range []string{`{}`, `{"webhook":{"enabled":true,"url":"http://127.0.0.1:1","token":"private"}}`} {
		c, e := m.Validate([]byte(raw))
		if e != nil {
			t.Fatal(e)
		}
		m.Apply(r, c)
		for range 35 {
			m.Event(r, Event{Kind: "wan.down"})
		}
		a, e := m.Read(context.Background(), r, "summary", []byte("{}"))
		if e != nil {
			t.Fatal(e)
		}
		expected := uint64(0)
		if raw != "{}" {
			expected = 3
		}
		if a.(map[string]any)["dropped"] != expected {
			t.Fatal("queue limit")
		}
		b, _ := json.Marshal([]any{a, m.Snapshot()})
		if strings.Contains(string(b), "private") {
			t.Fatal("secret")
		}
	}
}
