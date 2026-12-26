package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestIntegrationLifecycleCoverage(t *testing.T) {
	c, r, _ := fixtureReview()
	a, b := c.Entities[0], c.Entities[1]
	c.Entities = []string{a, b}
	c.Metrics = []string{"traffic"}
	r.SetDevices([]DeviceInfo{{Key: a, Members: []string{a, b}}})
	r.latest.Values = []Value{{a, Bytes{2, 0}}, {b, Bytes{5, 0}}}
	s := &intService{}
	for _, tc := range []struct {
		valid, clients bool
		want           string
	}{{true, true, "7"}, {true, true, "0"}, {true, false, ""}, {false, true, ""}, {true, true, "0"}} {
		r.latest.Valid = tc.valid
		r.latest.Clients = tc.clients
		p := intPointList(r, c, true)
		ok, msg := batchReview(s, c.MQTT, p, true, 0)
		if !ok || len(p) != 4 || p[0].value != tc.want || s.pending != 4 {
			t.Errorf("want %q, got %+v", tc.want, p)
		}
		for _, v := range msg {
			if strings.Contains(v, b) {
				t.Error("member leaked")
				break
			}
		}
		public := intPoints(r, c)
		if tc.want == "" && len(public) != 0 || tc.want != "" && (len(public) != 4 || public[0].value != tc.want) {
			t.Errorf("public %+v", public)
		}
		r.latest.Values = nil
	}
	c.Entities = []string{"d:ff:ff:ff:ff:ff:ff"}
	if len(intPoints(r, c)) != 0 {
		t.Fatal("unknown device synthesized")
	}
}
func TestIntegrationLifecycleDelayedEvent(t *testing.T) {
	r := newRuntime(nil, nil)
	m := r.modules["integrations"]
	c := intConfig{Webhook: intEndpoint{Enabled: true, URL: "https://old.invalid"}, Influx: intEndpoint{Enabled: true, URL: "https://same.invalid"}}
	m.Apply(r, c)
	r.Emit("wan.up", "wan", "", "info")
	e := r.Events()[0]
	c.Webhook.URL = "https://new.invalid"
	m.Apply(r, c)
	m.Event(r, e)
	v, _ := m.Read(context.Background(), r, "summary", json.RawMessage("{}"))
	o := v.(map[string]any)["outputs"].(map[string]any)
	if o["webhook"].(map[string]any)["dropped"] != uint64(1) || o["webhook"].(map[string]any)["queued"] != 0 || o["influxEvents"].(map[string]any)["queued"] != 1 {
		t.Fatal(o)
	}
}
func TestIntegrationLifecycleMigration(t *testing.T) {
	c, _, p := fixtureReview()
	s := &intService{}
	if ok, _ := batchReview(s, c.MQTT, p[:2], true, 0); !ok {
		t.Fatal("initial")
	}
	b, _ := json.Marshal(s.snapshot())
	s = &intService{}
	if s.restore(b) != nil {
		t.Fatal("restore")
	}
	c.MQTT.Cleanup = true
	c.MQTT.ID = "new"
	ok, out := batchReview(s, c.MQTT, p[:1], true, 0)
	if !ok || len(out) != 5 {
		t.Fatal("stale snapshot blocked current cleanup", len(out))
	}
}

func TestIntegrationLifecycleCheckpoint(t *testing.T) {
	c, _, p := fixtureReview()
	c.MQTT.URL = "mqtts://private.invalid:8883"
	s := &intService{}
	var disk []byte
	fail := true
	saves := 0
	s.checkpoint = func() error {
		saves++
		b, err := json.Marshal(s.snapshot()) // synchronous re-entry must not deadlock
		if fail {
			return errInvalid
		}
		disk = b
		return err
	}
	if ok, records := batchReview(s, c.MQTT, p[:2], true, 0); ok || len(records) != 0 {
		t.Fatal("sent before durable manifest")
	}
	fail = false
	if ok, _ := batchReview(s, c.MQTT, p[:2], true, 0); !ok || strings.Contains(string(disk), "private.invalid") {
		t.Fatal("snapshot")
	}
	if ok, _ := batchReview(s, c.MQTT, p[:2], false, 0); !ok || saves != 2 {
		t.Fatal("rewrote unchanged manifest")
	}
	old := s
	s = &intService{checkpoint: old.checkpoint}
	if s.restore(disk) != nil {
		t.Fatal("restart")
	}
	c.MQTT.Cleanup = true
	fail = true
	if ok, _ := batchReview(s, c.MQTT, p[:1], true, 0); ok || len(s.topics) != 2 {
		t.Fatal("failed checkpoint reported cleanup")
	}
	fail = false
	ok, records := batchReview(s, c.MQTT, p[:1], true, 0)
	key, _ := intPaths(intTopicKey(c.MQTT.ID, p[1]))
	if value, removed := records[key]; !ok || !removed || value != "" || s.partial {
		t.Fatal("retained second discovery")
	}
	fresh := &intService{}
	if fresh.restore(disk) != nil || len(fresh.topics) != 0 {
		t.Fatal("cleanup not saved")
	}
	if ok, _ := batchReview(&intService{}, c.MQTT, p[:1], true, 0); !ok {
		t.Fatal("best effort")
	}
}

func TestIntegrationLifecycleScope(t *testing.T) {
	c, _, points := fixtureReview()
	s := &intService{}
	c.MQTT.URL = "mqtt://one.invalid:1883"
	if ok, _ := batchReview(s, c.MQTT, points[:2], true, 0); !ok {
		t.Fatal("setup")
	}
	c.MQTT.URL = "mqtt://two.invalid:1883"
	c.MQTT.Cleanup = true
	if ok, records := batchReview(s, c.MQTT, points[:1], true, 0); !ok || len(records) != 5 || !s.partial {
		t.Fatal("wrong broker scope")
	}
	c.MQTT.URL = "mqtt://one.invalid:1883"
	if ok, records := batchReview(s, c.MQTT, points[:1], true, 0); !ok || len(records) != 8 || s.partial {
		t.Fatal("lost archived broker manifest")
	}
}
