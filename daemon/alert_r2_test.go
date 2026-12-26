package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestAlertR2Quality(t *testing.T) {
	for _, metric := range []string{"quality.publicIPChanged", "quality.pppoeRedials"} {
		t.Run(metric, func(t *testing.T) {
			q := alertTestRule()
			q.Conditions[0].Metric = metric
			r, m, now := alertFixture(t, alertConfig{Rules: []alertRule{q}})
			if metric == "quality.publicIPChanged" {
				for _, ev := range []Event{{Kind: "wan.ip", Key: "wan"}, {Kind: metric, Key: "invalid!"}} {
					m.Event(r, ev)
				}
				if len(m.Snapshot().(alertSnapshot).Alerts) != 0 {
					t.Fatal("unrelated event")
				}
				r.Emit(metric, "probe_1", metric, "info")
				e := <-r.notices
				m.Event(r, e)
				m.Event(r, e)
				v := m.Snapshot().(alertSnapshot)
				if len(v.Alerts) != 1 || v.Alerts[0].Key != "wan" || v.Active != 0 {
					t.Fatal(v)
				}
				for _, bad := range []func(*alertRule){func(q *alertRule) { q.Count = 2 }, func(q *alertRule) { q.Duration = 5 }, func(q *alertRule) { q.Conditions = append(q.Conditions, q.Conditions[0]) }} {
					x := q
					bad(&x)
					b, _ := json.Marshal(alertConfig{Rules: []alertRule{x}})
					if _, err := validateAlerts(b); err == nil {
						t.Fatal("accepted invalid event rule")
					}
				}
			} else {
				for i, values := range []map[string]float64{{"redials": 3}, {"pppoeRedials": 1}, {}, {"pppoeRedials": 0}} {
					*now += 5
					r.SetSignals("quality", values)
					m.Sample(r, Sample{})
					if m.Snapshot().(alertSnapshot).Active != []int{0, 1, 1, 0}[i] {
						t.Fatal(i)
					}
				}
			}
		})
	}
}

func TestAlertR2Baseline(t *testing.T) {
	for _, tc := range []struct {
		name     string
		coverage int64
		previous uint64
		reason   string
	}{
		{"boundary", 3240, 6480, ""}, {"partial", 3239, 6478, "coverage"}, {"zero", 3600, 0, "zero_base"}, {"missing", 0, 0, "coverage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHistory(30)
			h.tiers[0] = []Frame{{Start: 100, End: 100 + tc.coverage, Values: []Value{{"wan", Bytes{tc.previous, 0}}}}, {Start: 3700, End: 7300, Values: []Value{{"wan", Bytes{8280, 0}}}}}
			if tc.coverage == 0 {
				h.tiers[0] = h.tiers[0][1:]
			}
			calls := 0
			r := newRuntime(func() *History { calls++; return h }, nil)
			r.now = func() time.Time { return time.Unix(7300, 0) }
			a := &alertEngine{}
			q := alertTestRule()
			q.Conditions = append(q.Conditions, alertCondition{Metric: "deviation", Direction: "down", Threshold: 15}, alertCondition{Metric: "deviation", Direction: "up", Threshold: 1})
			a.apply(r, alertRoundConfig(t, []alertRule{q}))
			r.SetSignals("quality", map[string]float64{"wanDown": 0})
			a.evaluate(context.Background(), r, Sample{}, true)
			for range 2 {
				raw, err := a.read(context.Background(), r, "status", []byte("{}"))
				if err != nil {
					t.Fatal(err)
				}
				b, _ := json.Marshal(raw)
				var s struct {
					States map[string]struct {
						Seen      int64
						Baselines []struct {
							Direction, Reason                    string
							CurrentSeconds, PreviousSeconds      int64
							CurrentRate, PreviousRate, ChangePct *float64
						}
					}
				}
				if json.Unmarshal(b, &s) != nil || len(s.States["a"].Baselines) != 2 || s.States["a"].Seen != 7300 {
					t.Fatalf("missing evaluation: %s", b)
				}
				v := s.States["a"].Baselines[0]
				if v.Direction != "down" || v.CurrentSeconds != 3600 || v.PreviousSeconds != tc.coverage || v.CurrentRate == nil || *v.CurrentRate != 2.3 || v.Reason != tc.reason {
					t.Fatal(string(b))
				}
				if (v.PreviousRate == nil) != (tc.coverage == 0) || (v.ChangePct == nil) != (tc.reason != "") {
					t.Fatal(string(b))
				}
				if tc.reason == "" && (*v.ChangePct != 15 || *v.PreviousRate != 2) {
					t.Fatal(string(b))
				}
			}
			if calls != 1 {
				t.Fatal("repeated history read", calls)
			}
			b, _ := json.Marshal(a.snapshot())
			if strings.Contains(string(b), "baselines") {
				t.Fatal("persisted transient evidence")
			}
		})
	}
}

