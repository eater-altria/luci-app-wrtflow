package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestB02RevisionZero(t *testing.T) {
	r := newRuntime(nil, nil)
	m := r.modules["traffic"]
	initial := []byte(`{"autoServices":true}`)
	v, err := m.Validate(initial)
	if err != nil {
		t.Fatal(err)
	}
	m.Apply(r, v)
	if _, err = m.Validate(initial); err != nil {
		t.Fatal("unchanged legacy", err)
	}
	if _, err = m.Validate([]byte(`{"lanTotal":true}`)); err == nil || err.Error() != "config_conflict" {
		t.Fatal("versionless overwrite", err)
	}
	if _, err = m.Validate([]byte(`{"revision":1,"lanTotal":true}`)); err != nil {
		t.Fatal(err)
	}
}
func TestB02PartialWAN(t *testing.T) {
	s := Sampler{networks: map[string]Network{"w1": {L3: "ppp0", Up: true}, "lan": relayLAN()}, lanName: "lan"}
	for i := uint64(0); i < 2; i++ {
		o := Observation{Entities: map[string]Entity{}}
		ls, ws := s.selectNetworks(&o, trafficConfig{WANs: []string{"w1", "missing"}})
		s.interfaces(&o, ls, ws, map[string]Link{"ppp0": {Up: true, Index: "2", Role: "wan", RX: i * 100}, "br-lan": {Up: true, Index: "3", Role: "lan"}})
		for _, v := range o.Values {
			if v.Key == "wan" {
				t.Errorf("partial reported valid: %v %+v", v, o.Telemetry.Issues)
			}
		}
	}
}
func TestB02EdgeScope(t *testing.T) {
	c := &trafficConfig{WANs: []string{"wan"}, LANs: []string{"lan", "guest"}, Exclude: []string{"br-guest"}, CIDRs: []string{"192.168.3.5/32"}}
	s := Sampler{config: c, settings: &trafficSettings{}, nextNetwork: time.Now().Add(time.Hour), networks: map[string]Network{"wan": {Up: true, L3: "eth0", IPv4: []Address{{"203.0.113.1", 24}}, IPv6: []Address{{"2001:db8:111::1", 64}}}, "lan": relayLAN(), "guest": {Up: true, L3: "br-guest", IPv4: []Address{{"10.0.1.1", 24}}}}}
	s.settings.current.Store(c)
	s.relays.add("tcp,192.168.3.5,8443")
	s.readDevices = func([]Network, []Network) (map[string]Link, error) {
		return map[string]Link{"br-lan": {Up: true, Index: "2", Role: "lan"}, "br-guest": {Up: true, Index: "3", Role: "lan"}}, nil
	}
	var spec string
	s.meter.edge.run = func(input, bin string, args ...string) ([]byte, error) {
		if input != "" {
			spec = input
			return nil, nil
		}
		if spec == "" {
			return nil, errors.New("initial")
		}
		rules := strings.Repeat(`,{"rule":{}}`, strings.Count(spec, " return\n")+strings.Count(spec, " return comment ")+strings.Count(spec, "jump "))
		return []byte(fmt.Sprintf(`{"nftables":[{"table":{"name":"wrtflow","family":"netdev","handle":3,"comment":"wrtflow-v1"}},{"chain":{"name":"from_lan"}},{"chain":{"name":"to_lan"}},{"chain":{"name":"rx0","dev":"br-lan"}},{"chain":{"name":"tx0","dev":"br-lan"}},{"set":{"name":"up4"}},{"set":{"name":"down4"}},{"set":{"name":"up6"}},{"set":{"name":"down6"}}%s]}`, rules)), nil
	}
	s.meter.inet.run = func(string, string, ...string) ([]byte, error) { t.Fatal("unexpected inet"); return nil, nil }
	for i := int64(0); i < 2; i++ {
		o, err := s.observe(t0 + i*5)
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if !o.Clients {
				t.Fatal(o.DeviceError)
			}
			if !strings.Contains(spec, "ip daddr 10.0.1.0/24 return") || !strings.Contains(spec, "ip saddr 10.0.1.0/24 return") {
				t.Error("guest peer not excluded")
			}
			for _, rule := range []string{"ip daddr 203.0.113.1/32 return", "ip saddr 203.0.113.1/32 return", "ip6 daddr 2001:db8:111::1/128 return", "ip6 saddr 2001:db8:111::1/128 return"} {
				if !strings.Contains(spec, rule) {
					t.Error("hairpin peer", rule)
				}
			}
			if strings.Contains(spec, "203.0.113.0/24") || strings.Contains(spec, "2001:db8:111::/64") || strings.Contains(spec, "device \"br-guest\"") {
				t.Error("scope", spec)
			}
			if len(o.Relays) > 0 || o.IgnoredRelays != 1 || strings.Contains(spec, "wrtflow-relay") {
				t.Error("excluded relay advertised", o.Relays, o.IgnoredRelays)
			}
		}
	}
}
func TestB02Reconcile(t *testing.T) {
	h := newHistory(7)
	r := newRuntime(func() *History { return h }, nil)
	for i := int64(0); i < 3; i++ {
		o := Observation{Frame: Frame{Start: t0 + 5*i, End: t0 + 5*i + 5, Clients: i != 1, Values: []Value{{"wan", Bytes{101, 49}}}}, Entities: map[string]Entity{}}
		if i != 2 {
			o.dimension("router", "R", "router", "", Bytes{11, 8})
		}
		if o.Clients {
			o.dimension(hostA, "A", "device", "", Bytes{105, 11})
		}
		if !h.record(o) {
			t.Fatal(i)
		}
	}
	var out struct {
		Difference trafficBucket
		Meters     map[string]trafficMeter
	}
	if err := r.Read(context.Background(), "traffic.diagnostics", map[string]int64{"from": t0, "to": t0 + 15}, &out); err != nil {
		t.Fatal(err)
	}
	if out.Difference.Down != -15 || out.Difference.Up != 30 || out.Difference.Seconds != 5 || out.Meters["devices"].Seconds != 10 || out.Meters["router"].Seconds != 10 {
		t.Fatal(out)
	}
}
func TestB02Direction(t *testing.T) {
	for role, want := range map[string]Bytes{"wan": {101, 20}, "lan": {20, 101}} {
		for _, bits := range []int{0, 32, 64} {
			old := Link{Up: true, Role: role, Index: "1"}
			cur := old
			cur.RX = 101
			cur.TX = 20
			got, ok := measuredLink(old, cur, counterLimit{bits, 100}, 5*time.Second)
			if !ok || got != want {
				t.Error(role, bits, got)
			}
		}
	}
}
func TestB02Auto(t *testing.T) {
	var vals []string
	for i := 0; i < 65; i++ {
		ip := "192.168.3.5"
		if i == 64 {
			ip = "192.168.3.6"
		}
		vals = append(vals, fmt.Sprintf(`"r%03d":{"dest_ip":"%s","src_dport":"443","proto":"tcp"}`, i, ip))
	}
	auto, skipped, e := discoverServices([]byte(`{"values":{` + strings.Join(vals, ",") + `}}`))
	if e != nil {
		t.Fatal(e)
	}
	got, _ := selectedServices(trafficConfig{Auto: true}, auto, []Network{relayLAN()})
	if len(got) != 2 {
		t.Error(got, skipped)
	}
}
func TestB02LANFamily(t *testing.T) {
	l := relayLAN()
	for i := 0; i < 65; i++ {
		l.IPv6 = append(l.IPv6, Address{fmt.Sprintf("2001:db8:%x::1", i+100), 64})
	}
	spec, targets := inetRules(nil, []string{l.L3, "br-guest"}, nil, []Network{l, {Up: true, L3: "br-guest", IPv6: []Address{{"2001:db8:ffff::1", 64}}}}, nil)
	if len(targets) > 0 && !strings.Contains(spec, "ip6 saddr") {
		t.Error("LAN claims aggregate with IPv4 only", targets)
	}
}
func TestB02ConfigIgnored(t *testing.T) {
	v, err := validateTraffic([]byte(`{"localCIDRs":{"guest":["10.12.0.0/16"]}}`))
	if err != nil {
		return
	}
	s := Sampler{lanName: "lan", networks: map[string]Network{"lan": relayLAN(), "guest": {Up: true, L3: "br-guest"}}}
	l, _ := s.selectNetworks(&Observation{}, v.(trafficConfig))
	spec, _ := edgeRules(l, nil, nil)
	if !strings.Contains(spec, "10.12.0.0/16") {
		t.Error("accepted but ignored")
	}
}

