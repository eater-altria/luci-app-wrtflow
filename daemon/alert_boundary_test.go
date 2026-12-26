package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestAlertTLSLifetime(t *testing.T) {
	for _, disable := range []bool{false, true} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		ln.(*net.TCPListener).SetDeadline(time.Now().Add(2 * time.Second))
		ch := alertChannel{Kind: "webhook", Enabled: true, URL: "https://" + ln.Addr().String()}
		a := &alertEngine{queue: make(chan alertJob, 64)}
		r := newRuntime(nil, nil)
		a.apply(r, alertConfig{Channels: []alertChannel{ch}})
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		done := make(chan struct{})
		if disable {
			for range 64 {
				a.enqueue("webhook", "test")
			}
			go func() { defer close(done); a.deliver(ctx, r, alertSenders) }()
		} else {
			go func() {
				defer close(done)
				call, stop := context.WithTimeout(ctx, 250*time.Millisecond)
				defer stop()
				alertHTTP(call, ch, "test")
			}()
		}
		c, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetReadDeadline(time.Now().Add(time.Second))
		if _, err = c.Read(make([]byte, 4096)); err != nil {
			t.Fatal(err)
		}
		if disable {
			a.apply(r, alertConfig{})
		} else {
			<-done
		}
		c.SetReadDeadline(time.Now().Add(350 * time.Millisecond))
		if _, err = io.Copy(io.Discard, c); err != nil {
			t.Errorf("disable=%v handshake stayed open: %v", disable, err)
		}
		cancel()
		<-done
	}
}
func TestAlertRestoreIdentity(t *testing.T) {
	q := alertTestRule()
	c := alertChannel{Kind: "webhook", Enabled: true, URL: "https://old.invalid/private"}
	cfg := alertConfig{Rules: []alertRule{q}, Channels: []alertChannel{c}}
	r, m, _ := alertFixture(t, cfg)
	r.SetSignals("quality", map[string]float64{"wanDown": 1})
	m.Sample(r, Sample{})
	raw, _ := json.Marshal(m.Snapshot())
	if strings.Contains(string(raw), "private") {
		t.Fatal("destination in snapshot")
	}
	for _, before := range []bool{true, false} {
		for _, change := range []string{"none", "rule", "channel", "legacy"} {
			next := alertConfig{Rules: []alertRule{alertTestRule()}, Channels: []alertChannel{c}}
			state := raw
			switch change {
			case "rule":
				next.Rules[0].Conditions[0].Metric = "system.storeFailed"
			case "channel":
				next.Channels[0].URL = "https://new.invalid"
			case "legacy":
				state = []byte(`{"states":{"a":{"active":true,"opened":true,"last":123}}}`)
			}
			r2, m2, n := alertFixture(t, next)
			if before {
				m2 = factories["alerts"]()
			}
			if err := m2.Restore(state); err != nil {
				t.Fatal(err)
			}
			if before {
				b, _ := json.Marshal(next)
				v, err := m2.Validate(b)
				if err != nil {
					t.Fatal(err)
				}
				m2.Apply(r2, v)
			}
			s := m2.Snapshot().(alertSnapshot).States["a"]
			switch change {
			case "rule", "legacy":
				if s.Active || s.Opened || s.Last != 0 {
					t.Errorf("%s stale rule %+v", change, s)
				}
			case "channel":
				if !s.Active || s.Opened || s.Last != 0 {
					t.Errorf("stale delivery %+v", s)
				}
			case "none":
				if !s.Active || !s.Opened || s.Last == 0 {
					t.Error("unchanged state lost")
				}
			}
			r2.SetSignals("quality", map[string]float64{"wanDown": 0})
			r2.SetSignals("system", map[string]float64{"storeFailed": 0})
			*n += 5
			m2.Sample(r2, Sample{})
			v := m2.Snapshot().(alertSnapshot)
			if change == "channel" && (len(v.Alerts) != 2 || !v.Alerts[1].Suppressed) {
				t.Error("orphan recovery")
			}
			if change == "none" && (len(v.Alerts) != 2 || v.Alerts[1].Suppressed) {
				t.Error("lost valid recovery")
			}
		}
	}
}
func TestAlertScope(t *testing.T) {
	for _, target := range []string{"d:00:11:22:33:44:55", "g:lab"} {
		q := alertTestRule()
		q.Target = target
		b, _ := json.Marshal(alertConfig{Rules: []alertRule{q}})
		if _, err := validateAlerts(b); err == nil {
			t.Error("allowed global rule for", target)
		}
		q.Any = true
		q.Conditions = append(q.Conditions, alertCondition{Metric: "rate", Direction: "total", Threshold: 1})
		r, m, n := alertFixture(t, alertConfig{Rules: []alertRule{q}})
		r.SetSignals("quality", map[string]float64{"wanDown": 1})
		m.Sample(r, Sample{})
		if m.Snapshot().(alertSnapshot).Active != 0 {
			t.Error("missing target attributed", target)
		}
		r.SetDevices([]DeviceInfo{{Key: "d:00:11:22:33:44:55", Group: "lab"}})
		*n += 5
		m.Sample(r, Sample{})
		v := m.Snapshot().(alertSnapshot)
		if v.Active != 1 || !strings.Contains(v.Alerts[0].Message, "全局") {
			t.Error("mixed scope evidence missing", target)
		}
	}
}
func TestAlertDistinctEvents(t *testing.T) {
	q := alertTestRule()
	q.Conditions[0].Metric = "wan.ip"
	r, m, n := alertFixture(t, alertConfig{Rules: []alertRule{q}})
	for _, id := range []uint64{1, 2, 3, 2} {
		key := "wan"
		if id == 3 {
			key = "wan2"
		}
		m.Event(r, Event{At: *n, Key: key, Kind: "wan.ip", ID: id})
	}
	if v := m.Snapshot().(alertSnapshot); len(v.Alerts) != 3 {
		t.Fatalf("got %d events", len(v.Alerts))
	}
}
func TestAlertCivilBoundary(t *testing.T) {
	for _, tc := range []struct{ zone, window, date, want string }{
		{"America/Sao_Paulo", "day", "2018-11-04", "2018-11-04 01:00"},
		{"America/Asuncion", "month", "2017-10-05", "2017-10-01 01:00"},
		{"UTC", "week", "2026-01-01", "2025-12-29 00:00"},
		{"America/Havana", "day", "2020-11-01", "2020-11-01 00:00"},
	} {
		loc, err := time.LoadLocation(tc.zone)
		if err != nil {
			t.Fatal(err)
		}
		at, err := time.ParseInLocation("2006-01-02 15:04", tc.date+" 15:00", loc)
		if err != nil {
			t.Fatal(err)
		}
		if got := time.Unix(alertStart(at, tc.window), 0).In(loc).Format("2006-01-02 15:04"); got != tc.want {
			t.Error(tc.zone, got, "want", tc.want)
		}
	}
}

