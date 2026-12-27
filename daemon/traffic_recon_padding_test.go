package main

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestReconciliationLifecycle(t *testing.T) {
	f := newBoundaryFixture()
	var m Meter
	tables := map[string]string{}
	generation := 0
	run := func(input, bin string, args ...string) ([]byte, error) {
		if input == "" {
			family := args[3]
			if args[0] == "delete" {
				delete(tables, args[2])
				return nil, nil
			}
			if tables[family] == "" {
				return nil, errors.New("absent")
			}
			return []byte(tables[family]), nil
		}
		family := "inet"
		count := m.ip.localCount
		counters := map[string]uint64{"lcdown": 0, "lcup": 0}
		if strings.Contains(input, "create table netdev") {
			family = "netdev"
			count = strings.Count(input, "counter name ") - strings.Count(input, "counter name ps") + strings.Count(input, " return\n") +
				strings.Count(input, " goto pad_") + strings.Count(input, " goto size_")
			counters = testCarrierSample().data
		}
		generation++
		dump := fmt.Sprintf(`{"nftables":[{"table":{"family":"%s","handle":%d,"name":"wrtflow_ip","comment":"wrtflow-v1"}}`, family, generation)
		if family == "netdev" {
			for _, n := range []string{"padu0", "padd0"} {
				dump += fmt.Sprintf(`,{"chain":{"name":"%s","dev":"eth0"}}`, n)
			}
			for _, n := range []string{"pwd0", "pwu0"} {
				dump += fmt.Sprintf(`,{"chain":{"name":"%s","dev":"eth1"}}`, n)
			}
		}
		for name := range counters {
			dump += fmt.Sprintf(`,{"counter":{"name":"%s","bytes":0,"packets":0}}`, name)
		}
		tables[family] = dump + strings.Repeat(`,{"rule":{}}`, count) + "]}"
		return nil, nil
	}
	sample := func(id uint16, want bool) {
		m.carrier.run, m.localLeg.run = run, run
		if id != 0 {
			f.put("proc/net/pppoe", boundaryHeader+boundaryRow(id, "eth1"))
			b, ok := f.boundary()
			if !ok {
				t.Fatal("fixture")
			}
			padding, err := edgeSpec(f.lans, nil, nil, nil, b.devices)
			if err != nil {
				t.Fatal(err)
			}
			m.ip.rules, m.ip.epoch, m.ip.devices = b.rules+padding, b.epoch, b.devices
			m.ip.localRules, m.ip.localCount = localLegRules(f.lans, nil, nil, nil)
		}
		m.ip.at = time.Now().Add(-time.Second)
		m.ip.edgeValid = true
		o := Observation{Entities: map[string]Entity{}, Frame: Frame{Clients: true, Values: []Value{{"wan", Bytes{}}, {"router", Bytes{}}}}}
		m.observeReconciliation(context.Background(), &o)
		if (len(o.Values) == 5) != want {
			t.Fatalf("id %d generation %d values %v", id, generation, o.Values)
		}
	}
	sample(46, false)
	sample(46, true)
	sample(47, false)
	sample(47, true)
	delete(tables, "netdev")
	sample(47, false)
	sample(47, true)
	delete(tables, "inet")
	sample(47, false)
	sample(47, true)
	m = Meter{}
	sample(47, false)
	sample(47, true)
	t.Log("redial, either table disappeared, restart with PPPoE passed")
	m = Meter{}
	sample(0, false)
	m.clear()
	if len(tables) != 0 {
		t.Errorf("restart without PPPoE left %d owned tables", len(tables))
	}
}

func TestReconciliationLANShortPackets(t *testing.T) {
	for n := 20; n < 46; n++ {
		for pad := 0; pad <= 46-n; pad++ {
			old, cur := testCarrierSample(), testCarrierSample()
			for _, dir := range []string{"d", "u"} {
				key := fmt.Sprintf("lp%s%d", dir, n)
				cur.packets[key] = 1
				cur.data[key] = uint64(n + pad)
				if dir == "d" {
					cur.data[key] += 14
				}
			}
			// Includes an unrelated 100-byte upload and 500-byte download.
			input := Bytes{uint64(n + pad + 500), uint64(n + pad + 100)}
			got, ok := cur.clientPayload(old, input, time.Second)
			if !ok || got != (Bytes{uint64(n + 500), uint64(n + 100)}) {
				t.Fatal(n, pad, got, ok)
			}
		}
	}
	for _, bad := range []string{"missing", "underflow", "impossible", "reset", "short", "packets", "aggregate"} {
		old, cur := testCarrierSample(), testCarrierSample()
		cur.packets["lpu28"] = 1
		cur.data["lpu28"] = 46
		input := Bytes{Up: 46}
		switch bad {
		case "missing":
			delete(old.data, "lpu29")
		case "underflow":
			input.Up = 17
		case "aggregate":
			input.Up = 90
			cur.packets["lpu29"], cur.data["lpu29"] = 1, 46
		case "impossible":
			cur.data["lpu28"]++
		case "reset":
			old.data["lpu28"] = 47
		case "short":
			cur.data["lpu28"] = 27
		case "packets":
			delete(cur.packets, "lpd44")
		}
		if _, ok := cur.clientPayload(old, input, time.Second); ok {
			t.Fatal(bad)
		}
	}
}

func TestReconciliationPaddingScope(t *testing.T) {
	f := newBoundaryFixture()
	devices := map[string]string{}
	peers := []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}
	s, err := edgeSpec(f.lans, []string{"198.51.100.0/24"}, nil, peers, devices)
	if err != nil || len(devices) != 2 || devices["padu0"] != "eth0" || devices["padd0"] != "eth0" || strings.Contains(s, "update @") {
		t.Fatal(err, devices)
	}
	for _, marker := range []string{"ip saddr 198.51.100.0/24 return", "ip daddr 192.0.2.1/32 return", "ip length 28 counter name lpu28", "ip6 length 5 counter name lpd45", "meta length <= 46 goto pad_up", "meta length <= 60 goto pad_down"} {
		if !strings.Contains(s, marker) {
			t.Fatal(marker)
		}
	}
}
