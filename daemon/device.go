package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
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

const deviceSharedLimit = 4

type deviceAddress struct {
	Key     string  `json:"key"`
	IP      string  `json:"ip"`
	At      int64   `json:"at"`
	Since   int64   `json:"since,omitempty"`
	Samples []int64 `json:"samples,omitempty"`
	Shared  bool    `json:"shared,omitempty"`
	// A removal changes membership without observing the removed IP.
	// Keep these transitions separate from service evidence.
	SharedChanges []int64 `json:"sharedChanges,omitempty"`
}

func (a *deviceAddress) setShared(at int64, shared bool) {
	if a.Shared == shared {
		return
	}
	changes := a.SharedChanges
	n := len(changes)
	if n > 0 && at < changes[n-1] {
		return
	}
	if n > 0 && at == changes[n-1] {
		// Two opposite changes in one second cancel.
		a.SharedChanges = changes[: n-1 : n-1]
	} else {
		if n == deviceSharedLimit {
			first := a.Since
			if first == 0 {
				first = a.At
			}
			switch {
			case changes[0] == first:
				// There is no address before its first sighting. Fold that
				// toggle into the implicit starting state without losing data.
				changes = changes[1:]
			case a.Shared:
				// With four toggles the starting state equals the current
				// state. Keep the first exit and most recent entry.
				changes = []int64{changes[0], changes[3]}
			default:
				// Initially alone: keep the first entry AND exit. Dropping
				// a later pair preserves parity on both sides of the gap,
				// but the intervening shared interval is no longer known.
				changes = changes[:2]
			}
		}
		// Never mutate arrays held by an unlocked snapshot.
		a.SharedChanges = append(changes[:len(changes):len(changes)], at)
	}
	a.Shared = shared
}

// asOf never invents a reading at the rollback boundary. The backing
// samples are immutable because snapshots may be encoded after unlock.
func (a deviceAddress) asOf(now int64) deviceAddress {
	for n := len(a.SharedChanges); n > 0 && a.SharedChanges[n-1] > now; n-- {
		a.Shared = !a.Shared
		a.SharedChanges = a.SharedChanges[: n-1 : n-1]
	}
	if a.At <= now {
		return a
	}
	if a.Since == 0 || a.Since > now {
		return deviceAddress{}
	}
	for i := len(a.Samples) - 1; i >= 0; i-- {
		if a.Samples[i] <= now {
			a.At = a.Samples[i]
			a.Samples = a.Samples[:i:i]
			return a
		}
	}
	a.At, a.Since, a.Samples = a.Since, 0, nil
	return a
}

