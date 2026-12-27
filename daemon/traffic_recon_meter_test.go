package main

import (
	"errors"
	"fmt"
	"math"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestReconciliationPacketEvidence(t *testing.T) {
	for _, tc := range []struct {
		raw, packets, header, ip uint64
		valid                    bool
	}{
		{548, 1, 8, 540, true}, {178, 1, 22, 156, true}, {1108, 2, 14, 1080, true},
		{0, 0, 8, 0, true}, {26, 1, 8, 0, false}, {540, 0, 8, 0, false}, {0, 1, 8, 0, false}, {100, math.MaxUint64, 14, 0, false},
	} {
		if ip, ok := ipSize(tc.raw, tc.packets, tc.header); ok != tc.valid || ip != tc.ip {
			t.Fatal(tc, ip, ok)
		}
	}
	a := Pair{"02:00:00:00:00:01", "10.0.0.2"}
	b := Pair{a.MAC, "2001:db8::2"}
	prev := edgePacketSample{map[string]uint64{"pwdown": 1000, "pwup": 1000}, map[string]uint64{"pwdown": 5, "pwup": 5}, map[Pair]uint64{a: 2}}
	previous := map[Pair]Bytes{a: {1108, 312}}
	delta := map[Pair]Bytes{a: {554, 156}, b: {574, 176}}
	for _, mode := range []string{"valid", "missing", "packet_reset", "byte_reset", "missing_lan", "lan_reset", "short_lan", "missing_prev", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			cur := edgePacketSample{map[string]uint64{"pwdown": 2116, "pwup": 1376}, map[string]uint64{"pwdown": 7, "pwup": 7}, map[Pair]uint64{a: 3, b: 1}}
			prior := prev
			elapsed := 5 * time.Second
			switch mode {
			case "missing":
				delete(cur.packets, "pwdown")
			case "packet_reset":
				cur.packets["pwdown"] = 1
			case "byte_reset":
				cur.data["pwup"] = 2
			case "missing_lan":
				delete(cur.downloads, b)
			case "lan_reset":
				cur.downloads[a] = 1
			case "short_lan":
				cur.downloads[a] = 30
			case "missing_prev":
				prior.downloads = nil
			case "timeout":
				elapsed = time.Minute
			}
			var m reconcileMeter
			m.measure(cur, prior, previous, delta, elapsed)
			if m.edgeValid != (mode == "valid") || m.edgeValid && (m.reference != (Bytes{1100, 332}) || m.clients != m.reference) {
				t.Fatal(m)
			}
			if delta[a].Down != 554 || delta[b].Down != 574 {
				t.Fatal("raw counters changed")
			}
		})
	}
}

func TestReconciliationLocalScope(t *testing.T) {
	lan := relayLAN()
	guest := Network{L3: "br-guest", Up: true, IPv4: []Address{{"10.13.0.1", 24}}}
	var relays relayConfig
	relays.add("tcp,192.168.3.5,8443")
	relays.add("udp,2001:db8:3::20,443")
	matches, _ := relays.resolve(lan)
	peers := []netip.Prefix{netip.MustParsePrefix("203.0.113.4/32"), netip.MustParsePrefix("2001:db8:99::1/128")}
	rules, n := localLegRules([]Network{lan, guest}, []string{"198.51.100.0/24", "2001:db8:4::/64"}, matches, peers)
	if n < 20 {
		t.Fatal(n)
	}
	for _, key := range []string{
		`iifname "br-guest" ip saddr 10.13.0.0/24 ct direction original goto leg_ip_input`,
		`oifname "br-lan" ip6 daddr 2001:db8:3::/64 ct direction reply goto leg_ip6_output`,
		`iifname "br-lan" ip daddr 192.168.3.1 ip saddr 192.168.3.5 tcp sport 8443 counter name lcup return`,
		`oifname "br-lan" ip6 saddr 2001:db8:3::1 ip6 daddr 2001:db8:3::20 udp dport 443 counter name lcdown return`,
		"ip daddr 198.51.100.0/24 return", "ip6 saddr 2001:db8:4::/64 return",
	} {
		if !strings.Contains(rules, key) {
			t.Fatal("missing rule", key, rules)
		}
	}
	for _, peer := range []string{"ip daddr 203.0.113.4/32", "ip6 daddr 2001:db8:99::1/128", "ip daddr 10.13.0.0/24", "ip daddr 192.168.3.0/24", "ip daddr 198.51.100.0/24", "ip6 daddr 2001:db8:4::/64"} {
		if strings.Count(rules, "ct original "+peer+" return") != 2 {
			t.Fatal(peer, rules)
		}
	}
	for _, banned := range []string{"drop", "mark set", "dnat ", " redirect ", "queue ", "fw4"} {
		if strings.Contains(rules, banned) {
			t.Fatal(banned)
		}
	}
	rules, _ = localLegRules([]Network{lan}, []string{"192.168.3.5/32"}, matches, nil)
	if strings.Contains(rules, "8443") {
		t.Fatal(rules)
	}
	lan.L3 = "bad name"
	if rules, _ = localLegRules([]Network{lan}, nil, nil, nil); rules != "" {
		t.Fatal(rules)
	}
}

