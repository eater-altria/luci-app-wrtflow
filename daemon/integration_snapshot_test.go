package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestIntegrationRuntimeDeadline(t *testing.T) {
	a, opts := isolatedService(t)
	set := []byte(`{"version":1,"method":"config.set","args":{"module":"integrations","config":{"prometheus":true,"metrics":["alerts"]}}}`)
	if got := string(a.api.response(context.Background(), set, true)); !strings.Contains(got, `"prometheus":true`) {
		t.Fatal(got)
	}
	cold, err := newService(context.Background(), opts, a.r.now)
	if err != nil {
		t.Fatal(err)
	}
	read := func(ctx context.Context) string {
		return string(cold.api.response(ctx, []byte(intMetricsRequest), false))
	}
	cold.r.mu.Lock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	done := make(chan string, 1)
	go func() { done <- read(ctx) }()
	select {
	case got := <-done:
		cold.r.mu.Unlock()
		if got != `{"version":1,"error":"timeout"}` {
			t.Fatal(got)
		}
	case <-time.After(220 * time.Millisecond):
		cold.r.mu.Unlock()
		t.Fatalf("read required releasing Runtime.mu after deadline: %s", <-done)
	}
	if !cold.r.mu.TryLock() {
		t.Fatal("leaked runtime lock")
	}
	cold.r.mu.Unlock()
	cold.r.SetSignals("alerts", map[string]float64{"active": 3})
	if got := read(context.Background()); !strings.Contains(got, "wrtflow_active_alerts 3") {
		t.Fatal(got)
	}
}

func TestIntegrationSnapshotEmptyAndCancelled(t *testing.T) {
	r := newRuntime(nil, nil)
	cfg := intConfig{Metrics: []string{"traffic", "devices", "alerts"}, Entities: []string{"wan"}}
	for _, mqtt := range []bool{false, true} {
		p, err := intPushPoints(context.Background(), r, cfg, mqtt)
		if err != nil || mqtt && len(p) != 6 || !mqtt && len(p) != 0 {
			t.Fatalf("mqtt=%t: %v %v", mqtt, p, err)
		}
		for _, v := range p {
			if v.value != "" {
				t.Fatal("fabricated measurement", v)
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		r.mu.Lock()
		done := make(chan error, 1)
		go func() {
			points, err := intPushPoints(ctx, r, cfg, mqtt)
			if points != nil {
				t.Error("cancel returned points")
			}
			done <- err
		}()
		time.Sleep(10 * time.Millisecond)
		cancel()
		select {
		case err := <-done:
			if err != context.Canceled {
				t.Error(err)
			}
		case <-time.After(220 * time.Millisecond):
			t.Error("push still blocked after cancellation", mqtt)
		}
		r.mu.Unlock()
	}
}

func TestIntegrationSnapshotCoherent(t *testing.T) {
	r := newRuntime(nil, func() Status { return Status{DiskLimit: 100} })
	cfg := intConfig{Metrics: []string{"alerts", "system", "traffic", "devices"}, Entities: []string{"wan"}}
	r.SetSignals("alerts", map[string]float64{"active": 1})
	r.readView = func(ctx context.Context) (*History, Status, error) {
		if !r.mu.TryLock() {
			t.Fatal("runtime lock held while reading storage")
		}
		r.mu.Unlock()
		r.SetSignals("alerts", map[string]float64{"active": 2})
		return nil, Status{DiskLimit: 100}, nil
	}
	points, err := intReadPoints(context.Background(), r, cfg, false)
	if err != nil || !strings.Contains(intProm(points), "wrtflow_active_alerts 1") {
		t.Fatalf("mixed snapshots: %v %v", points, err)
	}
}
