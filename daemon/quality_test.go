package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestQualityWAN(t *testing.T) {
	r := newRuntime(nil, nil)
	m := r.modules["quality"]
	for i, up := range []bool{true, false, false, true, true} {
		s := Sample{Valid: true, Telemetry: Telemetry{WANs: []WANState{{Name: "wan", Known: true, Up: up, IPv4: "192.0.2.1", IPv6: "2001:db8::1/64"}}}}
		s.End = 86380 + int64(i*10)
		r.now = func() time.Time { return time.Unix(s.End, 0) }

		m.Sample(r, s)
	}
	v, e := m.Read(context.Background(), r, "summary", []byte(`{"from":86380,"to":86420}`))
	if e != nil {
		t.Fatal(e)
	}
	days := v.(map[string]any)["days"].([]qualityDay)
	if len(days) != 2 || days[0].Count != 1 || days[1].Count != 0 || days[1].Longest != 10 || *days[0].OnlinePct != 50 || r.Signals()["quality.redials"] != 1 {
		t.Fatal(days, r.Signals())
	}
	b, _ := json.Marshal(m.Snapshot())
	if !strings.Contains(string(b), "2001:db8::1") || m.Restore(b) != nil || m.Restore([]byte(`{"spans":[{"start":20,"end":10}]}`)) == nil {
		t.Fatal(string(b))
	}
	if _, e = m.Read(context.Background(), r, "summary", []byte(`{"zone":"../x"}`)); e == nil {
		t.Fatal("zone")
	}
}
func TestQualityValidation(t *testing.T) {
	for _, s := range []string{`{"enabled":true}`, `{"interval":9}`, `{"timeout":9}`, `{"foo":1}`, `{"targets":[{"id":"a","kind":"http","url":"https://user:secret@localhost"}]}`, `{"targets":[{"id":"a","kind":"tcp","url":"localhost:80"}]}`, `{"speed":{"enabled":true}}`, `{"speed":{"minutes":59}}`} {
		if _, e := qualityValidate([]byte(s)); e == nil {
			t.Fatal(s)
		}
	}
	c, e := qualityValidate([]byte("{}"))
	if e != nil || c.(qualityConfig).Enabled || c.(qualityConfig).Speed.Enabled {
		t.Fatal("defaults")
	}
}
func TestQualityThreshold(t *testing.T) {
	p := qualityProbe{ID: "v6", At: 100, Kind: "dns", IPv6: true, Path: "direct"}
	c := qualityConfig{Fail: 2, Recover: 2, Interval: 10}
	for i, v := range []float64{10, 20, -1, -1, 20, 90} {
		p.record(c, v)
		if p.State != []string{"", "up", "up", "down", "down", "up"}[i] {
			t.Fatal(i, p)
		}
		if i == 3 {
			q := qualityState{cfg: c, probes: []qualityProbe{p}}
			m, _ := q.analysis(100)
			if m["ipv6Down"] != 1 || m["dnsDown"] != 1 {
				t.Fatal(m)
			}
		}
	}
	if *p.Jitter != 40 || *p.RTT != 35 || p.LossPct < 33 {
		t.Fatal(p)
	}
}
func TestQualityLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/bad", 302)
		case "/bad":
			t.Error("redirect followed")
		case "/large":
			w.Write(make([]byte, 65537))
		case "/speed":
			if r.Method == "POST" {
				n, e := io.Copy(io.Discard, r.Body)
				if e != nil || n != qualityLimit {
					t.Error(n, e)
				}
			} else if r.Method == "GET" {
				w.Write(make([]byte, qualityLimit))
			}
		default:
			w.Write([]byte("ok"))
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, path := range []string{"/", "/redirect", "/large"} {
		var p qualityProbe
		if qualityHTTP(ctx, qualityTarget{URL: srv.URL + path}, &p) != (path == "/") || p.Response == nil {
			t.Fatal(path, p)
		}
	}
	r := newRuntime(nil, nil)
	raw := fmt.Sprintf(`{"enabled":true,"recover":1,"targets":[{"kind":"tcp","id":"a","url":%q},{"kind":"http","id":"b","url":"http://127.0.0.1:1/?secret=private","proxy":{"url":%q}}],"speed":{"enabled":true,"download":{"url":%q},"upload":{"url":%q}}}`, srv.Listener.Addr().String(), srv.URL, srv.URL+"/speed", srv.URL+"/speed")
	v, e := qualityValidate([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	q := &qualityState{cfg: v.(qualityConfig), lifecycle: ctx}
	q.tick(ctx, r)
	for _, p := range q.probes {
		if p.State != "up" {
			t.Fatal(p)
		}
	}
	if _, e = q.write(ctx, r, "speed", []byte("{}")); e != nil {
		t.Fatal(e)
	}
	if _, e = q.write(ctx, r, "speed", []byte("{}")); e == nil {
		t.Fatal("cooldown")
	}
	for {
		q.Lock()
		busy := q.running
		q.Unlock()
		if !busy {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	if len(q.Speeds) != 1 || !q.Speeds[0].OK || q.Speeds[0].DownBytes != qualityLimit {
		t.Fatal(q.Speeds)
	}
	b, _ := json.Marshal(q.probes)
	if strings.Contains(string(b), "private") {
		t.Fatal("leak")
	}
}
func TestQualityDNS(t *testing.T) {
	conn, e := net.ListenPacket("udp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	go func() {
		b := make([]byte, 1500)
		n, addr, e := conn.ReadFrom(b)
		if e != nil || n < 30 {
			return
		}
		b[2] = 129
		b[3] = 128
		b[7] = 1
		b[11] = 0
		answer := append(b[:30], 192, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 127, 0, 0, 1)
		conn.WriteTo(answer, addr)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var p qualityProbe
	if !qualityMeasure(ctx, qualityTarget{Kind: "dns", URL: conn.LocalAddr().String(), Domain: "example.test"}, &p) || p.DNS == nil {
		t.Fatal(p)
	}
}

func TestQualityScheduledFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r := newRuntime(nil, nil)
	c := qualityConfig{}
	c.Speed.Enabled = true
	c.Speed.Minutes = 60
	c.Speed.Download.URL = srv.URL
	c.Speed.Upload.URL = srv.URL
	q := &qualityState{cfg: c}
	q.tick(ctx, r)
	for {
		q.Lock()
		done := !q.running
		q.Unlock()
		if done {
			break
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	q.tick(ctx, r)
	q.Lock()
	defer q.Unlock()
	if q.running || len(q.Speeds) != 1 || q.Speeds[0].OK || q.Speeds[0].Idle != nil || q.Speeds[0].Down != nil || q.Speeds[0].Up != nil {
		t.Fatal(q.Speeds)
	}
}
func TestQualityTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if qualityHTTP(ctx, qualityTarget{URL: srv.URL}, &qualityProbe{}) || ctx.Err() == nil {
		t.Fatal("timeout")
	}
}
func TestQualityGapsAndBound(t *testing.T) {
	r := newRuntime(nil, nil)
	m := r.modules["quality"]
	s := Sample{Valid: true, Telemetry: Telemetry{WANs: []WANState{{Known: true, Up: true, Name: "wan"}, {Known: true, Up: false, Name: "wan6"}}}}
	s.End = 100
	r.now = func() time.Time { return time.Unix(s.End, 0) }
	m.Sample(r, s)
	if r.Signals()["quality.wanDown"] != 0 {
		t.Fatal("dual wan")
	}
	s.End = 500
	m.Sample(r, s)
	s.Valid = false
	s.End++
	m.Sample(r, s)
	if _, ok := r.Signals()["quality.wanDown"]; ok {
		t.Fatal("gap")
	}
	if len(m.Snapshot().(qualityHistory).Spans) != 0 {
		t.Fatal("gap covered")
	}
	s.Valid = true
	for i := 0; i < 5000; i++ {
		s.End++
		s.Telemetry.WANs[0].Up = i%2 == 0
		m.Sample(r, s)
	}
	h := m.Snapshot().(qualityHistory)
	b, e := json.Marshal(h)
	if e != nil || len(h.Spans) != 4096 || len(h.Changes) != 512 || len(b) > 1<<20 || m.Restore(b) != nil {
		t.Fatal(len(b), e)
	}
}