func TestTrafficKnownOfflineWAN(t *testing.T) {
	s := Sampler{networks: map[string]Network{"main": {L3: "ppp0", Up: true}, "backup": {Up: false}, "lan": relayLAN()}, lanName: "lan"}
	cfg := trafficConfig{WANs: []string{"main", "backup"}}
	for i, wantWAN := range []bool{false, true, false, false, false, true} {
		if i == 2 {
			delete(s.networks, "backup")
		}
		if i == 4 {
			s.networks["backup"] = Network{Up: false}
		}
		o := Observation{Entities: map[string]Entity{}}
		ls, ws := s.selectNetworks(&o, cfg)
		s.interfaces(&o, ls, ws, map[string]Link{"ppp0": {Up: true, Index: "2", Role: "wan", RX: uint64(i * 100)}, "br-lan": {Up: true, Index: "3", Role: "lan"}})
		gotWAN, raw := false, false
		for _, v := range o.Values {
			if v.Key == "wan" {
				gotWAN = true
			}
			if v.Key == "i:ppp0" && v.Down == 100 {
				raw = true
			}
		}
		if gotWAN != wantWAN || raw != (i > 0) {
			t.Fatal(i, o)
		}
	}
}

func TestTrafficDefaultLANRestart(t *testing.T) {
	r := newRuntime(func() *History { return newHistory(1) }, nil)
	m := r.modules["traffic"]
	legacy := []byte(`{"localCIDRs":{"home":["10.12.0.0/16"]}}`)
	v, err := m.Validate(legacy)
	if err != nil {
		t.Fatal(err)
	}
	m.Apply(r, v)
	s := Sampler{lanName: "home"}
	s.bindTraffic(r)
	if _, err = m.Validate(legacy); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Validate([]byte(`{"revision":1,"localCIDRs":{"guest":["10.12.0.0/16"]}}`)); err == nil {
		t.Fatal("ignored local CIDR")
	}
	if _, err = m.Validate([]byte(`{"revision":1,"localCIDRs":{"home":["10.12.0.0/16"]}}`)); err != nil {
		t.Fatal(err)
	}
	var result struct{ DefaultLAN string }
	if err = r.Read(context.Background(), "traffic.diagnostics", map[string]int64{"from": t0, "to": t0 + 5}, &result); err != nil || result.DefaultLAN != "home" {
		t.Fatal(err, result)
	}
}

