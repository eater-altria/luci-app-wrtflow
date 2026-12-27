package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

type alertConfig struct {
	MaskDevices bool           `json:"maskDevices,omitempty"`
	Zone        string         `json:"zone"`
	Quiet       string         `json:"quiet"`
	Rules       []alertRule    `json:"rules"`
	Channels    []alertChannel `json:"channels"`
	loc         *time.Location
}
type alertRule struct {
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	Target     string           `json:"target"`
	Level      string           `json:"level"`
	Enabled    bool             `json:"enabled"`
	Any        bool             `json:"any"`
	Count      int              `json:"count"`
	Duration   int64            `json:"duration"`
	Cooldown   int64            `json:"cooldown"`
	Conditions []alertCondition `json:"conditions"`
	slow       bool
	pulse      bool
	evidence   string
	eventID    uint64
}
type alertCondition struct {
	Metric    string  `json:"metric"`
	Direction string  `json:"direction,omitempty"`
	Window    string  `json:"window,omitempty"`
	Threshold float64 `json:"threshold"`
}

var alertID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,32}$")
var alertMAC = regexp.MustCompile("^d:([0-9a-f]{2}:){5}[0-9a-f]{2}$")
var alertQuiet = regexp.MustCompile("^([01][0-9]|2[0-3]):[0-5][0-9]-([01][0-9]|2[0-3]):[0-5][0-9]$")

func alertText(s string, n int) bool {
	return len(s) <= n && strings.TrimSpace(s) != "" && !strings.ContainsAny(s, "\r\n\x00")
}
func alertTarget(s string) bool {
	return s == "wan" || alertMAC.MatchString(s) || strings.HasPrefix(s, "g:") && alertText(s[2:], 96)
}
func validateAlerts(raw json.RawMessage) (any, error) {
	var c alertConfig
	if decodeArgs(raw, &c) != nil || len(c.Rules) > 32 || len(c.Channels) > 6 || c.Quiet != "" && (!alertQuiet.MatchString(c.Quiet) || c.Quiet[:5] == c.Quiet[6:]) {
		return nil, errInvalid
	}
	if c.Zone == "" {
		c.Zone = "Local"
	}
	if len(c.Zone) > 64 {
		return nil, errInvalid
	}
	loc, err := time.LoadLocation(c.Zone)
	if err != nil {
		return nil, errInvalid
	}
	c.loc = loc
	ids := map[string]bool{}
	for i := range c.Rules {
		q := &c.Rules[i]
		if !alertID.MatchString(q.ID) || ids[q.ID] || !alertText(q.Name, 96) || !alertTarget(q.Target) || !alertLevel(q.Level) || q.Count < 1 || q.Count > 720 || q.Duration < 0 || q.Duration > 86400 || q.Cooldown < 0 || q.Cooldown > 604800 || len(q.Conditions) < 1 || len(q.Conditions) > 6 {
			return nil, errInvalid
		}
		ids[q.ID] = true
		if q.Target != "wan" && !slices.ContainsFunc(q.Conditions, func(c alertCondition) bool { return !c.global() }) {
			return nil, errInvalid
		}
		for _, v := range q.Conditions {
			if v.Threshold <= 0 || v.Threshold > 1e18 || v.Metric != "bytes" && v.Window != "" {
				return nil, errInvalid
			}
			switch v.Metric {
			case "rate", "bytes", "deviation":
				if !slices.Contains([]string{"up", "down", "total"}, v.Direction) {
					return nil, errInvalid
				}
				if v.Metric == "bytes" && !slices.Contains([]string{"day", "week", "month", "24h", "30d"}, v.Window) {
					return nil, errInvalid
				}
				q.slow = q.slow || v.Metric != "rate"
				continue
			case "device.new", "wan.ip", "quality.publicIPChanged", "speed.complete":
				if q.Target != "wan" || len(q.Conditions) != 1 || q.Duration != 0 || q.Count != 1 || v.Threshold != 1 {
					return nil, errInvalid
				}
				q.pulse = true
			case "offline":
				if !alertMAC.MatchString(q.Target) || v.Threshold != 1 {
					return nil, errInvalid
				}
			case "quality.wanDown", "quality.ipv6Down", "quality.dnsDown", "system.storeFailed", "system.collectorFailed":
				if v.Threshold != 1 {
					return nil, errInvalid
				}
			case "quality.lossPct", "system.storagePct":
				if v.Threshold > 100 {
					return nil, errInvalid
				}
			case "quality.redials", "quality.pppoeRedials", "quality.rtt", "quality.jitter":
			default:
				return nil, errInvalid
			}
			if v.Direction != "" {
				return nil, errInvalid
			}
		}
	}
	kinds := map[string]bool{}
	for _, ch := range c.Channels {
		if kinds[ch.Kind] || !ch.valid() {
			return nil, errInvalid
		}
		kinds[ch.Kind] = true
	}
	return c, nil
}
func (c alertCondition) global() bool {
	return strings.HasPrefix(c.Metric, "quality.") || strings.HasPrefix(c.Metric, "system.")
}
func alertLevel(v string) bool { return v == "warning" || v == "info" || v == "critical" }

