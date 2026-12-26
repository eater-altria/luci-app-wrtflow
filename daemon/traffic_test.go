package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"strings"
	"testing"
)

func TestTrafficConfig(t *testing.T) {
	r := newRuntime(nil, nil)
	mod := r.modules["traffic"]
	for _, bad := range []string{`{"wan":"wan"}`, `{"wans":["wan"],"lans":["wan"]}`, `{"excludeInterfaces":["x;drop"]}`, `{"localCIDRs":{"guest":["0.0.0.0/0"]}}`, `{"excludeCIDRs":["10.0.0.2/8"]}`, `{"services":[{"name":"x","ip":"127.0.0.1","port":80,"proto":"tcp","external":80}]}`, `{"services":[{"name":"x","ip":"10.0.0.2","port":80,"proto":"tcp;drop","external":80}]}`} {
		if _, err := mod.Validate([]byte(bad)); err == nil {
			t.Fatal(bad)
		}
	}
	cfg, err := mod.Validate([]byte(`{"lans":["guest"],"localCIDRs":{"guest":["10.0.0.0/24"]},"wans":["wan","wan6"]}`))
	if err != nil {
		t.Fatal(err)
	}
	mod.Apply(r, cfg)
	s := Sampler{}
	s.bindTraffic(r)
	if s.settings.current.Load().Local["guest"][0] != "10.0.0.0/24" {
		t.Fatal("binding")
	}
	mod.Apply(r, trafficConfig{Auto: true})
	if !s.settings.current.Load().Auto {
		t.Fatal("live apply")
	}
	var out boundedOutput
	if _, err := out.Write(make([]byte, 2<<20+1)); err == nil {
		t.Fatal("unbounded output")
	}
}
func TestTrafficTopology(t *testing.T) {
	var n Network
	if err := json.Unmarshal([]byte(`{"interface":"guest","l3_device":"eth0.20","up":true,"ipv6-prefix-assignment":[{"address":"2001:db8:2::","mask":64,"local-address":{"address":"2001:db8:2::1","mask":64}}]}`), &n); err != nil {
		t.Fatal(err)
	}
	if n.gatewayFor(netip.MustParseAddr("2001:db8:2::9")).String() != "2001:db8:2::1" {
		t.Fatal(n)
	}
	s := Sampler{networks: map[string]Network{"guest": n, "lan": relayLAN()}}
	o := Observation{}
	c := trafficConfig{LANs: []string{"lan", "guest"}, Local: map[string][]string{"guest": {"10.20.0.0/16"}}}
	lans, _ := s.selectNetworks(&o, c)
	rules, err := edgeRules(lans, []string{"10.20.2.0/24"}, nil)
	if err != nil || strings.Count(rules, "hook ingress") != 2 || !strings.Contains(rules, `iifname "eth0.20" ip saddr 10.20.0.0/16`) || !strings.Contains(rules, "ip6 daddr 2001:db8:2::/64 return") || !strings.Contains(rules, "ip saddr 10.20.2.0/24 return") {
		t.Fatal(err, rules)
	}
	wans := []Network{{L3: "ppp", Device: "eth1"}, {L3: "ppp"}, {L3: "eth1"}, {L3: "wwan"}}
	sample := func(i int, idx string, v uint64) Observation {
		links := map[string]Link{"ppp": {Index: idx, Up: true, Role: "wan", RX: v}, "wwan": {Index: "2", Up: true, Role: "wan", TX: uint64(i)}, "eth1": {Index: "3", Up: true, Role: "wan", RX: 1000 * uint64(i)}}
		o := Observation{Entities: map[string]Entity{}}
		wan, _, _ := s.interfaces(&o, nil, wans, links)
		if len(wan) != 2 {
			t.Fatal(wan)
		}
		return o
	}
	value := func(o Observation) Bytes {
		for _, v := range o.Values {
			if v.Key == "wan" {
				return v.Bytes
			}
		}
		return Bytes{}
	}
	sample(1, "1", 20)
	if b := value(sample(2, "1", 50)); b != (Bytes{30, 1}) {
		t.Fatal(b)
	}
	if b := value(sample(3, "4", math.MaxUint64)); b != (Bytes{}) {
		t.Fatal("ifindex", b)
	}
	if b := value(sample(4, "4", 5)); b != (Bytes{}) {
		t.Fatal("wrap", b)
	}
	if b := value(sample(5, "4", 8)); b != (Bytes{3, 1}) {
		t.Fatal("recovery", b)
	}
}
func TestTrafficRedirect(t *testing.T) {
	auto, n, err := discoverServices([]byte(`{"values":{"a":{"name":"server","target":"DNAT","dest_ip":"192.168.3.5","proto":["tcp","udp"],"src_dport":"8080","dest_port":"80"},"b":{"enabled":"0"},"c":{"dest_ip":"192.168.3.9","src_dport":"30-40","proto":"tcp"}}}`))
	if err != nil || n != 1 || len(auto) != 2 {
		t.Fatal(auto, n, err)
	}
	c := trafficConfig{Auto: true, Services: []serviceSpec{auto[0]}}
	c.Services[0].Name = "manual"
	local := []Network{relayLAN()}
	services, n := selectedServices(c, auto, local)
	if len(services) != 2 || services[0].Name != "manual" || n != 0 {
		t.Fatal(services)
	}
	spec, targets := inetRules([]string{"ppp"}, []string{"br-lan", "guest"}, services, local, nil)
	if len(targets) != 6 || strings.Count(spec, "ct original proto-dst 8080") != 8 || strings.Contains(spec, "fw4") || strings.Contains(spec, "manual") {
		t.Fatal(spec)
	}
	for _, p := range []string{"ct status dnat ct direction original ip daddr 192.168.3.5 tcp dport 80", "ct status dnat ct direction reply ip saddr 192.168.3.5 udp sport 80", "ct status dnat return", "ct direction original ip6 saddr", "hook input", "hook output"} {
		if !strings.Contains(spec, p) {
			t.Fatal(p, spec)
		}
	}
	if strings.Contains(strings.Split(spec, "chain lan_transfer")[1], "ppp") {
		t.Fatal("WAN leaked into LAN")
	}
	c.CIDRs = []string{"192.168.3.0/24"}
	if result, _ := selectedServices(c, auto, local); len(result) != 0 {
		t.Fatal(result)
	}
}