func TestAlertSnapshotPrivateVersions(t *testing.T) {
	cfg := alertConfig{Rules: []alertRule{alertTestRule()}, Channels: []alertChannel{
		{Kind: "ha", Enabled: true, URL: "https://ha.invalid", Token: "fixture-ha"},
		{Kind: "gotify", Enabled: true, URL: "https://gotify.invalid", Token: "fixture-gotify"},
	}}
	r, m, _ := alertFixture(t, cfg)
	r.SetSignals("quality", map[string]float64{"wanDown": 1})
	m.Sample(r, Sample{})
	raw, _ := json.Marshal(m.Snapshot())
	if strings.Contains(string(raw), "fixture") || strings.Contains(string(raw), ".invalid") {
		t.Fatal("credential in snapshot")
	}
	status, err := m.Read(context.Background(), r, "status", []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(status)
	if strings.Contains(string(b), "Version") {
		t.Fatal("private versions in status")
	}
	cfg.Channels[0], cfg.Channels[1] = cfg.Channels[1], cfg.Channels[0]
	for _, changed := range []bool{false, true} {
		if changed {
			cfg.Channels[0].Token = "rotated"
		}
		_, next, _ := alertFixture(t, cfg)
		if err := next.Restore(raw); err != nil {
			t.Fatal(err)
		}
		if next.Snapshot().(alertSnapshot).States["a"].Opened == changed {
			t.Error("incorrect destination identity")
		}
	}
}

func TestAlertMergedMemberLifecycle(t *testing.T) {
	const a = "d:00:11:22:33:44:01"
	const b = "d:00:11:22:33:44:02"
	const group = "g:客厅"
	split := []DeviceInfo{{Key: a, Members: []string{a}, State: "online", Group: "客厅"}, {Key: b, Members: []string{b}, State: "offline"}}
	merged := []DeviceInfo{{Key: a, Members: []string{a, b}, State: "online", Group: "客厅"}}
	rate := alertTestRule()
	rate.Target = b
	rate.Conditions = []alertCondition{{Metric: "rate", Direction: "down", Threshold: 15}}
	offline := alertTestRule()
	offline.Target = b
	offline.ID = "offline"
	offline.Conditions = []alertCondition{{Metric: "offline", Threshold: 1}}
	grouped := rate
	grouped.Target = group
	grouped.ID = "room"
	cfg := alertConfig{Rules: []alertRule{rate, offline, grouped}, Channels: []alertChannel{{Kind: "webhook", Enabled: true, URL: "https://example.invalid"}}}
	r, m, now := alertFixture(t, cfg)
	tick := func(devices []DeviceInfo) {
		*now += 5
		r.SetDevices(devices)
		f := Frame{Start: *now - 5, End: *now, Clients: true, Values: []Value{{a, Bytes{75, 1}}, {b, Bytes{25, 2}}}}
		if len(devices) == 2 {
			f.Values = f.Values[:1]
		}
		m.Sample(r, Sample{Valid: true, Seconds: 5, Observation: Observation{Frame: f}})
	}
	history := func(key string) []alertEntry {
		t.Helper()
		var v struct{ Alerts []alertEntry }
		if err := r.Read(context.Background(), "alerts.history", map[string]string{"key": key}, &v); err != nil {
			t.Fatal(key, err)
		}
		for _, e := range v.Alerts {
			if e.Key != key {
				t.Fatal("history leaked across keys", e.Key, key)
			}
		}
		return v.Alerts
	}
	tick(split)
	tick(merged)
	tick(merged)
	if rows := history(b); len(rows) != 3 || rows[0].Kind != "recover" || rows[0].ID != "offline" || rows[1].ID != rate.ID || rows[1].Kind != "open" {
		t.Fatalf("member lifecycle after merge %+v", rows)
	}
	if rows := history(group); len(rows) != 1 || rows[0].ID != "room" {
		t.Fatalf("group history %+v", rows)
	}
	if len(history(a)) != 0 || len(history("g:other")) != 0 {
		t.Fatal("history duplicated across targets")
	}
	raw, _ := json.Marshal(m.Snapshot())
	prev := *now
	r, m, now = alertFixture(t, cfg)
	*now = prev
	if err := m.Restore(raw); err != nil {
		t.Fatal(err)
	}
	tick(nil)
	if r.Signals()["alerts.active"] != 2 {
		t.Fatal("missing directory emitted recovery")
	}
	tick(split)
	rows := history(b)
	if len(rows) != 5 || rows[1].ID != rate.ID || rows[1].Kind != "recover" || rows[1].Suppressed || rows[0].ID != "offline" || rows[0].Kind != "open" {
		t.Fatalf("member lifecycle after split %+v", rows)
	}
	if len(history(group)) != 1 {
		t.Fatal("group history lost after restart")
	}
}
func TestAlertMergedHistoryTotals(t *testing.T) {
	const a = "d:00:11:22:33:44:01"
	const b = "d:00:11:22:33:44:02"
	devices := []DeviceInfo{{Key: a, Members: []string{a, b, a}, State: "online", Group: "home"}}
	h := newHistory(30)
	h.tiers[0] = []Frame{{Start: 100, End: 105, Clients: true, Values: []Value{{a, Bytes{75, 1}}, {b, Bytes{25, 2}}}}}
	e := alertEval{ctx: context.Background(), h: h, devices: devices, t: time.Unix(105, 0), meters: map[string]alertMeter{}, cache: map[alertSpan]alertBin{}}
	var rules []alertRule
	for _, k := range []string{a, b, "g:home"} {
		rules = append(rules, alertRule{Target: k, Conditions: []alertCondition{{Metric: "bytes", Window: "24h", Direction: "total", Threshold: 103}}})
	}
	e.aggregate(rules)
	for _, q := range rules {
		bin := e.bin(q.Target, 105-86400, 105)
		if bin.seconds != 5 || bin.b != (Bytes{100, 3}) || e.meters[q.Target].offline != 0 {
			t.Errorf("target %s got %+v", q.Target, bin)
		}
	}
}
