//go:build ignore

// This executable runs only inside the disposable guest created by router-quality.py.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"
)

type object = map[string]any

const size = 4 << 20
const httpAddr = "127.0.0.1:18600"
const tcpAddr = "127.0.0.1:18601"
const dnsAddr = "127.0.0.1:18602"
const base = "http://" + httpAddr

var disabled atomic.Bool
var downloaded, uploaded atomic.Int64

func check(ok bool, format string, args ...any) {
	if !ok {
		panic(fmt.Sprintf(format, args...))
	}
}
func must(err error) {
	if err != nil {
		panic(err)
	}
}

func call(op, method string, args object, expected string, out any) {
	if args == nil {
		args = object{}
	}
	req, err := json.Marshal(object{"version": 1, "method": method, "args": args})
	must(err)
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/tmp/wrtflow", op)
	cmd.Stdin = bytes.NewReader(req)
	raw, err := cmd.Output()
	must(err)
	var reply struct {
		Version int
		Error   string
		Data    json.RawMessage
	}
	must(json.Unmarshal(raw, &reply))
	check(reply.Version == 1 && reply.Error == expected, "%s: unexpected response v%d error=%q expected=%q", method, reply.Version, reply.Error, expected)
	if out != nil {
		must(json.Unmarshal(reply.Data, out))
	}
}

// The controller and the rpcd wrapper run entirely inside this guest. Never
// follow LuCI redirects or send session data to an environment proxy.
type luci struct {
	client http.Client
	token  string
}

func (l *luci) request(path string, form url.Values, want int) []byte {
	const root = "http://127.0.0.1/cgi-bin/luci/admin/status/wrtflow"
	var res *http.Response
	var err error
	if form == nil {
		res, err = l.client.Get(root + path)
	} else {
		res, err = l.client.PostForm(root+path, form)
	}
	must(err)
	defer res.Body.Close()
	check(res.StatusCode == want || (want == 302 && res.StatusCode == 303), "LuCI %s status %d", path, res.StatusCode)
	data, err := io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
	must(err)
	check(len(data) <= 2<<20, "oversized controller response")
	return data
}

