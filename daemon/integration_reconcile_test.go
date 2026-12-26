package main

import (
	"context"
	"encoding/json"
	"testing"
)

func TestIntegrationReconcileLegacy(t *testing.T) {
	c, _, p := fixtureReview()
	s := &intService{}
	legacy, _ := json.Marshal(map[string]any{"pending": 2, "topics": []string{intTopicKey(c.MQTT.ID, p[0]), intTopicKey(c.MQTT.ID, p[1])}})
	if s.restore(legacy) != nil {
		t.Fatal("legacy")
	}
	c.MQTT.URL = "mqtt://two.invalid:1883"
	ok, m := batchReview(s, c.MQTT, p[:1], true, 0)
	raw, _ := json.Marshal(s.snapshot())
	s = &intService{}
	if s.restore(raw) != nil || len(s.legacy) != 2 || len(s.topics) != 1 {
		t.Fatal("lost quarantine")
	}
	if !ok || !s.partial {
		t.Fatal("legacy warning")
	}
	c.MQTT.Cleanup = true
	ok, removed := batchReview(s, c.MQTT, p[:1], true, 0)
	foreign, _ := intPaths(intTopicKey(c.MQTT.ID, p[1]))
	if _, found := removed[foreign]; !ok || found {
		t.Fatal("cleanup crossed quarantine")
	}
	for topic, value := range m {
		if value == "" {
			t.Error("foreign deletion", topic)
		}
	}
}

func TestIntegrationReconcileFirstInstall(t *testing.T) {
	r := newRuntime(nil, nil)
	mod := r.modules["integrations"]
	mod.Apply(r, intConfig{})
	c, _, p := fixtureReview()
	c.MQTT.Enabled = true
	c.MQTT.Discovery = false
	c.MQTT.URL = "mqtt://one.invalid:1883"
	mod.Apply(r, c)
	out, _ := mod.Read(context.Background(), r, "summary", []byte("{}"))
	if out.(map[string]any)["cleanupPartial"] != false {
		t.Fatal("false loss warning")
	}
	s := &intService{fresh: true}
	p[1].value = ""
	ok, m := batchReview(s, c.MQTT, p[:2], true, 0)
	if !ok || s.unverified || s.partial {
		t.Fatal("first publish")
	}
	for k, v := range m {
		if v == "" {
			t.Error("foreign deletion", k)
		}
	}
}

func TestIntegrationReconcileMissing(t *testing.T) {
	c, _, p := fixtureReview()
	c.MQTT.Enabled = true
	c.MQTT.URL = "mqtt://one.invalid:1883"
	first := &intService{fresh: true}
	ok, original := batchReview(first, c.MQTT, p[:2], true, 0)
	lost, _ := intPaths(intTopicKey(c.MQTT.ID, p[1]))
	if !ok || original[lost] == "" {
		t.Fatal("initial discovery")
	}
	// Simulate a restart with settings intact but no module snapshot.
	r := newRuntime(nil, nil)
	mod := r.modules["integrations"]
	mod.Apply(r, c)
	raw, _ := json.Marshal(mod.Snapshot())
	s := &intService{}
	if s.restore(raw) != nil {
		t.Fatal("restart")
	}
	if ok, _ := batchReview(s, c.MQTT, p[:1], true, 0); !ok {
		t.Fatal("publish")
	}
	raw, _ = json.Marshal(s.snapshot())
	if mod.Restore(raw) != nil {
		t.Fatal("restore")
	}
	v, _ := mod.Read(context.Background(), r, "summary", []byte("{}"))
	if v.(map[string]any)["cleanupPartial"] != true {
		t.Fatal("publish masked missing manifest")
	}
	s = &intService{}
	if s.restore(raw) != nil {
		t.Fatal("second restart")
	}
	c.MQTT.Cleanup = true
	if ok, deleted := batchReview(s, c.MQTT, p[:1], true, 0); !ok || len(deleted) != 5 {
		t.Fatal("cleanup")
	}
	raw, _ = json.Marshal(s.snapshot())
	if mod.Restore(raw) != nil {
		t.Fatal("restore cleanup")
	}
	out, _ := mod.Read(context.Background(), r, "summary", []byte("{}"))
	if out.(map[string]any)["cleanupPartial"] != true {
		t.Fatal("missing manifest forgotten")
	}
}
