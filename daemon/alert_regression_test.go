package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestAlertReviewDuplicate(t *testing.T) {
	q := alertTestRule()
	q.Count = 2
	r, m, n := alertFixture(t, alertConfig{Rules: []alertRule{q}})
	r.SetSignals("quality", map[string]float64{"wanDown": 1})
	s := Sample{Valid: true, Seconds: 5, Observation: Observation{Frame: Frame{Start: *n - 5, End: *n}}}
	m.Sample(r, s)
	m.Sample(r, s)
	if m.Snapshot().(alertSnapshot).Active != 0 {
		t.Error("same sample counted twice")
	}
	*n += 5
	m.Sample(r, s)
	if m.Snapshot().(alertSnapshot).Active != 0 {
		t.Error("duplicate with delayed arrival")
	}
	s.Start += 5
	s.End += 5
	m.Sample(r, s)
	if m.Snapshot().(alertSnapshot).Active != 1 {
		t.Error("new sample ignored")
	}
}
func TestAlertReviewDeviation(t *testing.T) {
	h := newHistory(30)
	for i := 0; i < 8; i++ {
		b := uint64(100)
		if i >= 4 {
			b = 115
		}
		h.tiers[0] = append(h.tiers[0], Frame{Start: int64(i) * 900, End: int64(i+1) * 900, Values: []Value{{"wan", Bytes{b, 0}}}})
	}
	e := alertEval{ctx: context.Background(), t: time.Unix(7200, 0), h: h, meters: map[string]alertMeter{}, cache: map[alertSpan]alertBin{}}
	v, ok := e.value("wan", alertCondition{Metric: "deviation", Direction: "down", Threshold: 15})
	if !ok || v != 15 {
		t.Errorf("400 -> 460: %.17g", v)
	}
	for _, n := range []uint64{114, 115, 116} {
		h.tiers[0][7].Values[0].Down = n
		clear(e.cache)
		yes, known := e.match(alertRule{Target: "wan", Conditions: []alertCondition{{Metric: "deviation", Direction: "down", Threshold: 15}}})
		if !known || yes != (n >= 115) {
			t.Errorf("unexpected deviation for %d", 345+n)
		}
	}
}
func TestAlertReviewCooldown(t *testing.T) {
	q := alertTestRule()
	q.Cooldown = 300
	r, m, n := alertFixture(t, alertConfig{Rules: []alertRule{q}})
	tick := func(v float64) {
		*n += 5
		r.SetSignals("quality", map[string]float64{"wanDown": v})
		m.Sample(r, Sample{})
	}
	tick(1)
	tick(0)
	if m.Snapshot().(alertSnapshot).States["a"].Last != 0 {
		t.Error("cooldown without a destination")
	}
	q.Name = "renamed"
	c := alertConfig{Rules: []alertRule{q}, Channels: []alertChannel{{Kind: "webhook", Enabled: true, URL: "https://example.invalid"}}}
	b, _ := json.Marshal(c)
	v, err := m.Validate(b)
	if err != nil {
		t.Fatal(err)
	}
	m.Apply(r, v)
	tick(1)
	snap := m.Snapshot().(alertSnapshot)
	if snap.Alerts[2].Suppressed {
		t.Errorf("first enabled-channel open suppressed, sent=%d", snap.Sent)
	}
	tick(0)
	tick(1)
	if !m.Snapshot().(alertSnapshot).Alerts[4].Suppressed {
		t.Error("cooldown missing after enqueue")
	}
}
func TestAlertReviewQueue(t *testing.T) {
	a := &alertEngine{queue: make(chan alertJob, 64)}
	r := newRuntime(nil, nil)
	c := alertConfig{Channels: []alertChannel{{Kind: "webhook", Enabled: true, URL: "https://example.invalid"}}}
	a.apply(r, c)
	a.enqueue("webhook", "test")
	a.apply(r, c)
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	a.deliver(ctx, r, map[string]alertSender{"webhook": func(context.Context, alertChannel, string) (bool, bool) { return true, false }})
	if a.Sent != 1 || a.Failed+a.Dropped != 0 {
		t.Error("accepted test lost without accounting after identical apply")
	}
}
func TestAlertReviewDisable(t *testing.T) {
	a := &alertEngine{queue: make(chan alertJob, 64)}
	r := newRuntime(nil, nil)
	c := alertConfig{Channels: []alertChannel{{Kind: "webhook", Enabled: true, URL: "https://example.invalid"}}}
	a.apply(r, c)
	for range 64 {
		a.enqueue("webhook", "test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	stopped := make(chan struct{})
	start := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.deliver(ctx, r, map[string]alertSender{"webhook": func(call context.Context, _ alertChannel, _ string) (bool, bool) {
			close(start)
			<-call.Done()
			close(stopped)
			return false, false
		}})
	}()
	select {
	case <-start:
	case <-ctx.Done():
		t.Fatal("sender never started")
	}
	a.apply(r, alertConfig{})
	select {
	case <-stopped:
	case <-time.After(100 * time.Millisecond):
		t.Error("old sender context not cancelled after disable")
	}
	cancel()
	<-done
	if a.Dropped != 64 || a.Failed+a.Sent != 0 {
		t.Fatal("cancelled batch accounting", a.Dropped)
	}
}
func TestAlertReviewSlow(t *testing.T) {
	a := &alertEngine{queue: make(chan alertJob, 64), work: make(chan struct{}, 1)}
	q := alertTestRule()
	q.slow = true
	q.Count = 2
	q.Conditions = []alertCondition{{Metric: "bytes", Window: "24h", Direction: "total", Threshold: 1}}
	h := newHistory(30)
	h.tiers[0] = []Frame{{Start: 100, End: 105, Values: []Value{{"wan", Bytes{10, 0}}}}}
	r := newRuntime(func() *History { return h }, nil)
	now := int64(105)
	r.now = func() time.Time { return time.Unix(now, 0) }
	c := alertConfig{loc: time.UTC, Rules: []alertRule{q}}
	for range 2 {
		a.apply(r, c)
		a.sample(r, Sample{})
		select {
		case <-a.work:
			if now != 105 {
				t.Error("same configuration reset schedule")
			}
		default:
			if now == 105 {
				t.Fatal("missed first evaluation")
			}
		}
		// Force an extra evaluation to check the per-rule guard as well.
		a.evaluate(context.Background(), r, Sample{}, true)
		now += 5
	}
	if a.Active > 0 {
		t.Error("two minute checks completed in 5 seconds on same history")
	}
	now = 165
	a.sample(r, Sample{})
	select {
	case <-a.work:
		a.evaluate(context.Background(), r, Sample{}, true)
	default:
		t.Fatal("missed next minute")
	}
	if a.Active != 1 {
		t.Fatal("next minute ignored")
	}
}
func TestAlertReviewOverflowRecovery(t *testing.T) {
	r := newRuntime(nil, nil)
	a := &alertEngine{queue: make(chan alertJob, 64)}
	q := alertTestRule()
	a.apply(r, alertConfig{Rules: []alertRule{q}, Channels: []alertChannel{{Enabled: true, Kind: "webhook", URL: "https://example.invalid"}}})
	for range 64 {
		a.enqueue("webhook", "test")
	}
	a.step(r, q, 100, true, true)
	if a.Dropped != 1 {
		t.Fatal("setup")
	}
	for range 64 {
		<-a.queue
	}
	a.step(r, q, 105, false, true)
	if !a.Alerts[0].Dropped || !a.Alerts[0].Suppressed || !a.Alerts[1].Suppressed || a.Alerts[1].Dropped || a.States[q.ID].Last != 0 {
		t.Error("overflow history/cooldown")
	}
	if len(a.queue) != 0 {
		t.Errorf("orphan recovery %s after dropped open, alerts=%+v", (<-a.queue).msg, a.Alerts)
	}
}
func TestAlertReviewFuture(t *testing.T) {
	e := alertEval{ctx: context.Background(), t: time.Unix(100, 0), meters: map[string]alertMeter{}, sample: Sample{Valid: true, Seconds: 5, Observation: Observation{Frame: Frame{Start: 200, End: 205, Values: []Value{{"wan", Bytes{5, 0}}}}}}}
	if _, ok := e.value("wan", alertCondition{Metric: "rate", Direction: "total"}); ok {
		t.Error("rate accepted from 105 seconds in future")
	}
}
func TestAlertReviewBudget(t *testing.T) {
	h := newHistory(30)
	r := newRuntime(func() *History { return h }, nil)
	now := time.Date(2026, 5, 31, 23, 50, 0, 0, time.UTC)
	r.now = func() time.Time { return now }
	var devices []DeviceInfo
	var values []Value
	var rules []alertRule
	for i := 0; i < 500; i++ {
		key := fmt.Sprintf("d:00:00:00:00:%02x:%02x", i/256, i%256)
		devices = append(devices, DeviceInfo{Key: key})
		values = append(values, Value{key, Bytes{1, 1}})
		if i < 32 {
			q := alertTestRule()
			q.ID = fmt.Sprint(i)
			q.Target = key
			q.Conditions = nil
			q.slow = true
			for _, w := range []string{"day", "week", "month", "24h", "30d"} {
				q.Conditions = append(q.Conditions, alertCondition{Metric: "bytes", Direction: "total", Window: w, Threshold: 1})
			}
			rules = append(rules, q)
		}
	}
	r.SetDevices(devices)
	for i := 1100; i > 0; i-- {
		end := now.Unix() - int64(i-1)*5
		h.tiers[2] = append(h.tiers[2], Frame{Start: end - 5, End: end, Clients: true, Values: append([]Value(nil), values...)})
	}
	a := &alertEngine{}
	a.apply(r, alertConfig{Rules: rules, loc: time.UTC})
	started := time.Now()
	a.evaluate(context.Background(), r, Sample{}, true)
	if a.Active != 32 {
		t.Fatalf("only %d of 32 rules triggered", a.Active)
	}
	t.Log("500 devices 550k readings 32 x 5:", time.Since(started))
}
func TestAlertReviewRequests(t *testing.T) {
	for _, k := range []string{"webhook", "ha", "gotify", "telegram", "bark"} {
		c := alertChannel{Enabled: true, Kind: k, URL: "https://example.invalid"}
		if k != "webhook" {
			c.Token = "12:fixture"
		}
		if k == "telegram" {
			c.URL = ""
			c.Chat = "-12"
		}
		if !c.valid() {
			t.Fatal(k)
		}
		req := alertRequest(context.Background(), c, "hello")
		var b map[string]string
		if json.NewDecoder(req.Body).Decode(&b) != nil {
			t.Fatal(k)
		}
		switch k {
		case "telegram":
			if req.URL.Hostname() != "api.telegram.org" || req.URL.Path != "/bot12:fixture/sendMessage" || b["chat_id"] != "-12" || b["text"] != "hello" {
				t.Fatal(k)
			}
		case "bark":
			if req.URL.Path != "/push" || b["device_key"] != c.Token || b["body"] != "hello" {
				t.Fatal(k)
			}
		case "ha":
			if req.Header.Get("Authorization") != "Bearer "+c.Token || b["message"] != "hello" {
				t.Fatal(k)
			}
		case "gotify":
			if req.Header.Get("X-Gotify-Key") != c.Token || req.URL.Path != "/message" || b["message"] != "hello" {
				t.Fatal(k)
			}
		case "webhook":
			if b["message"] != "hello" || len(b) != 1 {
				t.Fatal(k)
			}
		}
	}
}

func TestAlertDestinationChange(t *testing.T) {
	a := &alertEngine{queue: make(chan alertJob, 64)}
	r := newRuntime(nil, nil)
	ch := alertChannel{Enabled: true, Kind: "webhook", URL: "https://example.invalid"}
	q := alertTestRule()
	c := alertConfig{Rules: []alertRule{q}, Channels: []alertChannel{ch}}
	a.apply(r, c)
	a.step(r, q, 100, true, true)
	c.Channels = []alertChannel{{Kind: "smtp"}, ch}
	a.apply(r, c)
	if len(a.queue) != 1 || a.Dropped != 0 {
		t.Fatal("disabled channel disrupted queue")
	}
	ch.URL = "https://other.invalid"
	c.Channels = []alertChannel{ch}
	a.apply(r, c)
	if len(a.queue) != 0 || a.Dropped != 1 {
		t.Fatal("old queue not discarded")
	}
	a.step(r, q, 105, false, true)
	if len(a.queue) != 0 {
		t.Fatal("recovery sent to different destination")
	}
}

func TestAlertSharedAggregation(t *testing.T) {
	const k = "d:aa:bb:cc:dd:ee:ff"
	devices := []DeviceInfo{{Key: k, Group: "home", Members: []string{k, k}}}
	h := newHistory(30)
	h.tiers[0] = []Frame{
		{Start: 10, End: 20, Clients: true, Values: []Value{{k, Bytes{17, 9}}, {"wan", Bytes{15, 19}}}},
		{Start: 20, End: 30, Clients: false, Values: []Value{{k, Bytes{17, 9}}, {"wan", Bytes{15, 19}}}},
		{Start: 30, End: 40, Clients: true},
	}
	targets := map[string]bool{"wan": true, k: true, "g:home": true, "g:missing": true}
	e := alertEval{ctx: context.Background(), h: h, meters: map[string]alertMeter{}, cache: map[alertSpan]alertBin{}}
	for key := range targets {
		e.meters[key] = alertMembers(key, devices)
	}
	e.aggregateWindow(targets, 13, 35)
	for key := range targets {
		var want alertBin
		for _, frame := range h.tiers[0] {
			b, n := e.meters[key].sum(frame, 13, 35)
			want.b.add(b)
			want.seconds += n
		}
		if got := e.bin(key, 13, 35); got != want {
			t.Errorf("%s got %+v want %+v", key, got, want)
		}
	}
}

// Exercise HTTP framing and non-success responses without binding a socket.
func TestAlertHTTPFailureResponses(t *testing.T) {
	for _, code := range []int{302, 403, 503} {
		client, peer := net.Pipe()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		deadline, _ := ctx.Deadline()
		peer.SetDeadline(deadline)
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer peer.Close()
			req, err := http.ReadRequest(bufio.NewReader(peer))
			if err != nil {
				t.Error(err)
				return
			}
			if _, err = io.Copy(io.Discard, req.Body); err != nil {
				t.Error(err)
				return
			}
			req.Body.Close()
			fmt.Fprintf(peer, "HTTP/1.1 %d %s\r\nLocation: https://example.invalid/other\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", code, http.StatusText(code))
		}()
		tr := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return client, nil }, DisableKeepAlives: true}
		ok, retry := alertPost(tr, alertRequest(ctx, alertChannel{Kind: "webhook", URL: "http://fixture.invalid"}, "fixture"), "webhook")
		cancel()
		client.Close()
		<-done
		if ok || retry != (code == 503) {
			t.Errorf("status %d: ok %v retry %v", code, ok, retry)
		}
	}
}
