package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

var intTopic = regexp.MustCompile("^[a-zA-Z0-9_-]{1,32}/(binary_sensor|sensor)/[a-f0-9]{24}$")

func (s *intService) snapshot() any {
	s.Lock()
	defer s.Unlock()
	return map[string]any{"pending": s.pending, "topics": slices.Clone(s.topics)}
}
func (s *intService) restore(b json.RawMessage) error {
	var v struct {
		Pending int      `json:"pending"`
		Topics  []string `json:"topics"`
	}
	if decodeArgs(b, &v) != nil || len(v.Topics) > 320 || v.Pending < 0 || v.Pending > len(v.Topics) {
		return errInvalid
	}
	for i, k := range v.Topics {
		if slices.Contains(v.Topics[:i], k) || !intTopic.MatchString(k) {
			return errInvalid
		}
	}
	s.Lock()
	s.pending = v.Pending
	s.topics = v.Topics
	s.Unlock()
	return nil
}

type intSession struct {
	net.Conn
	seq uint16
}

func intField(s string) string { return string([]byte{byte(len(s) >> 8), byte(len(s))}) + s }
func (m *intSession) packet(head byte, payload string, ack string) bool {
	b := []byte{head}
	for n := len(payload); ; n /= 128 {
		if n < 128 {
			b = append(b, byte(n))
			break
		}
		b = append(b, byte(n%128)|128)
	}
	if _, e := m.Write(append(b, payload...)); e != nil {
		return false
	}
	buf := make([]byte, len(ack))
	_, e := io.ReadFull(m, buf)
	return e == nil && string(buf) == ack
}
func (m *intSession) put(topic, value string) bool {
	m.seq++
	if m.seq == 0 {
		m.seq++
	}
	id := string([]byte{byte(m.seq >> 8), byte(m.seq)})
	return m.packet(0x33, intField(topic)+id+value, "\x40\x02"+id)
}
func intConnect(ctx context.Context, c intBroker) *intSession {
	u, _ := url.Parse(c.URL)
	d := &net.Dialer{Timeout: 4 * time.Second}
	var conn net.Conn
	var err error
	if u.Scheme == "mqtts" {
		conn, err = (&tls.Dialer{NetDialer: d, Config: &tls.Config{MinVersion: tls.VersionTLS12}}).DialContext(ctx, "tcp", u.Host)
	} else {
		conn, err = d.DialContext(ctx, "tcp", u.Host)
	}
	if err != nil {
		return nil
	}
	m := &intSession{Conn: conn}
	m.SetDeadline(time.Now().Add(4 * time.Second))
	flags := byte(0x2e)
	body := intField(c.ID) + intField("wrtflow/"+c.ID+"/availability") + intField("offline")
	if c.Username != "" {
		flags |= 128
		body += intField(c.Username)
	}
	if c.Password != "" {
		flags |= 64
		body += intField(c.Password)
	}
	if !m.packet(16, intField("MQTT")+string([]byte{4, flags, 0, 45})+body, "\x20\x02\x00\x00") {
		m.Close()
		return nil
	}
	return m
}
func intPaths(k string) (string, string) {
	a := strings.Split(k, "/")
	return "homeassistant/" + a[1] + "/" + a[0] + "/" + a[2] + "/config", "wrtflow/" + a[0] + "/" + a[2] + "/state"
}
func (s *intService) batch(m *intSession, c intBroker, points []intPoint, first bool) bool {
	m.SetDeadline(time.Now().Add(8 * time.Second))
	base := "wrtflow/" + c.ID + "/availability"
	next := make([]string, 0, len(points))
	metrics := make([]map[string]any, 0, len(points))
	for _, p := range points {
		metrics = append(metrics, map[string]any{"name": p.name, "entity": p.key, "value": json.Number(p.value), "unit": p.unit})
		kind := "sensor"
		if p.binary {
			kind = "binary_sensor"
		}
		hash := sha256.Sum256([]byte(p.name + "/" + p.key))
		next = append(next, fmt.Sprintf("%s/%s/%x", c.ID, kind, hash[:12]))
	}
	s.Lock()
	old := slices.Clone(s.topics)
	s.Unlock()
	for _, k := range old {
		if !strings.HasPrefix(k, c.ID+"/") {
			continue
		}
		config, state := intPaths(k)
		if !slices.Contains(next, k) {
			if !m.put(config, "") || !m.put(state, "") {
				return false
			}
		} else if !c.Discovery && first && !m.put(config, "") {
			return false
		}
	}
	// Prune acknowledged removals before tracking new retained publications.
	s.Lock()
	s.topics = nil
	for _, k := range old {
		if slices.Contains(next, k) {
			s.topics = append(s.topics, k)
		}
	}
	s.pending = min(s.pending, len(s.topics))
	s.Unlock()
	for i, k := range next {
		p := points[i]
		config, state := intPaths(k)
		known := slices.Contains(old, k)
		if !known {
			s.Lock()
			s.topics = append(s.topics, k)
			s.Unlock()
		}
		if c.Discovery && (first || !known) {
			s.Lock()
			s.pending = len(s.topics)
			s.Unlock()
			data := map[string]any{"name": strings.TrimSpace(p.name + " " + p.key), "unique_id": c.ID + "_" + strings.Split(k, "/")[2], "state_topic": state, "availability_topic": base, "device": map[string]any{"identifiers": []string{"wrtflow_" + c.ID}, "name": "WRTFlow " + c.ID}}
			if p.binary {
				data["payload_on"] = "1"
				data["payload_off"] = "0"
				data["device_class"] = "problem"
			} else if p.unit != "" {
				data["unit_of_measurement"] = p.unit
			}
			payload, _ := json.Marshal(data)
			if !m.put(config, string(payload)) {
				return false
			}
		}
		if !m.put(state, p.value) {
			return false
		}
	}
	s.Lock()
	s.topics = next
	s.pending = 0
	if c.Discovery {
		s.pending = len(next)
	}
	s.Unlock()
	payload, err := json.Marshal(metrics)
	return err == nil && m.put("wrtflow/"+c.ID+"/metrics", string(payload)) && m.put(base, "online")
}
func (s *intService) publish(ctx context.Context, r *Runtime, c intConfig) {
	var m *intSession
	var stop func() bool
	intEvery(ctx, func() {
		first := m == nil
		if first {
			m = intConnect(ctx, c.MQTT)
		}
		if first && m != nil {
			conn := m.Conn
			stop = context.AfterFunc(ctx, func() { conn.Close() })
		}
		ok := m != nil && ctx.Err() == nil && s.batch(m, c.MQTT, intPoints(r, c), first)
		if !ok && m != nil {
			stop()
			m.Close()
			m = nil
		}
		s.record(ctx, "mqtt", ok)
	})
	// Closing without DISCONNECT triggers the retained offline will.
	if m != nil {
		m.Close()
	}
}
