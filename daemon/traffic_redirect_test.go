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

func TestTrafficB07ExactOptions(t *testing.T) {
	for _, tc := range []struct {
		options string
		invalid int
	}{
		{`"enabled":"no","Enabled":"yes"`, 0},
		{`"ENABLED":true,"enabled":"OFF"`, 0},
		{`"enabled":0,"Enabled":[]`, 0},
		{`"enabled":true,"name":"\u200b"`, 1},
		{`"name":"\u0001 \u200b"`, 1},
		{`"name":"*"`, 1},
	} {
		raw := fmt.Sprintf(`{"values":{"a":{%s,"dest_ip":"192.168.3.10","src_dport":"443"},"b":{"dest_ip":"192.168.3.10","src_dport":"443","Name":"wrong","Proto":"udp","DEST_IP":"192.168.3.20","SRC_DPORT":"80","DEST_PORT":"81","Target":"SNAT","Enabled":"no"}}}`, tc.options)
		var c serviceCounts
		list, err := c.discover([]byte(raw))
		if err != nil || c != (serviceCounts{invalid: tc.invalid}) || len(list) != 2 || list[0] != (serviceSpec{"TCP 443", "192.168.3.10", "tcp", 443, 443}) || list[1] != (serviceSpec{"UDP 443", "192.168.3.10", "udp", 443, 443}) {
			t.Errorf("%s: %+v %+v %v", tc.options, list, c, err)
		}
	}
}

func TestTrafficB07OverflowDedup(t *testing.T) {
	var rows []string
	for i := 0; i < 66; i++ {
		rows = append(rows, fmt.Sprintf(`"a%02d":{"proto":"tcp","dest_ip":"192.168.3.10","src_dport":"%d"}`, i, 8000+min(i, 64)))
	}
	var c serviceCounts
	list, err := c.discover([]byte(`{"values":{` + strings.Join(rows, ",") + `}}`))
	if err != nil || len(list) != 64 || list[63].Port != 8063 || c != (serviceCounts{duplicate: 1, overflow: 1}) {
		t.Fatal(err, len(list), c)
	}
}

func TestTrafficB07CanonicalFields(t *testing.T) {
	canonical := `"enabled":"YES","name":"live","target":"dnat","proto":["udp","tcp"],"dest_ip":"192.168.3.10","src_dport":"443","dest_port":"8443"`
	aliases := `"Enabled":"no","Name":"wrong","Target":"SNAT","PROTO":null,"Dest_IP":"192.168.3.20","Src_Dport":"80","Dest_Port":"81"`
	for _, fields := range []string{canonical + "," + aliases, aliases + "," + canonical} {
		var c serviceCounts
		list, err := c.discover([]byte(`{"values":{"a":{` + fields + `}},"Values":{}}`))
		if err != nil || c != (serviceCounts{}) || len(list) != 2 || list[0] != (serviceSpec{"live", "192.168.3.10", "udp", 8443, 443}) || list[1] != (serviceSpec{"live", "192.168.3.10", "tcp", 8443, 443}) {
			t.Fatal(list, c, err)
		}
	}
}

func TestTrafficB07MalformedProtocolList(t *testing.T) {
	raw := []byte(`{"values":{"a":{"dest_ip":"192.168.3.10","src_dport":"443","proto":["tcp","tcp","icmp",` + strings.Repeat("null,", 40000) + `null]}}}`)
	var c serviceCounts
	list, err := c.discover(raw)
	if err != nil || len(list) != 0 || c != (serviceCounts{invalid: 1}) {
		t.Fatal(list, c, err)
	}
}

func TestTrafficB08SharedFields(t *testing.T) {
	for _, tc := range []struct {
		name, ip, src, dst string
		disabled           bool
	}{
		{strings.Repeat("x", 65), "192.168.3.10", "443", "443", false},
		{strings.Repeat("网", 65), "192.168.3.10", "443", "443", false},
		{" * ", "192.168.3.10", "443", "443", false},
		{"\u200b*", "192.168.3.10", "443", "443", false},
		{"bad", "224.0.0.1", "443", "443", false},
		{"bad", "192.168.3.10", "0", "443", false},
		{"bad", "192.168.3.10", "443", "65536", false},
		{" * ", "192.168.3.10", "443", "443", true},
	} {
		raw := fmt.Sprintf(`{"values":{"a":{"enabled":%t,"name":%q,"dest_ip":%q,"src_dport":%q,"dest_port":%q,"proto":["tcp","tcp","udp","icmp"]},"b":{"name":"live","proto":"tcp","dest_ip":"192.168.3.10","src_dport":"443"}}}`, !tc.disabled, tc.name, tc.ip, tc.src, tc.dst)
		var counts serviceCounts
		list, err := counts.discover([]byte(raw))
		want := serviceCounts{invalid: 1}
		if tc.disabled {
			want = serviceCounts{}
		}
		if err != nil || len(list) != 1 || list[0].Name != "live" || counts != want {
			t.Errorf("%+v: %+v %+v %v", tc, list, counts, err)
		}
	}
}

