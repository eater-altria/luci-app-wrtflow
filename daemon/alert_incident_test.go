package main

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestAlertIncidentGateway(t *testing.T) {
	app, opts := isolatedService(t)
	call := func(method string, args map[string]any, want string) map[string]any {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"version": 1, "method": method, "args": args})
		if err != nil {
			t.Fatal(err)
		}
		var reply apiResponse
		buf := app.api.response(context.Background(), raw, method != "alerts.status")
		if err = json.Unmarshal(buf, &reply); err != nil || reply.Error != want {
			t.Fatalf("%s: got %q, want %q (%v)", method, reply.Error, want, err)
		}
		data, _ := reply.Data.(map[string]any)
		return data
	}
	call("config.set", map[string]any{"module": "alerts", "config": alertConfig{Rules: []alertRule{alertTestRule()}}}, "")
	tick := func(v float64) {
		app.r.SetSignals("quality", map[string]float64{"wanDown": v})
		app.r.modules["alerts"].Sample(app.r, Sample{})
	}
	status := func() (string, string, bool) {
		t.Helper()
		out := call("alerts.status", map[string]any{}, "")
		state := out["states"].(map[string]any)["a"].(map[string]any)
		ref, _ := state["incidentRef"].(string)
		return out["revision"].(string), ref, state["ack"].(bool)
	}
	restart := func() {
		if err := app.r.Checkpoint("alerts"); err != nil {
			t.Fatal(err)
		}
		var err error
		app, err = newService(context.Background(), opts, app.r.now)
		if err != nil {
			t.Fatal(err)
		}
	}
	// The fixture clock stays fixed through two different incidents.
	tick(1)
	rev, first, _ := status()
	call("alerts.ack", map[string]any{"id": "a", "revision": rev}, "invalid_arguments")
	args := map[string]any{"id": "a", "revision": rev, "incidentRef": first}
	tick(0)
	if _, ref, _ := status(); ref != "" {
		t.Fatal("inactive reference")
	}
	call("alerts.ack", args, "incident_changed")
	tick(1)
	rev2, second, ack := status()
	if rev2 != rev || first == "" || second == "" || first == second || ack {
		t.Fatal("incident not rotated")
	}
	call("alerts.ack", args, "incident_changed")
	if _, _, ack := status(); ack {
		t.Fatal("stale ack applied")
	}
	restart()
	rev3, ref, ack := status()
	if ref != second || ack || rev3 == rev {
		t.Fatal("restart lost incident")
	}
	args["incidentRef"] = second
	call("alerts.ack", args, "config_changed")
	args["revision"] = rev3
	call("alerts.ack", args, "")
	restart()
	if _, ref, ack := status(); ref != second || !ack {
		t.Fatal("lost acknowledgement")
	}
}

func TestAlertStartupCounters(t *testing.T) {
	app, opts := isolatedService(t)
	raw := []byte(`{"module":"alerts","config":{"channels":[{"enabled":true,"kind":"bark","url":"https://fixture.invalid","token":"fixture"}]}}`)
	if _, err := app.api.call(context.Background(), apiRequest{1, "config.set", raw}, true); err != nil {
		t.Fatal(err)
	}
	v := alertSnapshot{Channels: map[string]alertCounts{"bark": {Sent: 9}}, Sent: 9}
	for i := range 32 {
		v.Channels[fmt.Sprintf("relay%02d", i)] = alertCounts{}
	}
	if err := app.r.state.write("alerts", v); err != nil {
		t.Fatal(err)
	}
	next, err := newService(context.Background(), opts, app.r.now)
	if err != nil {
		t.Fatal(err)
	}
	got := next.r.modules["alerts"].Snapshot().(alertSnapshot)
	if len(got.Channels) != 32 || got.Channels["bark"].Sent != 9 || got.Sent != 9 {
		t.Fatal(len(got.Channels), got.Channels["bark"], got.Sent)
	}
}