func TestTrafficHistory(t *testing.T) {
	h := newHistory(7)
	r := newRuntime(func() *History { return h }, nil)
	spec := serviceSpec{"web", "2001:db8::2", "tcp", 443, 8443}
	for i := int64(0); i < 2; i++ {
		o := Observation{Frame: Frame{Start: t0 + 5*i, End: t0 + 5*i + 5, Clients: i == 0, Values: []Value{{"wan", Bytes{10, 10}}}}, Entities: map[string]Entity{}}
		o.dimension("router", "本机", "router", "", Bytes{5, 1})
		o.dimension("s:"+spec.key(), spec.Name, "service", spec.IP, Bytes{50, 20})
		o.dimension("hairpin:"+spec.key(), spec.Name, "service", spec.IP, Bytes{10, 5})
		if i == 0 {
			o.dimension(hostA, "client", "device", "", Bytes{20, 1})
		}
		if !h.record(o) {
			t.Fatal(i)
		}
	}
	ctx := context.Background()
	q := map[string]int64{"from": t0 + 1, "to": t0 + 9}
	var services struct{ Services []trafficServiceRow }
	if err := r.Read(ctx, "traffic.services", q, &services); err != nil || len(services.Services) != 1 {
		t.Fatal(err, services)
	}
	row := services.Services[0]
	if row.Down != 80 || row.Up != 32 || row.HairpinDown != 16 || row.Seconds != 8 || row.IP != spec.IP {
		t.Fatal(row)
	}
	var report struct {
		History []trafficBucket
		Meters  map[string]trafficMeter
	}
	if err := r.Read(ctx, "traffic.diagnostics", q, &report); err != nil || report.History[0].Down != -12 || report.History[0].Seconds != 4 || report.Meters["wan"].Seconds != 8 || report.Meters["devices"].Seconds != 4 {
		t.Fatal(err, report)
	}
	if _, ok := report.Meters["unattributed"]; ok {
		t.Fatal("inferred unknown")
	}
	if err := r.Read(ctx, "traffic.services", map[string]int{"invalid": 1}, &services); !errors.Is(err, errInvalid) {
		t.Fatal(err)
	}
}
func TestTrafficNFTLifecycle(t *testing.T) {
	var m Meter
	count, writes := 100, 0
	owner := tableOwner
	m.inet.run = func(input, bin string, args ...string) ([]byte, error) {
		if bin != "nft" {
			t.Fatal(bin)
		}
		if input != "" {
			writes++
			if !strings.HasPrefix(input, "delete table inet handle 7\ncreate table inet wrtflow") {
				t.Fatal(input)
			}
			return nil, nil
		}
		return []byte(fmt.Sprintf(`{"nftables":[{"table":{"family":"inet","name":"wrtflow","comment":%q,"handle":7}},{"counter":{"name":"d0","bytes":%d}},{"counter":{"name":"u0","bytes":0}},{"rule":{}},{"rule":{}}]}`, owner, count)), nil
	}
	sample := func(epoch string) Observation {
		o := Observation{Entities: map[string]Entity{}}
		m.forward(&o, []string{"wan"}, nil, epoch, nil, nil, nil)
		return o
	}
	if len(sample("1").Values) != 0 || writes != 1 {
		t.Fatal("warmup")
	}
	count += 5
	if o := sample("1"); len(o.Values) != 1 || o.Values[0].Down != 5 || writes != 1 {
		t.Fatal(o)
	}
	if len(sample("2").Values) != 0 || writes != 2 {
		t.Fatal("ifindex change")
	}
	count = 1
	if len(sample("2").Values) != 0 {
		t.Fatal("reset")
	}
	owner = "foreign"
	if len(sample("2").Values) != 0 || writes != 2 {
		t.Fatal("foreign table changed")
	}
	m.clear()
}

