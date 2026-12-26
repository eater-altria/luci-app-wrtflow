package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Drive the production sample order and event dispatcher. Only the wall-clock
// workers are disabled: the test advances probe rounds and WAN samples itself.
type qualityAlertLink struct {
	r         *Runtime
	q         *qualityState
	clock     atomic.Int64
	delivered chan uint64
	last      uint64
}

const linkStart int64 = 1750000000

func newQualityAlertLink(t *testing.T) *qualityAlertLink {
	t.Helper()
	l := &qualityAlertLink{r: newRuntime(nil, nil), q: new(qualityState), delivered: make(chan uint64, 128)}
	l.clock.Store(linkStart)
	r := l.r
	r.now = func() time.Time { return time.Unix(l.clock.Load(), 0).UTC() }
	r.modules["quality"] = l.q.module()
	r.order = slices.DeleteFunc(r.order, func(k string) bool { return k != "quality" && k != "alerts" })
	for _, k := range r.order {
		m := r.modules[k]
		m.Run = nil
		r.modules[k] = m
	}
	rules := []alertRule{}
	for _, spec := range []struct {
		id, metric string
		threshold  float64
	}{
		{"down", "quality.wanDown", 1}, {"all", "quality.redials", 1}, {"ppp", "quality.pppoeRedials", 2},
		{"public", "quality.publicIPChanged", 1}, {"iface", "wan.ip", 1},
	} {
		rule := alertTestRule()
		rule.ID, rule.Name = spec.id, spec.id
		rule.Conditions[0].Metric = spec.metric
		rule.Conditions[0].Threshold = spec.threshold
		rules = append(rules, rule)
	}
	l.apply(t, "alerts", alertConfig{Rules: rules})
	r.modules["observer"] = Module{Event: func(_ *Runtime, e Event) { l.delivered <- e.ID }}
	r.order = append(r.order, "observer")
	ctx, cancel := context.WithCancel(context.Background())
	wg := r.run(ctx)
	t.Cleanup(func() { cancel(); wg.Wait() })
	return l
}

func (l *qualityAlertLink) apply(t *testing.T, k string, c any) {
	t.Helper()
	m := l.r.modules[k]
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	v, err := m.Validate(raw)
	if err != nil {
		t.Fatal(k, err)
	}
	m.Apply(l.r, v)
}

// Wait for real events, including any alert events emitted by the dispatcher.
func (l *qualityAlertLink) snapshot(t *testing.T) alertSnapshot {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		events := l.r.Events()
		if len(events) == 0 || events[len(events)-1].ID == l.last {
			break
		}
		select {
		case l.last = <-l.delivered:
		case <-deadline.C:
			t.Fatal("event dispatch stalled")
		}
	}
	saved := l.r.modules["alerts"].Snapshot().(alertSnapshot)
	var status, history alertSnapshot
	if err := l.r.Read(context.Background(), "alerts.status", nil, &status); err != nil {
		t.Fatal(err)
	}
	if err := l.r.Read(context.Background(), "alerts.history", map[string]string{"key": "wan"}, &history); err != nil {
		t.Fatal(err)
	}
	slices.Reverse(history.Alerts)
	if status.Active != saved.Active || !slices.Equal(history.Alerts, saved.Alerts) {
		t.Fatal("published alerts disagree with snapshot")
	}
	return saved
}