func login() *luci {
	jar, err := cookiejar.New(nil)
	must(err)
	l := &luci{client: http.Client{Jar: jar, Timeout: 16 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	l.request("", url.Values{"luci_username": {"root"}, "luci_password": {""}}, 302)
	var session struct {
		Version int
		Data    struct {
			Writable bool
			Token    string
		}
	}
	must(json.Unmarshal(l.request("/session", nil, 200), &session))
	check(session.Version == 1 && session.Data.Writable && session.Data.Token != "", "no LuCI management session")
	l.token = session.Data.Token
	return l
}

func (l *luci) verify(revision string) {
	var reply struct {
		Version int
		Data    struct{ Revision string }
	}
	must(json.Unmarshal(l.request("/api?method=quality.summary", nil, 200), &reply))
	check(reply.Version == 1 && reply.Data.Revision == revision, "controller and daemon revisions differ")
}

func (l *luci) speed(args object, expected string) {
	raw, err := json.Marshal(object{"version": 1, "method": "quality.speed", "args": args})
	must(err)
	var reply struct {
		Version int
		Error   string
		Data    struct{ Running bool }
	}
	must(json.Unmarshal(l.request("/manage", url.Values{"token": {l.token}, "request": {string(raw)}}, 200), &reply))
	check(reply.Version == 1 && reply.Error == expected && reply.Data.Running == (expected == ""), "LuCI speed: error=%q expected=%q", reply.Error, expected)
}

func tcp() net.Listener {
	ln, err := net.Listen("tcp4", tcpAddr)
	must(err)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	return ln
}

func dns() net.PacketConn {
	conn, err := net.ListenPacket("udp4", dnsAddr)
	must(err)
	go func() {
		b := make([]byte, 512)
		for {
			n, addr, e := conn.ReadFrom(b)
			if e != nil {
				return
			}
			if n < 12 || string(b[12:n]) != "\x05probe\x04test\x00\x00\x01\x00\x01" {
				continue
			}
			b[2] = 0x81
			b[3] = 0x80
			b[7] = 1
			response := append(b[:n], 192, 12, 0, 1, 0, 1, 0, 0, 0, 30, 0, 4, 127, 0, 0, 1)
			if disabled.Load() {
				response[3] = 0x83
				response[7] = 0
				response = response[:n]
			}
			conn.WriteTo(response, addr)
		}
	}()
	return conn
}

func handle(w http.ResponseWriter, r *http.Request) {
	if disabled.Load() {
		w.WriteHeader(503)
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /ping":
		io.WriteString(w, "ok")
	case "HEAD /download":
		w.WriteHeader(200)
	case "GET /download":
		w.Header().Set("Content-Length", fmt.Sprint(size))
		chunk := make([]byte, 32768)
		for i := 0; i < size/len(chunk); i++ {
			time.Sleep(3 * time.Millisecond)
			n, err := w.Write(chunk)
			downloaded.Add(int64(n))
			if err != nil {
				return
			}
		}
	case "POST /upload":
		n, err := io.Copy(io.Discard, io.LimitReader(r.Body, size+1))
		uploaded.Add(n)
		if err != nil || n != size {
			w.WriteHeader(400)
			return
		}
		w.WriteHeader(204)
	default:
		w.WriteHeader(404)
	}
}

type probe struct {
	ID, State                           string
	Samples                             int
	At                                  int64
	RTT, Jitter, DNS, Connect, Response *float64
	LossPct                             float64
	IPv6                                bool
}
type speed struct {
	OK                     bool
	UpBytes, DownBytes     int64
	Up, Down, Idle, Loaded *float64
}
type summary struct {
	Revision     string
	ProbeHistory []struct {
		ID      string
		Samples int
		LossPct float64
	}
	ProbeEvents []struct{ ID, Event string }
	Probes      []probe
	Speeds      []speed
	Running     bool
	Issues      []string
}

func read() summary {
	var result summary
	call("api", "quality.summary", nil, "", &result)
	return result
}
func waitFor(timeout time.Duration, ready func(summary) bool) summary {
	end := time.Now().Add(timeout)
	for {
		result := read()
		if ready(result) {
			return result
		}
		check(time.Now().Before(end), "timeout waiting for quality.summary: %+v", result)
		time.Sleep(400 * time.Millisecond)
	}
}
func valid(x *float64) bool { return x != nil && *x >= 0 && *x < 3000 }
func show(x *float64) string {
	if x == nil {
		return "-"
	}
	return fmt.Sprintf("%.3f", *x)
}
func round(n, losses int, state string) {
	s := waitFor(20*time.Second, func(s summary) bool { return len(s.Probes) == 5 && s.Probes[0].Samples >= n })
	raw, _ := json.Marshal(s.Probes)
	fmt.Printf("round=%d state=%q failures=%d/%d issues=%v\n", n, state, losses, n, s.Issues)
	for _, prefix := range []string{"dns:", "ipv6:", "wan:"} {
		found := false
		for _, issue := range s.Issues {
			found = found || strings.HasPrefix(issue, prefix)
		}
		check(found == (state == "down"), "diagnosis %s at %d: %v", prefix, n, s.Issues)
	}
	check(!s.Running && len(s.Speeds) == 0, "unrequested speed traffic")
	seen := map[string]bool{}
	loss := 100 * float64(losses) / float64(n)
	for _, p := range s.Probes {
		check(!seen[p.ID] && p.At == s.Probes[0].At && p.Samples == n && p.State == state && math.Abs(p.LossPct-loss) < 0.001 && valid(p.RTT), "bad batch %s", raw)
		seen[p.ID] = true
		if n >= 2 {
			check(valid(p.Jitter), "missing jitter %s", p.ID)
		}
		if n == 2 || n == 6 {
			fmt.Printf("%s RTT=%s jitter=%s dns=%s connect=%s response=%s ms loss=%.2f%%\n", p.ID, show(p.RTT), show(p.Jitter), show(p.DNS), show(p.Connect), show(p.Response), p.LossPct)
			switch p.ID {
			case "v4":
				check(!p.IPv6, "v4 marked v6")
			case "v6":
				check(p.IPv6, "v6 not classified")
			case "tcp":
				check(valid(p.Connect), "missing TCP time")
			case "dns":
				check(valid(p.DNS), "missing DNS time")
			case "web":
				check(valid(p.Connect) && valid(p.Response), "missing HTTP timing")
			default:
				panic("unexpected target")
			}
		}
	}
	var status struct{ Signals map[string]float64 }
	call("api", "system.status", nil, "", &status)
	got, ok := status.Signals["quality.lossPct"]
	check(ok && math.Abs(got-loss) < 0.001, "bad loss signal %v", status.Signals)
	for _, key := range []string{"quality.rtt", "quality.jitter"} {
		value, known := status.Signals[key]
		if n >= 2 {
			check(known && value >= 0, "missing signal %s", key)
		}
	}
	for _, k := range []string{"quality.ipv6Down", "quality.dnsDown"} {
		value, ok := status.Signals[k]
		check((n == 1 && !ok) || (n > 1 && ok && ((state == "down" && value == 1) || (state == "up" && value == 0))), "wrong %s at %d: %v", k, n, status.Signals)
	}
}
func manual(l *luci, revision string) {
	l.speed(object{"revision": revision}, "")
	s := waitFor(35*time.Second, func(s summary) bool { return !s.Running && len(s.Speeds) > 0 })
	v := s.Speeds[0]
	check(len(s.Speeds) == 1 && v.OK && v.DownBytes == size && v.UpBytes == size && downloaded.Load() == size && uploaded.Load() == size && v.Up != nil && v.Down != nil && *v.Up > 0 && *v.Down > 0 && valid(v.Idle) && valid(v.Loaded), "invalid speed result %+v", v)
	call("manage", "quality.speed", object{"revision": revision}, "speed_busy", nil)
	fmt.Printf("speed down=%s up=%s Mbps idle=%s loaded=%s ms payload=%d/%d B cooldown=ok\n", show(v.Down), show(v.Up), show(v.Idle), show(v.Loaded), v.DownBytes, v.UpBytes)
}
func main() {
	cmdline, err := os.ReadFile("/proc/cmdline")
	must(err)
	check(strings.Contains(string(cmdline), "wrtflow_j19=isolated"), "guest only")
	ifaces, err := net.Interfaces()
	must(err)
	for _, i := range ifaces {
		check(i.Flags&net.FlagLoopback != 0 || i.Flags&net.FlagUp == 0, "unexpected active interface %s", i.Name)
	}
	for i := 0; i < 100; i++ {
		if _, e := os.Stat("/var/run/wrtflow/manage.sock"); e == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	var initial struct{ Revision string }
	call("api", "config.get", object{"module": "quality"}, "", &initial)
	check(initial.Revision != "", "missing initial quality revision")
	revision := initial.Revision
	l := login()
	defer l.client.CloseIdleConnections()
	l.verify(revision)
	l.speed(object{}, "config_changed")
	l.speed(object{"revision": revision}, "speed_disabled")
	original := read()
	check(original.Revision == revision, "initial summary revision")
	check(len(original.Probes) == 0 && !original.Running && len(original.Speeds) == 0, "default traffic")
	call("manage", "quality.speed", object{"revision": revision}, "speed_disabled", nil)
	ln := tcp()
	defer func() { ln.Close() }()
	resolver := dns()
	defer resolver.Close()
	listener, err := net.Listen("tcp4", httpAddr)
	must(err)
	server := &http.Server{Handler: http.HandlerFunc(handle), ReadTimeout: 8 * time.Second, WriteTimeout: 8 * time.Second}
	go server.Serve(listener)
	defer server.Close()
	speedEnabled := len(os.Args) == 2 && os.Args[1] == "--speed"
	config := object{"enabled": true, "interval": 10, "timeout": 2, "fail": 2, "recover": 2, "targets": []object{
		{"id": "v4", "kind": "icmp", "url": "127.0.0.1"},
		{"id": "v6", "kind": "icmp", "url": "::1"},
		{"id": "tcp", "kind": "tcp", "url": tcpAddr},
		{"id": "dns", "kind": "dns", "url": dnsAddr, "domain": "probe.test"},
		{"id": "web", "kind": "http", "url": base + "/ping"},
	}, "speed": object{"enabled": speedEnabled, "minutes": 0, "download": object{"url": base + "/download"}, "upload": object{"url": base + "/upload"}}}
	var saved struct {
		Revision string
		Config   struct{ Targets []struct{ URL string } }
	}
	call("manage", "config.set", object{"module": "quality", "config": config, "revision": revision}, "", &saved)
	check(saved.Revision != "" && saved.Revision != revision, "quality revision did not advance")
	call("manage", "quality.speed", object{"revision": revision}, "config_changed", nil)
	l.speed(object{"revision": revision}, "config_changed")
	revision = saved.Revision
	l.verify(revision)
	fmt.Println("LuCI and Go revisions agree; missing/stale speed revisions rejected")
	check(len(saved.Config.Targets) == 5, "save failed")
	for _, p := range saved.Config.Targets {
		check(p.URL == "********", "unmasked target")
	}
	round(1, 0, "")
	round(2, 0, "up")
	// Fail all five targets without changing the probe configuration.
	paths := []string{"/proc/sys/net/ipv4/icmp_echo_ignore_all", "/proc/sys/net/ipv6/icmp/echo_ignore_all"}
	for _, path := range paths {
		original, e := os.ReadFile(path)
		must(e)
		check(strings.TrimSpace(string(original)) == "0", "echo already disabled")
		defer os.WriteFile(path, original, 0600)
		must(os.WriteFile(path, []byte("1\n"), 0600))
	}
	disabled.Store(true)
	must(ln.Close())
	round(3, 1, "up")
	round(4, 2, "down")
	for _, path := range paths {
		must(os.WriteFile(path, []byte("0\n"), 0600))
	}
	disabled.Store(false)
	ln = tcp()
	round(5, 2, "down")
	round(6, 2, "up")
	check(downloaded.Load() == 0 && uploaded.Load() == 0, "unexpected speed payload before manual request")
	var history summary
	call("api", "quality.summary", object{"to": time.Now().Unix() + 1}, "", &history)
	check(history.Revision == revision, "changed summary revision")
	samples := map[string]int{}
	failures := map[string]float64{}
	for _, b := range history.ProbeHistory {
		samples[b.ID] += b.Samples
		failures[b.ID] += float64(b.Samples) * b.LossPct / 100
	}
	transitions := map[string][]string{}
	for _, e := range history.ProbeEvents {
		if e.Event == "down" || e.Event == "recovered" {
			transitions[e.ID] = append(transitions[e.ID], e.Event)
		}
	}
	for _, id := range []string{"v4", "v6", "dns", "tcp", "web"} {
		check(samples[id] == 6 && math.Abs(failures[id]-2) < 0.001 && strings.Join(transitions[id], ",") == "down,recovered", "history mismatch %s count=%d failures=%f events=%v", id, samples[id], failures[id], transitions[id])
	}
	fmt.Println("history: 5 targets x 6 samples, 2 failures and down/recovered per target")
	if speedEnabled {
		manual(l, revision)
	} else {
		check(downloaded.Load() == 0 && uploaded.Load() == 0, "unexpected transfer")
	}
	var log struct {
		Events []struct{ Kind, Key, Message string }
	}
	call("api", "events.list", nil, "", &log)
	changes := map[string][]string{}
	completed := 0
	for _, e := range log.Events {
		if e.Kind == "speed.complete" && e.Message == "complete" {
			completed++
		}
		if e.Kind == "quality.change" {
			changes[e.Key] = append(changes[e.Key], e.Message)
		}
	}
	for _, id := range []string{"v4", "v6", "dns", "tcp", "web"} {
		check(strings.Join(changes[id], ",") == "up,down,up", "events %v", changes)
	}
	check(speedEnabled && completed == 1 || !speedEnabled && completed == 0, "unexpected speed events: %d", completed)
	fmt.Printf("events=%v speed.complete=%d\n", changes, completed)
	call("manage", "config.set", object{"module": "quality", "config": object{}, "revision": revision}, "", nil)
	check(len(read().Probes) == 0, "probes retained after disable")
	fmt.Println("J19 PASS")
}
