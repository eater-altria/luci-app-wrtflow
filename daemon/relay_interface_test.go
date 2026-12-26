package main

import (
	"strings"
	"testing"
)

func TestRelayInterfaceScope(t *testing.T) {
	home := relayLAN()
	guest := Network{Up: true, L3: "br-guest", IPv4: []Address{{"192.168.3.254", 24}}, IPv6: []Address{{"2001:db8:4::1", 64}}}
	var c relayConfig
	c.add("tcp,192.168.3.5,8443")
	c.add("udp,2001:db8:4::20,53")
	v4, _ := c.resolve(home)
	guestMatches, _ := c.resolve(guest)
	if len(v4) != 1 || len(guestMatches) != 2 {
		t.Fatal("invalid fixture")
	}
	matches := append(v4, guestMatches[1])
	for _, lans := range [][]Network{{home, guest}, {guest, home}} {
		spec, err := edgeRules(lans, []string{"192.168.3.99/32"}, matches)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(spec, "wrtflow-relay") != 4 {
			t.Fatal(spec)
		}
		for _, rule := range []string{
			`iifname "br-lan" ip daddr 192.168.3.1 ip saddr 192.168.3.5 tcp sport 8443 update @up4`,
			`oifname "br-lan" ip saddr 192.168.3.1 ip daddr 192.168.3.5 tcp dport 8443 update @down4`,
			`iifname "br-guest" ip6 daddr 2001:db8:4::1 ip6 saddr 2001:db8:4::20 udp sport 53 update @up6`,
			`oifname "br-guest" ip6 saddr 2001:db8:4::1 ip6 daddr 2001:db8:4::20 udp dport 53 update @down6`,
		} {
			if strings.Count(spec, rule) != 1 {
				t.Errorf("missing scoped rule %s", rule)
			}
		}
		if pos := strings.Index(spec, "ip saddr 192.168.3.99/32 return"); pos < 0 || pos > strings.Index(spec, "wrtflow-relay") {
			t.Fatal("relay bypassed exclusion")
		}
	}
}

func TestRelayInterfaceOwnership(t *testing.T) {
	home := relayLAN()
	var c relayConfig
	c.add("tcp,192.168.3.5,8443")
	matches, _ := c.resolve(home)
	other := home
	other.L3 = "br-other"
	spec, err := edgeRules([]Network{home, other}, nil, matches)
	if err != nil || strings.Count(spec, "wrtflow-relay") != 2 ||
		!strings.Contains(spec, `iifname "br-lan" ip daddr 192.168.3.1 ip saddr 192.168.3.5`) ||
		!strings.Contains(spec, `oifname "br-lan" ip saddr 192.168.3.1 ip daddr 192.168.3.5`) {
		t.Error("did not preserve sampler's first matching LAN")
	}
	other.IPv4 = []Address{{"192.168.3.254", 24}}
	home.IPv4 = []Address{{"192.168.3.1", 32}}
	spec, err = edgeRules([]Network{home, other}, nil, matches)
	if err != nil || strings.Contains(spec, "wrtflow-relay") {
		t.Error("stale gateway/backend pair emitted a relay rule")
	}
}
