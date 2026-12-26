package main

import (
	"context"
	"crypto/rand"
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

const intArchiveLimit = 16

type intManifest struct {
	Topics     []string `json:"topics"`
	Pending    int      `json:"pending"`
	Partial    bool     `json:"partial,omitempty"`
	Unverified bool     `json:"unverified,omitempty"`
}
type intSnapshot struct {
	Legacy []string `json:"legacy,omitempty"`
	intManifest
	Version  int                    `json:"version"`
	Scope    string                 `json:"scope"`
	Revision uint64                 `json:"revision"`
	Archived map[string]intManifest `json:"archived,omitempty"`
}

var intScopePattern = regexp.MustCompile("^[0-9a-f]{64}$")

func intScope(c intBroker) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSuffix(c.URL, "/")+"\x00"+c.ID)))
}
func (m intManifest) valid() bool {
	if len(m.Topics) > 320 || m.Pending < 0 || m.Pending > len(m.Topics) {
		return false
	}
	for i, k := range m.Topics {
		if slices.Contains(m.Topics[:i], k) || !intTopic.MatchString(k) {
			return false
		}
	}
	return true
}
func (s *intService) stateLocked() intSnapshot {
	return intSnapshot{Legacy: s.legacy, intManifest: intManifest{s.topics, s.pending, s.partial, s.unverified}, Version: 1, Scope: s.scope, Revision: s.revision, Archived: s.archived}
}
func (s *intService) snapshot() any {
	s.Lock()
	defer s.Unlock()
	v := s.stateLocked()
	v.Topics = slices.Clone(v.Topics)
	v.Legacy = slices.Clone(v.Legacy)
	v.Archived = map[string]intManifest{}
	for k, m := range s.archived {
		m.Topics = slices.Clone(m.Topics)
		v.Archived[k] = m
	}
	return v
}
func (s *intService) setLocked(v intSnapshot) {
	s.unverified, s.legacy = v.Unverified, v.Legacy
	s.topics, s.pending, s.partial = v.Topics, v.Pending, v.Partial
	s.scope, s.revision, s.archived = v.Scope, v.Revision, v.Archived
}
func (s *intService) restore(b json.RawMessage) error {
	var v intSnapshot
	if len(b) > 1<<20 || decodeArgs(b, &v) != nil || !v.intManifest.valid() || v.Version < 0 || v.Version > 1 || len(v.Archived) > intArchiveLimit || v.Scope != "" && !intScopePattern.MatchString(v.Scope) {
		return errInvalid
	}
	for k, m := range v.Archived {
		if !intScopePattern.MatchString(k) || k == v.Scope || !m.valid() {
			return errInvalid
		}
	}
	if !(intManifest{Topics: v.Legacy}).valid() {
		return errInvalid
	}
	if v.Scope == "" && len(v.Topics) > 0 {
		if len(v.Legacy) > 0 {
			return errInvalid
		}
		// A legacy topic has an ID but no broker identity. Never infer ownership.
		v.Legacy = v.Topics
		v.intManifest = intManifest{Partial: true}
	}
	s.Lock()
	s.setLocked(v)
	s.Unlock()
	return nil
}

func (v intSnapshot) needsArchive(scope string) bool {
	return v.Scope != "" && v.Scope != scope && (len(v.Topics) > 0 || v.Partial || v.Unverified)
}

// Revisiting an archived broker consumes its old slot before parking the
// outgoing manifest. Never connect (including a retained Will) if it won't fit.
func (v intSnapshot) blocked(scope string) bool {
	_, known := v.Archived[scope]
	return v.needsArchive(scope) && !known && len(v.Archived) >= intArchiveLimit
}

func (v intSnapshot) lookup(scope string) (intManifest, bool) {
	if v.Scope == scope {
		return v.intManifest, true
	}
	m, ok := v.Archived[scope]
	return m, ok
}