func TestReconciliationOptionalFailure(t *testing.T) {
	var m Meter
	count, writes, attempts := 100, 0, 0
	m.inet.run = func(input, bin string, args ...string) ([]byte, error) {
		if input != "" {
			if strings.Contains(input, "client_output") {
				attempts++
				return nil, errors.New("unsupported")
			}
			writes++
			return nil, nil
		}
		return []byte(fmt.Sprintf(`{"nftables":[{"table":{"family":"inet","name":"wrtflow","comment":"wrtflow-v1","handle":7}},{"counter":{"name":"d0","bytes":%d}},{"counter":{"name":"u0","bytes":0}},{"rule":{}},{"rule":{}}]}`, count)), nil
	}
	sample := func() Observation {
		o := Observation{Entities: map[string]Entity{}}
		m.forward(&o, []string{"wan"}, nil, "1", nil, nil, nil)
		return o
	}
	if len(sample().Values) != 0 || writes != 1 {
		t.Fatal("missing warmup")
	}
	m.ip.localRules, m.ip.localCount = localLegRules([]Network{relayLAN()}, nil, nil, nil)
	for i := 0; i < 3; i++ {
		count += 25
		o := sample()
		if len(o.Values) != 1 || o.Values[0] != (Value{"router", Bytes{25, 0}}) || attempts != 1 || writes != 1 {
			t.Fatal("fallback must keep baseline and back off", i, o.Values, attempts, writes)
		}
	}
}

func TestReconciliationLocalReset(t *testing.T) {
	m := reconcileMeter{edgeValid: true, reference: Bytes{816, 312}, clients: Bytes{816, 312}}
	prev := map[string]uint64{"lcdown": 1000, "lcup": 15}
	for _, mode := range []string{"covered", "reset", "missing", "raw_gap", "router_gap", "client_gap"} {
		cur := map[string]uint64{"lcdown": 1540, "lcup": 171}
		o := Observation{Entities: map[string]Entity{}, Frame: Frame{Clients: true, Values: []Value{{"router", Bytes{540, 156}}, {"wan", Bytes{816, 312}}}}}
		switch mode {
		case "reset":
			cur["lcup"] = 0
		case "missing":
			delete(cur, "lcdown")
		case "raw_gap":
			o.Values = o.Values[:1]
		case "router_gap":
			o.Values = o.Values[1:]
		case "client_gap":
			o.Clients = false
		}
		m.record(&o, prev, cur, 5*time.Second)
		if mode == "covered" {
			if len(o.Entities) != 3 || len(o.Values) != 5 || o.Values[4] != (Value{localLegKey, Bytes{540, 156}}) {
				t.Fatal(o)
			}
		} else if len(o.Entities) != 0 {
			t.Fatal(mode, o)
		}
	}
}
