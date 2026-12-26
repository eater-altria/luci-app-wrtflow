package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var qualityLabel = regexp.MustCompile("^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$")

func qualityHost(h string) bool {
	if len(h) == 0 || len(h) > 253 {
		return false
	}
	for _, l := range strings.Split(h, ".") {
		if !qualityLabel.MatchString(l) {
			return false
		}
	}
	return true
}
func qualityURL(raw string, proxy bool) bool {
	if len(raw) > 1024 || strings.ContainsAny(raw, "#\\") {
		return false
	}
	u, e := url.Parse(raw)
	if e != nil || u.User != nil || u.Scheme != "http" && u.Scheme != "https" || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if p := u.Port(); p != "" {
		v, e := strconv.ParseUint(p, 10, 16)
		if e != nil || v == 0 {
			return false
		}
	}
	return (net.ParseIP(u.Hostname()) != nil || qualityHost(u.Hostname())) && (!proxy || u.Scheme == "http" && u.Path == "" && u.RawQuery == "")
}
func (t qualityTarget) valid() bool {
	if t.Kind != "http" && t.Proxy.URL != "" || t.Kind != "dns" && t.Domain != "" {
		return false
	}
	switch t.Kind {
	case "publicip":
		return strings.HasPrefix(t.URL, "https://") && qualityURL(t.URL, false)
	case "icmp":
		return net.ParseIP(t.URL) != nil
	case "tcp", "dns":
		a, e := netip.ParseAddrPort(t.URL)
		return e == nil && a.Port() > 0 && a.Addr().Zone() == "" && (t.Kind == "tcp" || qualityHost(t.Domain))
	case "http":
		return qualityURL(t.URL, false) && (t.Proxy.URL == "" || qualityURL(t.Proxy.URL, true))
	}
	return false
}

type qualityProbe struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Path         string `json:"path"`
	State        string `json:"state"`
	Family       string `json:"family"`
	Series       uint32 `json:"series,omitempty"`
	PublicFamily string `json:"publicFamily,omitempty"`
	publicAddr   netip.Addr
	mark         string
	ipv4         bool
	IPv6         bool     `json:"ipv6"`
	At           int64    `json:"at"`
	RTT          *float64 `json:"rtt"`
	Jitter       *float64 `json:"jitter"`
	DNS          *float64 `json:"dns"`
	Connect      *float64 `json:"connect"`
	Response     *float64 `json:"response"`
	LossPct      float64  `json:"lossPct"`
	Samples      int      `json:"samples"`
	window       []float64
}

