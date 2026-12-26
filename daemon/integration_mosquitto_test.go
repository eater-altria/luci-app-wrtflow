//go:build wrtflow_mosquitto

package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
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
	for scan.Scan() {
		line := scan.Text()
		switch line {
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
