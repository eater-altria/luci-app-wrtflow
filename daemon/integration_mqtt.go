package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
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
	seq       uint16
	confirmed map[string]bool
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
	if ack == "" {
		return true
	}
	buf := make([]byte, len(ack))
	_, e := io.ReadFull(m, buf)
	return e == nil && string(buf) == ack
}

type intMessage struct{ topic, value string }

// Read concurrently with writes so even unbuffered transports cannot deadlock.
// A window is committed only after all of its packet IDs have been acknowledged.
func (m *intSession) send(messages []intMessage, deadline time.Time) bool {
	if m.confirmed == nil {
		m.confirmed = map[string]bool{}
	}
	for len(messages) > 0 {
		window := messages[:min(16, len(messages))]
		messages = messages[len(window):]
		ids := map[uint16]bool{}
		frames := make([]string, 0, len(window))
		for _, msg := range window {
			m.seq++
			if m.seq == 0 {
				m.seq++
			}
			ids[m.seq] = true
			frames = append(frames, intField(msg.topic)+string([]byte{byte(m.seq >> 8), byte(m.seq)})+msg.value)
		}
		if m.SetDeadline(intEarlier(deadline, time.Now().Add(4*time.Second))) != nil {
			return false
		}
		written := make(chan bool, 1)
		go func() {
			for _, frame := range frames {
				if !m.packet(0x33, frame, "") {
					m.Close()
					written <- false
					return
				}
			}
			written <- true
		}()
		for len(ids) > 0 {
			var ack [4]byte
			_, err := io.ReadFull(m, ack[:])
			id := binary.BigEndian.Uint16(ack[2:])
			if err != nil || ack[0] != 64 || ack[1] != 2 || !ids[id] {
				m.Close()
				<-written
				return false
			}
			delete(ids, id)
		}
		if !<-written {
			return false
		}
		for _, msg := range window {
			if strings.HasSuffix(msg.topic, "/config") {
				m.confirmed[msg.topic] = true
			}
		}
	}
	return true
}
func intEarlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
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
	stop := context.AfterFunc(ctx, func() { m.Close() })
	defer stop()
	flags := byte(0x2e)
	body := intField(c.ID) + intField("wrtflow/"+c.ID+"/availability") + intField("offline")
	if c.Cleanup {
		flags = 2
		body = intField(c.ID)
	}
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
func intTopicKey(id string, p intPoint) string {
	kind := "sensor"
	if p.binary {
		kind = "binary_sensor"
	}
	hash := sha256.Sum256([]byte(p.name + "/" + p.key))
	return fmt.Sprintf("%s/%s/%x", id, kind, hash[:12])
}
func intDiscovery(c intBroker, p intPoint, k, state, base string) string {
	data := map[string]any{
		"name": strings.TrimSpace(p.name + " " + p.key), "unique_id": c.ID + "_" + strings.Split(k, "/")[2],
		"state_topic": state, "availability_mode": "all",
		"availability": []map[string]string{{"topic": base}, {"topic": state + "/availability"}},
		"device":       map[string]any{"identifiers": []string{"wrtflow_" + c.ID}, "name": "WRTFlow " + c.ID},
	}
	if p.binary {
		data["payload_on"] = "1"
		data["payload_off"] = "0"
		data["device_class"] = "problem"
	} else if p.unit != "" {
		data["unit_of_measurement"] = p.unit
	}
	b, _ := json.Marshal(data)
	return string(b)
}
func (s *intService) batch(m *intSession, c intBroker, points []intPoint, first bool) bool {
	if m.confirmed == nil {
		m.confirmed = map[string]bool{}
	}
	deadline := time.Now().Add(40 * time.Second)
	prefix := "wrtflow/" + c.ID + "/"
	base := prefix + "availability"
	s.Lock()
	old := slices.Clone(s.topics)
	hadDiscovery := s.pending > 0
	s.Unlock()
	next := make([]string, 0, len(points))
	for _, p := range points {
		next = append(next, intTopicKey(c.ID, p))
	}
	// nil denotes an unavailable sample. An explicit empty selection is distinct.
	if points == nil && !c.Cleanup {
		next = slices.Clone(old)
	}
	var remove, publish []intMessage
	if c.Cleanup {
		for _, k := range next {
			if !slices.Contains(old, k) {
				old = append(old, k)
			}
		}
		next = nil
	}
	for _, k := range old {
		if !strings.HasPrefix(k, c.ID+"/") {
			if c.Cleanup {
				return false
			}
			continue
		}
		config, state := intPaths(k)
		if !slices.Contains(next, k) {
			remove = append(remove, intMessage{config, ""}, intMessage{state, ""}, intMessage{state + "/availability", ""})
		} else if !c.Discovery && first && hadDiscovery {
			remove = append(remove, intMessage{config, ""}, intMessage{state + "/availability", ""})
		}
	}
	if c.Cleanup {
		remove = append(remove, intMessage{prefix + "metrics", ""}, intMessage{base, ""})
	}
	if !m.send(remove, deadline) {
		return false
	}
	if c.Cleanup {
		s.Lock()
		s.topics = nil
		s.pending = 0
		s.Unlock()
		return true
	}
	// Remember the entire potential publication set before the first write,
	// so a lost PUBACK cannot leave an untracked retained topic.
	s.Lock()
	s.topics = next
	s.pending = 0
	if c.Discovery {
		s.pending = len(next)
	}
	s.Unlock()
	metrics := make([]map[string]any, 0, len(points))
	for i, k := range next {
		config, state := intPaths(k)
		if points == nil {
			if c.Discovery {
				publish = append(publish, intMessage{state + "/availability", "offline"})
			} else {
				publish = append(publish, intMessage{state, ""})
			}
			continue
		}
		p := points[i]
		if c.Discovery && (first || !slices.Contains(old, k)) && !m.confirmed[config] {
			publish = append(publish, intMessage{config, intDiscovery(c, p, k, state, base)})
		}
		if p.value == "" {
			if c.Discovery {
				publish = append(publish, intMessage{state + "/availability", "offline"})
			} else {
				publish = append(publish, intMessage{state, ""})
			}
			continue
		}
		metrics = append(metrics, map[string]any{"name": p.name, "entity": p.key, "value": json.Number(p.value), "unit": p.unit})
		publish = append(publish, intMessage{state, p.value})
		if c.Discovery {
			publish = append(publish, intMessage{state + "/availability", "online"})
		}
	}
	payload, err := json.Marshal(metrics)
	if err != nil || !m.send(publish, deadline) {
		return false
	}
	if !m.send([]intMessage{{prefix + "metrics", string(payload)}, {base, "online"}}, deadline) {
		return false
	}
	clear(m.confirmed)
	return true
}
func (s *intService) publish(ctx context.Context, r *Runtime, c intConfig) {
	var m *intSession
	var stop func() bool
	confirmed := map[string]bool{}
	finished := false
	intEvery(ctx, func() {
		if finished {
			return
		}
		first := m == nil
		if first {
			m = intConnect(ctx, c.MQTT)
		}
		if first && m != nil {
			m.confirmed = confirmed
			conn := m.Conn
			stop = context.AfterFunc(ctx, func() { conn.Close() })
		}
		ok := m != nil && ctx.Err() == nil && s.batch(m, c.MQTT, intPointList(r, c, true), first)
		if ok && c.MQTT.Cleanup {
			finished = true
			s.Lock()
			if ctx.Err() == nil {
				s.cleaned = true
			}
			s.Unlock()
		}
		if (!ok || finished) && m != nil {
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
