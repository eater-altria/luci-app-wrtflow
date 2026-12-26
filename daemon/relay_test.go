package main

import (
	"fmt"
	"strings"
	"testing"
)

func relayLAN() Network {
	return Network{Up: true, L3: "br-lan",
		IPv4: []Address{{"192.168.3.1", 24}},
		IPv6: []Address{{"2001:db8:3::1", 64}},
	}
}

func TestRelayScope(t *testing.T) {
	lan := relayLAN()
	base, err := rulesFor(lan)
	if err != nil || strings.Contains(base, "wrtflow-relay") {
		t.Fatal(err, base)
	}
	var c relayConfig
	for _, value := range []string{
		"tcp,192.168.3.5,8443", "tcp,192.168.3.5,8443", "udp,192.168.3.5,8443",
		"tcp,2001:db8:3::20,443", "tcp,2001:db8:3:0::20,443",
	} {
		c.add(value)
	}
	matches, ignored := c.resolve(lan)
	if ignored != 0 || len(matches) != 3 {
		t.Fatalf("matches=%v ignored=%d", matches, ignored)
	}
	spec, err := rulesFor(lan, matches...)
	if err != nil || strings.Count(spec, "wrtflow-relay") != 6 {
		t.Fatal(err, spec)
	}
	for _, check := range []struct{ rule, skip string }{
		{"ip daddr 192.168.3.1 ip saddr 192.168.3.5 tcp sport 8443 update @up4 { ether saddr . ip saddr } return", "ip daddr 192.168.3.0/24 return"},
		{"ip saddr 192.168.3.1 ip daddr 192.168.3.5 udp dport 8443 update @down4 { ether daddr . ip daddr } return", "ip saddr 192.168.3.0/24 return"},
		{"ip6 daddr 2001:db8:3::1 ip6 saddr 2001:db8:3::20 tcp sport 443 update @up6 { ether saddr . ip6 saddr } return", "ip6 daddr 2001:db8:3::/64 return"},
		{"ip6 saddr 2001:db8:3::1 ip6 daddr 2001:db8:3::20 tcp dport 443 update @down6 { ether daddr . ip6 daddr } return", "ip6 saddr 2001:db8:3::/64 return"},
	} {
		pos := strings.Index(spec, check.rule)
		if pos < 0 || pos >= strings.Index(spec, check.skip) || strings.Count(spec, check.rule) != 1 {
			t.Fatalf("missing or misplaced %q in %s", check.rule, spec)
		}
	}
	var regular []string
	for _, line := range strings.Split(spec, "\n") {
		if !strings.Contains(line, "wrtflow-relay") {
			regular = append(regular, line)
		}
	}
	if strings.Join(regular, "\n") != base {
		t.Fatal("relay rules changed ordinary accounting")
	}
}

func TestRelayRejectsMalformedAndNonLAN(t *testing.T) {
	var c relayConfig
	invalid := []string{
		"", "tcp", "tcp,192.168.3.5", "udp,192.168.3.5,", "tcp,host.lan,80",
		"tcp,192.168.3.5,0", "tcp,192.168.3.5,-1", "udp,192.168.3.5,65536",
		"tcp,192.168.3.5,80,81", "icmp,192.168.3.5,80", "tcp,192.168.3.5,90;accept",
		"tcp,192.168.3.0/24,80", "tcp,::ffff:192.168.3.5,80", "udp,ff02::1,53",
		"tcp,2001:db8:3::5%eth0,443", "tcp,127.0.0.1,80", "tcp,0.0.0.0,80",
		"tcp,192.168.3.1,80", "tcp,192.168.3.0,80", "tcp,192.168.3.255,80",
		"tcp,192.168.4.5,80", "udp,2001:db8:3::1,53", "udp,fe80::1,53",
	}
	for _, value := range invalid {
		c.add(value)
	}
	lan := relayLAN()
	active, skipped := c.resolve(lan)
	if len(active) != 0 || skipped != len(invalid) {
		t.Fatalf("active=%v ignored=%d", active, skipped)
	}
	c.add("udp,192.168.3.23,65535")
	active, skipped = c.resolve(lan)
	if len(active) != 1 || skipped != len(invalid) {
		t.Fatalf("valid rule lost: %v ignored=%d", active, skipped)
	}
	lan.IPv4 = []Address{{"192.168.4.1", 24}}
	active, _ = c.resolve(lan)
	if len(active) != 1 || active[0].addr.String() != "192.168.4.5:80" {
		t.Fatalf("stale rules after LAN change: %v", active)
	}
	lan.Up = false
	if active, _ = c.resolve(lan); len(active) != 0 {
		t.Fatal("inactive network must not match")
	}
}

func TestRelayBoundsAndGateway(t *testing.T) {
	lan := relayLAN()
	lan.IPv4 = append(lan.IPv4, Address{"192.168.3.9", 29})
	var c relayConfig
	for i := 1; i <= maxRelays+1; i++ {
		c.add(fmt.Sprintf("tcp,192.168.3.10,%d", i))
	}
	active, skipped := c.resolve(lan)
	if len(active) != maxRelays || skipped != 1 || active[0].gateway.String() != "192.168.3.9" {
		t.Fatalf("active=%v ignored=%d", active, skipped)
	}
}
