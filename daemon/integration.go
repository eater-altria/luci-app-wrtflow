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
	if !intID.MatchString(m.ID) || !intURL(m.URL, m.Enabled, true, false) || len(m.Username) > 128 || len(m.Password) > 512 || strings.ContainsAny(m.Username+m.Password, "\x00\r\n") || m.Password != "" && m.Username == "" {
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
	cfg     intConfig
	wake    chan struct{}
	stop    context.CancelFunc
	events  chan Event
	dropped uint64
	status  map[string]intAttempt
	local   *bool
	view    *intView
	topics  []string
	pending int
}

func init() {
	register("integrations", func() Module {
		s := &intService{wake: make(chan struct{}, 1)}
		return Module{Validate: intValidate, Apply: func(r *Runtime, v any) {
			s.Lock()
			defer s.Unlock()
			if s.stop != nil {
				s.stop()
			}
			s.cfg = v.(intConfig)
			s.status = map[string]intAttempt{}
			s.view = nil
			s.local = nil
			s.events = make(chan Event, 32)
			r.SetSignals("nikki", nil)
			select {
			case s.wake <- struct{}{}:
			default:
			}
		}, Event: func(_ *Runtime, e Event) {
			s.Lock()
			defer s.Unlock()
			if s.cfg.Webhook.Enabled || s.cfg.Influx.Enabled {
				select {
				case s.events <- e:
				default:
					s.dropped++
				}
			}
		}, Read: func(_ context.Context, r *Runtime, op string, a json.RawMessage) (any, error) {
			if decodeArgs(a, &struct{}{}) != nil {
				return nil, errInvalid
			}
			s.Lock()
			c := s.cfg
			if op == "summary" {
				defer s.Unlock()
				st := map[string]intAttempt{}
				for k, v := range s.status {
					st[k] = v
				}
				return map[string]any{"localRunning": s.local, "status": st, "nikki": s.view, "dropped": s.dropped, "pending": s.pending}, nil
			}
			s.Unlock()
			if op != "metrics" {
				return nil, errMethod
			}
			if !c.Prometheus {
				return nil, errors.New("disabled")
			}
			return intProm(intPoints(r, c)), nil
		}, Run: s.run, Snapshot: s.snapshot, Restore: s.restore}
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
	for {
		select {
		case <-parent.Done():
			return
		case <-s.wake:
		}
		s.Lock()
		ctx, cancel := context.WithCancel(parent)
		s.stop = cancel
		c, q := s.cfg, s.events
		s.Unlock()
		var w sync.WaitGroup
		start := func(f func()) { w.Add(1); go func() { defer w.Done(); f() }() }
		if c.Nikki.Enabled {
			start(func() { intEvery(ctx, func() { s.poll(ctx, r, c.Nikki) }) })
		}
		if c.MQTT.Enabled {
			start(func() { s.publish(ctx, r, c) })
		}
		if c.Influx.Enabled {
			start(func() { intEvery(ctx, func() { s.sendMetrics(ctx, r, c) }) })
		}
		if c.Webhook.Enabled || c.Influx.Enabled {
			start(func() { s.sendEvents(ctx, c, q) })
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

func intPoints(r *Runtime, c intConfig) []intPoint {
	var out []intPoint
	add := func(n, k, v, u string, b bool) { out = append(out, intPoint{n, k, v, u, b}) }
	has := func(k string) bool { return slices.Contains(c.Metrics, k) }
	sample := r.Latest()
	if has("traffic") && sample.Valid && sample.Seconds > 0 && !math.IsInf(sample.Seconds, 0) {
		vals := map[string]Bytes{}
		for _, v := range sample.Values {
			if slices.Contains(c.Entities, v.Key) {
				vals[v.Key] = v.Bytes
			}
		}
		for _, d := range []string{"download", "upload"} {
			for _, rate := range []bool{false, true} {
				for _, k := range c.Entities {
					b, ok := vals[k]
					if !ok {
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
	if has("devices") && sample.Valid && sample.Clients {
		n := 0
		for _, d := range r.Devices() {
			if !d.Archived && d.State == "online" {
				n++
			}
		}
		add("online_devices", "", strconv.Itoa(n), "", false)
	}
	if has("system") && r.status != nil {
		st := r.Status()
		add("storage_bytes", "", strconv.FormatInt(st.DiskBytes, 10), "B", false)
		add("storage_limit_bytes", "", strconv.FormatInt(st.DiskLimit, 10), "B", false)
	}
	signals := r.Signals()
	for _, f := range [][3]string{
		{"quality.rtt", "rtt_milliseconds", "ms"}, {"quality.jitter", "jitter_milliseconds", "ms"}, {"quality.lossPct", "loss_percent", "%"}, {"quality.wanDown", "wan_down", "bool"}, {"quality.dnsDown", "dns_down", "bool"}, {"quality.ipv6Down", "ipv6_down", "bool"}, {"quality.redials", "redials_last_hour", ""}, {"alerts.active", "active_alerts", ""}, {"system.storagePct", "storage_percent", "%"}, {"system.storeFailed", "store_failed", "bool"}, {"system.collectorFailed", "collector_failed", "bool"}, {"nikki.down", "nikki_down", "bool"}, {"nikki.active", "nikki_connections", ""},
	} {
		v, ok := signals[f[0]]
		group, _, _ := strings.Cut(f[0], ".")
		if ok && has(group) && !math.IsNaN(v) && !math.IsInf(v, 0) {
			add(f[1], "", strconv.FormatFloat(v, 'g', -1, 64), f[2], f[2] == "bool")
		}
	}
	return out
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
