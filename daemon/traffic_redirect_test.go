package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestTrafficB05RedirectIsolation(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		invalid   int
	}{
		{"disabled port list", `{"enabled":"no","src_dport":["80","81"]}`, 0},
		{"disabled address list", `{"enabled":false,"dest_ip":["192.168.3.2"]}`, 0},
		{"disabled numeric port", `{"enabled":"off","dest_port":1234}`, 0},
		{"disabled malformed target", `{"enabled":"0","target":[],"name":123}`, 0},
		{"invalid enabled rule", `{"enabled":"on","src_dport":["80","81"]}`, 1},
		{"invalid implicit rule", `{"dest_ip":{}}`, 1},
		{"non-object", `[]`, 1},
		{"null", `null`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := fmt.Sprintf(`{"values":{"a":%s,"b":{"enabled":"on","name":"live","proto":"tcp","src_dport":"443","dest_ip":"192.168.3.10"}}}`, tc.raw)
			var counts serviceCounts
			list, err := counts.discover([]byte(raw))
			want := serviceSpec{"live", "192.168.3.10", "tcp", 443, 443}
			if err != nil || len(list) != 1 || list[0] != want || counts != (serviceCounts{invalid: tc.invalid}) {
				t.Fatalf("services=%+v counts=%+v err=%v", list, counts, err)
			}
		})
	}
	for _, raw := range []string{`{"values":`, `{"values":null}`, `{"values":[]}`, `{}`} {
		if _, _, err := discoverServices([]byte(raw)); err == nil {
			t.Errorf("accepted invalid envelope %s", raw)
		}
	}
}

func TestTrafficB06RedirectSchema(t *testing.T) {
	for _, field := range []string{
		`"proto":null`, `"proto":[]`, `"proto":" "`, `"proto":["tcp",42]`, `"proto":["tcp","tcp",null]`, `"proto":["udp",""]`,
		`"target":null`, `"target":""`, `"name":null`, `"dest_port":null`, `"dest_port":""`, `"dest_port":"+443"`, `"dest_port":"65536"`, `"dest_port":"0"`,
	} {
		t.Run(field, func(t *testing.T) {
			raw := fmt.Sprintf(`{"values":{"a":{"enabled":true,"dest_ip":"192.168.3.10","src_dport":"443",%s},"b":{"name":"live","proto":"tcp","dest_ip":"192.168.3.10","src_dport":"443"}}}`, field)
			var c serviceCounts
			list, err := c.discover([]byte(raw))
			if err != nil || len(list) != 1 || list[0].Name != "live" || c != (serviceCounts{invalid: 1}) {
				t.Fatal(list, c, err)
			}
		})
	}
}

func TestTrafficB06RedirectDefaults(t *testing.T) {
	for _, tc := range []struct {
		opts       string
		duplicates int
	}{
		{"", 0},
		{`"enabled":"YES","target":"dnat","proto":"tcp udp tcp",`, 1},
		{`"enabled":1,"proto":["tcp","tcp","udp","udp"],`, 2},
	} {
		raw := `{"values":{"a":{` + tc.opts + `"dest_ip":"192.168.3.10","src_dport":"443"}}}`
		var c serviceCounts
		list, err := c.discover([]byte(raw))
		if err != nil || len(list) != 2 || list[0] != (serviceSpec{"TCP 443", "192.168.3.10", "tcp", 443, 443}) || list[1] != (serviceSpec{"UDP 443", "192.168.3.10", "udp", 443, 443}) || c != (serviceCounts{duplicate: tc.duplicates}) {
			t.Fatal(list, c, err)
		}
	}
}

func TestTrafficB06RedirectSlots(t *testing.T) {
	var rows []string
	for i := 0; i < 32; i++ {
		rows = append(rows, fmt.Sprintf(`"a%d":{"enabled":true,"proto":null,"dest_ip":"192.168.3.10","src_dport":"%d"}`, i, 8000+i))
	}
	rows = append(rows, `"z":{"name":"live","proto":"tcp","dest_ip":"192.168.3.10","src_dport":"443"}`)
	trafficFixtureCommand(t, "ubus", `{"values":{`+strings.Join(rows, ",")+`}}`)
	now := time.Now()
	s := Sampler{nextHints: now.Add(time.Minute)}
	cfg := trafficConfig{Auto: true}
	s.refresh(context.Background(), cfg, now)
	c := s.autoCounts
	active := c.selectActive(cfg, s.auto, []Network{relayLAN()})
	if len(s.auto) != 1 || len(active) != 1 || active[0].Name != "live" || c != (serviceCounts{invalid: 32}) {
		t.Fatal(len(s.auto), len(active), c)
	}
}
