package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func alertRoundConfig(t *testing.T, rules []alertRule, channels ...alertChannel) alertConfig {
	t.Helper()
	raw, err := json.Marshal(alertConfig{Zone: "UTC", Rules: rules, Channels: channels})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := validateAlerts(raw)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.(alertConfig)
}

func TestAlertDeliveryBoundary(t *testing.T) {
	old := alertChannel{Kind: "webhook", Enabled: true, URL: "https://old.invalid"}
	next := old
	next.URL = "https://new.invalid"
	q := alertTestRule()
	q.Conditions[0].Metric = "device.new"
	for _, before := range [][]alertChannel{nil, {old}, {{Kind: "ha", Enabled: true, URL: old.URL, Token: "old"}}} {
		r := newRuntime(nil, nil)
		a := &alertEngine{queue: make(chan alertJob, 64)}
		a.apply(r, alertRoundConfig(t, []alertRule{q}, before...))
		r.Emit("device.new", "d:02:00:00:00:00:01", "", "info")
		a.apply(r, alertRoundConfig(t, []alertRule{q}, next))
		a.event(r, <-r.notices)
		if len(a.queue) != 0 || a.Dropped != 1 {
			t.Error("pre-change event crossed boundary", len(a.queue), a.Dropped)
		}
	}
}

func TestAlertCompleteBatch(t *testing.T) {
	a := &alertEngine{queue: make(chan alertJob, 64)}
	r := newRuntime(nil, nil)
	var rules []alertRule
	for i := range 32 {
		q := alertTestRule()
		q.ID = fmt.Sprint(i)
		q.Name = fmt.Sprintf("id%02d-", i) + strings.Repeat("a", 90)
		rules = append(rules, q)
	}
	a.apply(r, alertRoundConfig(t, rules, alertChannel{Kind: "webhook", Enabled: true, URL: "https://old.invalid"}))
	r.SetSignals("quality", map[string]float64{"wanDown": 1})
	a.sample(r, Sample{})
	var jobs []alertJob
	for len(a.queue) > 0 {
		jobs = append(jobs, <-a.queue)
	}
	var payload string
	a.sendBatch(context.Background(), r, map[string]alertSender{"webhook": func(_ context.Context, _ alertChannel, msg string) (bool, bool) {
		if len(msg) > 3600 {
			t.Error("oversized")
		}
		payload += msg
		return true, false
	}}, a.cfg.Channels, jobs)
	for _, q := range rules {
		if strings.Count(payload, q.Name) != 1 {
			t.Error("lost or repeated", q.ID)
		}
	}
}

func TestAlertInterfaceReplay(t *testing.T) {
	a := &alertEngine{queue: make(chan alertJob, 64)}
	r := newRuntime(nil, nil)
	q := alertTestRule()
	q.Conditions[0].Metric = "wan.ip"
	a.apply(r, alertRoundConfig(t, []alertRule{q}, alertChannel{Kind: "webhook", Enabled: true, URL: "https://old.invalid"}))
	for i := 1; i <= 257; i++ {
		name := fmt.Sprintf("wan%d", i)
		a.event(r, Event{At: 100, ID: uint64(i), Kind: "wan.ip", Key: name})
		if len(a.queue) != 1 {
			t.Fatal("missing job")
		}
		j := <-a.queue
		if i <= 2 && !strings.Contains(j.msg, name) {
			t.Error("missing interface", name)
		}
	}
	a.event(r, Event{At: 100, ID: 1, Kind: "wan.ip", Key: "wan1"})
	if len(a.queue) != 0 {
		t.Error("replayed an old event")
	}
}

func TestAlertIndependentChannels(t *testing.T) {
	a := &alertEngine{}
	r := newRuntime(nil, nil)
	release := make(chan struct{})
	healthy := make(chan struct{})
	done := make(chan struct{})
	senders := map[string]alertSender{"webhook": func(context.Context, alertChannel, string) (bool, bool) { <-release; return false, false }, "ha": func(context.Context, alertChannel, string) (bool, bool) { close(healthy); return true, false }}
	go func() {
		defer close(done)
		a.sendBatch(context.Background(), r, senders, []alertChannel{{Kind: "webhook", Enabled: true}, {Kind: "ha", Enabled: true}}, []alertJob{{msg: "open"}})
	}()
	select {
	case <-healthy:
	case <-time.After(time.Second):
		t.Error("healthy channel blocked")
	}
	close(release)
	<-done
}

func TestAlertConfirmedRecovery(t *testing.T) {
	for _, restart := range []bool{false, true} {
		a := &alertEngine{queue: make(chan alertJob, 64)}
		r := newRuntime(nil, nil)
		q := alertTestRule()
		cfg := alertRoundConfig(t, []alertRule{q}, alertChannel{Kind: "webhook", Enabled: true, URL: "https://host.invalid"}, alertChannel{Kind: "ha", Enabled: true, URL: "https://ha.invalid", Token: "fixture"})
		a.apply(r, cfg)
		var success, fail []string
		send := map[string]alertSender{"webhook": func(_ context.Context, _ alertChannel, s string) (bool, bool) {
			fail = append(fail, s)
			return false, false
		}, "ha": func(_ context.Context, _ alertChannel, s string) (bool, bool) {
			success = append(success, s)
			return true, false
		}}
		flush := func() {
			var jobs []alertJob
			for len(a.queue) > 0 {
				jobs = append(jobs, <-a.queue)
			}
			a.sendBatch(context.Background(), r, send, cfg.Channels, jobs)
		}
		a.step(r, q, 100, true, true)
		if restart {
			flush()
			raw, err := json.Marshal(a.snapshot())
			if err != nil {
				t.Fatal(err)
			}
			a = &alertEngine{queue: make(chan alertJob, 64)}
			if err = a.restore(raw); err != nil {
				t.Fatal(err)
			}
			a.apply(r, cfg)
		}
		a.step(r, q, 105, false, true)
		flush()
		if len(success) != 2 || !strings.Contains(success[1], "恢复") || len(fail) != 1 || a.Failed != 1 || a.Channels["webhook"].Dropped != 2 || a.Channels["ha"].Sent != 2 {
			t.Fatal(restart, success, fail, a.Channels)
		}
	}
}

