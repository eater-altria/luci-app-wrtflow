package main

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"unicode"
)

func init() { register("devices", newDeviceModule) }

const deviceCapacity = 512

type deviceProfile struct {
	Name     string   `json:"name"`
	Group    string   `json:"group"`
	Note     string   `json:"note"`
	Kind     string   `json:"kind"`
	Icon     string   `json:"icon"`
	Tags     []string `json:"tags"`
	Pinned   bool     `json:"pinned"`
	Archived bool     `json:"archived"`
}
type deviceTransition struct {
	At    int64  `json:"at"`
	State string `json:"state"`
}
type deviceAddress struct {
	Key string `json:"key"`
	IP  string `json:"ip"`
	At  int64  `json:"at"`
}
type deviceClock struct {
	Online     int64              `json:"online"`
	Known      int64              `json:"known"`
	Continuous int64              `json:"continuous"`
	Timeline   []deviceTransition `json:"timeline"`
}
type deviceRecord struct {
	Profile      deviceProfile
	Host, Parent string
	First, Last  int64
	Addresses    []deviceAddress
	Clock        deviceClock
	state        string
	active       int64
}
type deviceView struct {
	DeviceInfo
	deviceClock
	Profile   deviceProfile   `json:"profile"`
	Vendor    string          `json:"vendor"`
	Fresh     bool            `json:"fresh"`
	Addresses []deviceAddress `json:"addresses"`
}
type deviceBook struct {
	sync.Mutex
	records map[string]*deviceRecord
	prev    int64
	hints   deviceHintsCache
}

func newDeviceModule() Module {
	b := &deviceBook{records: map[string]*deviceRecord{}}
	return Module{Read: b.read, Write: b.write, Run: b.run, Sample: b.sample, Snapshot: b.snapshot, Restore: b.restore,
		Validate: func(raw json.RawMessage) (any, error) { return struct{}{}, decodeArgs(raw, &struct{}{}) },
		Apply:    func(r *Runtime, _ any) { b.Lock(); defer b.Unlock(); b.publish(r) }}
}
func deviceKey(k string) bool {
	if len(k) != 19 || !strings.HasPrefix(k, "d:") {
		return false
	}
	m, e := net.ParseMAC(k[2:])
	return e == nil && len(m) == 6 && m[0]&1 == 0 && m.String() == k[2:] && k != "d:00:00:00:00:00:00"
}
func deviceText(s string, n int) bool {
	v, _ := json.Marshal(s)
	return len(v) <= n+2 && deviceClean(s)
}
func deviceValid(p deviceProfile) bool {
	if !deviceText(p.Name, 64) || !deviceText(p.Note, 160) || !deviceText(p.Group, 32) || len(p.Tags) > 8 {
		return false
	}
	for i, t := range p.Tags {
		if t == "" || !deviceText(t, 24) || slices.Contains(p.Tags[:i], t) {
			return false
		}
	}
	icons := []string{"", "smartphone", "tablet", "monitor", "laptop", "router", "tv", "server", "cctv", "speaker", "box", "watch", "printer", "lightbulb", "gamepad-2"}
	return slices.Contains(icons, p.Kind) && slices.Contains(icons, p.Icon)
}
func (b *deviceBook) snapshot() any {
	b.Lock()
	out := map[string]deviceRecord{}
	for k, d := range b.records {
		v := *d
		v.Clock.Timeline = slices.Clone(d.Clock.Timeline)
		v.Addresses = slices.Clone(d.Addresses)
		out[k] = v
	}
	b.Unlock()
	// Trim only the copy. Even full profiles fit with four addresses and eight transitions.
	if len(out) > 384 {
		for _, limit := range []int{12, 8, 4} {
			raw, _ := json.Marshal(out)
			if len(raw) <= 1<<20 {
				break
			}
			for k, d := range out {
				d.Clock.Timeline = d.Clock.Timeline[max(0, len(d.Clock.Timeline)-limit):]
				d.Addresses = d.Addresses[max(0, len(d.Addresses)-limit/2):]
				out[k] = d
			}
		}
	}
	return out
}
func (b *deviceBook) restore(raw json.RawMessage) error {
	var m map[string]*deviceRecord
	if len(raw) > 1<<20 || decodeArgs(raw, &m) != nil || len(m) > deviceCapacity {
		return errInvalid
	}
	counts := map[string]int{}
	for k, d := range m {
		if !deviceKey(k) || d == nil || !deviceValid(d.Profile) || !deviceText(d.Host, 96) || d.First <= 0 || d.Last < d.First || d.Last > 253402300799 || len(d.Addresses) > 8 || len(d.Clock.Timeline) > 16 || d.Clock.Online < 0 || d.Clock.Known < d.Clock.Online || d.Clock.Known > d.Last+31536000000 || d.Clock.Continuous < 0 || d.Clock.Continuous > d.Clock.Online {
			return errInvalid
		}
		if p := d.Parent; p != "" {
			counts[p]++
			if k == p || m[p] == nil || m[p].Parent != "" || counts[p] > 7 {
				return errInvalid
			}
		}
		for _, a := range d.Addresses {
			if a.Key != k || !deviceIP(a.IP) || a.At < d.First || a.At > 253402300799 {
				return errInvalid
			}
		}
		for _, t := range d.Clock.Timeline {
			if t.At <= 0 || t.At > 253402300799 || !slices.Contains([]string{"online", "offline", "unknown"}, t.State) {
				return errInvalid
			}
		}
		d.state = "unknown"
		d.Clock.Continuous = 0
	}
	b.Lock()
	defer b.Unlock()
	b.records = m
	b.prev = 0
	return nil
}
func deviceIP(ip string) bool {
	a, e := netip.ParseAddr(ip)
	return e == nil && a.Zone() == "" && !a.IsUnspecified() && !a.IsMulticast() && !a.IsLoopback() && a.String() == ip
}
func deviceVendor(k string) string {
	if strings.ContainsRune("26ae", rune(k[3])) {
		return "私有地址"
	}
	return deviceVendors[k[2:10]]
}

