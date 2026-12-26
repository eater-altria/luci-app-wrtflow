package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestQualityR2PublicConfig(t *testing.T) {
	if _, err := qualityValidate([]byte(`{"targets":[{"id":"echo","kind":"publicip","url":"https://echo.invalid/value"}]}`)); err != nil {
		t.Fatal(err)
	}
}
func TestQualityR2Redials(t *testing.T) {
	r := newRuntime(nil, nil)
	q := &qualityState{}
	now := int64(1000)
	r.now = func() time.Time { return time.Unix(now, 0) }
	for _, up := range []bool{false, true} {
		s := Sample{Valid: true}
		s.End = now
		for i, p := range []string{"pppoe", "dhcp", ""} {
			s.Telemetry.WANs = append(s.Telemetry.WANs, WANState{Name: []string{"dsl", "cable", "other"}[i], Known: true, Up: up, Protocol: p})
		}
		q.sample(r, s)
		now += 5
	}
	if r.Signals()["quality.redials"] != 3 || r.Signals()["quality.pppoeRedials"] != 1 {
		t.Fatal(r.Signals())
	}
}
func TestQualityR2Family(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for host, family := range map[string]string{"127.0.0.1": "ipv4", "[::1]": "ipv6", "localhost": "unknown"} {
		var p qualityProbe
		qualityMeasure(ctx, qualityTarget{Kind: "http", URL: "https://" + host}, &p)
		data, _ := json.Marshal(p)
		if !strings.Contains(string(data), `"family":"`+family+`"`) {
			t.Error(family, "missing")
		}
	}
}
func TestQualityR2SeparateEndpoints(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer srv.Close()
	r := newRuntime(nil, nil)
	now := int64(1000)
	r.now = func() time.Time { return time.Unix(now, 0) }
	q := qualityState{cfg: qualityConfig{Enabled: true, Timeout: 1, Interval: 10, Recover: 1, Fail: 1}}
	m := q.module()
	for _, path := range []string{"/privateA", "/privateB"} {
		cfg := q.cfg
		cfg.Targets = []qualityTarget{{ID: "a", Kind: "http", URL: srv.URL + path}}
		m.Apply(r, cfg)
		q.tick(context.Background(), r)
		now += 10
	}
	bins, _, _ := qualityArchive(q.Points, 1000, 10000)
	if len(bins) != 2 {
		t.Fatalf("merged %d bins", len(bins))
	}
}

func TestQualityR2PublicHTTPS(t *testing.T) {
	for _, url := range []string{"http://localhost/", "https://a@localhost/", "https://localhost/#fragment", "https://localhost:0", "https://localhost:65536"} {
		if (qualityTarget{Kind: "publicip", URL: url}).valid() {
			t.Fatal("invalid endpoint accepted")
		}
	}
	for _, target := range []qualityTarget{{Kind: "publicip", URL: "https://localhost", Domain: "invalid"}, {Kind: "publicip", URL: "https://localhost", Proxy: qualityEndpoint{"http://localhost"}}} {
		if target.valid() {
			t.Fatal("unrelated fields accepted")
		}
	}
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != "GET" || r.ContentLength != 0 || r.UserAgent() != "" || r.Header.Get("Accept") != "text/plain" || r.Header.Get("Accept-Encoding") != "" {
			t.Error("unexpected request")
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		switch r.URL.Path {
		case "/jump":
			http.Redirect(w, r, "/valid", 302)
			return
		case "/type":
			w.Header().Set("Content-Type", "text/html")
		case "/status":
			w.WriteHeader(http.StatusBadGateway)
		case "/big":
			w.(http.Flusher).Flush()
			io.WriteString(w, strings.Repeat(" ", 65))
		case "/slow":
			<-r.Context().Done()
			return
		case "/broken":
			w.Header().Set("Content-Length", "44")
		}
		io.WriteString(w, "8.8.8.8\n")
	}))
	defer srv.Close()
	for i, path := range []string{"/valid", "/jump", "/type", "/status", "/big", "/broken", "/slow"} {
		timeout := 2 * time.Second
		if path == "/slow" {
			timeout = 300 * time.Millisecond
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		client := qualityClient(ctx, "")
		client.Transport.(*http.Transport).TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		a := qualityPublicRequest(ctx, client, srv.URL+path)
		cancel()
		if a.IsValid() != (i == 0) || hits.Load() != int32(i+1) {
			t.Fatalf("response %s count %d", path, hits.Load())
		}
	}
}

