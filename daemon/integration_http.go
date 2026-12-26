package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

func intRequest(ctx context.Context, h intEndpoint, path string, body []byte, line bool, out any) bool {
	return intExchange(ctx, h, path, body, line, func(reader io.Reader) string {
		if out == nil {
			_, err := io.Copy(io.Discard, reader)
			if err != nil {
				return "invalid"
			}
			return ""
		}
		if json.NewDecoder(reader).Decode(out) != nil {
			return "invalid"
		}
		return ""
	}) == ""
}
func intExchange(ctx context.Context, h intEndpoint, path string, body []byte, line bool, read func(io.Reader) string) string {
	if path != "" {
		h.URL = strings.TrimSuffix(h.URL, "/")
	}
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, e := http.NewRequestWithContext(ctx, method, h.URL+path, bytes.NewReader(body))
	if e != nil {
		return "unreachable"
	}
	auth := "Bearer "
	if line {
		auth = "Token "
		req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	} else if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if h.Token != "" {
		req.Header.Set("Authorization", auth+h.Token)
	}
	client := http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 16384}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return "unreachable"
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return "auth"
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "http"
	}
	limited := &io.LimitedReader{R: resp.Body, N: 1<<20 + 1}
	result := read(limited)
	if limited.N == 0 {
		return "limit"
	}
	return result
}
func (s *intService) sendMetrics(ctx context.Context, r *Runtime, c intConfig) {
	points, err := intPushPoints(ctx, r, c, false)
	if err != nil {
		s.record(ctx, "influx", false)
		return
	}
	var b strings.Builder
	for _, p := range points {
		b.WriteString("wrtflow,metric=" + p.name)
		if p.key != "" {
			b.WriteString(",entity=" + p.key)
		}
		b.WriteString(" value=" + p.value + "\n")
	}
	if b.Len() > 0 {
		s.record(ctx, "influx", intRequest(ctx, c.Influx, "", []byte(b.String()), true, nil))
	}
}

var intEventName = regexp.MustCompile("^[a-zA-Z0-9_.-]{1,64}$")

type intOutput struct {
	boundary        uint64
	endpoint        intEndpoint
	queue           []Event
	wake            chan struct{}
	cancel          context.CancelFunc
	failed, dropped uint64
}

func (s *intService) sendEvents(ctx context.Context, name string, o *intOutput) {
	for ctx.Err() == nil {
		s.Lock()
		if len(o.queue) == 0 {
			s.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-o.wake:
			}
			continue
		}
		e, h := o.queue[0], o.endpoint
		o.queue = o.queue[1:]
		call, cancel := context.WithCancel(ctx)
		o.cancel = cancel
		s.Unlock()
		var b []byte
		if name == "webhook" {
			b, _ = json.Marshal(map[string]any{"id": e.ID, "at": e.At, "kind": e.Kind, "level": e.Level})
		} else {
			b = []byte(fmt.Sprintf("wrtflow_event,kind=%s,level=%s id=%di,at=%di\n", e.Kind, e.Level, e.ID, e.At))
		}
		ok := intRequest(call, h, "", b, name == "influxEvents", nil)
		s.Lock()
		if call.Err() != nil {
			if !ok {
				o.dropped++
				s.dropped++
			}
		} else {
			if !ok {
				o.failed++
			}
			s.status[name] = intAttempt{time.Now().Unix(), ok}
		}
		cancel()
		o.cancel = nil
		s.Unlock()
	}
}

type intRow struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Bytes
	Active int `json:"active"`
	Delay  int `json:"delay,omitempty"`
}
type intView struct {
	At      int64     `json:"at"`
	Active  int       `json:"active"`
	Partial bool      `json:"partial"`
	Issue   string    `json:"issue,omitempty"`
	Unknown bool      `json:"unknown,omitempty"`
	Rows    []*intRow `json:"rows"`
}
type intProxy struct {
	Type  string
	Group bool
	Delay int
}

