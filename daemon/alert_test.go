package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func alertFixture(t *testing.T, c alertConfig) (*Runtime, Module, *int64) {
	t.Helper()
	r := newRuntime(func() *History { t.Fatal("sample read history"); return nil }, nil)
	now := int64(1750000000)
	r.now = func() time.Time { return time.Unix(now, 0).UTC() }
	m := r.modules["alerts"]
	b, _ := json.Marshal(c)
	v, err := m.Validate(b)
	if err != nil {
		t.Fatal(err)
	}
	m.Apply(r, v)
	return r, m, &now
}
func alertTestRule() alertRule {
	return alertRule{ID: "a", Name: "测试", Enabled: true, Count: 1, Level: "critical", Target: "wan", Conditions: []alertCondition{{Metric: "quality.wanDown", Threshold: 1}}}
}
func TestAlertLifecycle(t *testing.T) {
	q := alertTestRule()
	q.Count = 2
	q.Duration = 10
	q.Cooldown = 120
	q.Conditions = append(q.Conditions, alertCondition{Metric: "quality.rtt", Threshold: 100})
	cfg := alertConfig{Rules: []alertRule{q}}
	r, m, now := alertFixture(t, cfg)
	tick := func(v float64) {
		*now += 5
		r.SetSignals("quality", map[string]float64{"wanDown": 1, "rtt": v})
		m.Sample(r, Sample{})
	}
	tick(99)
	tick(100)
	tick(100)
	m.Sample(r, Sample{})
	if r.Signals()["alerts.active"] != 0 {
		t.Fatal("premature")
	}
	tick(100)
	tick(100)
	r.SetSignals("quality", nil)
	m.Sample(r, Sample{})
	if r.Signals()["alerts.active"] != 1 {
		t.Fatal("unknown cleared")
	}
	ack, _ := json.Marshal(map[string]string{"id": "a", "incidentRef": m.Snapshot().(alertSnapshot).States["a"].IncidentRef})
	if _, err := m.Write(context.Background(), r, "ack", ack); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(m.Snapshot())
	_, fresh, _ := alertFixture(t, cfg)
	if fresh.Restore(raw) != nil || !fresh.Snapshot().(alertSnapshot).States["a"].Ack {
		t.Fatal("restart")
	}
	if fresh.Restore([]byte(`{"states":{"!":{}}}`)) == nil {
		t.Fatal("invalid restore")
	}
	m = fresh
	tick(0)
	tick(101)
	tick(101)
	tick(101)
	v := m.Snapshot().(alertSnapshot)
	if len(v.Alerts) != 3 || !v.Alerts[2].Suppressed || v.States["a"].Ack || v.Alerts[1].Kind != "recover" {
		t.Fatalf("%+v", v)
	}
	if _, err := m.Write(context.Background(), r, "mute", []byte(`{"id":"a","seconds":301}`)); err != nil {
		t.Fatal(err)
	}
	*now += 121
	tick(0)
	tick(100)
	tick(100)
	tick(100)
	if !m.Snapshot().(alertSnapshot).Alerts[4].Suppressed {
		t.Fatal("mute")
	}
}
func TestAlertEvent(t *testing.T) {
	q := alertTestRule()
	q.Conditions[0].Metric = "device.new"
	r, m, now := alertFixture(t, alertConfig{Rules: []alertRule{q}})
	key := "d:aa:bb:cc:dd:ee:ff"
	e := Event{Kind: "device.new", Key: key, Message: "sensitive", At: *now}
	m.Event(r, e)
	m.Event(r, e)
	var out struct{ Alerts []alertEntry }
	if r.Read(context.Background(), "alerts.history", map[string]string{"key": key}, &out) != nil || len(out.Alerts) != 1 || strings.Contains(out.Alerts[0].Message, "sensitive") {
		t.Fatal(out)
	}
	for i := range 300 {
		e.At += int64(i + 1)
		m.Event(r, e)
	}
	b, _ := json.Marshal(m.Snapshot())
	if len(b) > 1<<20 || len(m.Snapshot().(alertSnapshot).Alerts) != 256 {
		t.Fatal("bound")
	}
}
func TestAlertTraffic(t *testing.T) {
	const k = "d:aa:bb:cc:dd:ee:ff"
	const k2 = "d:aa:bb:cc:dd:ee:11"
	devices := []DeviceInfo{{Key: k, Group: "home", State: "offline", Members: []string{k, k2}}, {Key: k2, Group: "home"}}
	tm := time.Date(2026, 3, 2, 0, 30, 0, 0, time.UTC)
	now := tm.Unix()
	h := newHistory(30)
	for i := 2; i > 0; i-- {
		f := Frame{Start: now - int64(i)*3600, End: now - int64(i-1)*3600, Clients: true, Values: []Value{{k, Bytes{uint64(3600 * (3 - i)), 0}}, {k2, Bytes{0, 3600}}, {"wan", Bytes{10, 20}}}}
		h.tiers[0] = append(h.tiers[0], f)
	}
	e := alertEval{ctx: context.Background(), t: tm, h: h, devices: devices, meters: map[string]alertMeter{}, cache: map[alertSpan]alertBin{}, sample: Sample{Valid: true, Seconds: 3600, Observation: Observation{Frame: h.tiers[0][1]}}}
	for _, tc := range []struct {
		key, metric, dir, w string
		want                float64
	}{
		{k, "offline", "", "", 1}, {"g:home", "bytes", "total", "day", 5400}, {k, "bytes", "up", "week", 1800}, {k, "bytes", "down", "month", 10800}, {"wan", "bytes", "total", "30d", 60}, {"wan", "bytes", "up", "24h", 40}, {k, "deviation", "down", "", 100}, {k, "rate", "total", "", 3},
	} {
		got, ok := e.value(tc.key, alertCondition{Metric: tc.metric, Direction: tc.dir, Window: tc.w})
		if !ok || got != tc.want {
			t.Errorf("%+v got %v", tc, got)
		}
	}
	q := alertTestRule()
	q.Any = true
	q.Conditions = append(q.Conditions, alertCondition{Metric: "bytes", Threshold: 30, Window: "day", Direction: "total"})
	r, m, _ := alertFixture(t, alertConfig{Rules: []alertRule{q}})
	m.Sample(r, Sample{})
	r.history = func() *History { return h }
	e.t = tm
	r.now = func() time.Time { return tm }
	q.Conditions[1].Threshold = 15
	if v, ok := e.match(q); !ok || !v {
		t.Fatal("any")
	}
	if v, ok := e.value("g:none", q.Conditions[1]); ok || v != 0 {
		t.Fatal("missing")
	}
}