func TestTrafficB08ValidLabelBoundary(t *testing.T) {
	label := strings.Repeat("网", 64)
	raw := fmt.Sprintf(`{"values":{"a":{"name":" %s ","dest_ip":"192.168.3.10","src_dport":"443","proto":"tcp tcp udp icmp"}}}`, label)
	var counts serviceCounts
	list, err := counts.discover([]byte(raw))
	if err != nil || len(list) != 2 || list[0].Name != label || list[1].Name != label || counts != (serviceCounts{duplicate: 1, invalid: 1}) {
		t.Fatal(list, counts, err)
	}
}

func trafficB10Input(last string) []byte {
	return []byte(`{"values":{"a":{"name":"first","dest_ip":"192.168.3.10","src_dport":"443","proto":[` + strings.Repeat(`"tcp",`, 340000) + last + `]},"b":{"name":"live","proto":"udp","dest_ip":"192.168.3.10","src_dport":"443"}}}`)
}

func TestTrafficB10ProtocolBudget(t *testing.T) {
	for _, last := range []string{`false`, `"tcp"`} {
		data := trafficB10Input(last)
		want, n := serviceCounts{invalid: 1}, 1
		if last == `"tcp"` {
			want, n = serviceCounts{duplicate: 340000}, 2
		}
		allocs := testing.AllocsPerRun(2, func() {
			var counts serviceCounts
			list, err := counts.discover(data)
			if err != nil || counts != want || len(list) != n || list[n-1].Name != "live" {
				t.Fatal(list, counts, err)
			}
		})
		if allocs > 200 {
			t.Errorf("tail %s: %.0f allocations", last, allocs)
		}
	}
}

func BenchmarkTrafficB10Protocols(b *testing.B) {
	for _, last := range []string{`false`, `"tcp"`} {
		data := trafficB10Input(last)
		b.Run(last, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				var counts serviceCounts
				if _, err := counts.discover(data); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestTrafficB10ProtocolEscapes(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		valid bool
	}{
		{`[ "t\u0063p", "ud\u0070", "t\u0063p", "tcp\tudp", "a,b\"c", "x\\", "\/" ]`, true},
		{`["t\u0063p","udp","\u3000"]`, false},
		{`["tcp","tcp","udp",["udp"]]`, false},
		{`["tcp","tcp","udp",{}]`, false},
	} {
		var c serviceCounts
		list, err := c.discover([]byte(`{"values":{"a":{"dest_ip":"192.168.3.10","src_dport":"443","proto":` + tc.raw + `}}}`))
		if tc.valid {
			if err != nil || len(list) != 2 || list[0].Proto != "tcp" || list[1].Proto != "udp" || c != (serviceCounts{duplicate: 3, invalid: 3}) {
				t.Fatal(tc.raw, list, c, err)
			}
		} else if err != nil || len(list) != 0 || c != (serviceCounts{invalid: 1}) {
			t.Fatal(tc.raw, list, c, err)
		}
	}
}

func trafficB11Input(full bool, tail string) []byte {
	items := strings.Repeat(`"t\u0063p",`, 180000)
	if full {
		items = `"\u0074cp","t\u0063p","tc\u0070","\u0074\u0063p","t\u0063\u0070","\u0074c\u0070","tcp\t","tcp\r",` + strings.Repeat(`"tcp\n",`, 250000)
	}
	return []byte(`{"values":{"a":{"dest_ip":"192.168.3.10","src_dport":"443","proto":[` + items + tail + `]}}}`)
}

func TestTrafficB11EscapedBudget(t *testing.T) {
	for _, full := range []bool{false, true} {
		data := trafficB11Input(full, "false")
		if len(data) > 2<<20 {
			t.Fatal(len(data))
		}
		allocs := testing.AllocsPerRun(2, func() {
			var c serviceCounts
			list, err := c.discover(data)
			if err != nil || len(list) != 0 || c != (serviceCounts{invalid: 1}) {
				t.Fatal(list, c, err)
			}
		})
		if allocs > 200 {
			t.Errorf("full=%t: %.0f allocations", full, allocs)
		}
	}
	var c serviceCounts
	list, err := c.discover(trafficB11Input(true, `"udp"`))
	if err != nil || len(list) != 2 || list[0].Proto != "tcp" || list[1].Proto != "udp" || c != (serviceCounts{duplicate: 250007}) {
		t.Fatal(list, c, err)
	}
}

func BenchmarkTrafficB11Escaped(b *testing.B) {
	for _, full := range []bool{false, true} {
		data := trafficB11Input(full, "false")
		b.Run(fmt.Sprintf("full=%t", full), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				var c serviceCounts
				if _, err := c.discover(data); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
