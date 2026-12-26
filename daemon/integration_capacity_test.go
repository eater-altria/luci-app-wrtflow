package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"testing"
	"time"
)

func TestIntegrationArchiveCapacity(t *testing.T) {
	c, _, points := fixtureReview()
	b := c.MQTT
	b.Enabled = true
	points = points[:1]
	s := &intService{fresh: true}
	url := func(i int) string { return fmt.Sprintf("mqtt://box%d.invalid:1883", i) }
	for i := 0; i < 18; i++ {
		b.URL = url(i)
		for _, mode := range []bool{false, true} {
			b.Cleanup = mode
			if ok, _ := batchReview(s, b, points, true, 0); !ok {
				t.Fatal(i, mode)
			}
		}
	}
	if len(s.archived) != 16 {
		t.Fatal(len(s.archived))
	}
	before, _ := json.Marshal(s.snapshot())
	b.URL = url(18)
	for _, mode := range []bool{false, true} {
		b.Cleanup = mode
		if ok, msg := batchReview(s, b, points, true, 0); ok || len(msg) > 0 {
			t.Errorf("capacity exceeded, cleanup=%v, ok=%v messages=%d", mode, ok, len(msg))
		}
	}
	after, _ := json.Marshal(s.snapshot())
	if string(before) != string(after) {
		t.Fatal("lost existing manifest")
	}
	r := newRuntime(nil, nil)
	mod := r.modules["integrations"]
	if err := mod.Restore(before); err != nil {
		t.Fatal(err)
	}
	c.MQTT = b
	mod.Apply(r, c)
	read := func() map[string]any {
		v, err := mod.Read(context.Background(), r, "summary", []byte("{}"))
		if err != nil {
			t.Fatal(err)
		}
		return v.(map[string]any)
	}
	if v := read(); v["archiveBlocked"] != true || v["archived"] != 16 {
		t.Fatalf("capacity not visible: %+v", v)
	}
	c.MQTT.Enabled = false
	c.MQTT.Cleanup = false
	c.MQTT.URL = url(1)
	mod.Apply(r, c)
	v := read()
	ref, _ := v["reviewRef"].(string)
	if ref == "" || v["offlineReview"] != true {
		t.Fatal("no offline review", v)
	}
	raw, _ := json.Marshal(map[string]string{"ref": ref, "confirm": "verified"})
	confirm := func() error { _, err := mod.Write(context.Background(), r, "confirmCleanup", raw); return err }
	c.MQTT.URL = url(2)
	mod.Apply(r, c)
	if confirm() == nil {
		t.Fatal("cross broker confirmation")
	}
	c.MQTT.URL = url(1)
	mod.Apply(r, c)
	if confirm() == nil {
		t.Fatal("replayed reference")
	}
	raw, _ = json.Marshal(map[string]any{"ref": read()["reviewRef"], "confirm": "verified"})
	if confirm() != nil || confirm() == nil || read()["archived"] != 15 {
		t.Fatal("cannot free one slot", read())
	}
	data, _ := json.Marshal(mod.Snapshot())
	if err := s.restore(data); err != nil {
		t.Fatal(err)
	}
	b.Cleanup = false
	if ok, _ := batchReview(s, b, points, true, 0); !ok || len(s.archived) != 16 {
		t.Fatal("retry failed")
	}
}

func TestIntegrationOfflineReviewGuard(t *testing.T) {
	c, _, p := fixtureReview()
	c.MQTT.URL = "mqtt://box.invalid:1883"
	scope := intScope(c.MQTT)
	s := &intService{cfg: c, reviewRef: intReviewRef(), archived: map[string]intManifest{scope: {Topics: []string{intTopicKey(c.MQTT.ID, p[0])}, Unverified: true}}}
	raw, _ := json.Marshal(map[string]string{"ref": s.reviewRef, "confirm": "verified"})
	reject := func() {
		t.Helper()
		if s.reviewRefLocked() != "" {
			t.Fatal("unexpected review")
		}
		if _, err := s.confirmCleanup(context.Background(), nil, "confirmCleanup", raw); err == nil {
			t.Fatal("unsafe confirmation")
		}
	}
	reject()
	s.archived[scope] = intManifest{Partial: true}
	s.mqttRunning = true
	reject()
	s.mqttRunning = false
	s.cfg.MQTT.ID = "other"
	reject()
	s.cfg.MQTT = c.MQTT
	s.cfg.MQTT.Enabled = true
	reject()
	if len(s.archived) != 1 {
		t.Fatal("manifest discarded")
	}
}

func TestIntegrationArchiveFullRevisit(t *testing.T) {
	c, _, p := fixtureReview()
	s := &intService{fresh: true}
	for i := 0; i <= intArchiveLimit; i++ {
		c.MQTT.URL = fmt.Sprintf("mqtt://%d.invalid:1883", i)
		if ok, _ := batchReview(s, c.MQTT, p[:1], true, 0); !ok {
			t.Fatal(i)
		}
	}
	c.MQTT.URL = "mqtt://0.invalid:1883"
	old := s.scope
	if ok, _ := batchReview(s, c.MQTT, p[:1], true, 0); !ok || len(s.archived) != intArchiveLimit || len(s.archived[old].Topics) != 1 {
		t.Fatal("full archive must allow swapping back")
	}
}

func TestIntegrationFullArchiveDoesNotConnect(t *testing.T) {
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, _, _ := fixtureReview()
	c.MQTT.URL = "mqtt://" + ln.Addr().String()
	c.MQTT.Enabled = true
	s := &intService{status: map[string]intAttempt{}, scope: fmt.Sprintf("%064x", 100), partial: true, archived: map[string]intManifest{}}
	for i := 0; i < intArchiveLimit; i++ {
		s.archived[fmt.Sprintf("%064x", i)] = intManifest{Unverified: true}
	}
	for _, cleanup := range []bool{false, true} {
		c.MQTT.Cleanup = cleanup
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		s.publish(ctx, newRuntime(nil, nil), c)
		cancel()
		if st, ok := s.status["mqtt"]; !ok || st.OK {
			t.Fatal("capacity failure unreported")
		}
		if err := ln.SetDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		conn, err := ln.Accept()
		if conn != nil {
			conn.Close()
			t.Fatal("connected before capacity check")
		}
		if e, ok := err.(net.Error); !ok || !e.Timeout() {
			t.Fatal(err)
		}
	}
}
