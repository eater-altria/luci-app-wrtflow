package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type alertChannel struct {
	Kind     string `json:"kind"`
	Enabled  bool   `json:"enabled"`
	URL      string `json:"url,omitempty"`
	Token    string `json:"token,omitempty"`
	Chat     string `json:"chat,omitempty"`
	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
	Password string `json:"password,omitempty"`
}
type alertSender func(context.Context, alertChannel, string) (bool, bool)

var alertSenders = map[string]alertSender{"webhook": alertHTTP, "bark": alertHTTP, "telegram": alertHTTP, "ha": alertHTTP, "gotify": alertHTTP, "smtp": alertSMTP}

// Registration is restricted to package initialization. After startup these
// tables are read concurrently by config validation and notification workers.
var alertExtensions = map[string]func(alertChannel) bool{}

func registerAlertHTTPS(kind string, validate func(alertChannel) bool, send alertSender) bool {
	if !alertID.MatchString(kind) || alertSenders[kind] != nil || validate == nil || send == nil {
		return false
	}
	alertExtensions[kind] = validate
	alertSenders[kind] = send
	return true
}

var alertBot = regexp.MustCompile("^[0-9]+:[a-zA-Z0-9_-]+$")
var alertChat = regexp.MustCompile("^(-?[0-9]+|@[a-zA-Z0-9_]+)$")

func alertAddress(v string) bool {
	m, err := mail.ParseAddress(v)
	return err == nil && m.Address == v && len(v) <= 254
}
func (c alertChannel) valid() bool {
	if alertSenders[c.Kind] == nil {
		return false
	}
	for _, s := range []string{c.URL, c.Token, c.Chat, c.From, c.To, c.Password} {
		if len(s) > 2048 || strings.ContainsAny(s, "\r\n\x00") || s == "********" {
			return false
		}
	}
	if c.Kind != "smtp" && (c.Password != "" || c.From != "" || c.To != "") || c.Kind != "telegram" && c.Chat != "" {
		return false
	}
	if c.Kind == "telegram" {
		return c.URL == "" && (!c.Enabled || c.Chat != "" && c.Token != "") && (c.Chat == "" || alertChat.MatchString(c.Chat)) && (c.Token == "" || alertBot.MatchString(c.Token))
	}
	u, err := url.Parse(c.URL)
	if err != nil || u.User != nil || u.Fragment != "" || c.URL != "" && u.Hostname() == "" || c.Enabled && c.URL == "" {
		return false
	}
	if u.Port() != "" {
		p, err := strconv.Atoi(u.Port())
		if err != nil || p < 1 || p > 65535 {
			return false
		}
	}
	if c.Kind == "smtp" {
		return c.Token == "" && (c.URL == "" || u.Scheme == "smtps" && u.Port() != "" && u.Path == "" && u.RawQuery == "") && (c.From == "" || alertAddress(c.From)) && (c.To == "" || alertAddress(c.To)) && (!c.Enabled || c.From != "" && c.To != "" && c.Password != "")
	}
	if c.URL != "" && u.Scheme != "https" {
		return false
	}
	if validate := alertExtensions[c.Kind]; validate != nil {
		return validate(c)
	}
	if c.Kind == "webhook" {
		return c.Token == ""
	}
	if c.Kind != "ha" && u.RawQuery != "" {
		return false
	}
	return !c.Enabled || strings.TrimSpace(c.Token) != ""
}

type alertCounts struct {
	Sent    uint64 `json:"sent"`
	Failed  uint64 `json:"failed"`
	Dropped uint64 `json:"dropped"`
}

// An open and its recovery share the same receipt even if both arrive
// before the sender wakes up. Only confirmed destinations survive restart.
type alertReceipt struct {
	Delivered []string `json:"delivered"`
}
type alertOutcome struct {
	remaining int
	delivered bool
}
type alertJob struct {
	gen       uint64
	kind, msg string
	recovery  bool
	receipt   *alertReceipt
	outcome   *alertOutcome
}

func (a *alertEngine) enqueue(kind, msg string) bool {
	return a.offer(alertJob{gen: a.delivery, kind: kind, msg: msg})
}
func (a *alertEngine) offer(job alertJob) bool {
	select {
	case a.queue <- job:
		return true
	default:
		a.Dropped++
		return false
	}
}
func (a *alertEngine) discardLocked(job alertJob) {
	a.Dropped++
	a.markLost(job.outcome)
}
func (a *alertEngine) markLost(out *alertOutcome) {
	if out == nil {
		return
	}
	for i := len(a.Alerts) - 1; i >= 0; i-- {
		if a.Alerts[i].outcome == out {
			a.Alerts[i].Dropped = true
			a.Alerts[i].Suppressed = true
			return
		}
	}
}

const alertCounterLimit = 32