type alertState struct {
	// Only exposed by status. The observation belongs to this runtime.
	Baselines   []alertBaseline `json:"baselines,omitempty"`
	IncidentRef string          `json:"incidentRef,omitempty"`
	Receipt     *alertReceipt   `json:"receipt,omitempty"`
	Active      bool            `json:"active"`
	Ack         bool            `json:"ack"`
	Since       int64           `json:"since"`
	Hits        int             `json:"hits"`
	Last        int64           `json:"last"`
	Mute        int64           `json:"mute"`
	Seen        int64           `json:"seen"`
	SampleEnd   int64           `json:"sampleEnd,omitempty"`
	Opened      bool            `json:"opened,omitempty"`
}
type alertEntry struct {
	outcome    *alertOutcome
	At         int64  `json:"at"`
	ID         string `json:"id"`
	Key        string `json:"key"`
	Level      string `json:"level"`
	Kind       string `json:"kind"`
	Message    string `json:"message"`
	Suppressed bool   `json:"suppressed"`
	Dropped    bool   `json:"dropped,omitempty"`
	EventID    uint64 `json:"eventId,omitempty"`
}
type alertSnapshot struct {
	Channels     map[string]alertCounts `json:"channels,omitempty"`
	Rules        map[string]string      `json:"ruleVersions,omitempty"`
	Destinations string                 `json:"deliveryVersion,omitempty"`
	States       map[string]alertState  `json:"states"`
	Alerts       []alertEntry           `json:"alerts,omitempty"`
	Active       int                    `json:"active"`
	Failed       uint64                 `json:"failed"`
	Dropped      uint64                 `json:"dropped"`
	Sent         uint64                 `json:"sent"`
}
type alertEngine struct {
	sync.Mutex
	alertSnapshot
	runtime               *Runtime
	cfg                   alertConfig
	generation            uint64
	delivery              uint64
	stopBatch             context.CancelFunc
	next                  int64
	scheduled             *alertObservation
	work                  chan struct{}
	queue                 chan alertJob
	eventFloor, lastEvent uint64
}

func init() {
	register("alerts", func() Module {
		a := &alertEngine{work: make(chan struct{}, 1), queue: make(chan alertJob, 64)}
		a.States = map[string]alertState{}
		return Module{Validate: validateAlerts, Apply: a.apply, Sample: a.sample, Event: a.event, Read: a.read, Write: a.write, Run: a.run, Snapshot: a.snapshot, Restore: a.restore}
	})
}

// Configuration arrays may be reordered or padded with disabled channels
// by the editor. Only a change to an enabled destination invalidates jobs.
func sameAlertDestinations(a, b []alertChannel) bool {
	for _, ch := range a {
		if ch.Enabled && !slices.Contains(b, ch) {
			return false
		}
	}
	for _, ch := range b {
		if ch.Enabled && !slices.Contains(a, ch) {
			return false
		}
	}
	return true
}