func TestTrafficCapacity(t *testing.T) {
	n := relayLAN()
	spec, _ := rulesFor(n)
	var m Meter
	full := false
	writes := 0
	m.edge.run = func(input, bin string, args ...string) ([]byte, error) {
		if input != "" {
			writes++
			return nil, nil
		}
		const item = `{"elem":{"val":{"concat":["02:01:02:03:04:05","192.168.3.2"]},"counter":{"bytes":100}}}`
		items := item
		if full {
			items += strings.Repeat(","+item, setCapacity-1)
		}
		rules := strings.Repeat(`,{"rule":{}}`, strings.Count(spec, " return\n")+strings.Count(spec, "jump "))
		return []byte(fmt.Sprintf(`{"nftables":[{"table":{"name":"wrtflow","family":"netdev","handle":3,"comment":"wrtflow-v1"}},{"chain":{"name":"from_lan"}},{"chain":{"name":"to_lan"}},{"chain":{"name":"rx0","dev":"br-lan"}},{"chain":{"name":"tx0","dev":"br-lan"}},{"set":{"name":"up4","elem":[%s]}},{"set":{"name":"down4"}},{"set":{"name":"up6"}},{"set":{"name":"down6"}}%s]}`, items, rules)), nil
	}
	for i, want := range []string{"starting", "", "capacity", "starting", ""} {
		full = i == 2
		delta, _, status := m.sample([]Network{n}, "1", nil, nil)
		if status != want || (delta == nil) != (status != "") || writes != 1 {
			t.Fatal(i, status, delta, writes)
		}
	}
}