// Bound decoder read-ahead as well as the number of retained items. A large
// object cannot force the decoder to buffer the full response.
func intCollection(reader io.Reader, key string, limit int, visit func(string, json.RawMessage)) string {
	const recordLimit = 32 << 10
	budget := &io.LimitedReader{R: reader, N: recordLimit}
	d := json.NewDecoder(budget)
	d.UseNumber()
	invalid := func() string {
		if budget.N == 0 {
			return "limit"
		}
		return "invalid"
	}
	if t, e := d.Token(); e != nil || t != json.Delim('{') {
		return invalid()
	}
	found := false
	var raw json.RawMessage
	for fields := 0; d.More(); fields++ {
		if fields >= 32 {
			return "limit"
		}
		budget.N = recordLimit
		k, e := d.Token()
		if e != nil {
			return invalid()
		}
		if k != key {
			if d.Decode(&raw) != nil {
				return invalid()
			}
			continue
		}
		if found {
			return "invalid"
		}
		found = true
		start, e := d.Token()
		if e != nil {
			return invalid()
		}
		// Mihomo may encode an idle connection list as null. Continue
		// parsing the object to reject duplicate keys and malformed tails.
		if key == "connections" && start == nil {
			continue
		}
		object := key == "proxies"
		if object && start != json.Delim('{') || !object && start != json.Delim('[') {
			return "invalid"
		}
		for i := 0; d.More(); i++ {
			if i >= limit {
				return "limit"
			}
			budget.N = recordLimit
			name := ""
			if object {
				tok, err := d.Token()
				if err != nil {
					return invalid()
				}
				name, _ = tok.(string)
			}
			if d.Decode(&raw) != nil {
				return invalid()
			}
			if len(raw) > recordLimit {
				return "limit"
			}
			visit(name, raw)
		}
		if _, err := d.Token(); err != nil {
			return invalid()
		}
	}
	if _, err := d.Token(); err != nil || !found {
		return invalid()
	}
	if _, err := d.Token(); err != io.EOF || budget.N == 0 {
		return invalid()
	}
	return ""
}

