package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const intMetricsRequest = `{"version":1,"method":"integrations.metrics","args":{}}`

func TestIntegrationMetricDeadlines(t *testing.T) {
	a, _ := isolatedService(t)
	mod := a.r.modules["integrations"]
	cfg := intConfig{Prometheus: true, Metrics: []string{"system"}}
	mod.Apply(a.r, cfg)
	check := func(name string, run func(context.Context) string, want string) {
		t.Helper()
		a.server.Lock()
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Millisecond)
		done := make(chan string, 1)
		go func() { done <- run(ctx) }()
		select {
		case v := <-done:
			if !strings.Contains(v, want) {
				t.Errorf("%s: %q", name, v)
			}
		case <-time.After(300 * time.Millisecond):
			t.Errorf("%s ignored cancellation while sampler held its lock", name)
			cancel()
			a.server.Unlock()
			<-done
			return
		}
		cancel()
		a.server.Unlock()
	}
	read := func(ctx context.Context) string { return string(a.api.response(ctx, []byte(intMetricsRequest), false)) }
	check("system", read, `"error":"timeout"`)
	check("influx", func(ctx context.Context) string {
		s := &intService{status: map[string]intAttempt{}}
		s.sendMetrics(ctx, a.r, cfg)
		return "finished"
	}, "finished")
	cfg.Metrics = []string{"alerts"}
	mod.Apply(a.r, cfg)
	check("no storage", read, `"data":`)
	cfg.Prometheus = false
	cfg.Metrics = []string{"system"}
	mod.Apply(a.r, cfg)
	check("disabled", read, `"error":"disabled"`)
}

func TestIntegrationMetricSocketDeadline(t *testing.T) {
	if testing.Short() {
		t.Skip("five-second Unix socket timeout")
	}
	a, c := isolatedService(t)
	a.r.modules["integrations"].Apply(a.r, intConfig{Prometheus: true, Metrics: []string{"system"}})
	addr := filepath.Join(filepath.Dir(c.history), "api")
	a.api.readerLimit = func() int { return 1 }
	stop, err := a.api.listen(addr, addr+"-admin")
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	read := func() string {
		conn, err := net.Dial("unix", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(6 * time.Second))
		if _, err = fmt.Fprintln(conn, intMetricsRequest); err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(conn)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}
	a.server.Lock()
	released := make(chan struct{})
	time.AfterFunc(5150*time.Millisecond, func() { a.server.Unlock(); close(released) })
	start := time.Now()
	got := read()
	t.Logf("deadline %s response %q", time.Since(start), got)
	<-released
	if got != `{"version":1,"error":"timeout"}` {
		t.Errorf("expected timeout, got %q", got)
	}
	if v := read(); !strings.Contains(v, "wrtflow_storage_bytes") {
		t.Errorf("reader did not recover: %q", v)
	}
}

// Preserve the synchronous fixture helpers while keeping cancellation
// mandatory on all daemon call sites.
func intPoints(r *Runtime, c intConfig) []intPoint { return intPointList(r, c, false) }
func intPointList(r *Runtime, c intConfig, missing bool) []intPoint {
	p, err := intReadPoints(context.Background(), r, c, missing)
	if err != nil {
		panic(err)
	}
	return p
}

func TestIntegrationPushReadBudget(t *testing.T) {
	a, _ := isolatedService(t)
	a.server.Lock()
	release := sync.OnceFunc(a.server.Unlock)
	escape := time.AfterFunc(3500*time.Millisecond, release)
	defer escape.Stop()
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, mqtt := range []bool{true, false} {
		start := time.Now()
		points, err := intPushPoints(ctx, a.r, intConfig{Metrics: []string{"system", "alerts"}}, mqtt)
		if err != context.DeadlineExceeded || points != nil || time.Since(start) > 1500*time.Millisecond {
			t.Fatalf("mqtt=%v got %v, %v", mqtt, points, err)
		}
	}
}

func TestIntegrationPushNoConnectionOnCancelledRead(t *testing.T) {
	a, _ := isolatedService(t)
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cfg := intConfig{Metrics: []string{"system"}, MQTT: intBroker{ID: "box", URL: "mqtt://" + ln.Addr().String(), Enabled: true, Cleanup: true}, Influx: intEndpoint{URL: "http://" + ln.Addr().String(), Enabled: true}}
	s := &intService{status: map[string]intAttempt{}}
	a.server.Lock()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	done := make(chan struct{})
	go func() { s.publish(ctx, a.r, cfg); close(done) }()
	influx := make(chan struct{})
	go func() { s.sendMetrics(ctx, a.r, cfg); close(influx) }()
	select {
	case <-influx:
	case <-time.After(300 * time.Millisecond):
		t.Error("cancelled InfluxDB still running")
	}
	select {
	case <-done:
	case <-time.After(300 * time.Millisecond):
		t.Error("cancelled MQTT still running")
	}
	cancel()
	a.server.Unlock()
	<-influx
	<-done
	if err := ln.SetDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	conn, err := ln.Accept()
	if conn != nil {
		conn.Close()
		t.Fatal("push connected without metrics")
	}
	if e, ok := err.(net.Error); !ok || !e.Timeout() {
		t.Fatal(err)
	}
}