func TestAlertScheduledDeliveryBoundary(t *testing.T) {
	for _, change := range []string{"address", "privacy", "credentials", "disabled", "in-flight"} {
		t.Run(change, func(t *testing.T) {
			const key = "d:02:00:00:00:00:01"
			h := newHistory(30)
			h.add(Frame{95, 100, true, []Value{{key, Bytes{Down: 50}}}})
			r := newRuntime(func() *History { return h.snapshot() }, nil)
			now := int64(100)
			r.now = func() time.Time { return time.Unix(now, 0) }
			r.SetDevices([]DeviceInfo{{Key: key, State: "online"}})
			q := alertTestRule()
			q.Target = key
			q.Conditions = []alertCondition{{Metric: "bytes", Window: "24h", Direction: "down", Threshold: 1}}
			a := &alertEngine{work: make(chan struct{}, 1), queue: make(chan alertJob, 64)}
			cfg := alertScheduleConfig(t, q)
			cfg.MaskDevices = true
			ch := alertChannel{Kind: "bark", Enabled: true, URL: "https://old.invalid", Token: "old"}
			cfg.Channels = []alertChannel{ch}
			a.apply(r, cfg)
			a.sample(r, Sample{})
			select {
			case <-a.work:
			default:
				t.Fatal("missing schedule")
			}
			switch change {
			case "privacy":
				cfg.MaskDevices = false
			case "credentials":
				ch.Token = "new"
			case "disabled":
				ch.Enabled = false
			default:
				ch.URL = "https://new.invalid"
			}
			cfg.Channels = []alertChannel{ch}
			evaluate := func() { a.evaluateObservation(context.Background(), r, Sample{}, true, true) }
			if change == "in-flight" {
				entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
				r.readView = func(context.Context) (*History, Status, error) {
					close(entered)
					<-release
					return h.snapshot(), Status{}, nil
				}
				go func() { defer close(done); evaluate() }()
				select {
				case <-entered:
				case <-time.After(time.Second):
					t.Fatal("worker never read history")
				}
				a.apply(r, cfg)
				close(release)
				<-done
				r.readView = nil
			} else {
				a.apply(r, cfg)
				evaluate()
			}
			if len(a.queue) != 0 || len(a.Alerts) != 0 || a.Active != 0 {
				t.Fatal("old observation crossed delivery boundary")
			}
			now += 5
			a.sample(r, Sample{})
			select {
			case <-a.work:
			default:
				t.Fatal("first new sample not scheduled")
			}
			evaluate()
			if a.Active != 1 || (len(a.queue) == 1) != ch.Enabled {
				t.Fatal("new observation lost", a.Active, len(a.queue))
			}
		})
	}
}

func TestAlertLegacyIncident(t *testing.T) {
	cfg := alertConfig{Rules: []alertRule{alertTestRule()}}
	r, m, _ := alertFixture(t, cfg)
	r.SetSignals("quality", map[string]float64{"wanDown": 1})
	m.Sample(r, Sample{})
	v := m.Snapshot().(alertSnapshot)
	state := v.States["a"]
	if !state.Active || state.IncidentRef == "" {
		t.Fatal("missing active reference")
	}
	state.IncidentRef = ""
	v.States["a"] = state
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	nextR, next, _ := alertFixture(t, cfg)
	if err = next.Restore(raw); err != nil {
		t.Fatal(err)
	}
	migrated := next.Snapshot().(alertSnapshot).States["a"]
	if migrated.IncidentRef == "" || !migrated.Active {
		t.Fatal("legacy incident lost")
	}
	ack, err := json.Marshal(map[string]string{"id": "a", "incidentRef": migrated.IncidentRef})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = next.Write(context.Background(), nextR, "ack", ack); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{"states":{"a":{"incidentRef":"dead"}}}`, `{"states":{"a":{"active":true,"incidentRef":"!"}}}`} {
		if next.Restore([]byte(bad)) == nil || !next.Snapshot().(alertSnapshot).States["a"].Ack {
			t.Fatal("invalid reference accepted")
		}
	}
}
