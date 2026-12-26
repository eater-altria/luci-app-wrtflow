package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestAlertG08Rollback(t *testing.T) {
	for _, mode := range []string{"live", "restore", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			q := alertTestRule()
			q.Count = 2
			q.Conditions[0].Metric = "quality.pppoeRedials"
			cfg := alertConfig{Rules: []alertRule{q}}
			r, m, now := alertFixture(t, cfg)
			tick := func(at int64, valid bool, count float64) alertState {
				*now = at
				var signals map[string]float64
				if count >= 0 {
					signals = map[string]float64{"pppoeRedials": count}
				}
				r.SetSignals("quality", signals)
				s := Sample{Valid: valid, Seconds: 5}
				s.Start, s.End = at-5, at
				m.Sample(r, s)
				return m.Snapshot().(alertSnapshot).States[q.ID]
			}
			old := tick(10000, true, 2)
			if old.Hits != 1 || old.SampleEnd != 10000 {
				t.Fatal(old)
			}
			if mode != "live" {
				snap := m.Snapshot().(alertSnapshot)
				if mode == "legacy" {
					old.Seen, old.Hits, old.Since = 995, 0, 0
					snap.States[q.ID] = old
				}
				b, err := json.Marshal(snap)
				if err != nil {
					t.Fatal(err)
				}
				r, m, now = alertFixture(t, cfg)
				if err = m.Restore(b); err != nil {
					t.Fatal(err)
				}
			}
			if mode != "legacy" {
				tick(1000, false, -1)
				tick(1005, false, -1)
			}
			if v := tick(1010, true, 2); v.Hits != 1 || v.Active || v.SampleEnd != 1010 {
				t.Fatalf("first valid observation lost or stale streak retained: %+v", v)
			}
			if v := tick(1010, true, 2); v.Active || v.Hits != 1 {
				t.Fatal("duplicate counted")
			}
			active := tick(1015, true, 2)
			if !active.Active {
				t.Fatal("missed PPPoE incident")
			}
			ack, _ := json.Marshal(map[string]string{"id": q.ID, "incidentRef": active.IncidentRef})
			if _, err := m.Write(context.Background(), r, "ack", ack); err != nil {
				t.Fatal(err)
			}
			if v := tick(500, false, -1); !v.Active || !v.Ack || v.IncidentRef != active.IncidentRef || v.SampleEnd != 0 {
				t.Fatal(v)
			}
			if v := tick(505, true, 0); v.Active || v.Ack {
				t.Fatal("known zero did not recover")
			}
		})
	}
}

func TestAlertG08Baseline(t *testing.T) {
	h := newHistory(30)
	h.tiers[0] = []Frame{{Start: 100, End: 3700, Values: []Value{{"wan", Bytes{3600, 0}}}}, {Start: 3700, End: 7300, Values: []Value{{"wan", Bytes{7200, 0}}}}}
	now := int64(7300)
	calls := 0
	r := newRuntime(func() *History { calls++; return h }, nil)
	r.now = func() time.Time { return time.Unix(now, 0) }
	a := &alertEngine{}
	q := alertTestRule()
	q.Conditions = []alertCondition{{Metric: "deviation", Direction: "down", Threshold: 15}}
	a.apply(r, alertRoundConfig(t, []alertRule{q}))
	ctx := context.Background()
	a.evaluate(ctx, r, Sample{}, true)
	read := func() alertState {
		raw, err := a.read(ctx, r, "status", []byte("{}"))
		if err != nil {
			t.Fatal(err)
		}
		return raw.(alertSnapshot).States[q.ID]
	}
	before := read()
	if len(before.Baselines) != 1 || !before.Active {
		t.Fatal(before)
	}
	now = 2500
	after := read()
	if len(after.Baselines) != 0 || !after.Active || after.IncidentRef != before.IncidentRef {
		t.Fatalf("rollback status: %+v", after)
	}
	if len(a.States[q.ID].Baselines) != 1 || calls != 1 {
		t.Fatal("status mutated state or scanned history")
	}
	a.sample(r, Sample{})
	a.evaluate(ctx, r, Sample{}, true)
	if v := read(); v.Seen != now || len(v.Baselines) != 1 || v.Baselines[0].Reason != "coverage" || !v.Active {
		t.Fatal(v)
	}
}

func TestAlertG08PublishRollback(t *testing.T) {
	q := alertTestRule()
	q.Conditions[0].Metric = "quality.pppoeRedials"
	r, m, now := alertFixture(t, alertConfig{Rules: []alertRule{q}})
	r.order = []string{"alerts"}
	srv := &Server{h: newHistory(30)}
	base := *now
	publish := func(offset int64, valid bool, signals map[string]float64) {
		*now = base + offset
		r.SetSignals("quality", signals)
		srv.publish(r, Observation{Frame: Frame{Start: *now - 5, End: *now, Values: []Value{{"wan", Bytes{1, 2}}}}}, 5, true)
		if r.Latest().Valid != valid {
			t.Fatalf("unexpected sample validity at %d", offset)
		}
	}
	publish(10000, true, map[string]float64{"pppoeRedials": 0})
	publish(1000, false, nil)
	publish(1005, false, nil)
	srv.install(newHistory(30), 0, *now)
	for i := range 20 {
		publish(1010+5*int64(i), true, map[string]float64{"pppoeRedials": 2})
		snap := m.Snapshot().(alertSnapshot)
		if snap.Active != 1 || len(snap.Alerts) != 1 || snap.States[q.ID].SampleEnd != *now {
			t.Fatalf("lost valid sample %d", i)
		}
	}
}