type alertTransport func(*http.Request) (*http.Response, error)

func (f alertTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestAlertDelivery(t *testing.T) {
	for _, ch := range []alertChannel{
		{Kind: "webhook", URL: "https://example.invalid/secret"},
		{Kind: "ha", URL: "https://example.invalid/service", Token: "secret"},
		{Kind: "gotify", URL: "https://example.invalid", Token: "secret"},
		{Kind: "bark", URL: "https://example.invalid", Token: "secret"},
		{Kind: "telegram", Token: "12:secret", Chat: "-100"},
		{Kind: "smtp", URL: "smtps://example.invalid:465", From: "a@example.invalid", To: "b@example.invalid", Password: "secret"},
	} {
		ch.Enabled = true
		r, m, _ := alertFixture(t, alertConfig{Channels: []alertChannel{ch}})
		if _, err := m.Write(context.Background(), r, "test", []byte(`{"kind":"`+ch.Kind+`"}`)); err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(m.Snapshot())
		if strings.Contains(string(raw), "secret") {
			t.Fatal("leak")
		}
		if ch.Kind == "smtp" {
			continue
		}
		for _, code := range []int{200, 302, 403, 503} {
			req := alertRequest(context.Background(), ch, "sample")
			ok, retry := alertPost(alertTransport(func(r *http.Request) (*http.Response, error) {
				b, _ := io.ReadAll(r.Body)
				if !strings.Contains(string(b), "sample") || r.Method != "POST" {
					t.Fatal("bad request")
				}
				return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(`{"ok":true,"code":200}`))}, nil
			}), req, ch.Kind)
			if ok != (code == 200) || retry != (code == 503) {
				t.Fatal(ch.Kind, code)
			}
		}
	}
}
func TestAlertReject(t *testing.T) {
	for _, s := range []string{`{"x":0}`, `{"quiet":"24:01-23:00"}`, `{"channels":[{"kind":"smtp","enabled":true}]}`, `{"channels":[{"kind":"webhook","url":"http://localhost"}]}`, `{"channels":[{"kind":"ha","url":"https://user:pass@example.invalid"}]}`, `{"rules":[{}]}`} {
		if _, err := validateAlerts([]byte(s)); err == nil {
			t.Fatal(s)
		}
	}
	c := alertConfig{loc: time.UTC, Quiet: "23:00-07:00"}
	if !c.quiet(0) || !c.quiet(23*3600) || c.quiet(7*3600) {
		t.Fatal("quiet")
	}
}