func intArray(raw json.RawMessage, limit int, visit func(*json.Decoder) bool) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return true
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('[') {
		return false
	}
	for i := 0; d.More(); i++ {
		if i >= limit || !visit(d) {
			return false
		}
	}
	return true
}
func intInspect(ctx context.Context, h intEndpoint) *intView {
	v := &intView{At: time.Now().Unix(), Rows: []*intRow{}}
	meta := map[string]intProxy{}
	issue := intExchange(ctx, h, "/proxies", nil, false, func(reader io.Reader) string {
		return intCollection(reader, "proxies", 512, func(name string, raw json.RawMessage) {
			var row struct {
				Type         string
				All, History json.RawMessage
			}
			if len(name) > 128 || name == "" || json.Unmarshal(raw, &row) != nil || len(row.Type) > 64 {
				v.Partial = true
				return
			}
			p := intProxy{Type: row.Type, Group: len(row.All) > 0 && row.All[0] == '['}
			if !intArray(row.History, 64, func(d *json.Decoder) bool {
				var item struct{ Delay int }
				if d.Decode(&item) != nil {
					return false
				}
				p.Delay = item.Delay
				return true
			}) {
				v.Partial = true
				p.Delay = 0
			}
			meta[name] = p
		})
	})
	if issue != "" {
		v.Partial = true
		v.Issue = issue
	}
	byKey := map[string]*intRow{}
	issue = intExchange(ctx, h, "/connections", nil, false, func(reader io.Reader) string {
		return intCollection(reader, "connections", 4096, func(_ string, raw json.RawMessage) {
			var a struct {
				Download, Upload *uint64
				Chains           json.RawMessage
			}
			if !uniqueJSON(raw) || json.Unmarshal(raw, &a) != nil || a.Download == nil || a.Upload == nil {
				v.Partial, v.Unknown, v.Issue = true, true, "invalid"
				return
			}
			// Keep confirmed rows even when the complete connection count is unknown.
			// Missing routing metadata only affects classification.
			v.Active++
			var chain []string
			if !intArray(a.Chains, 16, func(d *json.Decoder) bool {
				var name string
				if d.Decode(&name) != nil || len(name) > 128 {
					return false
				}
				chain = append(chain, name)
				return true
			}) {
				v.Partial = true
			}
			add := func(kind, name string) {
				key := kind + "\x00" + name
				row := byKey[key]
				if row == nil {
					if len(name) > 128 || name == "" || strings.IndexFunc(name, unicode.IsControl) >= 0 || h.Token != "" && strings.Contains(name, h.Token) || len(v.Rows) >= 128 && kind != "route" {
						v.Partial = true
						return
					}
					row = &intRow{Kind: kind, Name: name}
					byKey[key] = row
					v.Rows = append(v.Rows, row)
					if delay := meta[name].Delay; kind != "route" && delay > 0 {
						row.Delay = delay
					}
				}
				if ^row.Down < *a.Download || ^row.Up < *a.Upload {
					v.Partial = true
					return
				}
				row.Active++
				row.Down += *a.Download
				row.Up += *a.Upload
			}
			route := "unknown"
			if len(chain) > 0 {
				node := chain[0]
				p := meta[node]
				switch strings.ToLower(p.Type) {
				case "direct":
					route = "direct"
				case "", "reject", "rejectdrop", "pass", "compatible":
					if node == "DIRECT" {
						route = "direct"
					}
				default:
					if !p.Group {
						route = "proxy"
					}
				}
				add("node", node)
				seen := map[string]bool{}
				for _, g := range chain[1:] {
					if seen[g] {
						continue
					}
					if meta[g].Group {
						add("group", g)
						seen[g] = true
					} else if meta[g].Type == "" {
						v.Partial = true
					}
				}
			}
			if route == "unknown" {
				v.Partial = true
			}
			add("route", route)
		})
	})
	if issue == "unreachable" {
		return nil
	}
	if issue != "" {
		v.Issue = issue
		v.Partial = true
		v.Unknown = true
	}
	sort.SliceStable(v.Rows, func(i, j int) bool { return v.Rows[i].Kind > v.Rows[j].Kind })
	return v
}
func (s *intService) poll(ctx context.Context, r *Runtime, h intEndpoint) {
	s.report(ctx, r, intLocal(ctx), intInspect(ctx, h))
}
func (s *intService) report(ctx context.Context, r *Runtime, local *bool, v *intView) {
	s.Lock()
	if ctx.Err() != nil {
		s.Unlock()
		return
	}
	old, known := s.status["nikki"]
	s.local = local
	s.view = v
	s.status["nikki"] = intAttempt{time.Now().Unix(), v != nil}
	if v == nil {
		r.SetSignals("nikki", map[string]float64{"down": 1})
	} else {
		signals := map[string]float64{"down": 0}
		if !v.Unknown {
			signals["active"] = float64(v.Active)
		}
		r.SetSignals("nikki", signals)
	}
	s.Unlock()
	if v == nil && (!known || old.OK) {
		r.Emit("nikki.down", "nikki", "Mihomo controller unavailable", "warning")
	} else if v != nil && known && !old.OK {
		r.Emit("nikki.up", "nikki", "Mihomo controller recovered", "info")
	}
}
func intLocal(ctx context.Context) *bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ubus", "call", "service", "list", `{"name":"nikki"}`)
	p, e := cmd.StdoutPipe()
	if e != nil || cmd.Start() != nil {
		return nil
	}
	b, e := io.ReadAll(io.LimitReader(p, 65537))
	p.Close()
	if cmd.Wait() != nil || e != nil || len(b) > 65536 {
		return nil
	}
	return intRunning(b)
}
func intRunning(b []byte) *bool {
	var v struct {
		Nikki struct {
			Instances struct{ Nikki struct{ Running *bool } }
		}
	}
	if json.Unmarshal(b, &v) != nil {
		return nil
	}
	return v.Nikki.Instances.Nikki.Running
}