func TestQualityAlertLinkWAN(t *testing.T) {
	l := newQualityAlertLink(t)
	var want []string
	step := func(sec int64, known, up bool, proto string, uptime int64, all, ppp int, active []string, added ...string) {
		t.Helper()
		l.clock.Store(linkStart + sec)
		s := Sample{Valid: true}
		s.End = l.clock.Load()
		s.Start = s.End - 5
		s.Telemetry.Partial = !known || !up
		s.Telemetry.WANs = []WANState{{Name: "wan", Known: known, Up: up, Protocol: proto, Uptime: uptime}}
		l.r.observe(s)
		l.r.observe(s) // Duplicate publication must not advance counters or repeat alarms.
		a := l.snapshot(t)
		signals := l.r.Signals()
		down, ok := signals["quality.wanDown"]
		if ok != known || known && (up && down != 0 || !up && down != 1) {
			t.Fatalf("t=%d WAN %v", sec, signals)
		}
		for key, n := range map[string]int{"quality.redials": all, "quality.pppoeRedials": ppp, "alerts.active": len(active)} {
			v, ok := signals[key]
			if ok != (n >= 0) || ok && v != float64(n) {
				t.Fatalf("t=%d %s want %d got %v", sec, key, n, signals)
			}
		}
		want = append(want, added...)
		var got []string
		for _, e := range a.Alerts {
			got = append(got, e.ID+"."+e.Kind)
		}
		if !slices.Equal(got, want) || a.Active != len(active) {
			t.Fatalf("t=%d alerts %v want %v active %d", sec, got, want, a.Active)
		}
		for _, id := range active {
			if !a.States[id].Active {
				t.Fatalf("t=%d inactive %s", sec, id)
			}
		}
	}
	step(0, true, true, "dhcp", 50, 0, -1, nil)
	step(5, true, false, "dhcp", 0, 0, -1, []string{"down"}, "down.open")
	step(10, true, false, "dhcp", 0, 0, -1, []string{"down"})
	step(15, true, true, "dhcp", 1, 1, -1, []string{"all"}, "down.recover", "all.open")
	step(20, true, true, "dhcp", 6, 1, -1, []string{"all"})
	var report struct {
		Days []qualityDay `json:"days"`
		WAN  string       `json:"wan"`
	}
	if err := l.r.Read(context.Background(), "quality.summary", map[string]int64{"from": linkStart, "to": linkStart + 20}, &report); err != nil {
		t.Fatal(err)
	}
	if report.WAN != "up" || len(report.Days) != 1 {
		t.Fatal(report)
	}
	d := report.Days[0]
	if d.Covered != 20 || d.Offline != 10 || d.Count != 1 || d.Longest != 10 || d.OnlinePct == nil || *d.OnlinePct != 50 {
		t.Fatal(d)
	}
	step(25, true, true, "pppoe", 11, 1, 0, []string{"all"})
	step(30, true, true, "pppoe", 1, 2, 1, []string{"all"})
	step(35, true, true, "pppoe", 6, 2, 1, []string{"all"})
	step(40, true, true, "pppoe", 1, 3, 2, []string{"all", "ppp"}, "ppp.open")
	step(45, false, false, "", 0, 3, 2, []string{"all", "ppp"})
	step(50, true, true, "pppoe", 1, 3, 2, []string{"all", "ppp"})
	step(3629, true, true, "pppoe", 3580, 2, 2, []string{"all", "ppp"})
	step(3630, true, true, "pppoe", 3581, 1, 1, []string{"all"}, "ppp.recover")
	step(3640, true, true, "pppoe", 3591, 0, 0, nil, "all.recover")
	var types []string
	for _, e := range l.q.Changes {
		if e.Kind == "wan.redial" {
			types = append(types, e.RedialType)
		}
	}
	if !slices.Equal(types, []string{"other", "pppoe", "pppoe"}) {
		t.Fatal(types)
	}
}

