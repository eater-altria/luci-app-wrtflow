package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestQualityReply(t *testing.T) {
	packet := make([]byte, 24)
	packet[8] = 123
	ip := net.IPv4(127, 0, 0, 1)
	hdr := make([]byte, 20)
	hdr[0] = 0x45
	hdr[3] = 44
	hdr[9] = 1
	copy(hdr[12:], ip.To4())
	if !qualityReply(packet, packet, 0, ip) || !qualityReply(append(hdr, packet...), packet, 0, ip) {
		t.Error("IPv4 header")
	}
	hdr[15] = 2
	if qualityReply(append(hdr, packet...), packet, 0, ip) {
		t.Error("wrong source")
	}
	packet[0] = 129
	if !qualityReply(packet, packet, 129, net.IPv6loopback) {
		t.Error("IPv6")
	}
}
func TestQualityConnectCancel(t *testing.T) {
	for _, early := range []bool{true, false} {
		ln, e := net.Listen("tcp", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		done := make(chan bool, 1)
		go func() {
			done <- qualityHTTP(ctx, qualityTarget{URL: "https://127.0.0.1/", Proxy: qualityEndpoint{"http://" + ln.Addr().String()}}, &qualityProbe{})
		}()
		c, e := ln.Accept()
		ln.Close()
		if e != nil {
			t.Fatal(e)
		}
		c.SetDeadline(time.Now().Add(time.Second))
		b := make([]byte, 4096)
		n, _ := c.Read(b)
		if !strings.HasPrefix(string(b[:n]), "CONNECT ") {
			t.Fatal("CONNECT")
		}
		if early {
			cancel()
		}
		if <-done {
			t.Error("success")
		}
		cancel()
		c.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
		if _, e = io.Copy(io.Discard, c); e != nil {
			t.Error("proxy remained open", early, e)
		}
		c.Close()
	}
}
func TestQualityUploadWait(t *testing.T) {
	received := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			io.Copy(io.Discard, r.Body)
			close(received)
			time.Sleep(300 * time.Millisecond)
		} else {
			<-received
			time.Sleep(50 * time.Millisecond)
		}
	}))
	defer srv.Close()
	c := qualityConfig{}
	c.Speed.Download.URL = srv.URL
	c.Speed.Upload.URL = srv.URL
	var s qualitySpeed
	qualityTransfer(context.Background(), c, &s, true)
	if s.Loaded != nil || s.Up == nil || *s.Up < 120 {
		t.Error("post processing counted", s.Loaded, s.Up)
	}
}
func TestQualityUnrelatedDNS(t *testing.T) {
	conn, e := net.ListenPacket("udp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	go func() {
		b := make([]byte, 512)
		n, addr, e := conn.ReadFrom(b)
		if e != nil {
			return
		}
		b[2] = 129
		b[3] = 128
		b[7] = 1
		conn.WriteTo(append(b[:n], 1, 'x', 0, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 127, 0, 0, 1), addr)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if qualityDNS(ctx, qualityTarget{URL: conn.LocalAddr().String(), Domain: "example.test"}) {
		t.Error("unrelated A")
	}
}
func TestQualityExpiry(t *testing.T) {
	r := newRuntime(nil, nil)
	q := &qualityState{}
	s := Sample{Valid: true, Telemetry: Telemetry{WANs: []WANState{{Known: true, Name: "wan"}}}}
	s.End = 100
	r.now = func() time.Time { return time.Unix(s.End, 0) }
	q.sample(r, s)
	if r.Signals()["quality.wanDown"] != 1 {
		t.Fatal("expected current WAN signal before expiry")
	}
	r.now = func() time.Time { return time.Unix(401, 0) }
	q.tick(context.Background(), r)
	if _, ok := r.Signals()["quality.wanDown"]; ok {
		t.Error("stale signal")
	}
}
func TestQualityScheduleGap(t *testing.T) {
	r := newRuntime(nil, nil)
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	for _, kind := range []string{"http", "tcp"} {
		target := qualityTarget{ID: "a", Kind: kind, URL: srv.URL}
		if kind == "tcp" {
			target.URL = srv.Listener.Addr().String()
		}
		q := &qualityState{cfg: qualityConfig{Enabled: true, Targets: []qualityTarget{target}, Interval: 10, Timeout: 1, Recover: 2, Fail: 2}}
		for _, at := range []int64{100, 1000} {
			r.now = func() time.Time { return time.Unix(at, 0) }
			q.tick(context.Background(), r)
		}
		if q.probes[0].State != "" {
			t.Error("gap", kind, q.probes[0].State)
		}
	}
}
func TestQualitySingleStack(t *testing.T) {
	q := qualityState{probes: []qualityProbe{{ID: "a", IPv6: true, State: "down"}, {ID: "b", IPv6: true, State: "down"}}}
	_, issues := q.analysis(0)
	if strings.Contains(strings.Join(issues, " "), "wan:") {
		t.Error(issues)
	}
}
func TestQualityAddressGap(t *testing.T) {
	r := newRuntime(nil, nil)
	q := &qualityState{}
	s := Sample{Telemetry: Telemetry{WANs: []WANState{{Known: true, Up: true, Name: "wan", IPv4: "192.0.2.1"}}}}
	for i, v := range []bool{true, false, true} {
		s.End = 100 + int64(i)*5
		s.Valid = v
		q.sample(r, s)
	}
	if len(q.Changes) != 1 || len(q.Spans) != 0 {
		t.Error(q.Changes, q.Spans)
	}
}

func TestQualityAliases(t *testing.T) {
	b := make([]byte, 12)
	b[7] = 2
	b = append(b, 7, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 4, 't', 'e', 's', 't', 0, 0, 1, 0, 1)
	pos := len(b)
	b = append(b, 192, 12, 0, 5, 0, 1, 0, 0, 0, 1, 0, 4, 1, 'x', 192, 20)
	b = append(b, 192, 42, 0, 1, 0, 1, 0, 0, 0, 1, 0, 4, 127, 0, 0, 1)
	if !qualityAnswers(b, pos, "example.test") {
		t.Fatal("compressed CNAME")
	}
	for n := pos; n < len(b); n++ {
		if qualityAnswers(b[:n], pos, "example.test") {
			t.Fatal("truncated", n)
		}
	}
	b[45] = 42
	if qualityAnswers(b, pos, "example.test") {
		t.Error("cyclic pointer")
	}
}
func TestQualityEarlyResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "HEAD" {
			return
		}
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		buf.Flush()
	}))
	defer srv.Close()
	c := qualityConfig{}
	c.Speed.Upload.URL = srv.URL
	c.Speed.Download.URL = srv.URL
	var s qualitySpeed
	qualityTransfer(context.Background(), c, &s, true)
	if s.Up != nil || s.Loaded != nil {
		t.Error("early response accepted")
	}
}
func TestQualityDualStack(t *testing.T) {
	q := qualityState{probes: []qualityProbe{{ID: "a", IPv6: true, State: "down"}, {ID: "b", ipv4: true, State: "down"}}}
	_, issues := q.analysis(0)
	if !strings.Contains(strings.Join(issues, " "), "wan:a,b") {
		t.Error(issues)
	}
}