// Offline review is permitted only after the previous worker has exited.
// The synchronous Checkpoint below must never hold the module lock.
func (s *intService) commitManifest(before intSnapshot, scope string, next intManifest) bool {
	if before.Scope == scope && before.Pending == next.Pending && before.Partial == next.Partial && before.Unverified == next.Unverified && slices.Equal(before.Topics, next.Topics) {
		return true
	}
	archived := map[string]intManifest{}
	for k, m := range before.Archived {
		if k != scope {
			archived[k] = m
		}
	}
	if before.needsArchive(scope) {
		if before.blocked(scope) {
			return false
		}
		archived[before.Scope] = before.intManifest
	}
	s.Lock()
	s.setLocked(intSnapshot{Legacy: before.Legacy, intManifest: next, Version: 1, Scope: scope, Revision: before.Revision + 1, Archived: archived})
	save := s.checkpoint
	s.Unlock()
	if save != nil && save() != nil {
		s.Lock()
		s.setLocked(before)
		s.Unlock()
		return false
	}
	return true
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
			// A deletion may have reached the broker even if its PUBACK is lost.
			if msg.value == "" && strings.HasSuffix(msg.topic, "/config") {
				delete(m.confirmed, msg.topic)
			}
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
			if msg.value != "" && strings.HasSuffix(msg.topic, "/config") {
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
	before := s.stateLocked()
	fresh := s.fresh
	s.Unlock()
	scope := intScope(c)
	if before.blocked(scope) {
		return false
	}
	current := before.intManifest
	if before.Scope != "" && before.Scope != scope {
		var found bool
		current, found = before.Archived[scope]
		if !found {
			current.Unverified = true
		}
	}
	old := slices.Clone(current.Topics)
	hadDiscovery := current.Pending > 0
	partial := current.Partial || c.Cleanup && len(old) == 0 && (before.Scope != scope || before.Revision == 0)
	next := make([]string, 0, len(points))
	if !c.Discovery && !c.Cleanup && points != nil {
		selected := make([]intPoint, 0, len(points))
		for _, p := range points {
			if p.value != "" || slices.Contains(old, intTopicKey(c.ID, p)) {
				selected = append(selected, p)
			}
		}
		points = selected
	}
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
			partial = true
			continue
		}
		config, state := intPaths(k)
		if !slices.Contains(next, k) {
			if hadDiscovery || c.Cleanup {
				remove = append(remove, intMessage{config, ""}, intMessage{state + "/availability", ""})
			}
			remove = append(remove, intMessage{state, ""})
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
	manifest := intManifest{Topics: next, Partial: partial, Unverified: current.Unverified || before.Scope == "" && !fresh}
	if c.Discovery {
		manifest.Pending = len(next)
	}
	// All removals have been acknowledged. Persist the full set of possible
	// new retained topics before publishing even one of them.
	if !s.commitManifest(before, scope, manifest) {
		return false
	}
	if c.Cleanup {
		return true
	}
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
	s.Lock()
	s.checkpoint = func() error { return r.Checkpoint("integrations") }
	blocked := s.stateLocked().blocked(intScope(c.MQTT))
	s.Unlock()
	if blocked {
		s.record(ctx, "mqtt", false)
		return
	}
	var m *intSession
	var stop func() bool
	confirmed := map[string]bool{}
	finished := false
	intEvery(ctx, func() {
		if finished {
			return
		}
		points, err := intPushPoints(ctx, r, c, true)
		first := m == nil
		if first && err == nil && ctx.Err() == nil {
			m = intConnect(ctx, c.MQTT)
		}
		if first && m != nil {
			m.confirmed = confirmed
			conn := m.Conn
			stop = context.AfterFunc(ctx, func() { conn.Close() })
		}
		ok := err == nil && m != nil && ctx.Err() == nil && s.batch(m, c.MQTT, points, first)
		if ok && c.MQTT.Cleanup {
			finished = true
			s.Lock()
			if ctx.Err() == nil {
				s.reviewRef = intReviewRef()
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

func intReviewRef() string {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return ""
	}
	return fmt.Sprintf("%x", nonce)
}

func (s *intService) offlineReviewLocked() bool {
	c := s.cfg.MQTT
	if c.Enabled || c.URL == "" || s.mqttRunning {
		return false
	}
	m, ok := s.stateLocked().lookup(intScope(c))
	return ok && len(m.Topics) == 0 && (m.Partial || m.Unverified)
}

func (s *intService) reviewRefLocked() string {
	if s.offlineReviewLocked() {
		return s.reviewRef
	}
	if !s.cleaned || !s.cfg.MQTT.Enabled || !s.cfg.MQTT.Cleanup || s.scope != intScope(s.cfg.MQTT) || !(s.partial || s.unverified) {
		return ""
	}
	return s.reviewRef
}

// A completed cleanup parks the publisher. With MQTT disabled an operator
// can instead verify an exact, empty archived scope without contacting it.
func (s *intService) confirmCleanup(_ context.Context, _ *Runtime, op string, raw json.RawMessage) (any, error) {
	if op != "confirmCleanup" {
		return nil, errMethod
	}
	var q struct {
		Ref     string `json:"ref"`
		Confirm string `json:"confirm"`
	}
	if len(raw) > 512 || decodeArgs(raw, &q) != nil || !intObject(raw) || q.Confirm != "verified" || q.Ref == "" {
		return nil, errInvalid
	}
	s.Lock()
	defer s.Unlock()
	if q.Ref != s.reviewRefLocked() {
		return nil, errInvalid
	}
	if scope := intScope(s.cfg.MQTT); scope != s.scope {
		delete(s.archived, scope)
	} else {
		s.partial = false
		s.unverified = false
	}
	s.reviewRef = ""
	s.revision++
	return map[string]bool{"ok": true}, nil
}