func (p *qualityProbe) record(c qualityConfig, v float64) {
	p.window = qualityTail(p.window, v, 20)
	p.Samples = len(p.window)
	losses, run, n, j := 0, 0, 0, 0
	sum, diff := 0., 0.
	for i, x := range p.window {
		if (x < 0) == (v < 0) {
			run++
		} else {
			run = 0
		}
		if x < 0 {
			losses++
			continue
		}
		sum += x
		n++
		if i > 0 && p.window[i-1] >= 0 {
			diff += math.Abs(x - p.window[i-1])
			j++
		}
	}
	p.LossPct = 100 * float64(losses) / float64(p.Samples)
	p.RTT = nil
	p.Jitter = nil
	if n > 0 {
		p.RTT = qualityFloat(sum / float64(n))
	}
	if j > 0 {
		p.Jitter = qualityFloat(diff / float64(j))
	}
	if v < 0 && run >= c.Fail {
		p.State = "down"
	} else if v >= 0 && run >= c.Recover {
		p.State = "up"
	}
}
func qualityMS(t time.Time) float64 { return float64(time.Since(t)) / 1e6 }
func qualityClient(ctx context.Context, proxy string) *http.Client {
	tr := &http.Transport{DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 16384, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 8 * time.Second}
	// Transport may detach CONNECT and dialing from the request lifetime.
	tr.DialContext = func(_ context.Context, network, addr string) (net.Conn, error) {
		conn, e := (&net.Dialer{Timeout: 8 * time.Second}).DialContext(ctx, network, addr)
		if e != nil {
			return nil, e
		}
		if deadline, ok := ctx.Deadline(); ok {
			conn.SetDeadline(deadline)
		}
		context.AfterFunc(ctx, func() { conn.Close() })
		return conn, nil
	}
	if proxy != "" {
		u, _ := url.Parse(proxy)
		tr.Proxy = http.ProxyURL(u)
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func qualityHTTP(ctx context.Context, t qualityTarget, p *qualityProbe) bool {
	start := time.Now()
	var mu sync.Mutex
	var dns, connect time.Time
	var d, c, f *float64
	trace := &httptrace.ClientTrace{
		DNSStart: func(httptrace.DNSStartInfo) { mu.Lock(); defer mu.Unlock(); dns = time.Now() },
		DNSDone: func(httptrace.DNSDoneInfo) {
			mu.Lock()
			defer mu.Unlock()
			if !dns.IsZero() {
				d = qualityFloat(qualityMS(dns))
			}
		},
		ConnectStart: func(string, string) { mu.Lock(); defer mu.Unlock(); connect = time.Now() },
		ConnectDone: func(_, _ string, e error) {
			mu.Lock()
			defer mu.Unlock()
			if e == nil && !connect.IsZero() {
				c = qualityFloat(qualityMS(connect))
			}
		},
		GotFirstResponseByte: func() { mu.Lock(); defer mu.Unlock(); f = qualityFloat(qualityMS(start)) },
	}
	req, e := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), "GET", t.URL, nil)
	if e != nil {
		return false
	}
	resp, e := qualityClient(req.Context(), t.Proxy.URL).Do(req)
	mu.Lock()
	p.DNS = d
	p.Connect = c
	p.Response = f
	mu.Unlock()
	if e != nil {
		// The socket and context use the same deadline. The socket timer
		// can fire first, before the context has published its timeout.
		if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
			<-ctx.Done()
		}
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 || resp.ContentLength > 65536 {
		return false
	}
	n, e := io.Copy(io.Discard, io.LimitReader(resp.Body, 65537))
	return n <= 65536 && e == nil
}
func qualityEcho(ctx context.Context, host string) bool {
	ip := net.ParseIP(host)
	network := "ip4:icmp"
	typ, reply := byte(8), byte(0)
	if ip.To4() == nil {
		network = "ip6:ipv6-icmp"
		typ, reply = 128, 129
	}
	conn, e := (&net.Dialer{}).DialContext(ctx, network, host)
	if e != nil {
		return false
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	packet := make([]byte, 24)
	packet[0] = typ
	rand.Read(packet[4:])
	if typ == 8 {
		var sum uint32
		for i := 0; i < len(packet); i += 2 {
			sum += uint32(binary.BigEndian.Uint16(packet[i:]))
		}
		for sum > 65535 {
			sum = sum>>16 + sum&65535
		}
		binary.BigEndian.PutUint16(packet[2:], ^uint16(sum))
	}
	if _, e = conn.Write(packet); e != nil {
		return false
	}
	buf := make([]byte, 128)
	for i := 0; i < 32; i++ {
		n, peer, e := conn.(*net.IPConn).ReadFromIP(buf)
		if e != nil {
			return false
		}
		if peer != nil && peer.IP.Equal(ip) && qualityReply(buf[:n], packet, reply, ip) {
			return true
		}
	}
	return false
}
func qualityMeasure(ctx context.Context, t qualityTarget, p *qualityProbe) bool {
	p.DNS = nil
	p.Connect = nil
	p.Response = nil
	host := t.URL
	switch t.Kind {
	case "tcp", "dns":
		host, _, _ = net.SplitHostPort(host)
	case "http", "publicip":
		u, _ := url.Parse(t.URL)
		host = u.Hostname()
	}
	p.ipv4 = net.ParseIP(host).To4() != nil
	p.IPv6 = net.ParseIP(host) != nil && net.ParseIP(host).To4() == nil
	p.Family = "unknown"
	if p.ipv4 {
		p.Family = "ipv4"
	} else if p.IPv6 {
		p.Family = "ipv6"
	}
	start := time.Now()
	switch t.Kind {
	case "publicip":
		p.PublicFamily = "unknown"
		p.mark = ""
		p.publicAddr = qualityPublicRequest(ctx, qualityClient(ctx, ""), t.URL)
		if p.publicAddr.Is4() {
			p.PublicFamily = "ipv4"
		} else if p.publicAddr.Is6() {
			p.PublicFamily = "ipv6"
		}
		return p.publicAddr.IsValid()
	case "http":
		return qualityHTTP(ctx, t, p)
	case "tcp":
		conn, e := (&net.Dialer{}).DialContext(ctx, "tcp", t.URL)
		if e != nil {
			return false
		}
		conn.Close()
		p.Connect = qualityFloat(qualityMS(start))
		return true
	case "dns":
		ok := qualityDNS(ctx, t)
		p.DNS = qualityFloat(qualityMS(start))
		return ok
	case "icmp":
		return qualityEcho(ctx, t.URL)
	}
	return false
}
func (q *qualityState) analysis(now int64) (map[string]float64, []string) {
	m := map[string]float64{}
	issues := []string{}
	if now >= q.at && now-q.at <= 300 && q.wan != "" {
		m["wanDown"] = 0
		if q.wan == "down" {
			m["wanDown"] = 1
			issues = append(issues, "wan:telemetry")
		}
	}
	// An unknown link state does not erase confirmed events in the rolling window.
	if q.at > 0 || len(q.Redials) > 0 {
		m["redials"] = 0
		for _, w := range q.prev {
			if w.Known && w.Protocol == "pppoe" && now >= w.at && now-w.at <= 300 {
				m["pppoeRedials"] = 0
				break
			}
		}
		for _, e := range q.Redials {
			if e.At > now-3600 && e.At <= now {
				m["redials"] += float64(e.Count)
				if e.PPPoE > 0 {
					m["pppoeRedials"] += float64(e.PPPoE)
				}
			}
		}
	}
	counts := map[string]int{}
	var v4, v6 bool
	failed, good := []string{}, 0
	classes := map[string][]string{}
	for _, p := range q.probes {
		if now < p.At || now-p.At > int64(q.cfg.Interval*2) {
			continue
		}
		m["lossPct"] += p.LossPct
		counts["lossPct"]++
		for k, v := range map[string]*float64{"rtt": p.RTT, "jitter": p.Jitter} {
			if v != nil {
				m[k] += *v
				counts[k]++
			}
		}
		if p.RTT != nil && *p.RTT >= 200 {
			issues = append(issues, "latency:"+p.ID)
		}
		if p.Samples >= 3 && p.LossPct >= 10 {
			issues = append(issues, "loss:"+p.ID)
		}
		if p.Jitter != nil && *p.Jitter >= 50 && p.LossPct > 0 {
			issues = append(issues, "congestion:"+p.ID)
		}
		if p.State == "" {
			continue
		}
		if p.Path == "proxy" {
			if p.State == "down" {
				issues = append(issues, "proxy:"+p.ID)
			}
			continue
		}
		if p.State == "down" {
			v4 = v4 || p.ipv4
			v6 = v6 || p.IPv6
			failed = append(failed, p.ID)
		} else {
			good++
		}
		for k, match := range map[string]bool{"dns": p.Kind == "dns", "ipv6": p.IPv6} {
			if match {
				classes[k] = append(classes[k], p.ID)
				if p.State == "up" {
					m[k+"Down"] = 0
				}
			}
		}
	}
	for _, k := range []string{"dns", "ipv6"} {
		if ids := classes[k]; len(ids) > 0 {
			if _, ok := m[k+"Down"]; !ok {
				m[k+"Down"] = 1
				issues = append(issues, k+":"+strings.Join(ids, ","))
			}
		}
	}
	for k, n := range counts {
		m[k] /= float64(n)
	}
	if len(failed) == 1 && good > 0 {
		issues = append(issues, "target:"+failed[0])
	}
	if v4 && v6 && good == 0 {
		issues = append(issues, "wan:"+strings.Join(failed, ","))
	}
	return m, issues
}
func (q *qualityState) publish(r *Runtime, now int64) {
	m, _ := q.analysis(now)
	r.SetSignals("quality", m)
}
func (q *qualityState) run(ctx context.Context, r *Runtime) {
	q.Lock()
	q.lifecycle = ctx
	q.Unlock()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			q.tick(ctx, r)
		}
	}
}
func (q *qualityState) resetProbes() {
	if q.cancel != nil {
		q.cancel()
	}
	q.generation++
	q.sessions = nil
	q.probes = nil
	q.lastProbe = 0
}
func (q *qualityState) tick(ctx context.Context, r *Runtime) {
	q.Lock()
	now := r.now().Unix()
	c := q.cfg
	if now < q.lastProbe {
		q.resetProbes()
	}
	if now < q.lastSpeed {
		q.lastSpeed = now
	}
	gen := q.generation
	q.publish(r, now)
	if c.Speed.Enabled && c.Speed.Minutes > 0 && now-q.lastSpeed >= int64(c.Speed.Minutes*60) {
		q.startSpeed(ctx, r, now)
	}
	if !c.Enabled || q.lastProbe > 0 && now-q.lastProbe < int64(c.Interval) {
		q.Unlock()
		return
	}
	q.prepareSessions(c.Targets)
	q.lastProbe = now
	batch, cancel := context.WithTimeout(ctx, time.Duration(c.Timeout)*time.Second)
	q.cancel = cancel
	defer cancel()
	ps := make([]qualityProbe, len(c.Targets))
	for i, t := range c.Targets {
		ps[i].Series = q.sessions[t.ID].series
	}
	previous := map[string]qualityProbe{}
	for _, p := range q.probes {
		if p.At <= now && now-p.At <= int64(c.Interval*2) {
			previous[p.ID] = p
		}
	}
	q.Unlock()
	var wg sync.WaitGroup
	for i, target := range c.Targets {
		if prior, ok := previous[target.ID]; ok && prior.Series == ps[i].Series {
			ps[i] = prior
			if now-prior.At < int64(c.Interval) {
				continue
			}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := &ps[i]
			p.At = now
			p.ID = target.ID
			p.Kind = target.Kind
			p.Path = "direct"
			if target.Proxy.URL != "" {
				p.Path = "proxy"
			}
			start := time.Now()
			ok := qualityMeasure(batch, target, p)
			v := qualityMS(start)
			if !ok {
				v = -1
			}
			p.record(c, v)
		}()
	}
	wg.Wait()
	q.Lock()
	defer q.Unlock()
	if q.generation != gen || ctx.Err() != nil {
		return
	}
	for i := range ps {
		p := &ps[i]
		if p.Kind == "publicip" && previous[p.ID].At != p.At {
			p.mark = q.sessions[p.ID].observePublic(r, p.publicAddr)
			p.publicAddr = netip.Addr{}
		}
		q.lastProbe = min(q.lastProbe, p.At)
		if p.State != "" && previous[p.ID].State != p.State {
			level := "info"
			if p.State == "down" {
				level = "warning"
			}
			r.Emit("quality.change", p.ID, p.State, level)
		}
	}
	q.probes = ps
	signals, issues := q.analysis(r.now().Unix())
	q.archiveRound(now, previous, issues)
	r.SetSignals("quality", signals)
}