func TestAlertR2EvidenceLifecycle(t *testing.T) {
	r := newRuntime(func() *History { return newHistory(30) }, nil)
	r.now = func() time.Time { return time.Unix(7300, 0) }
	a := &alertEngine{}
	q := alertTestRule()
	q.Target = "g:unmatched"
	q.Conditions = []alertCondition{{Metric: "deviation", Direction: "total", Threshold: 30}}
	cfg := alertRoundConfig(t, []alertRule{q})
	a.apply(r, cfg)
	a.evaluate(context.Background(), r, Sample{}, true)
	v := a.copyState(false)
	if len(v.States["a"].Baselines) != 1 || v.States["a"].Baselines[0].Reason != "target" {
		t.Fatal(v)
	}
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), "unmatched") {
		t.Fatal("target leaked")
	}
	a.apply(r, cfg)
	if len(a.States["a"].Baselines) != 1 {
		t.Fatal("lost identical evaluation")
	}
	q.Target = "wan"
	a.apply(r, alertRoundConfig(t, []alertRule{q}))
	if len(a.States["a"].Baselines) != 0 {
		t.Fatal("stale evidence attached to new target")
	}
}

func TestAlertR2PublicDestination(t *testing.T) {
	r := newRuntime(nil, nil)
	q := alertTestRule()
	q.Conditions[0].Metric = "quality.publicIPChanged"
	a := &alertEngine{queue: make(chan alertJob, 1)}
	a.apply(r, alertRoundConfig(t, []alertRule{q}, alertChannel{Kind: "webhook", Enabled: true, URL: "https://example.invalid"}))
	a.event(r, Event{ID: 1, Kind: q.Conditions[0].Metric, Key: "private_probe", At: 500, Message: "untrusted"})
	select {
	case job := <-a.queue:
		if !strings.Contains(job.msg, "公网地址") || strings.Contains(job.msg, "private_probe") || strings.Contains(job.msg, "untrusted") {
			t.Fatal("unexpected public address notification")
		}
	default:
		t.Fatal("missing public address notification")
	}
}

func TestAlertR2GatewayBudget(t *testing.T) {
	app, _ := isolatedService(t)
	rules := make([]alertRule, 32)
	for i := range rules {
		q := alertTestRule()
		q.ID = fmt.Sprintf("hour%d", i)
		q.Conditions = nil
		for j := range 6 {
			q.Conditions = append(q.Conditions, alertCondition{Metric: "deviation", Direction: []string{"total", "down", "up"}[j%3], Threshold: 15})
		}
		rules[i] = q
	}
	cmd, err := json.Marshal(map[string]any{"version": 1, "method": "config.set", "args": map[string]any{"module": "alerts", "config": alertConfig{Rules: rules}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var reply apiResponse
	if err = json.Unmarshal(app.api.response(ctx, cmd, true), &reply); err != nil || reply.Error != "" {
		t.Fatal(err, reply.Error)
	}
	end := app.r.now().Unix()
	app.server.h.tiers[0] = []Frame{
		{Start: end - 7200, End: end - 3600, Values: []Value{{"wan", Bytes{3600, 3600}}}},
		{Start: end - 3600, End: end, Values: []Value{{"wan", Bytes{4140, 4140}}}},
	}
	m := app.r.modules["alerts"]
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx, app.r) }()
	defer func() { cancel(); <-done }()
	m.Sample(app.r, Sample{})
	for ctx.Err() == nil {
		out := app.api.response(ctx, []byte(`{"version":1,"method":"alerts.status","args":{}}`), false)
		var got struct {
			Data struct {
				Revision string
				Active   int
				States   map[string]alertState
			}
		}
		if err := json.Unmarshal(out, &got); err != nil || got.Data.Revision == "" {
			t.Fatal(err, string(out))
		}
		if got.Data.Active != 32 {
			time.Sleep(time.Millisecond)
			continue
		}
		if len(out) > 1<<20 || len(got.Data.States) != 32 {
			t.Fatal("status budget", len(out))
		}
		for _, v := range got.Data.States {
			if v.Seen != end || len(v.Baselines) != 6 {
				t.Fatal("missing evaluation")
			}
			for _, b := range v.Baselines {
				if b.ChangePct == nil || *b.ChangePct != 15 {
					t.Fatal("inconsistent comparison")
				}
			}
		}
		t.Logf("32 rules, 192 comparisons, %d bytes", len(out))
		return
	}
	t.Fatal(ctx.Err())
}