type deviceClock struct {
	Online     int64              `json:"online"`
	Known      int64              `json:"known"`
	Continuous int64              `json:"continuous"`
	Timeline   []deviceTransition `json:"timeline,omitempty"`
}
type deviceRecord struct {
	Revision     string `json:"revision,omitempty"`
	UnknownLast  bool   `json:"unknownLast,omitempty"`
	Profile      deviceProfile
	Text64       bool `json:"text64,omitempty"`
	Host, Parent string
	First, Last  int64
	LastOnline   int64 `json:"lastOnline,omitempty"`
	Addresses    []deviceAddress
	Clock        deviceClock
	Union        *deviceClock `json:"union,omitempty"`
	state        string
	active       int64
}
type deviceView struct {
	LastOnline int64  `json:"lastOnline,omitempty"`
	Revision   string `json:"revision"`
	DeviceInfo
	deviceClock
	Profile   deviceProfile   `json:"profile"`
	Vendor    string          `json:"vendor"`
	Fresh     bool            `json:"fresh"`
	Addresses []deviceAddress `json:"addresses"`
}
type deviceBook struct {
	sync.Mutex
	vendors map[string]string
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
	return len(s) <= n && utf8.ValidString(s) && deviceClean(s)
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
func (c deviceClock) clone() *deviceClock {
	c.Timeline = slices.Clone(c.Timeline)
	return &c
}
func (c *deviceClock) valid(last int64) bool {
	if len(c.Timeline) > 16 || c.Online < 0 || c.Known < c.Online || c.Known > last+31536000000 || c.Continuous < 0 || c.Continuous > c.Online {
		return false
	}
	for _, t := range c.Timeline {
		if t.At <= 0 || t.At > 253402300799 || !slices.Contains([]string{"online", "offline", "unknown"}, t.State) {
			return false
		}
	}
	return true
}

// JSON HTML escaping can expand one byte to six. Bound the encoded size of
// free text independently of the UTF-8 limits, only on oversized snapshots.
func (d *deviceRecord) snapshotText(encode bool) error {
	p := &d.Profile
	fields := []*string{&d.Host, &p.Name, &p.Group, &p.Note}
	for i := range p.Tags {
		fields = append(fields, &p.Tags[i])
	}
	for _, field := range fields {
		if encode {
			*field = base64.StdEncoding.EncodeToString([]byte(*field))
		} else {
			raw, err := base64.StdEncoding.DecodeString(*field)
			if err != nil {
				return errInvalid
			}
			*field = string(raw)
		}
	}
	d.Text64 = encode
	return nil
}

func deviceRevision() string {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(token[:])
}
func (d *deviceRecord) revision() string {
	if d.Revision == "" {
		d.Revision = deviceRevision()
	}
	return d.Revision
}
func (b *deviceBook) snapshot() any {
	b.Lock()
	out := map[string]deviceRecord{}
	for k, d := range b.records {
		v := *d
		v.UnknownLast = d.Last == 0
		if d.Union != nil {
			v.Union = d.Union.clone()
		}
		v.Clock.Timeline = slices.Clone(d.Clock.Timeline)
		v.Addresses = slices.Clone(d.Addresses)
		out[k] = v
	}
	b.Unlock()
	// Trim only the copy. Small directories fit even with maximum escaping.
	if len(out) > 96 {
		for _, limit := range []int{12, 8, 4, 2} {
			raw, _ := json.Marshal(out)
			if len(raw) <= 1<<20 {
				break
			}
			for k, d := range out {
				if limit == 4 {
					d.Profile.Tags = slices.Clone(d.Profile.Tags)
					d.snapshotText(true)
				}
				d.Clock.Timeline = d.Clock.Timeline[max(0, len(d.Clock.Timeline)-limit):]
				if d.Union != nil {
					u := d.Union
					u.Timeline = u.Timeline[max(0, len(u.Timeline)-limit):]
				}
				for i := range d.Addresses {
					d.Addresses[i].Samples = nil
				}
				for len(d.Addresses) > limit/2 {
					d.dropOldestAddress()
				}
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
		if !deviceKey(k) || d == nil || len(d.Profile.Tags) > 8 {
			return errInvalid
		}
		if d.Revision != "" {
			token, err := base64.RawURLEncoding.Strict().DecodeString(d.Revision)
			if err != nil || len(token) != 16 || len(d.Revision) != 22 {
				return errInvalid
			}
		}
		if d.Text64 && d.snapshotText(false) != nil {
			return errInvalid
		}
		// Only a snapshot that explicitly recorded the rollback can lack
		// timestamps. Reject missing fields in malformed legacy profiles.
		if d.UnknownLast {
			if d.Last != 0 || d.First < 0 || d.First > 253402300799 {
				return errInvalid
			}
			// Earlier rollback snapshots could clear a weak discovery
			// while retaining an older, confirmed online observation.
			if d.LastOnline != 0 {
				if d.First == 0 || d.LastOnline > 253402300799 {
					return errInvalid
				}
				d.Last = d.LastOnline
			}
			d.UnknownLast = false
		} else if d.First <= 0 || d.Last < d.First || d.Last > 253402300799 {
			return errInvalid
		}
		if d.LastOnline != 0 && (d.LastOnline < d.First || d.LastOnline > d.Last) {
			return errInvalid
		}
		if !deviceValid(d.Profile) || !deviceText(d.Host, 96) || len(d.Addresses) > 8 || !d.Clock.valid(d.Last) || d.Union != nil && !d.Union.valid(d.Last) {
			return errInvalid
		}
		if p := d.Parent; p != "" {
			counts[p]++
			if k == p || m[p] == nil || m[p].Parent != "" || counts[p] > 7 {
				return errInvalid
			}
		}
		for _, a := range d.Addresses {
			if len(a.Samples) > 4 || a.Since != 0 && (a.Since < d.First || a.Since >= a.At) {
				return errInvalid
			}
			if len(a.SharedChanges) > deviceSharedLimit {
				return errInvalid
			}
			first := a.Since
			if first == 0 {
				first = a.At
			}
			for i, at := range a.SharedChanges {
				if at < first || at > 253402300799 || i > 0 && at <= a.SharedChanges[i-1] {
					return errInvalid
				}
			}
			prev := a.Since
			for _, at := range a.Samples {
				if prev <= 0 || at <= prev || at >= a.At {
					return errInvalid
				}
				prev = at
			}
			if a.Key != k || !deviceIP(a.IP) || a.At <= 0 || a.At < d.First || a.At > 253402300799 {
				return errInvalid
			}
		}
		d.state = "unknown"
		d.Clock.Continuous = 0
	}
	for k, d := range m {
		if counts[k] > 0 {
			// Older snapshots only stored the primary clock.
			if d.Union == nil {
				d.Union = d.Clock.clone()
			}
			d.Union.Continuous = 0
		} else if d.Union != nil {
			return errInvalid
		}
	}
	b.Lock()
	defer b.Unlock()
	b.records = m
	b.hints = deviceHintsCache{}
	b.prev = 0
	return nil
}
func deviceCanonical(ip string) string {
	a, e := netip.ParseAddr(ip)
	if e != nil || a.Zone() != "" || a.IsUnspecified() || a.IsMulticast() || a.IsLoopback() {
		return ""
	}
	return a.String()
}
func deviceIP(ip string) bool {
	return ip != "" && deviceCanonical(ip) == ip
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
func (b *deviceBook) groupState(keys []string) string {
	state := "offline"
	for _, k := range keys {
		switch b.records[k].state {
		case "online":
			return "online"
		case "unknown":
			state = "unknown"
		}
	}
	return state
}
func (b *deviceBook) views(now int64, rich bool) []deviceView {
	return b.inventory(now, rich, false)
}
func (b *deviceBook) inventory(now int64, rich, compact bool) []deviceView {
	rows, _, _ := b.page(now, rich, compact, 0, 0)
	return rows
}
func (b *deviceBook) page(now int64, rich, compact bool, offset, limit int) ([]deviceView, int, string) {
	groups := b.groups()
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	total := len(keys)
	var catalog string
	if limit > 0 {
		hash := sha256.New()
		for _, k := range keys {
			hash.Write([]byte(b.records[k].revision()))
		}
		catalog = base64.RawURLEncoding.EncodeToString(hash.Sum(nil))
		keys = keys[min(offset, total):min(offset+limit, total)]
	}
	rows := make([]deviceView, 0, len(keys))
	for _, k := range keys {
		m := groups[k]
		d := b.records[k]
		p := d.Profile
		v := deviceView{DeviceInfo: DeviceInfo{Key: k, Name: p.Name, Group: p.Group, Archived: p.Archived, Members: m, State: b.groupState(m)}, Profile: p, deviceClock: d.Clock}
		if d.Union != nil {
			v.deviceClock = *d.Union
		}
		// A read may see a clock rollback before the sampler resets its baseline.
		// Only invalidate the projection, preserving both raw and merged clocks.
		if now < b.prev {
			v.State = "unknown"
			v.Continuous = 0
		}
		if rich {
			v.Revision = d.revision()
			v.Vendor = deviceVendor(k)
			if vendor := b.vendors[k[2:10]]; vendor != "" {
				v.Vendor = vendor
			}
			if compact {
				v.Timeline = nil
			} else {
				v.Timeline = slices.DeleteFunc(slices.Clone(v.Timeline), func(t deviceTransition) bool { return t.At > now })
			}
		}
		for _, key := range m {
			x := b.records[key]
			if x.First > 0 && x.First <= now && (v.First == 0 || x.First < v.First) {
				v.First = x.First
			}
			if x.LastOnline <= now {
				v.LastOnline = max(v.LastOnline, x.LastOnline)
				v.Last = max(v.Last, x.LastOnline)
			}
			if x.Last <= now {
				v.Last = max(v.Last, x.Last)
			}
			if rich {
				if compact {
					var latest [2]deviceAddress
					for _, a := range x.Addresses {
						a = a.asOf(now)
						if a.At == 0 {
							continue
						}
						i := 0
						if strings.Contains(a.IP, ":") {
							i = 1
						}
						if a.At >= latest[i].At {
							a.Samples = nil
							a.SharedChanges = nil
							latest[i] = a
						}
					}
					for _, a := range latest {
						if a.At > 0 {
							v.Addresses = append(v.Addresses, a)
						}
					}
				} else {
					for _, a := range x.Addresses {
						if a := a.asOf(now); a.At > 0 {
							a.SharedChanges = nil
							v.Addresses = append(v.Addresses, a)
						}
					}
				}
			}
			if v.Name == "" {
				v.Name = x.Host
			}
		}
		if v.Name == "" {
			v.Name = k[2:]
		}
		v.Fresh = v.First > 0 && now >= v.First && now-v.First < day
		rows = append(rows, v)
	}
	return rows, total, catalog
}
func (b *deviceBook) publish(r *Runtime) {
	out := []DeviceInfo{}
	now := b.prev
	if now == 0 {
		now = r.now().Unix()
	}
	for _, v := range b.views(now, false) {
		v.Icon = v.Profile.Icon
		if v.Icon == "" {
			v.Icon = v.Profile.Kind
		}
		out = append(out, v.DeviceInfo)
	}
	r.setDevicesAt(out, b.prev)
}
func sameDeviceProfile(a, b deviceProfile) bool {
	return a.Name == b.Name && a.Group == b.Group && a.Note == b.Note && a.Kind == b.Kind && a.Icon == b.Icon && a.Pinned == b.Pinned && a.Archived == b.Archived && slices.Equal(a.Tags, b.Tags)
}
func (b *deviceBook) write(ctx context.Context, r *Runtime, op string, raw json.RawMessage) (any, error) {
	if op != "merge" && op != "split" && op != "update" {
		return nil, errMethod
	}
	var a struct {
		Keys     []string        `json:"keys"`
		Expected json.RawMessage `json:"expected"`
		Profile  json.RawMessage `json:"profile"`
	}
	if decodeArgs(raw, &a) != nil || len(a.Keys) == 0 || len(a.Keys) > 64 || (op == "update") != (a.Profile != nil) {
		return nil, errInvalid
	}
	var expected map[string]string
	if a.Expected != nil {
		if decodeArgs(a.Expected, &expected) != nil || len(expected) != len(a.Keys) {
			return nil, errInvalid
		}
		for _, key := range a.Keys {
			if expected[key] == "" {
				return nil, errInvalid
			}
		}
	}
	if err := queryLock(ctx, b); err != nil {
		return nil, err
	}
	defer b.Unlock()
	g := b.groups()
	if expected != nil {
		for _, k := range a.Keys {
			if g[k] == nil || b.records[k].revision() != expected[k] {
				return nil, errors.New("device_changed")
			}
		}
	}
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
			if d := b.records[k]; !sameDeviceProfile(d.Profile, p) {
				d.Profile = p
				d.Revision = deviceRevision()
			}
		}
	case "merge":
		if len(a.Keys) < 2 || len(members) > 8 {
			return nil, errInvalid
		}
		for _, k := range members {
			b.records[k].Revision = deviceRevision()
		}
		primary := b.records[a.Keys[0]]
		if primary.Union == nil {
			primary.Union = primary.Clock.clone()
		}
		for _, k := range members[1:] {
			b.records[k].Parent = a.Keys[0]
			b.records[k].Union = nil
		}
	case "split":
		for _, k := range members {
			if b.records[k].Parent != "" || len(g[k]) > 1 {
				b.records[k].Revision = deviceRevision()
			}
			b.records[k].Union = nil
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