// Isolate the test-only HTTPS trust root from other tests in this binary.
func TestQualityAlertLinkPublic(t *testing.T) {
	if os.Getenv("WRTFLOW_G07_TLS") != "1" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestQualityAlertLinkPublic$")
		cmd.Env = append(os.Environ(), "WRTFLOW_G07_TLS=1", "GODEBUG=x509usefallbackroots=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		return
	}
	var reply atomic.Value
	var calls atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, reply.Load().(string))
	}))
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	x509.SetFallbackRoots(roots)
	l := newQualityAlertLink(t)
	const id = "private_probe"
	configure := func(path string) {
		l.apply(t, "quality", qualityConfig{Enabled: true, Timeout: 2, Interval: 10, Recover: 1, Fail: 1, Targets: []qualityTarget{{ID: id, Kind: "publicip", URL: srv.URL + path}}})
	}
	// An actual interface address change is a different rule and must not
	// count as an external change, even with a configured probe.
	configure("/first")
	for i, addr := range []string{"192.168.1.2", "192.168.1.3"} {
		s := Sample{Valid: true}
		s.End = linkStart + int64(i)*5
		l.clock.Store(s.End)
		s.Telemetry.WANs = []WANState{{Name: "wan", Known: true, Up: true, Protocol: "dhcp", IPv4: addr}}
		l.r.observe(s)
		a := l.snapshot(t)
		if len(a.Alerts) != i || i == 1 && a.Alerts[0].ID != "iface" {
			t.Fatal("interface rule", i, a.Alerts)
		}
	}
	const v4 = "8.8.8.8"
	const v6 = "2606:4700:4700::1111"
	const alt6 = "2606:4700:4700::1001"
	for i, row := range []struct {
		value, family string
		n             int
	}{
		{v4, "ipv4", 0}, {v6, "ipv6", 0}, {"192.168.0.1", "unknown", 0}, {v4, "ipv4", 0},
		{alt6, "ipv6", 1}, {alt6, "ipv6", 1}, {"1.1.1.1", "ipv4", 2}, {"1.1.1.1", "ipv4", 2},
		{v4, "ipv4", 2},
	} {
		if i == 8 {
			configure("/second")
		}
		reply.Store(row.value)
		l.clock.Store(linkStart + int64(i+1)*10)
		l.q.tick(context.Background(), l.r)
		l.q.tick(context.Background(), l.r)
		a := l.snapshot(t)
		if calls.Load() != int32(i+1) || len(l.q.probes) != 1 || l.q.probes[0].PublicFamily != row.family {
			t.Fatalf("probe round %d calls %d", i, calls.Load())
		}
		if a.Active != 0 || len(a.Alerts) != row.n+1 || a.Dropped != 0 {
			t.Fatalf("round %d: %+v", i, a)
		}
		n := 0
		for _, e := range l.r.Events() {
			if e.Kind != "quality.publicIPChanged" {
				continue
			}
			n++
			if n > row.n || e.Key != id || e.Message != e.Kind || e.Level != "info" {
				t.Fatalf("unexpected event round %d", i)
			}
			entry := a.Alerts[n]
			if entry.ID != "public" || entry.Kind != "open" || entry.Key != "wan" || entry.EventID != e.ID || entry.At != e.At || !strings.Contains(entry.Message, "公网地址已确认变化") {
				t.Fatal(entry)
			}
			l.r.modules["alerts"].Event(l.r, e) // Replay only the actual dispatched event.
		}
		if n != row.n || len(l.snapshot(t).Alerts) != len(a.Alerts) {
			t.Fatalf("round %d event count or replay", i)
		}
	}
	var report struct {
		Marks []qualityPublicMark `json:"publicChanges"`
	}
	if err := l.r.Read(context.Background(), "quality.summary", map[string]int64{"from": linkStart, "to": l.clock.Load() + 1}, &report); err != nil {
		t.Fatal(err)
	}
	var marks []string
	for _, m := range report.Marks {
		marks = append(marks, m.Kind)
	}
	if !slices.Equal(marks, []string{"baseline4", "baseline6", "changed6", "changed4", "baseline4"}) || report.Marks[0].Series == report.Marks[4].Series {
		t.Fatal(report)
	}
	raw, err := json.Marshal(l.snapshot(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{id, srv.URL, v4, v6, alt6, "1.1.1.1", "192.168.1.3", "192.168.0.1"} {
		if strings.Contains(string(raw), s) {
			t.Fatal("private data in alert state")
		}
	}
}

func TestQualityAlertLinkMultiWAN(t *testing.T) {
	l := newQualityAlertLink(t)
	// Losing only one exit must not open an outage. A missing observation
	// cannot establish either availability or recovery.
	for i, row := range []struct {
		primary, backup bool
		known           bool
		wan             string
		alarms          int
	}{
		{true, true, true, "up", 0},
		{false, true, true, "up", 0},
		{false, false, false, "", 0},
		{false, false, true, "down", 1},
		{false, false, false, "", 1},
		{true, true, true, "up", 3},
		{true, true, true, "up", 3},
	} {
		l.clock.Store(linkStart + int64(i)*5)
		s := Sample{Valid: true}
		s.End = l.clock.Load()
		s.Start = s.End - 5
		s.Telemetry.Partial = !row.primary || !row.known
		s.Telemetry.WANs = []WANState{
			{Name: "wan", Known: true, Up: row.primary, Protocol: "pppoe"},
			{Name: "backup", Known: row.known, Up: row.backup, Protocol: "dhcp"},
		}
		l.r.observe(s)
		a := l.snapshot(t)
		var report struct {
			WAN  string       `json:"wan"`
			Days []qualityDay `json:"days"`
		}
		if err := l.r.Read(context.Background(), "quality.summary", map[string]int64{"from": linkStart - 1, "to": s.End}, &report); err != nil {
			t.Fatal(err)
		}
		if report.WAN != row.wan || len(a.Alerts) != row.alarms || a.States["down"].Active != (i == 3 || i == 4) {
			t.Fatalf("round %d: %s %+v", i, report.WAN, a.Alerts)
		}
		if i == 6 {
			if len(report.Days) != 1 {
				t.Fatal(report)
			}
			d := report.Days[0]
			if d.Covered != 20 || d.Offline != 5 || d.Count != 1 || d.Longest != 5 || d.OnlinePct == nil || *d.OnlinePct != 75 {
				t.Fatal(d)
			}
			sig := l.r.Signals()
			if sig["quality.redials"] != 2 || sig["quality.pppoeRedials"] != 1 || a.Active != 1 || !a.States["all"].Active || a.States["ppp"].Active {
				t.Fatal(sig, a.Alerts)
			}
		}
	}
}
