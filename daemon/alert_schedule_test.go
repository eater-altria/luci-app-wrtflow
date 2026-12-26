package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestAlertMinutePlan(t *testing.T) {
	for _, window := range []string{"day", "week", "month", "24h", "30d"} {
		h := newHistory(30)
		r := newRuntime(func() *History { return h.snapshot() }, nil)
		now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).Unix() - 30
		r.now = func() time.Time { return time.Unix(now, 0) }
		q := alertTestRule()
		q.Count = 2
		q.Conditions = []alertCondition{{Metric: "bytes", Direction: "down", Window: window, Threshold: 10}}
		a := &alertEngine{queue: make(chan alertJob, 64), work: make(chan struct{}, 1)}
		cfg := alertScheduleConfig(t, q)
		a.apply(r, cfg)
		for i := range 2 {
			if !h.add(Frame{now - 5, now, true, []Value{{"wan", Bytes{Down: 11}}}}) {
				t.Fatal("frame")
			}
			a.sample(r, Sample{})
			select {
			case <-a.work:
			default:
				t.Fatal("missing schedule")
			}
			if i == 0 && strings.HasPrefix(window, "2") {
				now++
			}
			a.evaluate(context.Background(), r, Sample{}, true)
			a.apply(r, cfg)
			if i == 0 && strings.HasPrefix(window, "2") {
				now--
			}
			now += 60
		}
		rolling := window == "24h" || window == "30d"
		if (a.Active == 1) != rolling || !rolling && a.States[q.ID].Hits != 1 {
			t.Error(window, a.Active, a.States[q.ID])
		}
	}
}

func TestAlertMinuteConcurrency(t *testing.T) {
	h := newHistory(2)
	h.add(Frame{95, 100, true, []Value{{"wan", Bytes{Down: 11}}}})
	r := newRuntime(func() *History { return h.snapshot() }, nil)
	now := int64(100)
	r.now = func() time.Time { return time.Unix(now, 0) }
	a := &alertEngine{work: make(chan struct{}, 1), queue: make(chan alertJob, 64)}
	q := alertTestRule()
	q.Count = 2
	q.Duration = 60
	q.Conditions = []alertCondition{{Metric: "bytes", Direction: "down", Window: "24h", Threshold: 10}}
	cfg := alertScheduleConfig(t, q)
	a.apply(r, cfg)
	for i := range 2 {
		a.sample(r, Sample{})
		select {
		case <-a.work:
		default:
			t.Fatal("schedule lost")
		}
		now++
		done := make(chan struct{}, 8)
		for range 8 {
			go func() { a.evaluate(context.Background(), r, Sample{}, true); done <- struct{}{} }()
		}
		for range 8 {
			<-done
		}
		if a.Active != i || a.States[q.ID].Hits != i+1 || a.States[q.ID].Seen != now-1 {
			t.Fatal(a.States)
		}
		cfg.Channels = []alertChannel{{Kind: "webhook", Enabled: true, URL: "https://example.invalid"}}
		a.apply(r, cfg)
		now += 59
	}
}

func TestAlertMixedPeriod(t *testing.T) {
	r := newRuntime(nil, nil)
	q := alertTestRule()
	q.Count = 2
	q.Any = true
	q.Conditions = append(q.Conditions, alertCondition{Metric: "bytes", Direction: "down", Window: "day", Threshold: 10})
	a := &alertEngine{}
	cfg := alertScheduleConfig(t, q)
	a.apply(r, cfg)
	q = cfg.Rules[0]
	at := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).Unix()
	a.step(r, q, at-30, true, true)
	a.step(r, q, at+30, true, true)
	if a.States[q.ID].Hits != 1 || a.States[q.ID].Since != at+30 {
		t.Fatal(a.States)
	}
	a.step(r, q, at+90, true, true)
	a.step(r, q, at+86400, false, false)
	if !a.States[q.ID].Active {
		t.Fatal("unknown at midnight recovered incident")
	}
	a.step(r, q, at+86460, false, true)
	if a.States[q.ID].Active || len(a.Alerts) != 2 || a.Alerts[1].Kind != "recover" {
		t.Fatal(a.Alerts)
	}
}

func alertScheduleConfig(t *testing.T, q alertRule) alertConfig {
	t.Helper()
	raw, err := json.Marshal(alertConfig{Zone: "UTC", Rules: []alertRule{q}})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := validateAlerts(raw)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.(alertConfig)
}
