package main

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// Each enabled UCI section describes the backend of a router-local relay.
// The actual peer is derived from the LAN interface, never a whole subnet.
const maxRelays = 32

type relay struct {
	proto string
	addr  netip.AddrPort
}

type relayMatch struct {
	relay
	gateway netip.Addr
}

type relayConfig struct {
	entries []relay
	ignored int
}

func parseRelay(value string) (relay, bool) {
	f := strings.SplitN(value, ",", 3)
	if len(f) != 3 || (f[0] != "tcp" && f[0] != "udp") {
		return relay{}, false
	}
	ip, err := netip.ParseAddr(f[1])
	if err != nil || !ip.IsGlobalUnicast() || ip.Is4In6() || ip.Zone() != "" {
		return relay{}, false
	}
	port, err := strconv.ParseUint(f[2], 10, 16)
	if err != nil || port == 0 {
		return relay{}, false
	}
	return relay{f[0], netip.AddrPortFrom(ip, uint16(port))}, true
}

// A malformed optional rule must not disable normal traffic accounting.
func (c *relayConfig) add(value string) error {
	r, ok := parseRelay(value)
	if !ok {
		c.ignored++
		return nil
	}
	for _, existing := range c.entries {
		if r == existing {
			return nil
		}
	}
	if len(c.entries) >= maxRelays {
		c.ignored++
		return nil
	}
	c.entries = append(c.entries, r)
	return nil
}

func (n Network) gatewayFor(ip netip.Addr) netip.Addr {
	gw, _ := n.relayGateway(ip)
	return gw
}

func (n Network) relayGateway(ip netip.Addr) (netip.Addr, int) {
	if !n.Up {
		return netip.Addr{}, 0
	}
	addrs := n.IPv4
	if ip.Is6() {
		addrs = n.IPv6
	}
	var gateway netip.Addr
	best := 0
	for _, a := range addrs {
		gw, err := netip.ParseAddr(a.Address)
		if err != nil || !gw.IsGlobalUnicast() || gw.Zone() != "" || gw.Is4In6() {
			continue
		}
		if ip == gw {
			return netip.Addr{}, 0
		}
		p, err := gw.Prefix(a.Mask)
		if err != nil || a.Mask <= best || !p.Contains(ip) {
			continue
		}
		// Exclude IPv4 subnet and directed broadcast addresses except on /31.
		if ip.Is4() && a.Mask < 31 && (ip == p.Addr() || !p.Contains(ip.Next())) {
			return netip.Addr{}, 0
		}
		gateway, best = gw, a.Mask
	}
	return gateway, best
}

func (c relayConfig) resolve(lan Network) (matches []relayMatch, ignored int) {
	ignored = c.ignored
	for _, r := range c.entries {
		gw := lan.gatewayFor(r.addr.Addr())
		if !gw.IsValid() {
			ignored++
			continue
		}
		matches = append(matches, relayMatch{r, gw})
	}
	return
}

// Select the longest directly connected prefix; ties keep LAN order.
// Rule generation must also honor the gateway already resolved by the
// sampler, including when two LANs have the same gateway address.
func relayRoute(lans []Network, ip, required netip.Addr) (netip.Addr, string) {
	var gateway netip.Addr
	var device string
	best := 0
	for _, lan := range lans {
		gw, bits := lan.relayGateway(ip)
		if bits > best && (!required.IsValid() || gw == required) {
			gateway, device, best = gw, lan.L3, bits
		}
	}
	return gateway, device
}

func (m relayMatch) device(lans []Network) string {
	if !m.gateway.IsValid() {
		return ""
	}
	_, dev := relayRoute(lans, m.addr.Addr(), m.gateway)
	return dev
}

// Match the server port on both legs. Peer, transport and port must all
// match before the usual local-prefix exclusion. Reuse the normal MAC/IP
// counter and return immediately, so each packet is attributed only once.
func writeRelays(chain *strings.Builder, lans []Network, matches []relayMatch, family, set, key, other string) {
	port, dev := "sport", "iifname"
	if key == "daddr" {
		port, dev = "dport", "oifname"
	}
	for _, m := range matches {
		if m.addr.Addr().Is6() != (family == "ip6") {
			continue
		}
		// A single LAN is already scoped by its ingress and egress hooks.
		if len(lans) > 1 {
			device := m.device(lans)
			if device == "" {
				continue
			}
			fmt.Fprintf(chain, "%s %q ", dev, device)
		}
		fmt.Fprintf(chain, "%s %s %s %s %s %s %s %s %d update @%s { ether %s . %s %s } return comment \"wrtflow-relay\"\n",
			family, other, m.gateway, family, key, m.addr.Addr(), m.proto, port, m.addr.Port(), set, key, family, key)
	}
}
