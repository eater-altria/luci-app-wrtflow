package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	tableName   = "wrtflow"
	tableOwner  = "wrtflow-v1"
	setCapacity = 1024
)

var validInterface = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,14}$`)
var validNetwork = regexp.MustCompile(`^[a-zA-Z0-9_]{1,32}$`)

func command(input string, bin string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 1800*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	buf, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %.320s", bin, err, strings.TrimSpace(stderr.String()))
	}
	return buf, nil
}

type Address struct {
	Address string `json:"address"`
	Mask    int    `json:"mask"`
}
type Network struct {
	Up       bool      `json:"up"`
	Device   string    `json:"device"`
	L3       string    `json:"l3_device"`
	IPv4     []Address `json:"ipv4-address"`
	IPv6     []Address `json:"ipv6-address"`
	Prefixes []Address `json:"ipv6-prefix-assignment"`
}

func network(logical string) (Network, error) {
	var n Network
	if !validNetwork.MatchString(logical) {
		return n, errors.New("bad UCI network name")
	}
	data, err := command("", "ubus", "call", "network.interface."+logical, "status")
	if err != nil {
		return n, err
	}
	err = json.Unmarshal(data, &n)
	return n, err
}

func (n Network) prefixes() []netip.Prefix {
	var ranges []netip.Prefix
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
			found := false
			for _, r := range ranges {
				if r == p.Masked() {
					found = true
				}
			}
			if !found && len(ranges) < 16 {
				ranges = append(ranges, p.Masked())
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
	if !lan.Up || !validInterface.MatchString(lan.L3) {
		return "", errors.New("LAN not ready")
	}
	nets := lan.prefixes()
	if len(nets) == 0 {
		return "", errors.New("no unicast prefix on LAN")
	}
	var declarations, up, down strings.Builder
	for _, v6 := range []bool{false, true} {
		family, kind, suffix := "ip", "ipv4_addr", "4"
		skip := []string{"0.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16", "224.0.0.0/4", "255.255.255.255"}
		if v6 {
			family, kind, suffix = "ip6", "ipv6_addr", "6"
			skip = []string{"::/128", "::1/128", "fe80::/10", "ff00::/8"}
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
		for _, dir := range []string{"up", "down"} {
			key, other, chain := "saddr", "daddr", &up
			if dir == "down" {
				key, other, chain = "daddr", "saddr", &down
			}
			name := dir + suffix
			fmt.Fprintf(&declarations, "set %s { type ether_addr . %s; flags dynamic,timeout; timeout 30m; size %d; counter; }\n", name, kind, setCapacity)
			writeRelays(chain, relays, family, name, key, other)
			// Separate return rules allow overlapping delegated IPv6 prefixes.
			for _, cidr := range append(skip, local...) {
				fmt.Fprintf(chain, "%s %s %s return\n", family, other, cidr)
			}
			for _, cidr := range local {
				fmt.Fprintf(chain, "%s %s %s update @%s { ether %s . %s %s } return\n", family, key, cidr, name, key, family, key)
			}
		}
	}
	return fmt.Sprintf(`table netdev %s {
comment "%s"
%schain from_lan { type filter hook ingress device "%s" priority -500; policy accept;
%s}
chain to_lan { type filter hook egress device "%s" priority 500; policy accept;
%s}
}
`, tableName, tableOwner, declarations.String(), lan.L3, up.String(), lan.L3, down.String()), nil
}

type Pair struct{ MAC, IP string }

type nftElement struct {
	Elem struct {
		Value struct {
			Concat []string `json:"concat"`
		} `json:"val"`
		Counter *struct {
			Bytes uint64 `json:"bytes"`
		} `json:"counter"`
		Expires int64 `json:"expires"`
	} `json:"elem"`
}
type nftEntry struct {
	Table *struct {
		Name, Comment string
		Handle        uint64
	} `json:"table"`
	Chain *struct{ Name, Dev string } `json:"chain"`
	Set   *struct {
		Name string
		Elem []nftElement
	} `json:"set"`
	Rule *struct{ Chain string } `json:"rule"`
}
type tableSnapshot struct {
	Handle   uint64
	Data     map[Pair]Bytes
	Fresh    map[Pair]int64
	Complete bool
	Full     bool
}

var errForeign = errors.New("table netdev wrtflow belongs to another owner")

func parseTable(buf []byte) (tableSnapshot, error) {
	var doc struct {
		Entries []nftEntry `json:"nftables"`
	}
	s := tableSnapshot{Data: map[Pair]Bytes{}, Fresh: map[Pair]int64{}}
	if err := json.Unmarshal(buf, &doc); err != nil {
		return s, err
	}
	chains, sets, rules := 0, 0, 0
	for _, item := range doc.Entries {
		if t := item.Table; t != nil {
			if t.Name != tableName || t.Comment != tableOwner {
				return s, errForeign
			}
			s.Handle = t.Handle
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
			if len(set.Elem) >= setCapacity {
				s.Full = true
			}
			for _, record := range set.Elem {
				e := record.Elem
				if len(e.Value.Concat) != 2 || e.Counter == nil {
					return s, errors.New("unexpected netdev counter format")
				}
				k := Pair{strings.ToLower(e.Value.Concat[0]), e.Value.Concat[1]}
				b := s.Data[k]
				if strings.HasPrefix(set.Name, "up") {
					b.Up = e.Counter.Bytes
				} else {
					b.Down = e.Counter.Bytes
				}
				s.Data[k] = b
				s.Fresh[k] = max(s.Fresh[k], e.Expires)
			}
		}
	}
	if s.Handle == 0 {
		return s, errForeign
	}
	s.Complete = chains == 2 && sets >= 2 && rules >= 2
	return s, nil
}

func readTable() (tableSnapshot, error) {
	data, err := command("", "nft", "-j", "list", "table", "netdev", tableName)
	if err != nil {
		return tableSnapshot{}, err
	}
	return parseTable(data)
}

type Meter struct {
	installed string
	handle    uint64
	prev      map[Pair]Bytes
	retry     int64
}

func (m *Meter) clear() {
	if m.installed == "" {
		return
	}
	s, err := readTable()
	if err == nil && s.Handle == m.handle {
		if _, err = command("", "nft", "delete", "table", "netdev", tableName); err != nil {
			logErr("cleanup", err)
		}
	}
	m.installed = ""
	m.handle = 0
	m.prev = nil
}

func (m *Meter) sample(lan Network, now int64, relays []relayMatch) (map[Pair]Bytes, map[Pair]int64, string) {
	if now < m.retry {
		return nil, nil, "unavailable"
	}
	spec, err := rulesFor(lan, relays...)
	if err != nil {
		m.clear()
		return nil, nil, "lan"
	}
	s, err := readTable()
	if err != nil || m.installed != spec || s.Handle != m.handle || !s.Complete {
		// 'create' fails if an unrelated table exists. Only replace a
		// recognized instance, in a single atomic nft transaction.
		preamble := "create "
		if err == nil {
			preamble = "delete table netdev " + tableName + "\ncreate "
		}
		if !errors.Is(err, errForeign) {
			_, err = command(preamble+spec, "nft", "-f", "-")
			if err == nil {
				s, err = readTable()
			}
		}
		if err != nil || !s.Complete {
			logErr("netdev", err)
			m.prev = nil
			m.retry = now + 30
			return nil, nil, "unavailable"
		}
		m.installed = spec
		m.handle = s.Handle
		m.prev = s.Data
		return nil, nil, "starting"
	}
	prev := m.prev
	m.prev = s.Data
	if prev == nil {
		return nil, nil, "starting"
	}
	deltas := make(map[Pair]Bytes)
	for k, b := range s.Data {
		p := prev[k]
		d := Bytes{counterDiff(b.Down, p.Down), counterDiff(b.Up, p.Up)}
		if d.Down > 0 || d.Up > 0 {
			deltas[k] = d
		}
	}
	if s.Full {
		return deltas, s.Fresh, "capacity"
	}
	return deltas, s.Fresh, ""
}

// A reset never turns a restarted counter into a multi-terabyte unsigned wrap.
func counterDiff(current, prev uint64) uint64 {
	if current < prev {
		return current
	}
	return current - prev
}
