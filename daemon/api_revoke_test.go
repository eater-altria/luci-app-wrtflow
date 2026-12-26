package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Revoke access while the metrics query is blocked behind a cold disk read.
// The current configuration must still allow disclosure at delivery time.
func TestAPIRevokePendingMetrics(t *testing.T) {
	a, _ := isolatedService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	set := func(cfg string) {
		t.Helper()
		if _, err := a.api.call(ctx, apiRequest{1, "config.set", json.RawMessage(`{"module":"integrations","config":` + cfg + `}`)}, true); err != nil {
			t.Fatal(err)
		}
	}
	set(`{"prometheus":true,"entities":["d:02:00:00:00:00:01"],"metrics":["traffic","system"]}`)
	a.server.publish(a.r, serviceFrame(t0+1195), 5, true)
	started, release := make(chan struct{}), make(chan struct{})
	old := a.r.readView
	a.r.readView = func(c context.Context) (*History, Status, error) {
		close(started)
		select {
		case <-release:
			return old(c)
		case <-c.Done():
			return nil, Status{}, c.Err()
		}
	}
	done := make(chan string, 1)
	go func() { done <- string(a.api.response(ctx, []byte(intMetricsRequest), false)) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("metrics did not reach read barrier")
	}
	set(`{"prometheus":false}`)
	close(release)
	result := <-done
	if !strings.Contains(result, `"error":"config_changed"`) || strings.Contains(result, "02:00:00") || strings.Contains(result, `"data"`) {
		t.Fatalf("revoked query returned an unexpected result of %d bytes", len(result))
	}
	if response := string(a.api.response(ctx, []byte(intMetricsRequest), false)); !strings.Contains(response, `"error":"disabled"`) {
		t.Fatal("subsequent read was not disabled")
	}
}
