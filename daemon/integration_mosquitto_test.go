//go:build wrtflow_mosquitto

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"
)

// Only tests/home-assistant.py launches this process. A fixed destination
// on loopback keeps the fixture away from configured or production brokers.
func TestMosquittoDiscoveryFixture(t *testing.T) {
	port, err := strconv.Atoi(os.Getenv("WRTFLOW_TEST_MQTT_PORT"))
	if err != nil || port < 1024 || port > 65535 {
		t.Fatal("temporary port required")
	}
	app, _ := isolatedService(t)
	app.server.publish(app.r, serviceFrame(t0+1195), 5, true)
	r := app.r
	s := &intService{fresh: true}
	cfg := intConfig{
		Entities: []string{"wan"}, Metrics: []string{"traffic", "quality"},
		MQTT: intBroker{Enabled: true, URL: fmt.Sprintf("mqtt://127.0.0.1:%d", port), ID: "wrtflow_lab", Discovery: true},
	}
	var m *intSession
	defer func() {
		if m != nil {
			m.Close()
		}
	}()
	scan := bufio.NewScanner(os.Stdin)
	if !scan.Scan() || len(scan.Text()) != 48 {
		t.Fatal("temporary account required")
	}
	cfg.MQTT.Username, cfg.MQTT.Password = "publisher", scan.Text()
	var scheduled bool
	var firstPublish int64
	for scan.Scan() {
		line := scan.Text()
		switch line {
		case "schedule":
			if scheduled || m == nil || !cfg.MQTT.Cleanup {
				t.Fatal("expected a completed batch cleanup")
			}
			m.Close()
			m = nil
			cfg.MQTT.Cleanup = false
			cfg.Metrics = []string{"traffic", "quality"}
			scheduleFixture(t, r, cfg)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() {
				defer close(done)
				r.modules["integrations"].Run(ctx, r)
			}()
			defer func() { cancel(); <-done }()
			scheduled = true
			firstPublish = waitFixtureManifest(t, r, cfg, 11, 0)
			fmt.Println("ok", line)
			continue
		case "next", "receipt", "clear":
			if !scheduled {
				t.Fatal("scheduler not running")
			}
			if line == "next" {
				// No Apply or direct publish. Only the production ticker can deliver this.
				r.SetSignals("quality", map[string]float64{"wanDown": 1, "lossPct": 75})
			} else if line == "receipt" {
				// HA has already observed the new values. The publisher must
				// also have recorded a distinct successful attempt.
				waitFixtureManifest(t, r, cfg, 11, firstPublish)
			} else {
				cfg.MQTT.Cleanup = true
				cfg.Metrics = []string{"traffic"}
				scheduleFixture(t, r, cfg)
				waitFixtureManifest(t, r, cfg, 0, 0)
			}
			fmt.Println("ok", line)
			continue
		case "up", "loss", "down", "traffic", "disconnect", "cleanup":
		case "stop":
			return
		default:
			t.Fatalf("unknown fixture command %q", line)
		}
		if line == "disconnect" {
			if m == nil {
				t.Fatal("no session")
			}
			m.Close()
			m = nil
		} else {
			if line == "cleanup" || line == "traffic" {
				if m != nil {
					m.Close()
					m = nil
				}
				cfg.MQTT.Cleanup = line == "cleanup"
				cfg.Metrics = []string{"traffic"}
			}
			quality := map[string]float64{"wanDown": 0, "lossPct": 0}
			if line == "loss" {
				delete(quality, "lossPct")
			}
			if line == "down" {
				quality["wanDown"] = 1
				quality["lossPct"] = 100
			}
			r.SetSignals("quality", quality)
			points, e := intPushPoints(context.Background(), r, cfg, true)
			if e != nil || len(points) == 0 {
				t.Fatalf("metrics: %v", e)
			}
			first := m == nil
			if first {
				m = intConnect(context.Background(), cfg.MQTT)
			}
			if m == nil || !s.batch(m, cfg.MQTT, points, first) {
				t.Fatalf("publish failed for %s", line)
			}
		}
		fmt.Println("ok", line)
	}
	t.Fatal("fixture closed without stop")
}

func scheduleFixture(t *testing.T, r *Runtime, cfg intConfig) {
	t.Helper()
	mod := r.modules["integrations"]
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	value, err := mod.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	mod.Apply(r, value)
}

func waitFixtureManifest(t *testing.T, r *Runtime, cfg intConfig, want int, after int64) int64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		var summary struct {
			Status                  map[string]intAttempt
			Cleaned, CleanupPartial bool
			ScopeTopics             int
		}
		if err := r.Read(ctx, "integrations.summary", nil, &summary); err != nil {
			t.Fatal(err)
		}
		if attempt, ok := summary.Status["mqtt"]; ok && attempt.At > after {
			if !attempt.OK || summary.Cleaned != cfg.MQTT.Cleanup || summary.CleanupPartial || summary.ScopeTopics != want {
				t.Fatal("unexpected scheduled publish status")
			}
			raw, err := r.state.read("integrations")
			var saved intSnapshot
			if err != nil || json.Unmarshal(raw, &saved) != nil || saved.Scope != intScope(cfg.MQTT) ||
				!saved.valid() || len(saved.Topics) != want || saved.Pending != want {
				t.Fatal("unexpected persisted discovery manifest")
			}
			return attempt.At
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("scheduler timeout")
	return 0
}
