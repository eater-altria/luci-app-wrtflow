package main

import (
	"context"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// Neither packets nor counter values are inferred from the residual. The
// three offsets below apply only to the positively identified Ethernet path.
// At ingress skb->len excludes Ethernet; at netdev egress it includes it.
const (
	ipTableName             = "wrtflow_ip"
	ethernetHeader   uint64 = 14
	pppSessionHeader uint64 = 8
)

type edgePacketSample struct {
	data    map[string]uint64
	packets map[string]uint64
}

type reconcileMeter struct {
	rules, epoch       string
	devices            map[string]string
	localRules         string
	localCount         int
	previous           edgePacketSample
	at                 time.Time
	downloads          map[Pair]uint64
	lastLocal          map[string]uint64
	reference, clients Bytes
	edgeValid          bool
}

func ipSize(raw, packets, overhead uint64) (uint64, bool) {
	// A real IPv4 or IPv6 packet has at least a 20-byte header. Check
	// before multiplication to also reject overflows and counter skew.
	if (raw == 0) != (packets == 0) || packets > raw/(overhead+20) {
		return 0, false
	}
	return raw - packets*overhead, true
}

// Select the local leg by the client's original destination. On REDIRECT
// the live destination/source may already be the router's LAN address.
// A normal router-initiated connection must not become a local client leg.
func localLegRules(lans []Network, exclude []string, relays []relayMatch, peers []netip.Prefix) (string, int) {
	var groups, hooks strings.Builder
	count := 0
	line := func(dst *strings.Builder, pattern string, args ...any) {
		fmt.Fprintf(dst, pattern+"\n", args...)
		count++
	}
	if len(lans) == 0 || !prefixBudget(lans) || len(peers) > maxEdgePeers {
		return "", 0
	}
	var prefixes []netip.Prefix
	for _, lan := range lans {
		if !validInterface.MatchString(lan.L3) || !lan.Up || len(lan.prefixes()) == 0 {
			return "", 0
		}
		prefixes = append(prefixes, lan.prefixes()...)
	}
	for _, in := range []bool{true, false} {
		hook, dev, client, other, port, dir, target := "output", "oifname", "daddr", "saddr", "dport", "reply", "lcdown"
		if in {
			hook, dev, client, other, port, dir, target = "input", "iifname", "saddr", "daddr", "sport", "original", "lcup"
		}
		fmt.Fprintf(&hooks, "chain client_%s { type filter hook %s priority 12; policy accept;\n", hook, hook)
		for _, v6 := range []bool{false, true} {
			family := "ip"
			if v6 {
				family = "ip6"
			}
			var local []string
			for _, p := range prefixes {
				if p.Addr().Is6() == v6 {
					local = append(local, p.String())
				}
			}
			if len(local) == 0 {
				continue
			}
			// Explicit legacy relays are counted on the edge before the
			// peer-prefix exclusions. Mirror the same exceptions here.
			for _, match := range relays {
				if match.addr.Addr().Is6() != v6 || excludedEndpoint(exclude, match.gateway, match.addr.Addr()) {
					continue
				}
				device := match.device(lans)
				if !validInterface.MatchString(device) || (match.proto != "tcp" && match.proto != "udp") {
					return "", 0
				}
				line(&hooks, "%s %q %s %s %s %s %s %s %s %s %d counter name %s return", dev, device, family, other, match.gateway, family, client, match.addr.Addr(), match.proto, port, match.addr.Port(), target)
			}
			chain := "leg_" + family + "_" + hook
			fmt.Fprintf(&groups, "chain %s {\n", chain)
			for _, raw := range exclude {
				p, err := netip.ParsePrefix(raw)
				if err != nil {
					return "", 0
				}
				if p.Addr().Is6() == v6 {
					line(&groups, "%s %s %s return", family, client, p)
					local = append(local, p.String())
				}
			}
			for _, p := range peers {
				if p.IsValid() && p.Addr().Is6() == v6 {
					local = append(local, p.String())
				}
			}
			for _, p := range append(skipPeers(v6), local...) {
				line(&groups, "ct original %s daddr %s return", family, p)
			}
			line(&groups, "counter name %s", target)
			groups.WriteString("}\n")
			// goto (not jump) makes overlapping prefixes count only once.
			for _, lan := range lans {
				for _, p := range lan.prefixes() {
					if p.Addr().Is6() == v6 {
						line(&hooks, "%s %q %s %s %s ct direction %s goto %s", dev, lan.L3, family, client, p, dir, chain)
					}
				}
			}
		}
		hooks.WriteString("}\n")
	}
	return "counter lcdown { packets 0 bytes 0 }\ncounter lcup { packets 0 bytes 0 }\n" + groups.String() + hooks.String(), count
}

func (m *reconcileMeter) record(o *Observation, prev, cur map[string]uint64, elapsed time.Duration) {
	if !m.edgeValid || !o.Clients {
		return
	}
	for _, key := range []string{"lcdown", "lcup"} {
		if _, ok := prev[key]; !ok {
			return
		}
		if _, ok := cur[key]; !ok {
			return
		}
	}
	down, dok := nftDelta(prev["lcdown"], cur["lcdown"], elapsed)
	up, uok := nftDelta(prev["lcup"], cur["lcup"], elapsed)
	if !dok || !uok {
		return
	}
	var wan, router bool
	for _, v := range o.Values {
		wan = wan || v.Key == "wan"
		router = router || v.Key == "router"
	}
	if !wan || !router {
		return
	}
	o.dimension(referenceKey, "PPPoE IP", "diagnostic", "", m.reference)
	o.dimension(clientIPKey, "终端 IP", "diagnostic", "", m.clients)
	o.dimension(localLegKey, "本机承接终端段", "diagnostic", "", Bytes{down, up})
}

func (s *Sampler) prepareReconciliation(o *Observation, links map[string]Link, lans []Network, exclude []string, relays []relayMatch, peers []netip.Prefix) {
	m := &s.meter.ip
	m.rules, m.localRules = "", ""
	m.devices = nil
	m.edgeValid = false
	for _, w := range o.Telemetry.WANs {
		if w.Protocol != "pppoe" {
			continue
		}
		if boundary, ok := s.pppoeBoundary(o, links, lans); ok {
			rules, count := localLegRules(lans, exclude, relays, peers)
			padding, err := edgeSpec(lans, exclude, relays, peers, boundary.devices)
			if rules != "" && err == nil && padding != "" {
				m.rules, m.devices, m.epoch = boundary.rules+padding, boundary.devices, boundary.epoch
				m.localRules, m.localCount = rules, count
				return
			}
		}
		o.Telemetry.Issues = append(o.Telemetry.Issues, Issue{"info", "reconciliation_scope", "暂时无法确认 PPPoE 的 IP 计量边界", "需要独占的普通以太网承载、单一会话和可识别的内网封装。共享接口、硬件卸载或接口重建时仅显示已有计量。"})
		return
	}
}

// The discriminator and short-frame counters are present even when idle.
// Reject missing counters, resets and impossible byte/packet combinations.
func (cur edgePacketSample) delta(prev edgePacketSample, name string, elapsed time.Duration) (uint64, uint64, bool) {
	a, okA := prev.data[name]
	b, okB := cur.data[name]
	p, okP := prev.packets[name]
	q, okQ := cur.packets[name]
	raw, okBytes := nftDelta(a, b, elapsed)
	packets, okPackets := nftDelta(p, q, elapsed)
	return raw, packets, okA && okB && okP && okQ && okBytes && okPackets && (raw == 0) == (packets == 0)
}

func (cur edgePacketSample) payload(prev edgePacketSample, down bool, elapsed time.Duration) (uint64, bool) {
	name, prefix, header := "pwup", "psu", pppSessionHeader+ethernetHeader
	if down {
		name, prefix, header = "pwdown", "psd", pppSessionHeader
	}
	raw, packets, ok := cur.delta(prev, name, elapsed)
	if !ok {
		return 0, false
	}
	// Either the IP datagram or its PPPoE envelope can include padding.
	// Remove each observed short-frame bucket from the total and credit
	// only its declared IP length. A driver may strip some or all padding.
	var ip uint64
	for size := uint64(20); size < minEthernetPayload; size++ {
		b, n, ok := cur.delta(prev, prefix+strconv.Itoa(int(size)), elapsed)
		if !ok || n > packets || b > raw || b < n*(size+header) || b > n*(minEthernetPayload+header) {
			return 0, false
		}
		raw -= b
		packets -= n
		ip += n * size
	}
	if (raw == 0) != (packets == 0) || packets > raw/(minEthernetPayload+header) {
		return 0, false
	}
	return ip + raw - packets*header, true
}

func (m *Meter) observeReconciliation(ctx context.Context, o *Observation) {
	ip := &m.ip
	if ip.rules == "" && m.carrier.diagnostic && m.localLeg.diagnostic && !m.carrier.dirty() && !m.localLeg.dirty() {
		ip.previous = edgePacketSample{}
		ip.lastLocal = nil
		return
	}
	// The extra reads happen after the original measurements. Reserve part
	// of the sampling deadline so even a stalled diagnostic cannot consume it.
	budget := 1200 * time.Millisecond
	if until, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(until)-350*time.Millisecond)
	}
	if budget <= 0 {
		ip.previous = edgePacketSample{}
		ip.lastLocal = nil
		return
	}
	child, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	m.carrier.ctx, m.localLeg.ctx = child, child
	defer func() { m.carrier.ctx, m.localLeg.ctx = nil, nil }()
	m.carrier.initDiagnostic("netdev", ip.rules == "")
	m.localLeg.initDiagnostic("inet", ip.localRules == "")
	spec := func(family, rules string) string {
		if rules == "" {
			return ""
		}
		return fmt.Sprintf("table %s %s {\ncomment %q\n%s}\n", family, ipTableName, tableOwner, rules)
	}
	carrier, cs := m.carrier.sync("netdev", spec("netdev", ip.rules), ip.epoch, func(s tableSnapshot) bool {
		want := 4 + 2*(minEthernetPayload-20) + lanPaddingCounters
		// One rule per line. A named counter and return verdict on the same
		// line are a single rule, as are goto rules for client selection.
		rules := 0
		for rest := ip.rules; rest != ""; {
			var line string
			line, rest, _ = strings.Cut(rest, "\n")
			if strings.Contains(line, "counter name ") || strings.HasSuffix(line, " return") || strings.Contains(line, " goto ") {
				rules++
			}
		}
		if len(s.Counters) != want || len(s.Packets) != want || s.Rules != rules {
			return false
		}
		for chain, dev := range ip.devices {
			if s.Devices[chain] != dev {
				return false
			}
		}
		return true
	})
	leg, ls := m.localLeg.sync("inet", spec("inet", ip.localRules), ip.epoch, func(s tableSnapshot) bool {
		_, down := s.Counters["lcdown"]
		_, up := s.Counters["lcup"]
		return down && up && len(s.Counters) == 2 && s.Rules == ip.localCount
	})
	now := time.Now()
	elapsed := now.Sub(ip.at)
	prev, priorLocal := ip.previous, ip.lastLocal
	ip.at, ip.previous, ip.lastLocal = now, edgePacketSample{carrier.Counters, carrier.Packets}, leg.Counters
	if cs != "" || ls != "" || !ip.edgeValid || !o.Clients || priorLocal == nil || prev.data == nil {
		return
	}
	for _, key := range []string{"pfc", "pmismatch"} {
		if _, packets, ok := ip.previous.delta(prev, key, elapsed); !ok || packets != 0 {
			return
		}
	}
	down, dok := ip.previous.payload(prev, true, elapsed)
	up, uok := ip.previous.payload(prev, false, elapsed)
	clients, cok := ip.previous.clientPayload(prev, ip.clients, elapsed)
	if !dok || !uok || !cok {
		return
	}
	ip.clients = clients
	ip.reference = Bytes{down, up}
	ip.record(o, priorLocal, leg.Counters, elapsed)
}
