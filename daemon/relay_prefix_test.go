package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRelayPrefixSelection(t *testing.T) {
	for _, tc := range []struct {
		name                               string
		reverse, sameGateway, tie, exclude bool
	}{
		{name: "wide-first"},
		{name: "narrow-first", reverse: true},
		{name: "shared-gateway", sameGateway: true},
		{name: "tie", tie: true},
		{name: "tie-reverse", tie: true, reverse: true},
		{name: "narrow-gateway-excluded", exclude: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wide := relayLAN()
			narrow := Network{Up: true, L3: "br-small", IPv4: []Address{{"192.168.3.9", 29}}, IPv6: []Address{{"2001:db8:3::9", 125}}}
			if tc.sameGateway {
				wide.IPv4[0].Address = narrow.IPv4[0].Address
				wide.IPv6[0].Address = narrow.IPv6[0].Address
			}
			if tc.tie {
				narrow.IPv4[0].Mask = 24
				narrow.IPv6[0].Mask = 64
			}
			c := &trafficConfig{WANs: []string{"wan"}, LANs: []string{"wide", "small"}}
			if tc.reverse {
				c.LANs = []string{"small", "wide"}
			}
			if tc.exclude {
				c.CIDRs = []string{"192.168.3.9/32", "2001:db8:3::9/128"}
			}
			s := Sampler{config: c, settings: &trafficSettings{}, nextNetwork: time.Now().Add(time.Hour), networks: map[string]Network{"wide": wide, "small": narrow}}
			s.settings.current.Store(c)
			s.relays.add("tcp,192.168.3.10,8443")
			s.relays.add("udp,2001:db8:3::a,53")
			s.readDevices = func([]Network, []Network) (map[string]Link, error) {
				return map[string]Link{"br-lan": {Up: true, Index: "2", Role: "lan"}, "br-small": {Up: true, Index: "3", Role: "lan"}}, nil
			}
			var spec string
			s.meter.inet.run = func(string, string, ...string) ([]byte, error) { t.Fatal("unexpected inet"); return nil, nil }
			s.meter.edge.run = func(input, bin string, args ...string) ([]byte, error) {
				if input != "" {
					spec = input
					return nil, nil
				}
				if spec == "" {
					return nil, errors.New("initial")
				}
				doc := `{"nftables":[{"table":{"name":"wrtflow","family":"netdev","handle":3,"comment":"wrtflow-v1"}},{"chain":{"name":"from_lan"}},{"chain":{"name":"to_lan"}}`
				for i, name := range c.LANs {
					for _, dir := range []string{"rx", "tx"} {
						doc += fmt.Sprintf(`,{"chain":{"name":"%s%d","dev":%q}}`, dir, i, s.networks[name].L3)
					}
				}
				for _, set := range []string{"up4", "down4", "up6", "down6"} {
					doc += fmt.Sprintf(`,{"set":{"name":%q}}`, set)
				}
				doc += strings.Repeat(`,{"rule":{}}`, strings.Count(spec, " return\n")+strings.Count(spec, " return comment ")+strings.Count(spec, "jump "))
				return []byte(doc + "]}"), nil
			}
			if _, err := s.observe(t0); err != nil {
				t.Fatal(err)
			}
			o, err := s.observe(t0 + 5)
			if err != nil || !o.Clients {
				t.Fatal(err, o.DeviceError)
			}
			var rules []string
			for _, line := range strings.Split(spec, "\n") {
				if strings.Contains(line, "wrtflow-relay") {
					rules = append(rules, line)
				}
			}
			if tc.exclude {
				if len(rules) != 0 || o.IgnoredRelays != 2 || len(o.Relays) != 0 {
					t.Fatal("excluded gateway fell back to wider prefix", rules)
				}
				return
			}
			if len(rules) != 4 || len(o.Relays) != 2 || o.IgnoredRelays != 0 {
				t.Fatal(rules, o.Relays, o.IgnoredRelays)
			}
			want := narrow
			if tc.tie && !tc.reverse {
				want = wide
			}
			for _, rule := range rules {
				gw := want.IPv4[0].Address
				if strings.Contains(rule, "ip6 ") {
					gw = want.IPv6[0].Address
				}
				dir := "iifname"
				if strings.Contains(rule, "@down") {
					dir = "oifname"
				}
				if !strings.Contains(rule, fmt.Sprintf("%s %q ", dir, want.L3)) || !strings.Contains(rule, " "+gw+" ") {
					t.Errorf("want %s %s, got %s", want.L3, gw, rule)
				}
			}
		})
	}
}
