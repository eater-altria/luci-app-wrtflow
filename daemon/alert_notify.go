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
	"strconv"
	"strings"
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

type alertJob struct {
	gen       uint64
	kind, msg string
}

func (a *alertEngine) enqueue(kind, msg string) bool {
	select {
	case a.queue <- alertJob{a.delivery, kind, msg}:
		return true
	default:
		a.Dropped++
		return false
	}
}
func (a *alertEngine) deliver(ctx context.Context, r *Runtime, senders map[string]alertSender) {
	for {
		var first alertJob
		select {
		case <-ctx.Done():
			return
		case first = <-a.queue:
		}
		batch := []alertJob{first}
		timer := time.NewTimer(time.Second)
	collect:
		for len(batch) < 64 {
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				break collect
			case j := <-a.queue:
				batch = append(batch, j)
			}
		}
		timer.Stop()
		a.Lock()
		gen := a.delivery
		current := batch[:0]
		for _, job := range batch {
			if job.gen == gen {
				current = append(current, job)
			} else {
				a.Dropped++
			}
		}
		channels := a.cfg.Channels
		sending, cancel := context.WithCancel(ctx)
		a.stopBatch = cancel
		a.Unlock()
		completed := a.sendBatch(sending, r, senders, channels, current)
		cancel()
		a.Lock()
		if !completed {
			a.Dropped += uint64(len(current))
		}
		a.stopBatch = nil
		a.Unlock()
	}
}

// Apply cancels this context before replacing delivery destinations.
func (a *alertEngine) sendBatch(ctx context.Context, r *Runtime, senders map[string]alertSender, channels []alertChannel, batch []alertJob) bool {
	for _, ch := range channels {
		if !ch.Enabled {
			continue
		}
		var lines []string
		size := 0
		for _, j := range batch {
			if j.kind != "" && j.kind != ch.Kind {
				continue
			}
			if size+len(j.msg) > 3600 {
				lines = append(lines, "更多告警请查看 WRTFlow")
				break
			}
			lines = append(lines, j.msg)
			size += len(j.msg) + 1
		}
		if len(lines) == 0 {
			continue
		}
		for attempt := 0; attempt < 2; attempt++ {
			if ctx.Err() != nil {
				return false
			}
			call, cancel := context.WithTimeout(ctx, 8*time.Second)
			ok, retry := senders[ch.Kind](call, ch, strings.Join(lines, "\n"))
			cancel()
			if ctx.Err() != nil {
				return false
			}
			if !ok && retry && attempt == 0 {
				select {
				case <-ctx.Done():
					return false
				case <-time.After(time.Second):
				}
				continue
			}
			a.Lock()
			if ok {
				a.Sent++
			} else {
				a.Failed++
			}
			a.publish(r)
			a.Unlock()
			break
		}
	}
	return true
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
