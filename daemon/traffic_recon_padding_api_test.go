package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestReconciliationClientPaddingAPI(t *testing.T) {
	for _, mode := range []string{"padded", "plain", "missing", "skew", "length_mismatch", "compressed"} {
		t.Run(mode, func(t *testing.T) {
			f := newBoundaryFixture()
			var m Meter
			var dump string
			writes := 0
			up := 0
			m.edge.run = func(input, bin string, args ...string) ([]byte, error) {
				if input == "" {
					if dump == "" {
						return nil, errors.New("absent")
					}
					x := strings.Replace(dump, `"name":"up4"`, fmt.Sprintf(`"name":"up4","elem":[{"elem":{"val":{"concat":["b8:27:eb:00:00:01","192.168.3.2"]},"counter":{"packets":%d,"bytes":%d}}}]`, min(up, 1), up), 1)
					return []byte(x), nil
				}
				writes++
				dump = fmt.Sprintf(`{"nftables":[{"table":{"family":"netdev","handle":%d,"name":"wrtflow","comment":"wrtflow-v1"}}`, writes)
				for _, n := range []string{"up4", "down4", "up6", "down6"} {
					dump += fmt.Sprintf(`,{"set":{"name":"%s"}}`, n)
				}
				for _, n := range []string{"from_lan", "to_lan", "rx0", "tx0"} {
					dump += fmt.Sprintf(`,{"chain":{"name":"%s","dev":"eth0"}}`, n)
				}
				dump += strings.Repeat(`,{"rule":{"chain":"test"}}`, strings.Count(input, " return\n")+strings.Count(input, "jump ")) + "]}"
				return nil, nil
			}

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
					if mode == "skew" && name == "lpu28" {
						dump += `,{"counter":{"name":"lpu28","bytes":28,"packets":1}}`
						continue
					}
					dump += fmt.Sprintf(`,{"counter":{"name":"%s","bytes":0,"packets":0}}`, name)
				}
				tables[family] = dump + strings.Repeat(`,{"rule":{}}`, count) + "]}"
				return nil, nil
			}

			m.carrier.run, m.localLeg.run = run, run
			b, ok := f.boundary()
			if !ok {
				t.Fatal("boundary")
			}
			pad, e := edgeSpec(f.lans, nil, nil, nil, b.devices)
			if e != nil {
				t.Fatal(e)
			}
			m.ip.rules, m.ip.devices, m.ip.epoch = b.rules+pad, b.devices, b.epoch
			m.ip.localRules, m.ip.localCount = localLegRules(f.lans, nil, nil, nil)
			if _, _, st := m.sample(f.lans, "1", nil, nil); st != "starting" {
				t.Fatal(st)
			}
			m.observeReconciliation(context.Background(), &Observation{})
			up = 46
			if mode == "plain" || mode == "skew" {
				up = 28
			}
			put := func(k string, n int) {
				x := fmt.Sprintf(`"name":"%s","bytes":0,"packets":0`, k)
				y := fmt.Sprintf(`"name":"%s","bytes":%d,"packets":1`, k, n)
				if mode == "missing" && k == "lpu28" {
					y = strings.TrimSuffix(y, `,"packets":1`)
				}
				if !strings.Contains(tables["netdev"], x) {
					t.Fatal(k)
				}
				tables["netdev"] = strings.Replace(tables["netdev"], x, y, 1)
			}
			if mode == "length_mismatch" {
				put("pmismatch", 50)
			}
			if mode == "compressed" {
				put("pfc", 49)
			}
			put("pwup", 50)
			put("psu28", 50)
			if mode == "skew" {
				// 28B packet before first auxiliary read, another 46B padded packet after second raw read.
			} else {
				put("lpu28", up)
			}
			m.edgeAt = time.Now().Add(-time.Second)
			m.ip.at = m.edgeAt
			raw, fresh, st := m.sample(f.lans, "1", nil, nil)
			if st != "" || raw[Pair{deviceA[2:], "192.168.3.2"}].Up != uint64(up) || writes != 1 {
				t.Fatal(st, raw, writes)
			}
			o := Observation{Entities: map[string]Entity{}, Frame: Frame{Start: 110, End: 115, Clients: true, Values: []Value{{"wan", Bytes{Up: 28}}}}}
			if mode == "skew" {
				tables["netdev"] = strings.Replace(tables["netdev"], `"lpu28","bytes":28,"packets":1`, `"lpu28","bytes":74,"packets":2`, 1)
			}
			o.clients(raw, fresh, nil)
			o.dimension("router", "router", "router", "", Bytes{})
			m.observeReconciliation(context.Background(), &o)
			r, _, h := deviceFixture()
			if !h.record(o) {
				t.Fatal("admission")
			}
			d := readReconciliation(t, r, 110, 115)
			c := d.Reconciliation
			if d.Difference.Seconds != 5 || d.Difference.Up != int64(28-up) {
				t.Fatal(d)
			}
			if mode == "missing" || mode == "skew" || mode == "length_mismatch" || mode == "compressed" {
				if c != nil {
					t.Errorf("unexpected coverage raw=%d corrected=%d diff=%d", up, c.Clients.Up, c.Difference.Up)
				}
				return
			}
			if c == nil || c.Seconds != 5 || c.RawDevices.Up != uint64(up) || c.Clients.Up != 28 || c.Reference.Up != 28 || c.Difference.Up != 0 {
				t.Fatal(c)
			}
			t.Log("raw", c.RawDevices.Up, "corrected", c.Clients.Up, "diff", c.Difference.Up)
		})
	}
}