func TestAlertMaskAndReenable(t *testing.T) {
	a := &alertEngine{queue: make(chan alertJob, 64)}
	r := newRuntime(nil, nil)
	q := alertTestRule()
	q.Conditions[0].Metric = "device.new"
	cfg := alertRoundConfig(t, []alertRule{q}, alertChannel{Kind: "webhook", Enabled: true, URL: "https://host.invalid"})
	const key = "d:02:00:00:00:00:01"
	a.apply(r, cfg)
	r.Emit("device.new", key, "", "info")
	a.event(r, <-r.notices)
	if len(a.queue) != 1 {
		t.Fatal("initial event")
	}
	cfg.MaskDevices = true
	a.apply(r, cfg)
	if len(a.queue) != 0 {
		t.Fatal("unmasked message still queued")
	}
	<-r.notices
	a.apply(r, alertRoundConfig(t, []alertRule{q}))
	r.Emit("device.new", key, "", "info")
	a.apply(r, cfg)
	a.event(r, <-r.notices)
	if len(a.queue) != 0 {
		t.Fatal("disabled period leaked")
	}
	r.Emit("device.new", key, "", "info")
	a.event(r, <-r.notices)
	if len(a.queue) != 1 || strings.Contains((<-a.queue).msg, key) || a.Alerts[len(a.Alerts)-1].Key != key {
		t.Fatal("masking")
	}
	if e := <-r.notices; strings.Contains(e.Key, key) {
		t.Error("device exposed through alert event")
	}
}

func TestAlertIndependentQueues(t *testing.T) {
	a := &alertEngine{queue: make(chan alertJob, 64)}
	r := newRuntime(nil, nil)
	cfg := alertRoundConfig(t, nil, alertChannel{Kind: "webhook", Enabled: true, URL: "https://host.invalid"}, alertChannel{Kind: "ha", Enabled: true, URL: "https://ha.invalid", Token: "fixture"})
	a.apply(r, cfg)
	slow, fast, done := make(chan struct{}), make(chan struct{}, 2), make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer func() { cancel(); <-done }()
	senders := map[string]alertSender{"webhook": func(ctx context.Context, _ alertChannel, _ string) (bool, bool) {
		close(slow)
		<-ctx.Done()
		return false, false
	}, "ha": func(context.Context, alertChannel, string) (bool, bool) { fast <- struct{}{}; return true, false }}
	go func() { defer close(done); a.deliver(ctx, r, senders) }()
	for i := range 2 {
		a.Lock()
		for range 64 {
			if !a.enqueue("", "one") {
				t.Error("unexpected overflow")
			}
		}
		a.Unlock()
		select {
		case <-fast:
		case <-ctx.Done():
			t.Fatal("blocked healthy channel", i)
		}
		if i == 0 {
			select {
			case <-slow:
			case <-ctx.Done():
				t.Fatal("slow sender not running")
			}
		}
	}
}

func TestAlertCanceledReadAndView(t *testing.T) {
	ctx, stop := context.WithCancel(context.Background())
	stop()
	a := &alertEngine{}
	r := newRuntime(nil, nil)
	if _, err := a.read(ctx, r, "status", nil); err != context.Canceled {
		t.Error(err)
	}
	q := alertTestRule()
	q.Conditions = []alertCondition{{Metric: "bytes", Window: "day", Direction: "up", Threshold: 1}}
	a.apply(r, alertRoundConfig(t, []alertRule{q}))
	called := false
	r.readView = func(ctx context.Context) (*History, Status, error) {
		called = true
		return nil, Status{}, context.Canceled
	}
	a.evaluate(context.Background(), r, Sample{}, true)
	if !called || a.States[q.ID].Seen != 0 {
		t.Fatal("failed view consumed evaluation")
	}
}

func TestAlertAllChannelsFailed(t *testing.T) {
	r := newRuntime(nil, nil)
	a := &alertEngine{queue: make(chan alertJob, 64)}
	q := alertTestRule()
	cfg := alertRoundConfig(t, []alertRule{q}, alertChannel{Kind: "ha", Enabled: true, URL: "https://ha.invalid", Token: "fixture"})
	a.apply(r, cfg)
	a.step(r, q, 100, true, true)
	a.sendBatch(context.Background(), r, map[string]alertSender{"ha": func(context.Context, alertChannel, string) (bool, bool) { return false, false }}, cfg.Channels, []alertJob{<-a.queue})
	a.step(r, q, 105, false, true)
	if len(a.queue) > 0 || !a.Alerts[0].Dropped || !a.Alerts[1].Suppressed {
		t.Fatal("recovery accepted after all sends failed")
	}
}
