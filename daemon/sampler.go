package main

import (
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

type Link struct {
	Index  string
	RX, TX uint64
	Role   string
	Up     bool
}

func contents(path string) string {
	data, _ := os.ReadFile(path)
	return strings.TrimSpace(string(data))
}

func parseLinks(buf string) map[string]Link {
	links := map[string]Link{}
	for _, line := range strings.Split(buf, "\n") {
		pos := strings.LastIndexByte(line, ':')
		if pos < 0 {
			continue
		}
		name := strings.TrimSpace(line[:pos])
		n := strings.Fields(line[pos+1:])
		if name == "lo" || !validInterface.MatchString(name) || len(n) < 16 {
			continue
		}
		rx, e1 := strconv.ParseUint(n[0], 10, 64)
		tx, e2 := strconv.ParseUint(n[8], 10, 64)
		if e1 == nil && e2 == nil {
			links[name] = Link{RX: rx, TX: tx}
		}
	}
	return links
}

func readLinks(lan, wan Network) (map[string]Link, error) {
	data, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return nil, err
	}
	links := parseLinks(string(data))
	if len(links) == 0 {
		return nil, errors.New("no network devices")
	}
	for name, b := range links {
		dir := "/sys/class/net/" + name
		b.Index = contents(dir + "/ifindex")
		state := contents(dir + "/operstate")
		b.Up = (state == "up" || state == "unknown") && contents(dir+"/carrier") != "0"
		b.Role = "other"
		if name == wan.L3 || name == wan.Device {
			b.Role = "wan"
		}
		if name == lan.L3 || name == lan.Device {
			b.Role = "lan"
		}
		if validInterface.MatchString(lan.L3) {
			if _, err := os.Stat(filepath.Join("/sys/class/net", lan.L3, "brif", name)); err == nil {
				b.Role = "lan"
			}
		}
		links[name] = b
	}
	return links, nil
}

func linkDelta(old, cur Link) (Bytes, bool) {
	if old.Index == "" || old.Index != cur.Index || old.Role != cur.Role {
		return Bytes{}, false
	}
	rx, tx := counterDiff(cur.RX, old.RX), counterDiff(cur.TX, old.TX)
	if cur.Role == "lan" {
		return Bytes{tx, rx}, true
	}
	return Bytes{rx, tx}, true
}

func cleanName(s string) string {
	if s == "*" {
		return ""
	}
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "")))
	if len([]rune(s)) > 80 {
		s = string([]rune(s)[:80])
	}
	return s
}

type Host struct{ Name, IP string }

func deviceHints() map[string]Host {
	m := map[string]Host{}
	for _, line := range strings.Split(contents("/tmp/dhcp.leases"), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		key := strings.ToLower(fields[1])
		m[key] = Host{cleanName(fields[3]), fields[2]}
	}
	// Static leases take precedence over client-provided labels.
	data, err := command("", "ubus", "call", "uci", "get", `{"config":"dhcp","type":"host"}`)
	var doc struct {
		Values map[string]struct {
			Name, IP string
			MAC      any
		}
	}
	if err == nil && json.Unmarshal(data, &doc) == nil {
		for _, v := range doc.Values {
			var macs []string
			switch names := v.MAC.(type) {
			case string:
				macs = strings.Fields(names)
			case []any:
				for _, a := range names {
					if mac, ok := a.(string); ok {
						macs = append(macs, mac)
					}
				}
			}
			for _, mac := range macs {
				key := strings.ToLower(mac)
				h := m[key]
				if name := cleanName(v.Name); name != "" {
					h.Name = name
				}
				if p, e := netip.ParseAddr(v.IP); e == nil && p.Is4() {
					h.IP = v.IP
				}
				m[key] = h
			}
		}
	}
	return m
}

type Sampler struct {
	lanName, wanName             string
	lan, wan                     Network
	links                        map[string]Link
	meter                        Meter
	relays                       relayConfig
	hints                        map[string]Host
	nextNetwork, nextHints, prev int64
	offload                      bool
	wasWAN                       string
}

type Observation struct {
	Frame
	Entities              map[string]Entity
	LAN, WAN, DeviceError string
	Relays                []string
	IgnoredRelays         int
	Offload               bool
}