func TestQualityR2PublicRanges(t *testing.T) {
	for _, s := range []string{"", "0.0.0.1", "127.0.0.1", "10.1.2.3", "169.254.0.1", "192.168.0.1", "172.16.0.1", "100.127.255.254", "192.0.0.2", "192.0.2.5", "198.18.0.1", "198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "::", "::1", "::ffff:8.8.8.8", "fe80::1", "fd00::1", "ff02::1", "2001:db8::1", "3fff::1", "2002::1", "2001::1", "64:ff9b::1", "2606:4700::1%invalid", "8.8.8.8\n1.1.1.1", "8.8.8.8/32", "8.8.8.8:80", "{\"ip\":\"8.8.8.8\"}"} {
		if qualityPublicAddress(s).IsValid() {
			t.Fatal("accepted non-public or non-literal address", s)
		}
	}
}

func TestQualityR2PublicBaseline(t *testing.T) {
	r := newRuntime(nil, nil)
	target := qualityTarget{ID: "echo", Kind: "publicip", URL: "https://echo.invalid/private?token=redacted"}
	q := new(qualityState)
	q.prepareSessions([]qualityTarget{target})
	s := q.sessions["echo"]
	for i, tc := range []struct{ addr, mark string }{
		{"8.8.8.8", "baseline4"}, {"2606:4700:4700::1111", "baseline6"}, {"invalid", ""}, {"8.8.8.8", ""}, {"1.1.1.1", "changed4"}, {"2606:4700:4700::1001", "changed6"},
	} {
		mark := s.observePublic(r, qualityPublicAddress(tc.addr))
		if mark != tc.mark {
			t.Fatalf("observation %d got %q", i, mark)
		}
		at := int64(1000 + i)
		q.probes = []qualityProbe{{ID: "echo", Kind: "publicip", Series: s.series, At: at, Path: "direct", mark: mark, window: []float64{2}}}
		q.archiveRound(at, nil, nil)
	}
	events := r.Events()
	if len(events) != 2 {
		t.Fatal(events)
	}
	for _, e := range events {
		if e.Kind != "quality.publicIPChanged" || e.Level != "info" || e.Key != "echo" || e.Message != e.Kind {
			t.Error(e)
		}
	}
	raw, _ := json.Marshal(q.qualityHistory)
	q2 := new(qualityState)
	if err := q2.restore(raw); err != nil {
		t.Fatal(err)
	}
	summary, e := q2.read(context.Background(), r, "summary", []byte(`{"from":1000,"to":1010}`))
	if e != nil {
		t.Fatal(e)
	}
	view, _ := json.Marshal([]any{summary, events, q2.qualityHistory})
	for _, word := range []string{"8.8.8.8", "2606:", "1.1.1.1", "echo.invalid", "private", "redacted"} {
		if strings.Contains(string(view), word) {
			t.Fatal("address or endpoint leaked")
		}
	}
	if len(summary.(map[string]any)["publicChanges"].([]qualityPublicMark)) != 4 {
		t.Fatal("missing history")
	}
	q2.prepareSessions([]qualityTarget{target})
	next := q2.sessions["echo"]
	if next.series == s.series || next.observePublic(r, qualityPublicAddress("8.8.8.8")) != "baseline4" {
		t.Fatal("mixed reboot")
	}
	target.URL += "-replacement"
	q2.prepareSessions([]qualityTarget{target})
	if q2.sessions["echo"].series == next.series || q2.sessions["echo"].observePublic(r, qualityPublicAddress("1.1.1.1")) != "baseline4" || len(r.Events()) != 2 {
		t.Fatal("mixed endpoints")
	}
}

func TestQualityR2Budget(t *testing.T) {
	h := qualityHistory{}
	const base int64 = 250000000000
	for i := int64(0); i < 4096; i++ {
		h.Spans = append(h.Spans, qualitySpan{base + i, base + i + 1, false, false})
	}
	for i := int64(0); i < 3600; i++ {
		h.Redials = append(h.Redials, qualityRedial{At: base + i, Count: 64, PPPoE: 64})
	}
	for i := int64(0); i < 512; i++ {
		h.Changes = append(h.Changes, qualityChange{At: base + i, Name: strings.Repeat("a", 32), Kind: "wan.ip", Address: "2001:db8:ffff:ffff:ffff:ffff:ffff:ffff"})
	}
	v := qualityFloat(123456.123456789)
	for i := int64(0); i < 64; i++ {
		h.Speeds = append(h.Speeds, qualitySpeed{base + i, qualityLimit, qualityLimit, v, v, v, v, true})
	}
	for i := int64(0); i < qualityPointLimit; i++ {
		h.Points = append(h.Points, qualityPoint{qualitySeries: qualitySeries{ID: strings.Repeat("d", 24), Kind: "publicip", Path: "direct", Series: 1000000000}, At: base + i, Micros: 86400e6, State: "down", Prior: "down", Evidence: 255, Public: "baseline6", Fresh: true})
	}
	raw, err := json.Marshal(h)
	t.Log("full snapshot", len(raw))
	if err != nil || len(raw) > 1<<20 || newQuality().Restore(raw) != nil {
		t.Fatal(err, len(raw))
	}
}

// The temporary CA is process-wide in Go. Restrict it to this one test binary,
// leave the host trust store and the rest of the suite untouched.
func TestQualityR2Loopback(t *testing.T) {
	if os.Getenv("WRTFLOW_E07_TLS") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestQualityR2Loopback$")
		cmd.Env = append(os.Environ(), "WRTFLOW_E07_TLS=1", "GODEBUG=x509usefallbackroots=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return
	}
	var reply atomic.Value
	reply.Store("8.8.8.8")
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, reply.Load().(string))
	}))
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	x509.SetFallbackRoots(roots)
	r := newRuntime(nil, nil)
	now := int64(1000)
	r.now = func() time.Time { return time.Unix(now, 0) }
	cfg := qualityConfig{Enabled: true, Timeout: 2, Interval: 10, Recover: 1, Fail: 1, Targets: []qualityTarget{{ID: "echo", Kind: "publicip", URL: srv.URL + "/private?token=discard"}}}
	q := qualityState{cfg: cfg}
	for i, v := range []string{"8.8.8.8", "192.168.0.1", "8.8.8.8", "1.1.1.1"} {
		reply.Store(v)
		q.tick(context.Background(), r)
		p := q.probes[0]
		if p.Family != "ipv4" || p.publicAddr.IsValid() || (p.PublicFamily == "ipv4") != (i != 1) || (p.State == "up") != (i != 1) {
			t.Fatalf("round %d: %s %s", i, p.State, p.PublicFamily)
		}
		now += 10
	}
	raw, _ := json.Marshal(q.qualityHistory)
	if e := q.restore(raw); e != nil {
		t.Fatal(e)
	}
	q.tick(context.Background(), r)
	cfg.Targets = []qualityTarget{{ID: "echo", Kind: "publicip", URL: srv.URL + "/other"}}
	q.module().Apply(r, cfg)
	q.tick(context.Background(), r)
	bins, _, _ := qualityArchive(q.Points, 1000, 10000)
	if !validQualityPoints(q.Points) {
		t.Fatal("cannot reload same-second change")
	}
	if len(bins) != 3 || bins[0].Samples != 4 || bins[0].LossPct != 25 || bins[1].Samples != 1 || bins[2].Samples != 1 {
		t.Fatal(bins)
	}
	marks := qualityPublicHistory(q.Points, 1000, 1100)
	if len(marks) != 4 || marks[0].Kind != "baseline4" || marks[1].Kind != "changed4" || marks[2].Kind != "baseline4" || marks[3].Kind != "baseline4" {
		t.Fatal(marks)
	}
	n := 0
	for _, e := range r.Events() {
		if e.Kind == "quality.publicIPChanged" {
			n++
			if e.Key != "echo" || e.Message != e.Kind || e.Level != "info" {
				t.Error(e)
			}
		}
	}
	if n != 1 {
		t.Fatal(n)
	}
	result, _ := json.Marshal([]any{q.probes, q.qualityHistory, r.Events()})
	for _, x := range []string{"8.8.8.8", "1.1.1.1", "private", "discard", "127.0.0.1"} {
		if strings.Contains(string(result), x) {
			t.Error("private data exposed")
		}
	}
}

