package main

import (
	"crypto/sha256"
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// Additional rules share the existing table dumps and aggregate counters.
// Losing the extension must not disable device, router or service accounting.
func (o *nftOwner) syncOptional(family, base, epoch, rules, generation string, valid func(tableSnapshot, bool) bool) (tableSnapshot, string, bool) {
	if rules != "" && strings.HasSuffix(base, "}\n") {
		spec := strings.TrimSuffix(base, "}\n") + rules + "}\n"
		extendedEpoch := epoch + "|" + generation
		fingerprint := sha256.Sum256([]byte(extendedEpoch + "\n" + spec))
		if o.declined != fingerprint || !time.Now().Before(o.nextProbe) {
			prevSpec, prevEpoch, prevHandle, prevShape := o.spec, o.epoch, o.handle, o.shape
			snap, status := o.sync(family, spec, extendedEpoch, func(s tableSnapshot) bool { return valid(s, true) })
			if status != "unavailable" {
				o.nextProbe = time.Time{}
				return snap, status, true
			}
			// A rejected transaction leaves the previous table intact. The
			// regular sync below still verifies its owner, handle and shape.
			if prevSpec == base && prevEpoch == epoch && prevHandle == o.handle && prevShape == o.shape {
				o.spec, o.epoch = prevSpec, prevEpoch
			}
			o.declined = fingerprint
			o.nextProbe = time.Now().Add(15 * time.Minute)
		}
	}
	snap, status := o.sync(family, base, epoch, func(s tableSnapshot) bool { return valid(s, false) })
	return snap, status, false
}

// Neither packets nor counter values are inferred from the residual. The
// three offsets below apply only to the positively identified Ethernet path.
// At ingress skb->len excludes Ethernet; at netdev egress it includes it.
const (
	ethernetHeader   uint64 = 14
	pppSessionHeader uint64 = 8
)

type edgePacketSample struct {
	data      map[string]uint64
	packets   map[string]uint64
	downloads map[Pair]uint64
}

type reconcileMeter struct {
	rules, epoch       string
	devices            map[string]string
	localRules         string
	localCount         int
	previous           edgePacketSample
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

func (cur edgePacketSample) direction(prev edgePacketSample, name string, header uint64, elapsed time.Duration) (uint64, bool) {
	a, okA := prev.data[name]
	b, okB := cur.data[name]
	p, okP := prev.packets[name]
	q, okQ := cur.packets[name]
	raw, okBytes := nftDelta(a, b, elapsed)
	packets, okPackets := nftDelta(p, q, elapsed)
	if !okA || !okB || !okP || !okQ || !okBytes || !okPackets {
		return 0, false
	}
	return ipSize(raw, packets, header)
}

func (m *reconcileMeter) measure(cur, prev edgePacketSample, previous map[Pair]Bytes, deltas map[Pair]Bytes, elapsed time.Duration) {
	down, dok := cur.direction(prev, "pwdown", pppSessionHeader, elapsed)
	up, uok := cur.direction(prev, "pwup", pppSessionHeader+ethernetHeader, elapsed)
	if !dok || !uok {
		return
	}
	var clients Bytes
	for k, b := range deltas {
		if b.Down != 0 {
			p, had := prev.downloads[k]
			q, has := cur.downloads[k]
			n, ok := nftDelta(p, q, elapsed)
			if !has || !had && previous[k].Down != 0 || !ok {
				return
			}
			if b.Down, ok = ipSize(b.Down, n, ethernetHeader); !ok {
				return
			}
		}
		clients.add(b)
	}
	m.reference = Bytes{down, up}
	m.clients = clients
	m.edgeValid = true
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
	*m = reconcileMeter{previous: m.previous}
	for _, w := range o.Telemetry.WANs {
		if w.Protocol != "pppoe" {
			continue
		}
		if boundary, ok := s.pppoeBoundary(o, links, lans); ok {
			rules, count := localLegRules(lans, exclude, relays, peers)
			if rules != "" {
				m.rules, m.devices, m.epoch = boundary.rules, boundary.devices, boundary.epoch
				m.localRules, m.localCount = rules, count
				return
			}
		}
		o.Telemetry.Issues = append(o.Telemetry.Issues, Issue{"info", "reconciliation_scope", "暂时无法确认 PPPoE 的 IP 计量边界", "需要独占的普通以太网承载、单一会话和可识别的内网封装。共享接口、硬件卸载或接口重建时仅显示已有计量。"})
		return
	}
}