// Caller holds the engine lock. Counts use requests for Sent/Failed and
// individual destination jobs for Dropped.
func (a *alertEngine) finishLocked(kind string, jobs []alertJob, sent, failed bool) {
	if a.Channels == nil {
		a.Channels = map[string]alertCounts{}
	}
	stats := a.Channels[kind]
	if sent {
		stats.Sent++
		a.Sent++
	} else {
		if failed {
			stats.Failed++
			a.Failed++
		}
		stats.Dropped += uint64(len(jobs))
		a.Dropped += uint64(len(jobs))
	}
	a.Channels[kind] = stats
	a.trimCounters(a.Channels, kind)
	for _, job := range jobs {
		if sent && !job.recovery && job.receipt != nil {
			job.receipt.Delivered = append(job.receipt.Delivered, kind)
		}
		if out := job.outcome; out != nil {
			out.remaining--
			out.delivered = out.delivered || sent
			if out.remaining == 0 && !out.delivered {
				a.markLost(out)
				if !job.recovery && job.receipt != nil {
					for id, state := range a.States {
						if state.Receipt == job.receipt {
							state.Opened = false
							state.Receipt = nil
							a.States[id] = state
							break
						}
					}
				}
			}
		}
	}
}

// Each enabled destination has one FIFO and one worker. Slow requests
// cannot consume another destination's queue or reorder its recoveries.
func (a *alertEngine) deliver(ctx context.Context, r *Runtime, senders map[string]alertSender) {
	var workers sync.WaitGroup
	var generation uint64
	var routes map[string]chan alertJob
	defer workers.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-a.queue:
			a.Lock()
			if job.gen != a.delivery || ctx.Err() != nil {
				a.discardLocked(job)
				a.Unlock()
				continue
			}
			if routes == nil || generation != job.gen {
				a.Unlock()
				workers.Wait()
				a.Lock()
				if job.gen != a.delivery || ctx.Err() != nil {
					a.discardLocked(job)
					a.Unlock()
					continue
				}
				generation = job.gen
				routes = map[string]chan alertJob{}
				lifetime, cancel := context.WithCancel(ctx)
				a.stopBatch = cancel
				for _, ch := range a.cfg.Channels {
					if !ch.Enabled {
						continue
					}
					queue := make(chan alertJob, 64)
					routes[ch.Kind] = queue
					workers.Add(1)
					go func() { defer workers.Done(); a.channelWorker(lifetime, r, senders, ch, queue) }()
				}
			}
			for kind, queue := range routes {
				if job.kind != "" && job.kind != kind {
					continue
				}
				select {
				case queue <- job:
				default:
					a.finishLocked(kind, []alertJob{job}, false, false)
					a.publish(r)
				}
			}
			a.Unlock()
		}
	}
}
func (a *alertEngine) channelWorker(ctx context.Context, r *Runtime, senders map[string]alertSender, ch alertChannel, queue <-chan alertJob) {
	defer func() {
		a.Lock()
		defer a.Unlock()
		for len(queue) > 0 {
			a.finishLocked(ch.Kind, []alertJob{<-queue}, false, false)
		}
		a.publish(r)
	}()
	for {
		var first alertJob
		select {
		case <-ctx.Done():
			return
		case first = <-queue:
		}
		batch := []alertJob{first}
		timer := time.NewTimer(time.Second)
	collect:
		for len(batch) < 64 {
			select {
			case <-ctx.Done():
				break collect
			case <-timer.C:
				break collect
			case j := <-queue:
				batch = append(batch, j)
			}
		}
		timer.Stop()
		if !a.sendBatch(ctx, r, senders, []alertChannel{ch}, batch) {
			return
		}
	}
}
func (a *alertEngine) sendBatch(ctx context.Context, r *Runtime, senders map[string]alertSender, channels []alertChannel, batch []alertJob) bool {
	var wg sync.WaitGroup
	for _, ch := range channels {
		if !ch.Enabled {
			continue
		}
		run := func() { a.sendParts(ctx, r, senders[ch.Kind], ch, batch) }
		if len(channels) == 1 {
			run()
			break
		}
		wg.Add(1)
		go func() { defer wg.Done(); run() }()
	}
	wg.Wait()
	return ctx.Err() == nil
}
func (a *alertEngine) sendParts(ctx context.Context, r *Runtime, send alertSender, ch alertChannel, batch []alertJob) {
	var body strings.Builder
	var part []alertJob
	flush := func() {
		if len(part) == 0 {
			return
		}
		ok := false
		for attempt := 0; attempt < 2 && ctx.Err() == nil; attempt++ {
			call, cancel := context.WithTimeout(ctx, 8*time.Second)
			var retry bool
			ok, retry = send(call, ch, body.String())
			cancel()
			if ok || !retry || attempt > 0 {
				break
			}
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
		}
		a.Lock()
		a.finishLocked(ch.Kind, part, ok, !ok && ctx.Err() == nil)
		a.publish(r)
		a.Unlock()
		body.Reset()
		part = part[:0]
	}
	for _, j := range batch {
		if j.kind != "" && j.kind != ch.Kind {
			continue
		}
		if j.recovery {
			// Flush only when this job depends on an open in the current part.
			for _, pending := range part {
				if !pending.recovery && pending.receipt == j.receipt {
					flush()
					break
				}
			}
			a.Lock()
			confirmed := j.receipt != nil && slices.Contains(j.receipt.Delivered, ch.Kind)
			if !confirmed {
				a.finishLocked(ch.Kind, []alertJob{j}, false, false)
				a.publish(r)
			}
			a.Unlock()
			if !confirmed {
				continue
			}
		}
		if body.Len()+1+len(j.msg) > 3600 {
			flush()
		}
		if body.Len() > 0 {
			body.WriteByte('\n')
		}
		body.WriteString(j.msg)
		part = append(part, j)
	}
	flush()
}

