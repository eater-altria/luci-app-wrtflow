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
	if path != "" {
		h.URL = strings.TrimSuffix(h.URL, "/")
	}
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, e := http.NewRequestWithContext(ctx, method, h.URL+path, bytes.NewReader(body))
	if e != nil {
		return false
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
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false
	}
	data, e := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	return e == nil && len(data) <= 1<<20 && (out == nil || json.Unmarshal(data, out) == nil)
}
func (s *intService) sendMetrics(ctx context.Context, r *Runtime, c intConfig) {
	var b strings.Builder
	for _, p := range intPoints(r, c) {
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

func (s *intService) sendEvents(ctx context.Context, c intConfig, q <-chan Event) {
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-q:
			if !intEventName.MatchString(e.Kind) || !intEventName.MatchString(e.Level) {
				continue
			}
			if c.Webhook.Enabled {
				b, _ := json.Marshal(map[string]any{"id": e.ID, "at": e.At, "kind": e.Kind, "level": e.Level})
				s.record(ctx, "webhook", intRequest(ctx, c.Webhook, "", b, false, nil))
			}
			if c.Influx.Enabled {
				line := fmt.Sprintf("wrtflow_event,kind=%s,level=%s id=%di,at=%di\n", e.Kind, e.Level, e.ID, e.At)
				s.record(ctx, "influxEvents", intRequest(ctx, c.Influx, "", []byte(line), true, nil))
			}
		}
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
	Rows    []*intRow `json:"rows"`
}
type intConn struct {
	Download, Upload *uint64
	Chains           []string
}
type intProxy struct {
	Type    string
	All     []string
	History []struct{ Delay int }
}

func intInspect(ctx context.Context, h intEndpoint) *intView {
	var data struct{ Connections json.RawMessage }
	var connections []intConn
	if !intRequest(ctx, h, "/connections", nil, false, &data) || json.Unmarshal(data.Connections, &connections) != nil || len(connections) > 4096 {
		return nil
	}
	var meta struct{ Proxies map[string]intProxy }
	v := &intView{At: time.Now().Unix(), Rows: []*intRow{}, Active: len(connections)}
	if !intRequest(ctx, h, "/proxies", nil, false, &meta) || meta.Proxies == nil {
		v.Partial = true
		meta.Proxies = nil
	}
	byKey := map[string]*intRow{}
	for _, a := range connections {
		if a.Download == nil || a.Upload == nil {
			return nil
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
				if history := meta.Proxies[name].History; kind != "route" && len(history) > 0 && history[len(history)-1].Delay > 0 {
					row.Delay = history[len(history)-1].Delay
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
		if len(a.Chains) > 0 {
			node := a.Chains[0]
			p := meta.Proxies[node]
			switch strings.ToLower(p.Type) {
			case "direct":
				route = "direct"
			case "", "reject", "rejectdrop", "pass", "compatible":
				if node == "DIRECT" {
					route = "direct"
				}
			default:
				if p.All == nil {
					route = "proxy"
				}
			}
			add("node", node)
			seen := map[string]bool{}
			for _, g := range a.Chains[1:] {
				if seen[g] {
					continue
				}
				if meta.Proxies[g].All != nil {
					add("group", g)
					seen[g] = true
				} else if meta.Proxies[g].Type == "" {
					v.Partial = true
				}
			}
		}
		if route == "unknown" {
			v.Partial = true
		}
		add("route", route)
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
		r.SetSignals("nikki", map[string]float64{"down": 0, "active": float64(v.Active)})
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