// Versions never leave private state. Canonical channel order keeps a
// harmless editor reorder from invalidating a pending recovery.
func alertVersion(value any) string {
	data, _ := json.Marshal(value)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
func (v *alertSnapshot) bind(c alertConfig) {
	enabled := map[string]alertChannel{}
	for _, ch := range c.Channels {
		if ch.Enabled {
			enabled[ch.Kind] = ch
		}
	}
	destination := alertVersion(enabled)
	if c.MaskDevices {
		destination = alertVersion([]any{enabled, true})
	}
	states := map[string]alertState{}
	rules := map[string]string{}
	for _, q := range c.Rules {
		if !q.Enabled {
			continue
		}
		version := alertVersion([]any{c.Zone, q.Target, q.Any, q.Count, q.Duration, q.Conditions})
		rules[q.ID] = version
		state := v.States[q.ID]
		if v.Rules[q.ID] != version {
			state = alertState{}
		}
		if v.Destinations != destination {
			state.Opened = false
			state.Receipt = nil
			state.Last = 0
		}
		states[q.ID] = state
	}
	v.Rules = rules
	v.Destinations = destination
	v.States = states
}
func (a *alertEngine) apply(r *Runtime, v any) {
	a.Lock()
	defer a.Unlock()
	c := v.(alertConfig)
	sameChannels := a.cfg.MaskDevices == c.MaskDevices && sameAlertDestinations(a.cfg.Channels, c.Channels)
	if a.generation != 0 && sameChannels && a.cfg.Zone == c.Zone && a.cfg.Quiet == c.Quiet && reflect.DeepEqual(a.cfg.Rules, c.Rules) {
		a.cfg = c
		return
	}
	if !sameChannels {
		a.delivery++
		if events := r.Events(); len(events) > 0 {
			a.eventFloor = events[len(events)-1].ID
		}
		if a.stopBatch != nil {
			a.stopBatch()
		}
	drain:
		for {
			select {
			case job := <-a.queue:
				a.discardLocked(job)
			default:
				break drain
			}
		}
	}
	// A pending observation belongs to its original recipients and mask.
	// Workers already inside View also check generation before committing.
	if !sameChannels || a.cfg.Zone != c.Zone || !reflect.DeepEqual(a.cfg.Rules, c.Rules) {
		a.next = 0
		a.scheduled = nil
	}
	a.bind(c)
	a.runtime = r
	a.cfg = c
	a.trimCounters(a.Channels, "")
	a.generation++
	a.publish(r)
}
func (a *alertEngine) publish(r *Runtime) {
	a.Active = 0
	for _, s := range a.States {
		if s.Active {
			a.Active++
		}
	}
	r.SetSignals("alerts", map[string]float64{"active": float64(a.Active), "failed": float64(a.Failed), "dropped": float64(a.Dropped)})
}
func (a *alertEngine) copyState(history bool) alertSnapshot {
	v := a.alertSnapshot
	v.Channels = maps.Clone(a.Channels)
	v.States = map[string]alertState{}
	for k, s := range a.States {
		if history {
			s.Baselines = nil
		} else {
			s.Baselines = slices.Clone(s.Baselines)
		}
		if s.Receipt != nil {
			if history {
				s.Receipt = &alertReceipt{Delivered: slices.Clone(s.Receipt.Delivered)}
			} else {
				s.Receipt = nil
			}
		}
		v.States[k] = s
	}
	v.Alerts = nil
	if history {
		v.Alerts = slices.Clone(a.Alerts)
		for i := range v.Alerts {
			v.Alerts[i].outcome = nil
		}
		v.Rules = maps.Clone(a.Rules)
	} else {
		v.Rules = nil
		v.Destinations = ""
	}
	return v
}
func (a *alertEngine) snapshot() any { a.Lock(); defer a.Unlock(); return a.copyState(true) }
func validAlertVersion(v string) bool {
	if len(v) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}

// Legacy snapshots could exceed the counter limit after extension churn.
// Keep module totals and protect enabled channels and the current result.
func (a *alertEngine) trimCounters(counts map[string]alertCounts, latest string) {
	if len(counts) <= alertCounterLimit {
		return
	}
	for _, kind := range slices.Sorted(maps.Keys(counts)) {
		if kind == latest || slices.ContainsFunc(a.cfg.Channels, func(c alertChannel) bool { return c.Enabled && c.Kind == kind }) {
			continue
		}
		delete(counts, kind)
		if len(counts) <= alertCounterLimit {
			return
		}
	}
}

func (a *alertEngine) restore(raw json.RawMessage) error {
	var v alertSnapshot
	if len(raw) > 1<<20 || decodeArgs(raw, &v) != nil || len(v.States) > 32 || len(v.Alerts) > 256 {
		return errInvalid
	}
	if len(v.Rules) > 32 || v.Destinations != "" && !validAlertVersion(v.Destinations) {
		return errInvalid
	}
	for id, version := range v.Rules {
		if !alertID.MatchString(id) || !validAlertVersion(version) {
			return errInvalid
		}
	}
	for k := range v.Channels {
		if !alertID.MatchString(k) {
			return errInvalid
		}
	}
	v.Active = 0
	for id, s := range v.States {
		s.Baselines = nil
		if s.Receipt != nil {
			if !s.Opened || len(s.Receipt.Delivered) > 6 {
				return errInvalid
			}
			for _, k := range s.Receipt.Delivered {
				if !alertID.MatchString(k) {
					return errInvalid
				}
			}
		}
		if !alertID.MatchString(id) || s.Hits < 0 || s.Hits > 720 || s.SampleEnd < 0 || s.Opened && !s.Active || s.Mute < 0 || s.Last < 0 || s.Seen < 0 || s.Since < 0 || s.Ack && !s.Active {
			return errInvalid
		}
		if s.IncidentRef != "" && (!s.Active || !alertID.MatchString(s.IncidentRef)) {
			return errInvalid
		}
		if s.Active {
			// Migrate active incidents from snapshots predating instance references.
			if s.IncidentRef == "" {
				s.IncidentRef = configNonce()
				v.States[id] = s
			}
			v.Active++
		}
	}
	for _, e := range v.Alerts {
		if !alertID.MatchString(e.ID) || !alertTarget(e.Key) || e.At <= 0 || !alertText(e.Message, 256) || !alertLevel(e.Level) || (e.Kind != "open" && e.Kind != "recover") {
			return errInvalid
		}
	}
	a.Lock()
	defer a.Unlock()
	if a.generation != 0 {
		v.bind(a.cfg)
	}
	// Cold startup loads the snapshot before settings. Defer eviction until
	// apply knows which channels are enabled.
	if a.generation != 0 || len(a.cfg.Channels) > 0 {
		a.trimCounters(v.Channels, "")
	}
	a.alertSnapshot = v
	if a.runtime != nil {
		a.publish(a.runtime)
	}
	return nil
}
func (a *alertEngine) read(ctx context.Context, r *Runtime, op string, raw json.RawMessage) (any, error) {
	if err := queryLock(ctx, a); err != nil {
		return nil, err
	}
	defer a.Unlock()
	switch op {
	case "history":
		var p struct {
			Key string `json:"key"`
		}
		if decodeArgs(raw, &p) != nil || p.Key != "" && !alertTarget(p.Key) {
			return nil, errInvalid
		}
		rows := []alertEntry{}
		for i := len(a.Alerts) - 1; i >= 0; i-- {
			e := a.Alerts[i]
			if p.Key == "" || p.Key == e.Key {
				e.outcome = nil
				rows = append(rows, e)
			}
		}
		return map[string]any{"alerts": rows}, nil
	case "status":
		if decodeArgs(raw, &struct{}{}) != nil {
			return nil, errInvalid
		}
		status := a.copyState(false)
		now := r.now().Unix()
		for id, state := range status.States {
			if state.Seen > now {
				state.Baselines = nil
				status.States[id] = state
			}
		}
		return status, nil
	}
	return nil, errMethod
}
func (a *alertEngine) write(_ context.Context, r *Runtime, op string, raw json.RawMessage) (any, error) {
	a.Lock()
	defer a.Unlock()
	ok := map[string]bool{"ok": true}
	switch op {
	case "ack":
		var p struct {
			ID          string `json:"id"`
			IncidentRef string `json:"incidentRef"`
		}
		if decodeArgs(raw, &p) != nil || !alertID.MatchString(p.ID) || !alertID.MatchString(p.IncidentRef) {
			return nil, errInvalid
		}
		s := a.States[p.ID]
		if !s.Active || s.IncidentRef != p.IncidentRef {
			return nil, errors.New("incident_changed")
		}
		s.Ack = true
		a.States[p.ID] = s
	case "mute":
		var p struct {
			ID      string
			Seconds *int64
		}
		if decodeArgs(raw, &p) != nil || p.Seconds == nil || *p.Seconds < 0 || *p.Seconds > 604800 {
			return nil, errInvalid
		}
		s, exists := a.States[p.ID]
		if !exists {
			return nil, errInvalid
		}
		s.Mute = 0
		if *p.Seconds > 0 {
			s.Mute = r.now().Unix() + *p.Seconds
		}
		a.States[p.ID] = s
	case "test":
		var p struct{ Kind string }
		if decodeArgs(raw, &p) != nil || !slices.ContainsFunc(a.cfg.Channels, func(c alertChannel) bool { return c.Enabled && c.Kind == p.Kind }) {
			return nil, errInvalid
		}
		if !a.enqueue(p.Kind, "WRTFlow 通知测试") {
			a.publish(r)
			return nil, errors.New("queue_full")
		}
	default:
		return nil, errMethod
	}
	return ok, nil
}
func (c alertConfig) quiet(t int64) bool {
	if c.Quiet == "" {
		return false
	}
	start, end := c.Quiet[:5], c.Quiet[6:]
	now := time.Unix(t, 0).In(c.loc).Format("15:04")
	if start > end {
		return now >= start || now < end
	}
	return now >= start && now < end
}
func (a *alertEngine) record(r *Runtime, q alertRule, key string, t int64, s *alertState, recovery bool) {
	kind, label := "open", "触发"
	muted := s.Mute > t || a.cfg.quiet(t) || !slices.ContainsFunc(a.cfg.Channels, func(c alertChannel) bool { return c.Enabled })
	if recovery {
		kind, label = "recover", "恢复"
		muted = muted || !s.Opened
	} else {
		muted = muted || s.Last > 0 && t >= s.Last && t-s.Last < q.Cooldown
	}
	receipt := s.Receipt
	s.Receipt = nil
	s.Opened = false
	msg := fmt.Sprintf("%s · %s", q.Name, label)
	if q.evidence != "" {
		msg += " · " + q.evidence
	}
	e := alertEntry{EventID: q.eventID, At: t, ID: q.ID, Key: key, Level: q.Level, Kind: kind, Message: msg, Suppressed: muted}
	target := key
	if a.cfg.MaskDevices && alertMAC.MatchString(key) {
		target = "设备已隐藏"
	}
	if !muted {
		if !recovery && !q.pulse {
			receipt = &alertReceipt{}
		}
		e.outcome = &alertOutcome{}
		for _, ch := range a.cfg.Channels {
			if ch.Enabled {
				e.outcome.remaining++
			}
		}
		job := alertJob{gen: a.delivery, msg: q.Level + " · " + msg + " · " + target, receipt: receipt, recovery: recovery, outcome: e.outcome}
		if !a.offer(job) {
			e.Dropped = true
			e.Suppressed = true
		} else if !recovery {
			s.Last = t
			s.Opened = !q.pulse
			s.Receipt = receipt
		}
	}
	if len(a.Alerts) >= 256 {
		a.Alerts = a.Alerts[1:]
	}
	a.Alerts = append(a.Alerts, e)
	r.Emit("alert."+kind, target, msg, q.Level)
}
func (a *alertEngine) event(r *Runtime, e Event) {
	switch e.Kind {
	case "speed.complete":
		if e.Key != "speed" || e.evidence == "" {
			return
		}
	case "quality.publicIPChanged":
		if !qualityID.MatchString(e.Key) {
			return
		}
	case "device.new", "wan.ip":
	default:
		return
	}
	a.Lock()
	defer a.Unlock()
	key := "wan"
	if e.Kind == "device.new" {
		if !alertMAC.MatchString(e.Key) {
			return
		}
		key = e.Key
	}
	// Runtime has a single ordered dispatcher, including its overflow FIFO.
	if e.ID != 0 {
		if e.ID <= a.lastEvent {
			return
		}
		a.lastEvent = e.ID
		if e.ID <= a.eventFloor {
			for _, q := range a.cfg.Rules {
				if q.Enabled && q.pulse && q.Conditions[0].Metric == e.Kind {
					a.Dropped++
				}
			}
			a.publish(r)
			return
		}
	}
	for _, q := range a.cfg.Rules {
		if !q.Enabled || !q.pulse || q.Conditions[0].Metric != e.Kind {
			continue
		}
		if e.ID == 0 && slices.ContainsFunc(a.Alerts, func(v alertEntry) bool { return v.EventID == 0 && v.At == e.At && v.Key == key && v.ID == q.ID }) {
			continue
		}
		s := a.States[q.ID]
		q.eventID = e.ID
		if e.Kind == "speed.complete" {
			q.evidence = e.evidence
		} else if e.Kind == "wan.ip" && validNetwork.MatchString(e.Key) {
			q.evidence = "接口 " + e.Key
		} else if e.Kind == "quality.publicIPChanged" {
			// A probe ID is user-defined. Do not forward it or the measured address.
			q.evidence = "公网地址已确认变化"
		}
		a.record(r, q, key, e.At, &s, false)
		a.States[q.ID] = s
	}
	a.publish(r)
}
