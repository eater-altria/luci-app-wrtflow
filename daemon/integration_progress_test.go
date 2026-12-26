package main

import (
	"fmt"
	"testing"
)

func TestIntegrationReconcileDeleted(t *testing.T) {
	c, _, p := fixtureReview()
	s := &intService{}
	progress := map[string]bool{}
	topic, _ := intPaths(intTopicKey(c.MQTT.ID, p[1]))
	if ok, m := intBatchProgress(s, c.MQTT, p[:2], true, 0, progress); !ok || m[topic] == "" {
		t.Fatal("setup")
	}
	s.checkpoint = func() error { return fmt.Errorf("disk") }
	ok, m := intBatchProgress(s, c.MQTT, p[:1], false, 0, progress)
	if v, found := m[topic]; ok || !found || v != "" {
		t.Fatal("expected acknowledged removal before checkpoint failure")
	}
	if progress[topic] {
		t.Error("deletion counted as a publication")
	}
	s.checkpoint = nil
	if ok, m = intBatchProgress(s, c.MQTT, p[:2], true, 0, progress); !ok || m[topic] == "" {
		t.Fatal("reconnect did not repair discovery")
	}
}
