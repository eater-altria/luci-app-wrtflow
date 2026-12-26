package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type intEndpoint struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
	Token   string `json:"token"`
}
type intBroker struct {
	Enabled   bool   `json:"enabled"`
	URL       string `json:"url"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	ID        string `json:"id"`
	Discovery bool   `json:"discovery"`
	Cleanup   bool   `json:"cleanup"`
}
type intConfig struct {
	Prometheus bool        `json:"prometheus"`
	Entities   []string    `json:"entities"`
	Metrics    []string    `json:"metrics"`
	MQTT       intBroker   `json:"mqtt"`
	Nikki      intEndpoint `json:"nikki"`
	Influx     intEndpoint `json:"influx"`
	Webhook    intEndpoint `json:"webhook"`
}

var intID = regexp.MustCompile("^[A-Za-z0-9_-]{1,32}$")
var intKey = regexp.MustCompile("^(wan|i:[A-Za-z0-9_.-]{1,15}|d:([0-9a-f]{2}:){5}[0-9a-f]{2})$")
var intGroups = []string{"traffic", "quality", "devices", "alerts", "system", "nikki"}

func intURL(raw string, on, broker, root bool) bool {
	if raw == "" {
		return !on
	}
	u, e := url.Parse(raw)
	if e != nil || len(raw) > 2048 || u.Hostname() == "" || u.User != nil || u.Fragment != "" || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if p := u.Port(); p != "" {
		n, e := strconv.Atoi(p)
		if e != nil || n < 1 || n > 65535 {
			return false
		}
	} else if broker {
		return false
	}
	if (root || broker) && (u.RawQuery != "" || u.ForceQuery || u.Path != "" && u.Path != "/") {
		return false
	}
	if broker {
		return u.Scheme == "mqtt" || u.Scheme == "mqtts"
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

// Reject nulls, repeated keys and case aliases in the validated configuration.
// Secret field names must match the platform redaction keys exactly.
func intObject(raw json.RawMessage) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return false
	}
	keys := map[string]bool{}
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || keys[key] || key == "" || key[0] < 'a' || key[0] > 'z' || strings.ToLower(key) != key {
			return false
		}
		keys[key] = true
		var value json.RawMessage
		if d.Decode(&value) != nil || string(value) == "null" {
			return false
		}
		if value[0] == '{' && !intObject(value) {
			return false
		}
	}
	_, err = d.Token()
	return err == nil
}
func intValidate(raw json.RawMessage) (any, error) {
	c := intConfig{Entities: []string{"wan"}, Metrics: slices.Clone(intGroups), MQTT: intBroker{ID: "wrtflow"}}
	if len(raw) > 32768 || decodeArgs(raw, &c) != nil || !intObject(raw) || len(c.Entities) > 32 || len(c.Entities) == 0 || len(c.Metrics) == 0 || len(c.Metrics) > len(intGroups) {
		return nil, errInvalid
	}
	for i, k := range c.Entities {
		if !intKey.MatchString(k) || slices.Contains(c.Entities[:i], k) {
			return nil, errInvalid
		}
	}
	for i, k := range c.Metrics {
		if !slices.Contains(intGroups, k) || slices.Contains(c.Metrics[:i], k) {
			return nil, errInvalid
		}
	}
	for i, h := range []intEndpoint{c.Nikki, c.Influx, c.Webhook} {
		if !intURL(h.URL, h.Enabled, false, i == 0) || len(h.Token) > 1024 || strings.IndexFunc(h.Token, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
			return nil, errInvalid
		}
	}
	m := c.MQTT
	if m.Cleanup && !m.Enabled || !intID.MatchString(m.ID) || !intURL(m.URL, m.Enabled, true, false) || len(m.Username) > 128 || len(m.Password) > 512 || strings.ContainsAny(m.Username+m.Password, "\x00\r\n") || m.Password != "" && m.Username == "" {
		return nil, errInvalid
	}
	return c, nil
}

type intAttempt struct {
	At int64 `json:"at"`
	OK bool  `json:"ok"`
}
type intService struct {
	sync.Mutex
	cfg         intConfig
	wake        chan struct{}
	stop        context.CancelFunc
	outputs     map[string]*intOutput
	cleaned     bool
	mqttRunning bool
	reviewRef   string
	partial     bool
	unverified  bool
	fresh       bool
	legacy      []string
	scope       string
	revision    uint64
	archived    map[string]intManifest
	checkpoint  func() error
	dropped     uint64
	status      map[string]intAttempt
	local       *bool
	view        *intView
	topics      []string
	pending     int
}

func intChange(previous json.RawMessage, next any) error {
	target := next.(intConfig).MQTT
	if !target.Cleanup {
		return nil
	}
	var old intConfig
	if json.Unmarshal(previous, &old) != nil || intScope(old.MQTT) != intScope(target) ||
		old.MQTT.Username != target.Username || old.MQTT.Password != target.Password {
		return errInvalid
	}
	return nil
}

func init() {
	register("integrations", func() Module {
		s := &intService{wake: make(chan struct{}, 1), outputs: map[string]*intOutput{"webhook": {wake: make(chan struct{}, 1)}, "influxEvents": {wake: make(chan struct{}, 1)}}}
		return Module{Validate: intValidate, CheckChange: intChange, Apply: func(r *Runtime, v any) {
			s.Lock()
			defer s.Unlock()
			next := v.(intConfig)
			// Startup restores state before applying the persisted settings. A user
			// enabling a previously unconfigured instance has a known empty baseline.
			if s.status == nil && s.scope == "" {
				s.fresh = next.MQTT.URL == "" && len(s.legacy) == 0 && !s.partial && !s.unverified
				if !s.fresh {
					s.unverified = true
				}
			}
			var boundary uint64
			if events := r.Events(); len(events) > 0 {
				boundary = events[len(events)-1].ID
			}
			for name, out := range s.outputs {
				h := next.Webhook
				if name == "influxEvents" {
					h = next.Influx
				}
				if h != out.endpoint {
					n := uint64(len(out.queue))
					out.dropped += n
					s.dropped += n
					out.queue = nil
					if out.cancel != nil {
						out.cancel()
					}
					out.endpoint = h
					out.boundary = boundary
					delete(s.status, name)
				}
			}
			if s.status != nil && next.MQTT == s.cfg.MQTT && next.Nikki == s.cfg.Nikki && next.Influx == s.cfg.Influx && slices.Equal(next.Entities, s.cfg.Entities) && slices.Equal(next.Metrics, s.cfg.Metrics) {
				s.cfg = next
				return
			}
			if s.stop != nil {
				s.stop()
			}
			s.cfg = next
			if s.status == nil {
				s.status = map[string]intAttempt{}
			}
			delete(s.status, "mqtt")
			delete(s.status, "nikki")
			delete(s.status, "influx")
			s.cleaned = false
			s.reviewRef = intReviewRef()
			s.view = nil
			s.local = nil

			r.SetSignals("nikki", nil)
			select {
			case s.wake <- struct{}{}:
			default:
			}
		}, Event: func(_ *Runtime, e Event) {
			s.Lock()
			defer s.Unlock()
			if e.Level == "" {
				e.Level = "info"
			}
			if !intEventName.MatchString(e.Kind) || !intEventName.MatchString(e.Level) {
				return
			}
			for _, out := range s.outputs {
				if !out.endpoint.Enabled {
					continue
				}
				if e.ID != 0 && e.ID <= out.boundary || len(out.queue) >= 32 {
					s.dropped++
					out.dropped++
					continue
				}
				out.queue = append(out.queue, Event{ID: e.ID, At: e.At, Kind: e.Kind, Level: e.Level})
				select {
				case out.wake <- struct{}{}:
				default:
				}
			}
		}, Read: func(ctx context.Context, r *Runtime, op string, a json.RawMessage) (any, error) {
			if decodeArgs(a, &struct{}{}) != nil {
				return nil, errInvalid
			}
			if err := queryLock(ctx, s); err != nil {
				return nil, err
			}
			c := s.cfg
			if op == "summary" {
				defer s.Unlock()
				st := map[string]intAttempt{}
				for k, v := range s.status {
					st[k] = v
				}
				outputs := map[string]any{}
				for k, o := range s.outputs {
					outputs[k] = map[string]any{"queued": len(o.queue), "failed": o.failed, "dropped": o.dropped}
				}
				v := s.stateLocked()
				scope := intScope(c.MQTT)
				current, known := v.lookup(scope)
				if v.Scope == "" {
					current = v.intManifest
				}
				return map[string]any{
					"outputs": outputs, "cleaned": s.cleaned, "cleanupPartial": current.Partial || current.Unverified,
					"reviewRef": s.reviewRefLocked(), "offlineReview": s.offlineReviewLocked(),
					"archiveBlocked": c.MQTT.Enabled && v.blocked(scope), "archived": len(v.Archived), "archiveLimit": intArchiveLimit,
					"scopeKnown": known, "scopeTopics": len(current.Topics),
					"localRunning": s.local, "status": st, "nikki": s.view, "dropped": s.dropped, "pending": current.Pending,
				}, nil
			}
			s.Unlock()
			if op != "metrics" {
				return nil, errMethod
			}
			if !c.Prometheus {
				return nil, errors.New("disabled")
			}
			points, err := intReadPoints(ctx, r, c, false)
			if err != nil {
				return nil, err
			}
			return intProm(points), ctx.Err()
		}, Write: s.confirmCleanup, Run: s.run, Snapshot: s.snapshot, Restore: s.restore}
	})
}
func (s *intService) record(ctx context.Context, name string, ok bool) {
	s.Lock()
	defer s.Unlock()
	if ctx.Err() == nil {
		s.status[name] = intAttempt{time.Now().Unix(), ok}
	}
}
func (s *intService) run(parent context.Context, r *Runtime) {
	var workers sync.WaitGroup
	for name, out := range s.outputs {
		workers.Add(1)
		go func() { defer workers.Done(); s.sendEvents(parent, name, out) }()
	}
	defer workers.Wait()
	for {
		select {
		case <-parent.Done():
			return
		case <-s.wake:
		}
		s.Lock()
		ctx, cancel := context.WithCancel(parent)
		s.stop = cancel
		c := s.cfg
		s.mqttRunning = c.MQTT.Enabled
		s.Unlock()
		var w sync.WaitGroup
		start := func(f func()) { w.Add(1); go func() { defer w.Done(); f() }() }
		if c.Nikki.Enabled {
			start(func() { intEvery(ctx, func() { s.poll(ctx, r, c.Nikki) }) })
		}
		if c.MQTT.Enabled {
			start(func() {
				s.publish(ctx, r, c)
				s.Lock()
				s.mqttRunning = false
				s.Unlock()
			})
		}
		if c.Influx.Enabled {
			start(func() { intEvery(ctx, func() { s.sendMetrics(ctx, r, c) }) })
		}
		<-ctx.Done()
		cancel()
		w.Wait()
	}
}
func intEvery(ctx context.Context, f func()) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for ctx.Err() == nil {
		f()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type intPoint struct {
	name, key, value, unit string
	binary                 bool
}

// A blocked sampler must not consume the entire push interval. Never
// interpret a cancelled read as an empty set of retained MQTT topics.
func intPushPoints(ctx context.Context, r *Runtime, c intConfig, includeMissing bool) ([]intPoint, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return intReadPoints(ctx, r, c, includeMissing)
}

// Prefer a status-only read on runtimes that provide it. Older runtimes
// share their cached read view and honour cancellation at the server lock.
func intStorageStatus(ctx context.Context, r *Runtime) (Status, error) {
	if reader, ok := any(r).(interface {
		StatusContext(context.Context) (Status, error)
	}); ok {
		return reader.StatusContext(ctx)
	}
	_, st, err := r.View(ctx)
	return st, err
}

// MQTT also needs configured series that have no current measurement.
func intReadPoints(ctx context.Context, r *Runtime, c intConfig, includeMissing bool) ([]intPoint, error) {
	snapshot, err := r.metricSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	var out []intPoint
	add := func(n, k, v, u string, b bool) { out = append(out, intPoint{n, k, v, u, b}) }
	has := func(k string) bool { return slices.Contains(c.Metrics, k) }
	sample := snapshot.sample
	if has("traffic") {
		valid := sample.Valid && sample.Seconds > 0 && !math.IsInf(sample.Seconds, 0)
		owners := map[string]string{}
		vals := map[string]Bytes{}
		for _, k := range c.Entities {
			owners[k] = k
		}
		// The selected identity is independent of the availability of a sample.
		for _, d := range snapshot.devices {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if sample.Clients && strings.HasPrefix(d.Key, "d:") && slices.Contains(c.Entities, d.Key) {
				vals[d.Key] = Bytes{}
			}
			for _, member := range d.Members {
				if member == d.Key || !strings.HasPrefix(member, "d:") || !intKey.MatchString(member) {
					continue
				}
				if sample.Clients && slices.Contains(c.Entities, member) {
					vals[member] = Bytes{}
				}
				if slices.Contains(c.Entities, d.Key) {
					owners[member] = d.Key
				}
			}
		}
		seen := map[string]bool{}
		for _, v := range sample.Values {
			k, ok := owners[v.Key]
			if !ok || seen[v.Key] || !sample.Clients && strings.HasPrefix(v.Key, "d:") {
				continue
			}
			seen[v.Key] = true
			b := vals[k]
			b.add(v.Bytes)
			vals[k] = b
		}
		for _, d := range []string{"download", "upload"} {
			for _, rate := range []bool{false, true} {
				for _, k := range c.Entities {
					if owners[k] != k {
						continue
					}
					b, ok := vals[k]
					if !ok || !valid {
						if includeMissing {
							if rate {
								add(d+"_bytes_per_second", k, "", "B/s", false)
							} else {
								add(d+"_interval_bytes", k, "", "B", false)
							}
						}
						continue
					}
					n := b.Down
					if d == "upload" {
						n = b.Up
					}
					if rate {
						add(d+"_bytes_per_second", k, strconv.FormatFloat(float64(n)/sample.Seconds, 'f', -1, 64), "B/s", false)
					} else {
						add(d+"_interval_bytes", k, strconv.FormatUint(n, 10), "B", false)
					}
				}
			}
		}
	}
	// Sample publication and catalog publication can straddle a clock step.
	// Check both pieces of evidence from the same snapshot as system.summary.
	now := r.now().Unix()
	onlineKnown := sample.Valid && sample.Clients && len(snapshot.devices) > 0 &&
		now >= sample.End && now >= snapshot.devicesAt
	if has("devices") && onlineKnown {
		n := 0
		for _, d := range snapshot.devices {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !d.Archived && d.State == "online" {
				n++
			}
		}
		add("online_devices", "", strconv.Itoa(n), "", false)
	}
	if includeMissing && has("devices") && !onlineKnown {
		add("online_devices", "", "", "", false)
	}
	if has("system") && r.status != nil {
		st, err := intStorageStatus(ctx, r)
		if err != nil {
			return nil, err
		}
		add("storage_bytes", "", strconv.FormatInt(st.DiskBytes, 10), "B", false)
		add("storage_limit_bytes", "", strconv.FormatInt(st.DiskLimit, 10), "B", false)
	}
	for _, f := range [][3]string{
		{"quality.rtt", "rtt_milliseconds", "ms"}, {"quality.jitter", "jitter_milliseconds", "ms"}, {"quality.lossPct", "loss_percent", "%"}, {"quality.wanDown", "wan_down", "bool"}, {"quality.dnsDown", "dns_down", "bool"}, {"quality.ipv6Down", "ipv6_down", "bool"}, {"quality.redials", "redials_last_hour", ""}, {"alerts.active", "active_alerts", ""}, {"system.storagePct", "storage_percent", "%"}, {"system.storeFailed", "store_failed", "bool"}, {"system.collectorFailed", "collector_failed", "bool"}, {"nikki.down", "nikki_down", "bool"}, {"nikki.active", "nikki_connections", ""},
	} {
		group, key, _ := strings.Cut(f[0], ".")
		v, ok := snapshot.signals[group][key]
		if ok && has(group) && !math.IsNaN(v) && !math.IsInf(v, 0) {
			add(f[1], "", strconv.FormatFloat(v, 'g', -1, 64), f[2], f[2] == "bool")
		} else if has(group) && includeMissing {
			add(f[1], "", "", f[2], f[2] == "bool")
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
func intProm(points []intPoint) string {
	var b strings.Builder
	last := ""
	for _, p := range points {
		if last != p.name {
			fmt.Fprintf(&b, "# HELP wrtflow_%s WRTFlow %s.\n# TYPE wrtflow_%s gauge\n", p.name, strings.ReplaceAll(p.name, "_", " "), p.name)
			last = p.name
		}
		b.WriteString("wrtflow_" + p.name)
		if p.key != "" {
			fmt.Fprintf(&b, "{entity=%q}", p.key)
		}
		b.WriteString(" " + p.value + "\n")
	}
	return b.String()
}