func TestQualityR2ProtocolEvidence(t *testing.T) {
	for _, proto := range []string{"dhcp", "pppoe", "", "ppp", "pppoe_backup"} {
		r := newRuntime(nil, nil)
		q := new(qualityState)
		for i, uptime := range []int64{50, 1} {
			s := Sample{Valid: true}
			s.End = 1000 + int64(i)*5
			s.Telemetry.WANs = []WANState{{Name: "pppoe_wan", Known: true, Up: true, Protocol: proto, Uptime: uptime}}
			q.sample(r, s)
		}
		if len(q.Changes) != 1 || q.Changes[0].Kind != "wan.redial" || (q.Changes[0].RedialType == "pppoe") != (proto == "pppoe") {
			t.Fatal(q.Changes)
		}
		raw, _ := json.Marshal(q.qualityHistory)
		if err := q.restore(raw); err != nil {
			t.Fatal(err)
		}
		m, _ := q.analysis(4604)
		if m["redials"] != 1 {
			t.Fatal(m)
		}
		if v, ok := m["pppoeRedials"]; ok != (proto == "pppoe") || ok && v != 1 {
			t.Fatal(proto, m)
		}
		m, _ = q.analysis(4605)
		if m["pppoeRedials"] != 0 || m["redials"] != 0 {
			t.Fatal(m)
		}
	}
}

func TestQualityR2SequenceWrap(t *testing.T) {
	h := qualityHistory{}
	for i, n := range []uint32{1, ^uint32(0)} {
		h.Points = append(h.Points, qualityPoint{qualitySeries: qualitySeries{ID: "echo", Kind: "http", Path: "direct", Series: n}, At: int64(i + 1)})
	}
	raw, err := json.Marshal(h)
	q := new(qualityState)
	if err != nil || q.restore(raw) != nil {
		t.Fatal("restore")
	}
	target := qualityTarget{ID: "echo", Kind: "http", URL: "https://example.test"}
	q.prepareSessions([]qualityTarget{target})
	if q.sessions["echo"].series != 2 {
		t.Fatal("reserved or retained series reused")
	}
	q.prepareSessions([]qualityTarget{target})
	if q.sessions["echo"].series != 2 {
		t.Fatal("unchanged target split")
	}
	target.Proxy.URL = "http://proxy.test"
	q.prepareSessions([]qualityTarget{target})
	if q.sessions["echo"].series != 3 {
		t.Fatal("changed route merged")
	}
}