// Sample outside the database lock. Reading nft or netifd must not block the UI.
func (s *Sampler) observe(now int64) (Observation, error) {
	if now >= s.nextNetwork || s.nextNetwork-now > 30 {
		s.nextNetwork = now + 30
		lan, err := network(s.lanName)
		if err == nil {
			s.lan = lan
		} else {
			s.nextNetwork = now + sampleSeconds
		}
		wan, err := network(s.wanName)
		if err == nil {
			s.wan = wan
		} else {
			s.nextNetwork = now + sampleSeconds
		}
		if !s.lan.Up || !s.wan.Up {
			s.nextNetwork = now + sampleSeconds
		}
	}
	if now >= s.nextHints || s.nextHints-now > 60 {
		s.hints = deviceHints()
		flag, err := command("", "uci", "-q", "get", "firewall.@defaults[0].flow_offloading_hw")
		s.offload = err == nil && strings.TrimSpace(string(flag)) == "1"
		s.nextHints = now + 60
	}
	links, err := readLinks(s.lan, s.wan)
	if err != nil {
		return Observation{}, err
	}
	o := Observation{Frame: Frame{Start: s.prev, End: now}, Entities: map[string]Entity{}, LAN: s.lan.L3, WAN: s.wan.L3, Offload: s.offload}
	for name, link := range links {
		key := "i:" + name
		o.Entities[key] = Entity{Key: key, Role: link.Role, Name: name, Seen: now, Present: link.Up}
		delta, ok := linkDelta(s.links[name], link)
		if !ok {
			continue
		}
		o.Values = append(o.Values, Value{key, delta})
		if name == o.WAN && s.wasWAN == o.WAN && s.wan.Up {
			o.Values = append(o.Values, Value{"wan", delta})
		}
	}
	if _, ok := links[o.WAN]; !ok {
		s.nextNetwork = now + sampleSeconds
	}
	s.wasWAN = o.WAN
	s.prev = now
	s.links = links
	relays, ignored := s.relays.resolve(s.lan)
	o.IgnoredRelays = ignored
	deltas, fresh, status := s.meter.sample(s.lan, now, relays)
	if status != "unavailable" && status != "lan" {
		for _, m := range relays {
			o.Relays = append(o.Relays, strings.ToUpper(m.proto)+" "+m.addr.String())
		}
	}
	o.DeviceError = status
	o.Clients = deltas != nil
	if deltas != nil {
		o.clients(deltas, fresh, s.hints)
	}
	return o, nil
}

func (o *Observation) clients(deltas map[Pair]Bytes, fresh map[Pair]int64, hints map[string]Host) {
	// Combine address churn and all observed IP families by layer-2 client.
	totals := map[string]Bytes{}
	names := map[string]Pair{}
	for k, b := range deltas {
		total := totals[k.MAC]
		total.add(b)
		totals[k.MAC] = total
		slot := k.MAC
		if strings.Contains(k.IP, ":") {
			slot += "/6"
		}
		previous := names[slot]
		if previous.IP == "" || fresh[k] > fresh[previous] || (fresh[k] == fresh[previous] && k.IP < previous.IP) {
			names[slot] = k
		}
	}
	keys := make([]string, 0, len(totals))
	for mac := range totals {
		keys = append(keys, mac)
	}
	sort.Strings(keys)
	for _, mac := range keys {
		key := "d:" + mac
		h := hints[mac]
		ip := names[mac].IP
		if ip == "" {
			ip = h.IP
		}
		o.Entities[key] = Entity{Key: key, Role: "device", MAC: mac, Name: h.Name, IP: ip, IPv6: names[mac+"/6"].IP, Seen: o.End, Present: true}
		o.Values = append(o.Values, Value{key, totals[mac]})
	}
}

func (h *History) record(o Observation) bool {
	if o.End < h.last() {
		return false
	}
	for k, e := range h.entities {
		if e.Role == "device" {
			e.Present = o.End-e.Seen <= 300
		} else {
			e.Present = false
		}
		if e.Seen < o.End-h.retention && !e.Present {
			delete(h.entities, k)
		} else {
			h.entities[k] = e
		}
	}
	values := o.Values[:0]
	for _, v := range o.Values {
		if v.Key == "wan" {
			values = append(values, v)
			continue
		}
		e := o.Entities[v.Key]
		prev, known := h.entities[v.Key]
		if !known && len(h.entities) >= maxEntities {
			h.limited = true
			continue
		}
		if e.IP == "" {
			e.IP = prev.IP
		}
		if e.IPv6 == "" {
			e.IPv6 = prev.IPv6
		}
		if e.Name == "" {
			e.Name = prev.Name
		}
		h.entities[v.Key] = e
		values = append(values, v)
	}
	o.Values = values
	return h.add(o.Frame)
}