func TestAlertWorker(t *testing.T) {
	q := alertTestRule()
	q.Conditions = []alertCondition{{Metric: "bytes", Threshold: 5, Window: "day", Direction: "total"}}
	r, m, now := alertFixture(t, alertConfig{Rules: []alertRule{q}})
	h := newHistory(30)
	h.tiers[0] = []Frame{{Start: *now - 5, End: *now, Values: []Value{{"wan", Bytes{3, 2}}}}}
	calls := 0
	r.history = func() *History { calls++; return h }
	for range 10 {
		m.Sample(r, Sample{})
	}
	if calls != 0 {
		t.Fatal("inline history")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); m.Run(ctx, r) }()
	select {
	case <-r.notices:
		cancel()
	case <-ctx.Done():
		t.Fatal("worker timeout")
	}
	<-done
	if calls != 1 || r.Signals()["alerts.active"] != 1 {
		t.Fatal("aggregate")
	}
}
func TestAlertRetry(t *testing.T) {
	a := &alertEngine{queue: make(chan alertJob, 64)}
	r := newRuntime(nil, nil)
	a.cfg.Channels = []alertChannel{{Enabled: true, Kind: "webhook"}}
	for range 64 {
		a.enqueue("", "test")
	}
	if a.enqueue("", "overflow") || a.Dropped != 1 {
		t.Fatal("unbounded")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	calls := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.deliver(ctx, r, map[string]alertSender{"webhook": func(ctx context.Context, _ alertChannel, msg string) (bool, bool) {
			calls++
			if _, ok := ctx.Deadline(); !ok || strings.Count(msg, "test") != 64 {
				t.Error("missing deadline or batch")
			}
			return false, true
		}})
	}()
	for r.Signals()["alerts.failed"] == 0 && ctx.Err() == nil {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	if calls != 2 || a.Failed != 1 {
		t.Fatal(calls, a.Failed)
	}
}
func TestAlertResponseBounds(t *testing.T) {
	for _, body := range []string{"{}", strings.Repeat("x", 16385)} {
		ok, retry := alertPost(alertTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		}), &http.Request{}, "telegram")
		if ok || retry {
			t.Fatal("invalid response")
		}
	}
	ok, retry := alertPost(alertTransport(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") }), &http.Request{}, "webhook")
	if ok || !retry {
		t.Fatal("offline")
	}
}
func TestAlertSMTP(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"example.com"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, pub, priv)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	server := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}}}
	left, right := net.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer right.Close()
		conn := tls.Server(right, server)
		deadline, _ := ctx.Deadline()
		right.SetDeadline(deadline)
		rd := bufio.NewReader(conn)
		for _, pair := range [][2]string{{"220 example.test", "EHLO"}, {"250-example.test\r\n250 AUTH PLAIN", "AUTH PLAIN "}, {"235 ok", "MAIL FROM:"}, {"250 ok", "RCPT TO:"}, {"250 ok", "DATA"}, {"354 go", "From:"}} {
			if _, err := io.WriteString(conn, pair[0]+"\r\n"); err != nil {
				t.Error(err)
				return
			}
			line, err := rd.ReadString('\n')
			if err != nil || !strings.HasPrefix(line, pair[1]) {
				t.Error("unexpected SMTP exchange", err)
				return
			}
		}
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				t.Error(err)
				return
			}
			if line == ".\r\n" {
				break
			}
		}
		io.WriteString(conn, "250 ok\r\n")
	}()
	ok, _ := alertMail(ctx, left, &tls.Config{RootCAs: roots, ServerName: "example.com"}, alertChannel{From: "bot@example.invalid", To: "test@example.invalid", Password: "fixture"}, "test")
	<-done
	if !ok {
		t.Fatal("delivery")
	}
}