// Send a single A question to the configured endpoint. A system resolver
// may satisfy a lookup from /etc/hosts without testing this server.
func qualityDNS(ctx context.Context, t qualityTarget) bool {
	conn, e := (&net.Dialer{}).DialContext(ctx, "udp", t.URL)
	if e != nil {
		return false
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	query := make([]byte, 12)
	rand.Read(query[:2])
	query[2] = 1
	query[5] = 1
	for _, part := range strings.Split(t.Domain, ".") {
		query = append(query, byte(len(part)))
		query = append(query, part...)
	}
	query = append(query, 0, 0, 1, 0, 1)
	if _, e = conn.Write(query); e != nil {
		return false
	}
	b := make([]byte, 513)
	n, e := conn.Read(b)
	if e != nil || n > 512 || n < len(query) || string(b[:2]) != string(query[:2]) || b[2]&0xfa != 0x80 || b[3]&15 != 0 || binary.BigEndian.Uint16(b[4:]) != 1 || string(b[12:len(query)]) != string(query[12:]) {
		return false
	}
	return qualityAnswers(b[:n], len(query), t.Domain)
}

// Only allow compression pointers to previously parsed label boundaries.
func qualityAnswers(b []byte, pos int, domain string) bool {
	if len(b) < 12 || pos < 12 || pos > len(b) {
		return false
	}
	labels := map[int]string{}
	name := func(start int) (string, int) {
		var parts []string
		var offsets []int
		tail := ""
		for {
			if start >= len(b) {
				return "", 0
			}
			n := int(b[start])
			if n >= 192 {
				if start+1 >= len(b) {
					return "", 0
				}
				var ok bool
				tail, ok = labels[(n&63)*256+int(b[start+1])]
				if !ok {
					return "", 0
				}
				offsets = append(offsets, start)
				parts = append(parts, tail)
				start += 2
				break
			}
			if n == 0 {
				start++
				break
			}
			if n > 63 || start+1+n > len(b) {
				return "", 0
			}
			label := string(b[start+1 : start+1+n])
			if !qualityLabel.MatchString(label) {
				return "", 0
			}
			offsets = append(offsets, start)
			parts = append(parts, strings.ToLower(label))
			start += 1 + n
		}
		result := strings.Join(parts, ".")
		if result == "" || len(result) > 253 {
			return "", 0
		}
		for i, off := range offsets {
			labels[off] = strings.Join(parts[i:], ".")
		}
		return result, start
	}
	domain = strings.ToLower(domain)
	if question, end := name(12); question != domain || end+4 != pos {
		return false
	}
	aliases := map[string]string{}
	addresses := map[string]bool{}
	answers := int(binary.BigEndian.Uint16(b[6:]))
	count := answers + int(binary.BigEndian.Uint16(b[8:])) + int(binary.BigEndian.Uint16(b[10:]))
	for i := 0; i < count; i++ {
		var owner string
		var end int
		if i >= answers && pos < len(b) && b[pos] == 0 {
			end = pos + 1
		} else {
			owner, end = name(pos)
		}
		if end == 0 || end+10 > len(b) {
			return false
		}
		size := int(binary.BigEndian.Uint16(b[end+8:]))
		pos = end + 10 + size
		if pos > len(b) {
			return false
		}
		if i >= answers {
			continue
		}
		switch binary.BigEndian.Uint32(b[end:]) {
		case 0x00010001:
			if size != 4 || aliases[owner] != "" {
				return false
			}
			addresses[owner] = true
		case 0x00050001:
			target, next := name(end + 10)
			if next != pos || addresses[owner] || aliases[owner] != "" && aliases[owner] != target {
				return false
			}
			aliases[owner] = target
		}
	}
	if pos != len(b) {
		return false
	}
	for i := 0; i <= len(aliases); i++ {
		if addresses[domain] {
			return true
		}
		domain = aliases[domain]
		if domain == "" {
			break
		}
	}
	return false
}

func qualityReply(buf, packet []byte, reply byte, ip net.IP) bool {
	if ip.To4() != nil && len(buf) >= 20 && buf[0]>>4 == 4 {
		size := int(buf[0]&15) * 4
		if size < 20 || size > len(buf) || buf[9] != 1 || !net.IP(buf[12:16]).Equal(ip) {
			return false
		}
		buf = buf[size:]
	}
	return len(buf) == len(packet) && len(buf) >= 8 && buf[0] == reply && buf[1] == 0 && string(buf[4:]) == string(packet[4:])
}