var deviceVendors = map[string]string{"00:1b:63": "Apple",
	"00:03:93": "Apple",
	"f0:18:98": "Apple",
	"b8:27:eb": "Raspberry Pi",
	"dc:a6:32": "Raspberry Pi",
	"e4:5f:01": "Raspberry Pi",
	"00:11:32": "Synology",
	"00:0c:29": "VMware",
	"00:50:56": "VMware",
	"00:1a:11": "Google",
	"50:c7:bf": "TP-Link",
	"00:1d:0f": "TP-Link",
	"18:fe:34": "Espressif",
	"24:0a:c4": "Espressif",
	"00:16:3e": "Xen",
	"64:09:80": "Xiaomi",
	"00:17:88": "Philips"}

func (b *deviceBook) groups() map[string][]string {
	g := map[string][]string{}
	for k, d := range b.records {
		if d.Parent == "" {
			g[k] = []string{k}
		}
	}
	for k, d := range b.records {
		if d.Parent != "" {
			g[d.Parent] = append(g[d.Parent], k)
		}
	}
	for _, m := range g {
		slices.Sort(m[1:])
	}
	return g
}
func (b *deviceBook) views(now int64, rich bool) []deviceView {
	rows := []deviceView{}
	for k, m := range b.groups() {
		d := b.records[k]
		p := d.Profile
		v := deviceView{DeviceInfo: DeviceInfo{Key: k, Name: p.Name, Group: p.Group, Archived: p.Archived, Members: m, First: d.First, State: d.state}, Profile: p, deviceClock: d.Clock}
		if rich {
			v.Vendor = deviceVendor(k)
			v.Timeline = slices.Clone(v.Timeline)
		}
		for _, key := range m {
			x := b.records[key]
			v.First = min(v.First, x.First)
			v.Last = max(v.Last, x.Last)
			if rich {
				v.Addresses = append(v.Addresses, x.Addresses...)
			}
			if v.Name == "" {
				v.Name = x.Host
			}
		}
		if v.Name == "" {
			v.Name = k[2:]
		}
		v.Fresh = now >= v.First && now-v.First < day
		rows = append(rows, v)
	}
	slices.SortFunc(rows, func(a, c deviceView) int { return strings.Compare(a.Key, c.Key) })
	return rows
}
func (b *deviceBook) publish(r *Runtime) {
	out := []DeviceInfo{}
	for _, v := range b.views(b.prev, false) {
		out = append(out, v.DeviceInfo)
	}
	r.SetDevices(out)
}
func (b *deviceBook) write(_ context.Context, r *Runtime, op string, raw json.RawMessage) (any, error) {
	if op != "merge" && op != "split" && op != "update" {
		return nil, errMethod
	}
	var a struct {
		Keys    []string        `json:"keys"`
		Profile json.RawMessage `json:"profile"`
	}
	if decodeArgs(raw, &a) != nil || len(a.Keys) == 0 || len(a.Keys) > 64 || (op == "update") != (a.Profile != nil) {
		return nil, errInvalid
	}
	b.Lock()
	defer b.Unlock()
	g := b.groups()
	members := []string{}
	profiles := map[string]deviceProfile{}
	for i, k := range a.Keys {
		if g[k] == nil || slices.Contains(a.Keys[:i], k) {
			return nil, errInvalid
		}
		members = append(members, g[k]...)
		if op == "update" {
			var fields map[string]json.RawMessage
			if decodeArgs(a.Profile, &fields) != nil || len(fields) == 0 {
				return nil, errInvalid
			}
			for f, v := range fields {
				if string(v) == "null" || !slices.Contains([]string{"name", "kind", "icon", "group", "tags", "note", "archived", "pinned"}, f) {
					return nil, errInvalid
				}
			}
			p := b.records[k].Profile
			p.Tags = slices.Clone(p.Tags)
			if decodeArgs(a.Profile, &p) != nil || !deviceValid(p) {
				return nil, errInvalid
			}
			profiles[k] = p
		}
	}
	switch op {
	case "update":
		for k, p := range profiles {
			b.records[k].Profile = p
		}
	case "merge":
		if len(a.Keys) < 2 || len(members) > 8 {
			return nil, errInvalid
		}
		for _, k := range members[1:] {
			b.records[k].Parent = a.Keys[0]
			primary := b.records[a.Keys[0]]
			if b.records[k].state == "online" || primary.state == "offline" {
				primary.state = b.records[k].state
			}
		}
	case "split":
		for _, k := range members {
			if b.records[k].Parent == "" && len(g[k]) > 1 {
				b.records[k].state = "unknown"
				b.records[k].Clock.Continuous = 0
			}
			b.records[k].Parent = ""
		}
	}
	b.publish(r)
	return struct{}{}, nil
}
func deviceClean(s string) bool {
	if s == "*" || strings.TrimSpace(s) != s {
		return false
	}
	for _, c := range s {
		if unicode.IsControl(c) || unicode.In(c, unicode.Cf) {
			return false
		}
	}
	return true
}
