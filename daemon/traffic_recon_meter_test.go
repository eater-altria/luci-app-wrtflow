package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"strconv"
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
	prev := testCarrierSample()
	prev.data["pwdown"], prev.data["pwup"] = 1000, 1000
	prev.packets["pwdown"], prev.packets["pwup"] = 5, 5
	for _, mode := range []string{"valid", "missing", "packet_reset", "byte_reset", "timeout", "missing_short", "bad_short"} {
		t.Run(mode, func(t *testing.T) {
			cur := testCarrierSample()
			cur.data["pwdown"], cur.data["pwup"] = 2116, 1376
			cur.packets["pwdown"], cur.packets["pwup"] = 7, 7
			elapsed := 5 * time.Second
			switch mode {
			case "missing":
				delete(cur.packets, "pwdown")
			case "packet_reset":
				cur.packets["pwdown"] = 1
			case "byte_reset":
				cur.data["pwup"] = 2
			case "timeout":
				elapsed = time.Minute
			case "missing_short":
				delete(cur.data, "psd25")
			case "bad_short":
				cur.data["psu37"] = 100
				cur.packets["psu37"] = 1
			}
			down, dok := cur.payload(prev, true, elapsed)
			up, uok := cur.payload(prev, false, elapsed)
			if (dok && uok) != (mode == "valid") || dok && uok && (down != 1100 || up != 332) {
				t.Fatal(mode, down, up)
			}
		})
	}
}

func testCarrierSample() edgePacketSample {
	a := edgePacketSample{map[string]uint64{"pwdown": 0, "pwup": 0, "pfc": 0, "pmismatch": 0}, map[string]uint64{"pwdown": 0, "pwup": 0, "pfc": 0, "pmismatch": 0}}
	for _, dir := range []string{"d", "u"} {
		for n := 20; n < 46; n++ {
			k := fmt.Sprintf("lp%s%d", dir, n)
			a.data[k], a.packets[k] = 0, 0
		}
		for n := 20; n < 46; n++ {
			k := fmt.Sprintf("ps%s%d", dir, n)
			a.data[k], a.packets[k] = 0, 0
		}
	}
	return a
}

func TestReconciliationEthernetPadding(t *testing.T) {
	for _, pad := range []bool{true, false} {
		prev, cur := testCarrierSample(), testCarrierSample()
		// RA: empty UDP gives 28 IP bytes, but the ingress frame may show
		// all 46 payload bytes if the driver kept the 10 bytes of padding.
		rx, tx := uint64(36), uint64(50)
		if pad {
			rx, tx = 46, 60
		}
		cur.data["pwdown"], cur.data["psd28"] = rx, rx
		cur.data["pwup"], cur.data["psu28"] = tx, tx
		for _, k := range []string{"pwdown", "psd28", "pwup", "psu28"} {
			cur.packets[k] = 1
		}
		for _, dir := range []bool{true, false} {
			if ip, ok := cur.payload(prev, dir, time.Second); !ok || ip != 28 {
				t.Fatal(pad, dir, ip, ok)
			}
		}
		cur.data["pwdown"] += 548
		cur.packets["pwdown"]++
		if ip, ok := cur.payload(prev, true, time.Second); !ok || ip != 568 {
			t.Fatal(ip, ok)
		}
	}
}