func TestTrafficPeerScopeAndHairpin(t *testing.T) {
	s := Sampler{lanName: "guest", wanName: "uplink", networks: map[string]Network{
		"guest":  {L3: "br-guest", IPv4: []Address{{"10.0.1.1", 24}}},
		"uplink": {Up: true, IPv4: []Address{{"203.0.113.1", 24}, {"203.0.113.2", 24}}, IPv6: []Address{{"2001:db8:1::11", 64}}},
	}}
	peers := s.edgePeers(trafficConfig{Exclude: []string{"br-guest"}, Local: map[string][]string{"guest": {"10.5.0.0/24"}}})
	edge, err := edgeRules([]Network{relayLAN()}, nil, nil, peers...)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"10.0.1.0/24", "10.5.0.0/24", "203.0.113.1/32", "203.0.113.2/32", "2001:db8:1::11/128"} {
		family, suffix := "ip", "4"
		if strings.Contains(target, ":") {
			family, suffix = "ip6", "6"
		}
		for dir, key := range map[string]string{"up": "daddr", "down": "saddr"} {
			pos := strings.Index(edge, family+" "+key+" "+target+" return")
			if pos < 0 || pos >= strings.Index(edge, "update @"+dir+suffix) {
				t.Fatal(target, dir, edge)
			}
		}
	}
	service := serviceSpec{"web", "192.168.3.5", "tcp", 80, 8080}
	rules, targets := inetRules([]string{"eth0"}, []string{"br-lan"}, []serviceSpec{service}, nil, nil)
	if len(targets) != 3 || targets[2].key != "hairpin:"+service.key() || strings.Contains(rules, "203.0.113.1") || strings.Count(rules, "ct original proto-dst 8080") != 4 {
		t.Fatal(rules, targets)
	}
}
