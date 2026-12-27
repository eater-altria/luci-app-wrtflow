package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	tableName    = "wrtflow"
	tableOwner   = "wrtflow-v1"
	setCapacity  = 1024
	maxEdgePeers = 192
)

var validInterface = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,14}$`)
var validNetwork = regexp.MustCompile(`^[a-zA-Z0-9_]{1,32}$`)

type boundedOutput struct{ buf bytes.Buffer }

func (b *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > 2<<20-b.buf.Len() {
		return 0, errors.New("command_output_limit")
	}
	return b.buf.Write(p)
}
func trafficCommand(parent context.Context, input string, bin string, args ...string) ([]byte, error) {
	if parent == nil {
		parent = context.Background()
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(parent, 1800*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	var out boundedOutput
	cmd.Stdout = &out
	cmd.WaitDelay = 200 * time.Millisecond
	if err := cmd.Run(); err != nil {
		return nil, errors.New("command_failed")
	}
	return out.buf.Bytes(), nil
}

type Address struct {
	Address string `json:"address"`
	Mask    int    `json:"mask"`
}
type Network struct {
	Name     string `json:"interface"`
	Protocol string `json:"proto"`
	Uptime   int64  `json:"uptime"`

	Up        bool      `json:"up"`
	upUnknown bool      // Missing or null netifd status, distinct from explicit false.
	Device    string    `json:"device"`
	L3        string    `json:"l3_device"`
	IPv4      []Address `json:"ipv4-address"`
	IPv6      []Address `json:"ipv6-address"`
	Prefixes  []Address `json:"ipv6-prefix-assignment"`
}

func (n *Network) UnmarshalJSON(data []byte) error {
	type plain Network
	var doc struct {
		*plain
		Up       *bool `json:"up"`
		Assigned []struct {
			Address string
			Mask    int
			Local   Address `json:"local-address"`
		} `json:"ipv6-prefix-assignment"`
	}
	doc.plain = (*plain)(n)
	if err := json.Unmarshal(data, &doc); err != nil {
		return err
	}
	n.upUnknown = doc.Up == nil
	n.Up = doc.Up != nil && *doc.Up
	n.Prefixes = nil
	for _, p := range doc.Assigned {
		n.Prefixes = append(n.Prefixes, Address{p.Address, p.Mask})
		if p.Local.Address != "" {
			if p.Local.Mask == 0 {
				p.Local.Mask = p.Mask
			}
			n.IPv6 = append(n.IPv6, p.Local)
		}
	}
	return nil
}

func (n Network) prefixes() []netip.Prefix {
	var ranges []netip.Prefix
	seen := map[netip.Prefix]bool{}
	for _, addrs := range [][]Address{n.IPv4, n.IPv6, n.Prefixes} {
		for _, a := range addrs {
			ip, err := netip.ParseAddr(a.Address)
			if err != nil || !ip.IsGlobalUnicast() || a.Mask <= 0 {
				continue
			}
			p := netip.PrefixFrom(ip, a.Mask)
			if !p.IsValid() {
				continue
			}
			p = p.Masked()
			if !seen[p] {
				seen[p] = true
				ranges = append(ranges, p)
			}
			if len(ranges) > maxEdgePeers {
				return ranges
			}
		}
	}
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].String() < ranges[j].String() })
	return ranges
}

// Observe the client-facing edge. Ingress precedes the software flowtable.
// Egress sees replies after NAT and also includes transparent proxy replies.
// No fw4 chain, policy, mark, verdict or packet is changed.
func rulesFor(lan Network, relays ...relayMatch) (string, error) {
	return edgeRules([]Network{lan}, nil, relays)
}

func skipPeers(v6 bool) []string {
	if v6 {
		return []string{"::/128", "::1/128", "fe80::/10", "ff00::/8"}
	}
	return []string{"0.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16", "224.0.0.0/4", "255.255.255.255"}
}

func edgeRules(lans []Network, exclude []string, relays []relayMatch, peers ...netip.Prefix) (string, error) {
	return edgeSpec(lans, exclude, relays, peers, nil)
}

// Use identical endpoint selection for raw counters and the optional LAN
// padding audit. The latter lives in another table and creates no sets.
func edgeSpec(lans []Network, exclude []string, relays []relayMatch, peers []netip.Prefix, padding map[string]string) (string, error) {
	var nets []netip.Prefix
	if len(lans) == 0 {
		return "", errors.New("LAN not ready")
	}
	for _, lan := range lans {
		if !lan.Up || !validInterface.MatchString(lan.L3) {
			return "", errors.New("LAN not ready")
		}
		prefixes := lan.prefixes()
		if len(prefixes) == 0 {
			return "", errors.New("missing LAN prefix")
		}
		nets = append(nets, prefixes...)
	}
	if len(nets) == 0 || len(nets) > 64 {
		return "", errors.New("LAN prefix count")
	}
	if len(peers) > maxEdgePeers {
		return "", errors.New("peer prefix count")
	}
	var declarations, up, down strings.Builder
	for _, v6 := range []bool{false, true} {
		family, kind, suffix := "ip", "ipv4_addr", "4"
		skip := skipPeers(v6)
		if v6 {
			family, kind, suffix = "ip6", "ipv6_addr", "6"
		}
		var local []string
		for _, p := range nets {
			if p.Addr().Is6() == v6 {
				local = append(local, p.String())
			}
		}
		if len(local) == 0 {
			continue
		}
		// Peer-only exclusions never expand the set of eligible client addresses.
		for _, p := range peers {
			if p.IsValid() && p.Addr().Is6() == v6 {
				local = append(local, p.String())
			}
		}
		for _, dir := range []string{"up", "down"} {
			key, other, chain := "saddr", "daddr", &up
			if dir == "down" {
				key, other, chain = "daddr", "saddr", &down
			}
			name := dir + suffix
			action := "goto size_" + dir
			if padding == nil {
				fmt.Fprintf(&declarations, "set %s { type ether_addr . %s; flags dynamic,timeout; timeout 30m; size %d; counter; }\n", name, kind, setCapacity)
				action = fmt.Sprintf("update @%s { ether %s . %s %s } return", name, key, family, key)
			}
			for _, p := range exclude {
				cidr, err := netip.ParsePrefix(p)
				if err != nil {
					return "", errInvalid
				}
				if cidr.Addr().Is6() == v6 {
					fmt.Fprintf(chain, "%s %s %s return\n%s %s %s return\n", family, key, cidr, family, other, cidr)
				}
			}
			writeRelays(chain, lans, relays, family, action, key, other)
			// Separate return rules allow overlapping delegated IPv6 prefixes.
			for _, cidr := range append(skip, local...) {
				fmt.Fprintf(chain, "%s %s %s return\n", family, other, cidr)
			}
			for _, lan := range lans {
				dev := "iifname"
				if dir == "down" {
					dev = "oifname"
				}
				for _, p := range lan.prefixes() {
					if p.Addr().Is6() == v6 {
						fmt.Fprintf(chain, "%s %q %s %s %s %s\n", dev, lan.L3, family, key, p, action)
					}
				}
			}
		}
	}
	if padding != nil {
		return paddingRules(lans, padding, up.String(), down.String()), nil
	}
	var hooks strings.Builder
	seen := map[string]bool{}
	for i, l := range lans {
		if seen[l.L3] {
			continue
		}
		seen[l.L3] = true
		fmt.Fprintf(&hooks, "chain rx%d { type filter hook ingress device %q priority -500; policy accept; jump from_lan; }\nchain tx%d { type filter hook egress device %q priority 500; policy accept; jump to_lan; }\n", i, l.L3, i, l.L3)
	}
	return fmt.Sprintf("table netdev %s {\ncomment %q\n%schain from_lan {\n%s}\nchain to_lan {\n%s}\n%s}\n", tableName, tableOwner, declarations.String(), up.String(), down.String(), hooks.String()), nil
}

type Pair struct{ MAC, IP string }

type nftElement struct {
	Elem struct {
		Value struct {
			Concat []string `json:"concat"`
		} `json:"val"`
		Counter *struct {
			Bytes   *uint64 `json:"bytes"`
			Packets *uint64 `json:"packets"`
		} `json:"counter"`
		Expires int64 `json:"expires"`
	} `json:"elem"`
}
type nftEntry struct {
	Counter *struct {
		Name    string
		Bytes   *uint64
		Packets *uint64
	} `json:"counter"`
	Table *struct {
		Name, Comment, Family string
		Handle                uint64
	} `json:"table"`
	Chain *struct{ Name, Dev string } `json:"chain"`
	Set   *struct {
		Name string
		Elem []nftElement
	} `json:"set"`
	Rule *struct{ Chain string } `json:"rule"`
}
type tableSnapshot struct {
	Family    string
	Shape     [32]byte
	Counters  map[string]uint64
	Packets   map[string]uint64
	Downloads map[Pair]uint64
	Devices   map[string]string
	Sets      map[string]bool
	Rules     int

	Handle     uint64
	Directions map[Pair]uint8
	Data       map[Pair]Bytes
	Fresh      map[Pair]int64
	Complete   bool
	Full       bool
}

var errForeign = errors.New("table netdev wrtflow belongs to another owner")

func parseTable(buf []byte) (tableSnapshot, error) {
	return parseOwnedTable(buf, tableName, true)
}

func parseOwnedTable(buf []byte, name string, downloads bool) (tableSnapshot, error) {
	var doc struct {
		Entries []nftEntry `json:"nftables"`
	}
	s := tableSnapshot{Directions: map[Pair]uint8{}, Counters: map[string]uint64{}, Devices: map[string]string{}, Sets: map[string]bool{}, Data: map[Pair]Bytes{}, Fresh: map[Pair]int64{}}
	if err := json.Unmarshal(buf, &doc); err != nil {
		return s, err
	}
	// Exclude changing element and counter values from the structural signature.
	var shape struct {
		Entries []map[string]json.RawMessage `json:"nftables"`
	}
	if err := json.Unmarshal(buf, &shape); err != nil {
		return s, err
	}
	hash := sha256.New()
	for _, row := range shape.Entries {
		for _, key := range []string{"rule", "chain"} {
			if raw := row[key]; raw != nil {
				hash.Write(raw)
			}
		}
	}
	copy(s.Shape[:], hash.Sum(nil))
	chains, sets, rules := 0, 0, 0
	if name == ipTableName {
		s.Packets = make(map[string]uint64)
	}
	if downloads {
		s.Downloads = make(map[Pair]uint64)
	}
	for _, item := range doc.Entries {
		if c := item.Counter; c != nil {
			if c.Bytes == nil {
				return s, errors.New("missing nft counter bytes")
			}
			s.Counters[c.Name] = *c.Bytes
			if s.Packets != nil && c.Packets != nil {
				s.Packets[c.Name] = *c.Packets
			}
		}
		if c := item.Chain; c != nil {
			s.Devices[c.Name] = c.Dev
		}
		if t := item.Table; t != nil {
			if t.Name != name || t.Comment != tableOwner || s.Handle != 0 {
				return s, errForeign
			}
			s.Handle = t.Handle
			s.Family = t.Family
		}
		if c := item.Chain; c != nil && (c.Name == "from_lan" || c.Name == "to_lan") {
			chains++
		}
		if item.Rule != nil {
			rules++
		}
		if set := item.Set; set != nil {
			if set.Name != "up4" && set.Name != "down4" && set.Name != "up6" && set.Name != "down6" {
				continue
			}
			sets++
			s.Sets[set.Name] = true
			if len(set.Elem) >= setCapacity {
				s.Full = true
			}
			for _, record := range set.Elem {
				e := record.Elem
				if len(e.Value.Concat) != 2 || e.Counter == nil || e.Counter.Bytes == nil {
					return s, errors.New("unexpected netdev counter format")
				}
				k := Pair{strings.ToLower(e.Value.Concat[0]), e.Value.Concat[1]}
				b := s.Data[k]
				if strings.HasPrefix(set.Name, "up") {
					s.Directions[k] |= 1
					b.Up = *e.Counter.Bytes
				} else {
					s.Directions[k] |= 2
					b.Down = *e.Counter.Bytes
					if s.Downloads != nil && e.Counter.Packets != nil {
						s.Downloads[k] = *e.Counter.Packets
					}
				}
				s.Data[k] = b
				s.Fresh[k] = max(s.Fresh[k], e.Expires)
			}
		}
	}
	if s.Handle == 0 {
		return s, errForeign
	}
	s.Rules = rules
	s.Complete = chains == 2 && sets >= 2 && rules >= 2
	return s, nil
}

type nftOwner struct {
	diagnostic          bool
	unverified          bool
	downloads           bool
	ctx                 context.Context
	cleanupAt           time.Time
	cleanupAttempts     int
	run                 func(string, string, ...string) ([]byte, error)
	family, spec, epoch string
	handle              uint64
	shape               [32]byte
	retry               time.Time
	retrySpec           string
}

func (o *nftOwner) execute(input, bin string, args ...string) ([]byte, error) {
	if o.run != nil {
		return o.run(input, bin, args...)
	}
	return trafficCommand(o.ctx, input, bin, args...)
}
func (o *nftOwner) read() (tableSnapshot, error) {
	name := tableName
	if o.diagnostic {
		name = ipTableName
	}
	data, err := o.execute("", "nft", "-j", "list", "table", o.family, name)
	if err != nil {
		return tableSnapshot{}, err
	}
	s, err := parseOwnedTable(data, name, o.downloads)
	if err == nil && s.Family != o.family {
		return tableSnapshot{}, errForeign
	}
	return s, err
}

func (o *nftOwner) dirty() bool { return o.handle != 0 || o.unverified }

// After an unclean shutdown the previous process cannot give us its handle.
// Only adopt a table after read verifies its name, family and owner comment.
func (o *nftOwner) initDiagnostic(family string, inactive bool) {
	if o.diagnostic {
		return
	}
	o.diagnostic, o.family = true, family
	// A command failure can mean a missing table or a transient netlink
	// error. Retry once at cold start, without polling on inactive links.
	for attempt := 0; inactive && attempt < 2; attempt++ {
		s, err := o.read()
		if err == nil {
			o.handle = s.Handle
			return
		}
		if errors.Is(err, errForeign) {
			return
		}
		if o.ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			o.unverified = true
			return
		}
	}
}

func (o *nftOwner) clear() {
	if !o.dirty() {
		return
	}
	snap, err := o.read()
	if err == nil && o.unverified {
		o.handle, o.unverified = snap.Handle, false
	}
	if err == nil && snap.Handle == o.handle {
		_, err = o.execute("", "nft", "delete", "table", o.family, "handle", strconv.FormatUint(o.handle, 10))
	}
	if err != nil && !errors.Is(err, errForeign) {
		o.cleanupAttempts++
		o.cleanupAt = time.Now().Add(time.Duration(1<<min(o.cleanupAttempts, 5)) * time.Second)
		return
	}
	o.handle = 0
	o.unverified = false
	o.spec = ""
	o.cleanupAttempts = 0
	o.cleanupAt = time.Time{}
}
func (o *nftOwner) sync(family, spec, epoch string, valid func(tableSnapshot) bool) (tableSnapshot, string) {
	o.family = family
	if spec == "" {
		o.retrySpec = ""
		if o.cleanupAttempts < 4 && !time.Now().Before(o.cleanupAt) {
			o.clear()
		}
		if o.dirty() {
			return tableSnapshot{}, "cleanup"
		}
		return tableSnapshot{}, "lan"
	}
	o.cleanupAttempts = 0
	o.cleanupAt = time.Time{}
	if time.Now().Before(o.retry) && epoch == o.epoch && spec == o.retrySpec {
		return tableSnapshot{}, "unavailable"
	}
	s, err := o.read()
	if err == nil && s.Handle == o.handle && o.spec == spec && o.epoch == epoch && o.shape == s.Shape && valid(s) {
		return s, ""
	}
	o.epoch = epoch
	pre := "create "
	if err == nil {
		pre = fmt.Sprintf("delete table %s handle %d\ncreate ", family, s.Handle)
	}
	if !errors.Is(err, errForeign) {
		_, err = o.execute(pre+spec, "nft", "-f", "-")
		// An applied replacement invalidates the old handle, even if the
		// subsequent list command times out. Recheck ownership on cleanup.
		if o.diagnostic && (err == nil || errors.Is(err, context.DeadlineExceeded) || o.ctx != nil && o.ctx.Err() != nil) {
			o.handle, o.unverified = 0, true
		}
		if err == nil {
			s, err = o.read()
		}
	}
	if err == nil {
		o.handle, o.unverified = s.Handle, false
	}
	if err != nil || !valid(s) {
		o.retrySpec = spec
		o.retry = time.Now().Add(30 * time.Second)
		o.spec = ""
		return tableSnapshot{}, "unavailable"
	}
	o.handle = s.Handle
	o.shape = s.Shape
	o.spec = spec
	o.retrySpec = ""
	o.retry = time.Time{}
	return s, "starting"
}

type Meter struct {
	edge, inet        nftOwner
	ip                reconcileMeter
	carrier, localLeg nftOwner
	prev              map[Pair]Bytes
	counters          map[string]uint64
	edgeAt, inetAt    time.Time
}

func (m *Meter) clear() {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	for _, owner := range []*nftOwner{&m.edge, &m.inet, &m.carrier, &m.localLeg} {
		owner.ctx = ctx
		for i := 0; i < 2 && owner.dirty() && ctx.Err() == nil; i++ {
			owner.clear()
		}
		owner.ctx = nil
		if owner.dirty() {
			logErr("cleanup", errors.New("nft_cleanup_pending"))
		}
	}
}
func (m *Meter) sample(lans []Network, epoch string, exclude []string, relays []relayMatch, peers ...netip.Prefix) (map[Pair]Bytes, map[Pair]int64, string) {
	spec, _ := edgeRules(lans, exclude, relays, peers...)
	m.edge.downloads = m.ip.rules != ""
	s, status := m.edge.sync("netdev", spec, epoch, func(s tableSnapshot) bool {
		if !s.Complete || s.Rules != strings.Count(spec, " return\n")+strings.Count(spec, " return comment ")+strings.Count(spec, "jump ") {
			return false
		}
		for _, k := range []string{"up4", "down4", "up6", "down6"} {
			if s.Sets[k] != strings.Contains(spec, "set "+k+" ") {
				return false
			}
		}
		seen := map[string]bool{}
		for i, l := range lans {
			if seen[l.L3] {
				continue
			}
			seen[l.L3] = true
			if s.Devices[fmt.Sprintf("rx%d", i)] != l.L3 || s.Devices[fmt.Sprintf("tx%d", i)] != l.L3 {
				return false
			}
		}
		return true
	})
	prev := m.prev
	prevDownloads := m.ip.downloads
	m.ip.downloads = nil
	m.ip.edgeValid = false
	if !s.Full && s.Downloads != nil {
		m.ip.downloads = s.Downloads
		for k, dir := range s.Directions {
			if dir&2 != 0 {
				packets, ok := s.Downloads[k]
				if !ok || (packets == 0) != (s.Data[k].Down == 0) {
					m.ip.downloads = nil
					break
				}
			}
		}
	}
	now := time.Now()
	elapsed := now.Sub(m.edgeAt)
	m.edgeAt = now
	m.prev = s.Data
	if s.Full {
		m.prev = nil
		return nil, nil, "capacity"
	}
	if status != "" {
		return nil, nil, status
	}
	if prev == nil {
		return nil, nil, "starting"
	}
	deltas := make(map[Pair]Bytes)
	usable := m.ip.downloads != nil && prevDownloads != nil
	var clients Bytes
	for k, b := range s.Data {
		p := prev[k]
		// Each direction expires independently. Missing elements have no counter
		// to compare. A present zero is a real read and needs the reset check.
		if s.Directions[k]&1 == 0 {
			p.Up = 0
		}
		if s.Directions[k]&2 == 0 {
			p.Down = 0
		}
		down, okDown := nftDelta(p.Down, b.Down, elapsed)
		up, okUp := nftDelta(p.Up, b.Up, elapsed)
		if !okDown || !okUp {
			return nil, nil, "reset"
		}
		if usable {
			payload := down
			if s.Directions[k]&2 != 0 {
				packets, okPackets := nftDelta(prevDownloads[k], m.ip.downloads[k], elapsed)
				ip, okIP := ipSize(down, packets, ethernetHeader)
				usable = okPackets && okIP
				payload = ip
			}
			clients.add(Bytes{payload, up})
		}
		d := Bytes{down, up}
		if d.Down > 0 || d.Up > 0 {
			deltas[k] = d
		}
	}
	m.ip.clients, m.ip.edgeValid = clients, usable
	return deltas, s.Fresh, ""
}

// A reset never turns a restarted counter into a multi-terabyte unsigned wrap.
func counterDiff(current, prev uint64) uint64 {
	if current < prev {
		return current
	}
	return current - prev
}