func alertRequest(ctx context.Context, c alertChannel, msg string) *http.Request {
	endpoint := c.URL
	body := map[string]string{"message": msg}
	switch c.Kind {
	case "telegram":
		endpoint = "https://api.telegram.org/bot" + c.Token + "/sendMessage"
		body = map[string]string{"chat_id": c.Chat, "text": msg}
	case "bark":
		endpoint = strings.TrimRight(endpoint, "/") + "/push"
		body = map[string]string{"device_key": c.Token, "title": "WRTFlow", "body": msg}
	case "gotify":
		endpoint = strings.TrimRight(endpoint, "/") + "/message"
		body["title"] = "WRTFlow"
	case "ha":
		body["title"] = "WRTFlow"
	}
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Kind == "ha" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if c.Kind == "gotify" {
		req.Header.Set("X-Gotify-Key", c.Token)
	}
	return req
}
func alertHTTP(ctx context.Context, c alertChannel, msg string) (bool, bool) {
	// Transport can keep dialing or handshaking after RoundTrip returns.
	// Bind the socket itself to the notification's deadline and cancellation.
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 8192, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, TLSHandshakeTimeout: 8 * time.Second}
	tr.DialContext = func(_ context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{Deadline: deadline}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		if err = conn.SetDeadline(deadline); err != nil {
			conn.Close()
			return nil, err
		}
		context.AfterFunc(ctx, func() { conn.Close() })
		return conn, nil
	}
	return alertPost(tr, alertRequest(ctx, c, msg), c.Kind)
}
func alertPost(tr http.RoundTripper, req *http.Request, kind string) (bool, bool) {
	if req == nil {
		return false, false
	}
	res, err := tr.RoundTrip(req)
	if err != nil {
		return false, true
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return false, res.StatusCode >= 500
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16385))
	if err != nil || len(raw) > 16384 {
		return false, false
	}
	if kind == "telegram" || kind == "bark" {
		var v struct {
			OK   bool
			Code int
		}
		return json.Unmarshal(raw, &v) == nil && (kind == "telegram" && v.OK || kind == "bark" && v.Code == 200), false
	}
	return true, false
}

type alertConn struct {
	net.Conn
	reader io.Reader
}

func (c alertConn) Read(b []byte) (int, error) { return c.reader.Read(b) }
func alertSMTP(ctx context.Context, c alertChannel, msg string) (bool, bool) {
	u, _ := url.Parse(c.URL)
	d := net.Dialer{}
	conn, err := d.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return false, false
	}
	return alertMail(ctx, conn, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12}, c, msg)
}
func alertMail(ctx context.Context, conn net.Conn, config *tls.Config, c alertChannel, msg string) (bool, bool) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil {
		return false, false
	}
	secure := tls.Client(alertConn{conn, io.LimitReader(conn, 65536)}, config)
	client, err := smtp.NewClient(secure, config.ServerName)
	if err != nil {
		return false, false
	}
	defer client.Close()
	if client.Auth(smtp.PlainAuth("", c.From, c.Password, config.ServerName)) != nil || client.Mail(c.From) != nil || client.Rcpt(c.To) != nil {
		return false, false
	}
	w, err := client.Data()
	if err != nil {
		return false, false
	}
	data := "From: " + c.From + "\r\nTo: " + c.To + "\r\nSubject: WRTFlow\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n"
	encoded := base64.StdEncoding.EncodeToString([]byte(msg))
	for len(encoded) > 0 {
		n := min(76, len(encoded))
		data += encoded[:n] + "\r\n"
		encoded = encoded[n:]
	}
	if _, err = io.WriteString(w, data); err != nil {
		return false, false
	}
	return w.Close() == nil, false
}
