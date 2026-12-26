package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

type deviceHint struct {
	host        string
	ips         []string
	reachable   bool
	connections []string
	count       int
	partial     bool
}
type deviceHintsCache struct {
	at          int64
	hosts       map[string]*deviceHint
	connections bool
	incomplete  bool
	applied     bool
}

const deviceReadLimit = 512 << 10
const deviceConnectionLimit = 12

func deviceLines(in io.Reader, fn func([]string)) bool {
	if in == nil {
		return true
	}
	r := &io.LimitedReader{R: in, N: deviceReadLimit + 1}
	s := bufio.NewScanner(r)
	s.Split(func(data []byte, eof bool) (int, []byte, error) {
		if eof && r.N == 0 && bytes.IndexByte(data, '\n') < 0 {
			return 0, nil, nil
		}
		return bufio.ScanLines(data, eof)
	})
	for s.Scan() {
		fn(strings.Fields(s.Text()))
	}
	return s.Err() == nil && r.N > 0
}
func deviceSources(now int64, lans []string, leases, neighbors, flows io.Reader) deviceHintsCache {
	c := deviceHintsCache{at: now, hosts: map[string]*deviceHint{}, connections: flows != nil}
	owners := map[string]string{}
	add := func(mac, ip, host string, strong bool) {
		k := "d:" + strings.ToLower(mac)
		ip = deviceCanonical(ip)
		if !deviceKey(k) || ip == "" {
			return
		}
		h := c.hosts[k]
		if h == nil {
			if len(c.hosts) >= deviceCapacity {
				if other := c.hosts[owners[ip]]; other != nil {
					other.partial = true
				}
				owners[ip] = ""
				c.incomplete = true
				return
			}
			h = &deviceHint{}
			c.hosts[k] = h
		}
		if host != "" {
			h.host = cleanName(host)
		}
		if !slices.Contains(h.ips, ip) && len(h.ips) < 8 {
			h.ips = append(h.ips, ip)
		}
		h.reachable = h.reachable || strong
		if old, ok := owners[ip]; ok && old != k {
			h.partial = true
			if other := c.hosts[old]; other != nil {
				other.partial = true
			}
			owners[ip] = ""
		} else {
			owners[ip] = k
		}
	}
	leasesOK := deviceLines(leases, func(f []string) {
		if len(f) >= 4 {
			end, e := strconv.ParseInt(f[0], 10, 64)
			if e == nil && (end == 0 || end > now) {
				add(f[1], f[2], f[3], false)
			}
		}
	})
	neighborsOK := deviceLines(neighbors, func(f []string) {
		if len(f) >= 6 && f[1] == "dev" && slices.Contains(lans, f[2]) && f[3] == "lladdr" && !slices.Contains(f, "FAILED") {
			add(f[4], f[0], "", slices.Contains(f, "REACHABLE"))
		}
	})
	flowsOK := deviceLines(flows, func(f []string) {
		if len(f) < 10 || !slices.Contains(f, "[ASSURED]") {
			return
		}
		i := slices.Index(f, "tcp")
		if i < 0 {
			i = slices.Index(f, "udp")
		}
		if i < 0 || i+2 >= len(f) {
			return
		}
		ttl, e := strconv.Atoi(f[i+2])
		if e != nil || ttl < 1 {
			return
		}
		var src, dst, port string
		for _, s := range f {
			if strings.HasPrefix(s, "src=") {
				src = s[4:]
			}
			if strings.HasPrefix(s, "dst=") {
				dst = s[4:]
			}
			if strings.HasPrefix(s, "dport=") {
				port = s[6:]
				break
			}
		}
		dst = deviceCanonical(dst)
		h := c.hosts[owners[deviceCanonical(src)]]
		p, e := strconv.ParseUint(port, 10, 16)
		if h == nil {
			return
		}
		if dst == "" || e != nil || p == 0 {
			h.partial = true
			return
		}
		h.count++
		if len(h.connections) < deviceConnectionLimit {
			h.connections = append(h.connections, f[i]+" · "+dst+" · "+port)
		}
		// Long-lived TCP entries may survive sleep for days.
		if f[i] == "udp" && ttl >= 100 && ttl <= 120 {
			h.reachable = true
		}
	})
	c.incomplete = c.incomplete || !leasesOK || !neighborsOK || !flowsOK
	return c
}
func deviceLocal(ctx context.Context, lans []string) deviceHintsCache {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var neigh bytes.Buffer
	neighOK := false
	cmd := exec.CommandContext(ctx, "ip", "neigh", "show")
	cmd.WaitDelay = time.Second
	if pipe, e := cmd.StdoutPipe(); e == nil && cmd.Start() == nil {
		_, readErr := io.CopyN(&neigh, pipe, deviceReadLimit+1)
		pipe.Close()
		neighOK = cmd.Wait() == nil && readErr == io.EOF
	}
	open := func(path string) io.Reader {
		f, e := os.Open(path)
		if e != nil {
			return nil
		}
		defer f.Close()
		v, e := io.ReadAll(io.LimitReader(f, deviceReadLimit+1))
		if e != nil {
			return nil
		}
		return bytes.NewReader(v)
	}
	leases := open("/tmp/dhcp.leases")
	c := deviceSources(time.Now().Unix(), lans, leases, &neigh, open("/proc/net/nf_conntrack"))
	c.incomplete = c.incomplete || !neighOK || leases == nil
	return c
}
func (b *deviceBook) run(ctx context.Context, r *Runtime) {
	if r.history != nil {
		h := r.History()
		if h != nil {
			b.seed(r, h)
		}
	}
	if runtime.GOOS != "linux" {
		return
	}
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	var oui deviceOUICache
	for {
		b.refreshOUI(&oui, deviceOUIPath, 0)
		sample := r.Latest()
		lans := slices.Clone(sample.Telemetry.LANs)
		if sample.LAN != "" && !slices.Contains(lans, sample.LAN) {
			lans = append(lans, sample.LAN)
		}
		if len(lans) > 0 {
			c := deviceLocal(ctx, lans)
			b.Lock()
			b.hints = c
			b.Unlock()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Preserve the latest observation of each family under churn.
func (d *deviceRecord) dropOldestAddress() {
	i := 0
	if len(d.Addresses) > 2 {
		v6 := strings.Contains(d.Addresses[0].IP, ":")
		if !slices.ContainsFunc(d.Addresses[1:], func(a deviceAddress) bool { return strings.Contains(a.IP, ":") == v6 }) {
			i = 1
		}
	}
	d.Addresses = slices.Delete(d.Addresses, i, i+1)
}

func (d *deviceRecord) address(k, ip string, now int64) {
	d.recordAddresses(k, []string{ip}, now, false)
}

// Compare against the previous set per family. Multiple simultaneous
// IPv6 addresses must not masquerade as a change on each refresh.
func (d *deviceRecord) observeAddresses(k string, ips []string, now int64) {
	d.recordAddresses(k, ips, now, true)
}

// A traffic sample carries just one representative per family. Only
// a new address set can retire its co-observed siblings.
func (d *deviceRecord) recordAddresses(k string, ips []string, now int64, set bool) {
	if now <= 0 || len(ips) == 0 {
		return
	}
	latest := [2]int64{}
	family := func(ip string) int {
		if strings.Contains(ip, ":") {
			return 1
		}
		return 0
	}
	for _, a := range d.Addresses {
		f := family(a.IP)
		latest[f] = max(latest[f], a.At)
	}
	var counts [2]int
	if set {
		for _, ip := range ips {
			counts[family(ip)]++
		}
	}
	for _, raw := range ips {
		ip := deviceCanonical(raw)
		prev := latest[family(ip)]
		if ip == "" || now < prev {
			continue
		}
		a := deviceAddress{Key: k, IP: ip, At: now}
		duplicate := false
		for i, x := range d.Addresses {
			if x.IP != ip {
				continue
			}
			if x.At == now {
				duplicate = true
				break
			}
			if x.At != prev && !x.Shared {
				continue
			}
			a.Shared, a.SharedChanges = x.Shared, x.SharedChanges
			a.Since = x.Since
			if a.Since == 0 {
				a.Since = x.At
			} else {
				// Keep actual timestamps only. Never infer service ownership between samples.
				a.Samples = append(slices.Clone(x.Samples[max(0, len(x.Samples)-3):]), x.At)
			}
			d.Addresses = slices.Delete(d.Addresses, i, i+1)
			break
		}
		if duplicate {
			continue
		}
		d.Addresses = append(d.Addresses, a)
		if len(d.Addresses) > 8 {
			d.dropOldestAddress()
		}
	}
	if set {
		for i := range d.Addresses {
			a := &d.Addresses[i]
			f := family(a.IP)
			if counts[f] > 0 && now >= latest[f] {
				a.setShared(now, counts[f] > 1 && a.At == now && slices.Contains(ips, a.IP))
			}
		}
	}
}
func (b *deviceBook) sample(r *Runtime, s Sample) {
	b.Lock()
	defer b.Unlock()
	now := s.End
	if now <= 0 || now == b.prev {
		return
	}
	// A restored book has no previous sample. Its evidence still needs
	// validation against the first new clock reading.
	if now < b.prev || b.prev == 0 {
		if now < b.prev || b.hints.at > now {
			b.hints = deviceHintsCache{}
		}
		for _, d := range b.records {
			if d.First > now {
				d.First = 0
			}
			if d.LastOnline > now {
				d.LastOnline = 0
			}
			if d.Last > now {
				d.Last = d.LastOnline
			}
			d.Clock.rollback(now)
			if d.Union != nil {
				d.Union.rollback(now)
			}
			for i, a := range d.Addresses {
				d.Addresses[i] = a.asOf(now)
			}
			d.Addresses = slices.DeleteFunc(d.Addresses, func(a deviceAddress) bool { return a.At == 0 })
			d.active = 0
			d.state = "unknown"
		}
	}
	if now < b.prev {
		b.prev = now
		b.publish(r)
		return
	}
	previous := b.prev
	delta := now - previous
	// Partial also reports unrelated WAN and service issues. Clients is the
	// sampler’s coverage flag for device counters.
	covered := s.Valid && s.Clients
	if b.prev == 0 || s.Start != b.prev || !validSampleSpan(delta, s.Seconds) || !covered || s.Seconds != 0 && (s.Seconds < float64(delta)-1 || s.Seconds > float64(delta)+1) {
		delta = 0
	}
	b.prev = now
	hints := b.hints.hosts
	if !s.Valid || b.hints.at <= 0 || now-b.hints.at > 45 || now < b.hints.at {
		hints = nil
	}
	get := func(k string, at int64) *deviceRecord {
		d := b.records[k]
		if d == nil && len(b.records) < deviceCapacity && deviceKey(k) {
			d = &deviceRecord{First: at, Last: at, state: "unknown"}
			b.records[k] = d
			r.Emit("device.new", k, "发现新设备", "info")
		}
		return d
	}
	if covered {
		for _, v := range s.Values {
			if v.Down != 0 || v.Up != 0 {
				if d := get(v.Key, now); d != nil {
					d.confirm(now)
				}
			}
		}
	}
	for k, h := range hints {
		if d := get(k, b.hints.at); d != nil {
			if h.host != "" && deviceText(h.host, 96) {
				d.Host = h.host
			}
			if h.reachable {
				d.confirm(b.hints.at)
			}
			d.discovered(b.hints.at)
			d.Last = max(d.Last, b.hints.at)
			if !b.hints.applied {
				d.observeAddresses(k, h.ips, b.hints.at)
			}
		}
	}
	if hints != nil {
		b.hints.applied = true
	}
	if covered {
		for k, e := range s.Entities {
			if d := get(k, now); d != nil {
				// Physical discovery may predate the first usable counter. It
				// establishes lifetime only, never activity or address freshness.
				if e.First > 0 && e.First <= now && (e.Seen == 0 || e.First <= e.Seen) && (e.Key == "" || e.Key == k) {
					d.discovered(e.First)
				}
				if e.Name != "" && deviceText(e.Name, 96) {
					d.Host = e.Name
				}
				if d.active == now || len(d.Addresses) == 0 {
					d.address(k, e.IP, d.Last)
					d.address(k, e.IPv6, d.Last)
				}
			}
		}
	}
	for k, m := range b.groups() {
		old := b.groupState(m)
		for _, id := range m {
			d := b.records[id]
			state := "offline"
			if d.active > 0 && now-d.active <= 90 && s.Valid {
				state = "online"
			} else if d.Last == 0 || !covered || hints[id] != nil || now-d.Last < 1800 {
				state = "unknown"
			}
			d.Clock.advance(previous, now, delta, d.state, state)
			d.state = state
		}
		state := b.groupState(m)
		if u := b.records[k].Union; u != nil {
			u.advance(previous, now, delta, old, state)
		}
		if state != old && state != "unknown" {
			r.Emit("device."+state, k, state, "info")
		}
	}
	b.publish(r)
}

// Import retained devices without emitting new-device notifications on upgrade.
func (b *deviceBook) seed(r *Runtime, h *History) {
	first := map[string]int64{}
	h.visit(0, h.last(), func(f Frame) {
		for _, v := range f.Values {
			if strings.HasPrefix(v.Key, "d:") && first[v.Key] == 0 {
				first[v.Key] = f.Start
			}
		}
	})
	b.Lock()
	defer b.Unlock()
	now := r.now().Unix()
	for k, e := range h.entities {
		if e.Seen <= 0 || e.Seen > now || !deviceKey(k) {
			continue
		}
		d := b.records[k]
		if d == nil {
			if len(b.records) >= deviceCapacity {
				continue
			}
			d = &deviceRecord{First: e.Seen, Last: e.Seen, state: "unknown"}
			b.records[k] = d
			if deviceText(e.Name, 96) {
				d.Host = e.Name
			}
			d.address(k, e.IP, e.Seen)
			d.address(k, e.IPv6, e.Seen)
		}
		// Rollups can start before the first physical observation.
		at := e.First
		if at == 0 {
			at = first[k]
		}
		if at > 0 && at <= now {
			d.discovered(at)
		}
	}
	b.publish(r)
}

func (c *deviceClock) advance(previous, now, delta int64, old, state string) {
	if delta == 0 || state != "online" || old != "online" {
		c.Continuous = 0
	}
	if state == old && state != "unknown" {
		c.Known += delta
		if state == "online" {
			c.Online += delta
			c.Continuous += delta
		}
	}
	if delta == 0 && previous > 0 && old != "unknown" && state != "unknown" {
		c.transition(previous, "unknown")
	}
	c.transition(now, state)
}
func (c *deviceClock) transition(now int64, state string) {
	if len(c.Timeline) == 0 || c.Timeline[len(c.Timeline)-1].State != state {
		c.Timeline = append(c.Timeline, deviceTransition{now, state})
		if len(c.Timeline) > 16 {
			c.Timeline = c.Timeline[1:]
		}
	}
}

func (d *deviceRecord) discovered(at int64) {
	if d.First == 0 || at < d.First {
		d.First = at
	}
}
func (d *deviceRecord) confirm(at int64) {
	d.active = max(d.active, at)
	d.LastOnline = max(d.LastOnline, at)
	d.discovered(at)
	d.Last = max(d.Last, at)
}
func (c *deviceClock) rollback(now int64) {
	c.Continuous = 0
	c.Timeline = slices.DeleteFunc(c.Timeline, func(t deviceTransition) bool { return t.At > now })
	if len(c.Timeline) > 0 {
		c.transition(now, "unknown")
	}
}