func TestReconciliationClientCounters(t *testing.T) {
	for _, mode := range []string{"valid", "missing_lan", "lan_reset", "short_lan", "missing_prev", "missing_bytes", "packet_reset_idle", "missing_packet_idle", "lost_scope", "redial", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			var m Meter
			m.ip.rules, m.ip.epoch = "measure", "one"
			n := relayLAN()
			spec, err := rulesFor(n)
			if err != nil {
				t.Fatal(err)
			}
			writes := 0
			round := 0
			m.edge.run = func(input, bin string, args ...string) ([]byte, error) {
				if input != "" {
					if strings.Contains(input, "measure") {
						t.Fatal("diagnostic rules leaked into the original edge table")
					}
					writes++
					return nil, nil
				}
				data := `"bytes":1108,"packets":2`
				extra := ""
				if mode == "missing_prev" {
					data = `"bytes":1108`
				}
				if round > 0 {
					data = `"bytes":1662,"packets":3`
					extra = `"elem":[{"elem":{"val":{"concat":["02:00:00:00:00:01","2001:db8::2"]},"counter":{"bytes":574,"packets":1}}}],`
					switch mode {
					case "missing_lan":
						data = `"bytes":1662`
					case "missing_bytes":
						data = `"packets":3`
					case "lan_reset":
						data = `"bytes":1662,"packets":1`
					case "short_lan":
						data = `"bytes":1662,"packets":30`
					case "packet_reset_idle":
						data = `"bytes":1108,"packets":1`
					case "missing_packet_idle":
						data = `"bytes":1108`
					}
				}
				rules := strings.Repeat(`,{"rule":{}}`, strings.Count(spec, " return\n")+strings.Count(spec, "jump "))
				return []byte(fmt.Sprintf(`{"nftables":[{"table":{"family":"netdev","name":"wrtflow","comment":"wrtflow-v1","handle":3}},{"chain":{"name":"from_lan"}},{"chain":{"name":"to_lan"}},{"chain":{"name":"rx0","dev":"br-lan"}},{"chain":{"name":"tx0","dev":"br-lan"}},{"set":{"name":"up4","elem":[{"elem":{"val":{"concat":["02:00:00:00:00:01","10.0.0.2"]},"counter":{"bytes":%d,"packets":%d}}}]}},{"set":{"name":"down4","elem":[{"elem":{"val":{"concat":["02:00:00:00:00:01","10.0.0.2"]},"counter":{%s}}}]}},{"set":{"name":"up6","elem":[{"elem":{"val":{"concat":["02:00:00:00:00:01","2001:db8::2"]},"counter":{"bytes":%d,"packets":%d}}}]}},{"set":{%s"name":"down6"}}%s]}`, round*156, round, data, round*176, round, extra, rules)), nil
			}
			if _, _, st := m.sample([]Network{n}, "1", nil, nil); st != "starting" {
				t.Fatal(st)
			}
			round++
			if mode == "lost_scope" {
				m.ip.rules = ""
			}
			if mode == "redial" {
				m.ip.epoch = "two"
			}
			if mode == "timeout" {
				m.edgeAt = time.Now().Add(-time.Minute)
			}
			raw, _, st := m.sample([]Network{n}, "1", nil, nil)
			if mode == "missing_bytes" || mode == "timeout" {
				if st == "" || m.ip.edgeValid || raw != nil {
					t.Fatal("invented observation", st, raw)
				}
				return
			}
			if writes != 1 || st != "" {
				t.Fatal("raw meter interrupted", writes, st)
			}
			valid := mode == "valid" || mode == "redial"
			if m.ip.edgeValid != valid || valid && m.ip.clients != (Bytes{1100, 332}) {
				t.Fatal(m.ip)
			}
			if !strings.Contains(mode, "idle") && (raw[Pair{"02:00:00:00:00:01", "10.0.0.2"}].Down != 554 || raw[Pair{"02:00:00:00:00:01", "2001:db8::2"}].Down != 574) {
				t.Fatal("raw counters changed", raw)
			}
			if mode == "lost_scope" {
				m.ip.rules = "measure"
				if _, _, st := m.sample([]Network{n}, "1", nil, nil); st != "" || writes != 1 || m.ip.edgeValid {
					t.Fatal("reacquired scope", st, writes)
				}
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
	m.ip.rules = "counter pwdown { packets 0 bytes 0 }\n"
	m.carrier.run = func(input, bin string, args ...string) ([]byte, error) { return nil, errors.New("unavailable") }
	m.localLeg.run = func(input, bin string, args ...string) ([]byte, error) {
		if input != "" {
			if !strings.Contains(input, "client_output") || !strings.Contains(input, "create table inet wrtflow_ip") {
				t.Fatal(input)
			}
			attempts++
		}
		return nil, errors.New("unsupported")
	}
	for i := 0; i < 3; i++ {
		count += 25
		o := sample()
		m.observeReconciliation(context.Background(), &o)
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

func TestReconciliationPreEncapsulationPadding(t *testing.T) {
	for _, down := range []bool{true, false} {
		name, prefix, header := "pwup", "psu", uint64(22)
		if down {
			name, prefix, header = "pwdown", "psd", 8
		}
		for size := 20; size < 46; size++ {
			for ipPad := size; ipPad <= 46; ipPad++ {
				prev, cur := testCarrierSample(), testCarrierSample()
				short := prefix + strconv.Itoa(size)
				cur.data[name], cur.data[short] = uint64(ipPad)+header, uint64(ipPad)+header
				cur.packets[name], cur.packets[short] = 1, 1
				got, ok := cur.payload(prev, down, time.Second)
				if !ok || got != uint64(size) {
					t.Fatalf("down=%t, IP=%d, wire=%d, got %d ok=%t", down, size, cur.data[name], got, ok)
				}
			}
		}
	}
}

func TestReconciliationObservedShortFrame(t *testing.T) {
	prev, cur := testCarrierSample(), testCarrierSample()
	for _, k := range []string{"pwdown", "psd34"} {
		cur.data[k] = 108
		cur.packets[k] = 2
	}
	if got, ok := cur.payload(prev, true, 5*time.Second); !ok || got != 68 {
		t.Fatalf("two declared 34-byte packets, 108 B at ingress: %d %t", got, ok)
	}
	for _, k := range []string{"pwdown", "psd34"} {
		cur.data[k]++
	}
	if _, ok := cur.payload(prev, true, 5*time.Second); ok {
		t.Fatal("accepted excessive padding")
	}
}

func TestReconciliationObservedPaddedUplink(t *testing.T) {
	prev, cur := testCarrierSample(), testCarrierSample()
	for _, k := range []string{"pwup", "psu40"} {
		cur.data[k] = 12 * 68
		cur.packets[k] = 12
	}
	if got, ok := cur.payload(prev, false, 5*time.Second); !ok || got != 12*40 {
		t.Fatalf("padded upload: %d %v", got, ok)
	}
	cur.data["pwup"]++
	cur.data["psu40"]++
	if _, ok := cur.payload(prev, false, 5*time.Second); ok {
		t.Fatal("accepted excess egress padding")
	}
}
