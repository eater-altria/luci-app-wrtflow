package main

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestAlertDelayedObservation(t *testing.T) {
	const key = "d:02:00:00:00:00:01"
	for _, metric := range []string{"rate", "quality.wanDown", "offline"} {
		h := newHistory(30)
		now := int64(100)
		r := newRuntime(func() *History { return h.snapshot() }, nil)
		r.now = func() time.Time { return time.Unix(now, 0) }
		a := &alertEngine{work: make(chan struct{}, 1)}
		q := alertTestRule()
		q.Target = "g:home"
		extra := alertCondition{Metric: metric, Threshold: 1}
		if metric == "rate" {
			extra.Direction = "down"
		}
		if metric == "offline" {
			q.Target = key
		}
		q.Conditions = []alertCondition{{Metric: "bytes", Direction: "down", Window: "24h", Threshold: 10}, extra}
		a.apply(r, alertScheduleConfig(t, q))
		tick := func(amount uint64, state string, down float64) Sample {
			s := Sample{Observation: Observation{Frame: Frame{now - 5, now, true, []Value{{key, Bytes{Down: amount}}}}}, Valid: true, Seconds: 5}
			if !h.add(s.Frame) {
				t.Fatal("frame")
			}
			r.SetDevices([]DeviceInfo{{Key: key, State: state, Group: "home"}})
			r.SetSignals("quality", map[string]float64{"wanDown": down})
			a.sample(r, s)
			return s
		}
		tick(20, "offline", 0)
		now += 5
		later := tick(0, "online", 1)
		select {
		case <-a.work:
		default:
			t.Fatal("not scheduled")
		}
		a.evaluate(context.Background(), r, later, true)
		if a.States[q.ID].Seen != 100 || a.States[q.ID].Active != (metric != "quality.wanDown") {
			t.Errorf("%s %+v", metric, a.States[q.ID])
		}
	}
}
func TestAlertCounterRetention(t *testing.T) {
	a := &alertEngine{}
	for i := range 40 {
		ch := alertChannel{Kind: fmt.Sprintf("relay%d", i), Enabled: true}
		a.cfg.Channels = []alertChannel{{Kind: "webhook", Enabled: true}, ch}
		if i == 0 {
			a.finishLocked("webhook", nil, true, false)
		}
		a.finishLocked(ch.Kind, nil, true, false)
	}
	raw, err := json.Marshal(a.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	b := &alertEngine{}
	if err = b.restore(raw); err != nil {
		t.Fatal(len(a.Channels), err)
	}
	if b.Sent != 41 || len(b.Channels) > 32 || b.Channels["webhook"].Sent != 1 || b.Channels["relay39"].Sent != 1 {
		t.Fatal(b.Channels)
	}
}
func TestAlertLegacyCounters(t *testing.T) {
	old := alertSnapshot{Sent: 40, Channels: map[string]alertCounts{}}
	for i := range 40 {
		old.Channels[fmt.Sprintf("relay%02d", i)] = alertCounts{Sent: 1}
	}
	raw, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	a := &alertEngine{cfg: alertConfig{Channels: []alertChannel{{Kind: "relay00", Enabled: true}}}}
	if err = a.restore(raw); err != nil {
		t.Fatal(err)
	}
	if a.Sent != 40 || len(a.Channels) != 32 || a.Channels["relay00"].Sent != 1 {
		t.Fatal(a.Channels)
	}
}

func TestAlertTestOverflowPublished(t *testing.T) {
	a := &alertEngine{queue: make(chan alertJob, 64)}
	r := newRuntime(nil, nil)
	a.apply(r, alertConfig{Channels: []alertChannel{{Kind: "webhook", Enabled: true, URL: "https://example.invalid"}}})
	for i := range 65 {
		_, err := a.write(context.Background(), r, "test", []byte(`{"kind":"webhook"}`))
		if (err != nil) != (i == 64) {
			t.Fatal(i, err)
		}
	}
	if r.Signals()["alerts.dropped"] != 1 || a.Dropped != 1 {
		t.Fatal(r.Signals(), a.Dropped)
	}
}

func TestAlertEditorRevision(t *testing.T) {
	app, _ := isolatedService(t)
	call := func(method string, args map[string]any, want string) map[string]any {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"version": 1, "method": method, "args": args})
		if err != nil {
			t.Fatal(err)
		}
		var reply apiResponse
		buf := app.api.response(context.Background(), raw, method != "alerts.status")
		if err = json.Unmarshal(buf, &reply); err != nil || reply.Error != want {
			t.Fatalf("%s: got %s, want %s (%v)", method, reply.Error, want, err)
		}
		data, _ := reply.Data.(map[string]any)
		return data
	}
	configure := func(name string) string {
		q := alertTestRule()
		q.Name = name
		c := alertConfig{Rules: []alertRule{q}, Channels: []alertChannel{{Kind: "webhook", Enabled: true, URL: "https://example.invalid/" + name}}}
		result := call("config.set", map[string]any{"module": "alerts", "config": c}, "")
		version, _ := result["revision"].(string)
		if version == "" {
			t.Fatal("missing revision")
		}
		return version
	}
	old := configure("OLD")
	current := configure("NEW")
	if current == old {
		t.Fatal("revision unchanged")
	}
	app.r.SetSignals("quality", map[string]float64{"wanDown": 1})
	mod := app.r.modules["alerts"]
	mod.Sample(app.r, Sample{})
	status := call("alerts.status", map[string]any{}, "")
	if rev, ok := status["revision"]; !ok || rev != current {
		t.Fatal("mismatched status revision")
	}
	actions := map[string]map[string]any{
		"alerts.ack":  {"id": "a", "incidentRef": status["states"].(map[string]any)["a"].(map[string]any)["incidentRef"]},
		"alerts.mute": {"id": "a", "seconds": 3600},
		"alerts.test": {"kind": "webhook"},
	}
	for method, args := range actions {
		args["revision"] = old
		call(method, args, "config_changed")
	}
	state := mod.Snapshot().(alertSnapshot).States["a"]
	if !state.Active || state.Ack || state.Mute != 0 {
		t.Fatal(state)
	}
	// No sender is started in this service fixture.
	for method, args := range actions {
		args["revision"] = current
		call(method, args, "")
	}
	state = mod.Snapshot().(alertSnapshot).States["a"]
	if !state.Ack || state.Mute == 0 {
		t.Fatal(state)
	}
}
