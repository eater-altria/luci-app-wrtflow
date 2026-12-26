package main

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
)

func TestTrafficB04RedirectStatus(t *testing.T) {
	for _, tc := range []struct {
		flag            string
		active, invalid bool
	}{
		{"", true, false}, {`"yes"`, true, false}, {`"TRUE"`, true, false}, {`"on"`, true, false}, {`"1"`, true, false}, {"true", true, false}, {"1", true, false},
		{`"no"`, false, false}, {`"OFF"`, false, false}, {`"False"`, false, false}, {`"0"`, false, false}, {"false", false, false}, {"0", false, false},
		{`"bad"`, false, true}, {`""`, false, true}, {"null", false, true}, {"2", false, true}, {"[]", false, true},
	} {
		t.Run("enabled="+tc.flag, func(t *testing.T) {
			flag := ""
			if tc.flag != "" {
				flag = `"enabled":` + tc.flag + ","
			}
			data := []byte(`{"values":{"a":{` + flag + `"name":"first","dest_ip":"192.168.3.10","src_dport":"443","proto":"tcp"},"b":{"name":"live","dest_ip":"192.168.3.10","src_dport":"443","proto":"tcp"}}}`)
			var c serviceCounts
			list, err := c.discover(data)
			wantName, wantCounts := "live", serviceCounts{}
			if tc.active {
				wantName = "first"
				wantCounts.duplicate = 1
			}
			if tc.invalid {
				wantCounts.invalid = 1
			}
			if err != nil || len(list) != 1 || list[0].Name != wantName || c != wantCounts {
				t.Fatal(list, c, err)
			}
		})
	}
}

func TestTrafficB04DisabledSlots(t *testing.T) {
	for _, n := range []int{32, 64} {
		values := map[string]map[string]string{}
		for i := 0; i <= n; i++ {
			values[fmt.Sprintf("r%02d", i)] = map[string]string{"enabled": "no", "proto": "tcp", "dest_ip": "192.168.3.10", "src_dport": fmt.Sprint(9000 + i)}
		}
		values[fmt.Sprintf("r%02d", n)]["enabled"] = "yes"
		data, err := json.Marshal(map[string]any{"values": values})
		if err != nil {
			t.Fatal(err)
		}
		var c serviceCounts
		list, err := c.discover(data)
		active := c.selectActive(trafficConfig{Auto: true}, list, []Network{relayLAN()})
		if err != nil || len(list) != 1 || len(active) != 1 || active[0].Port != 9000+n || c != (serviceCounts{}) {
			t.Errorf("disabled=%d candidates=%d active=%d counts=%+v err=%v", n, len(list), len(active), c, err)
		}
	}
}

func TestTrafficB04LatestLabel(t *testing.T) {
	for _, path := range []string{"s:", "hairpin:"} {
		t.Run(path, func(t *testing.T) {
			h := newHistory(7)
			r := newRuntime(func() *History { return h }, nil)
			s := serviceSpec{"old", "192.168.3.10", "tcp", 443, 443}
			for i := int64(0); i < 2; i++ {
				o := Observation{Frame: Frame{Start: t0 + i*5, End: t0 + i*5 + 5}, Entities: map[string]Entity{}}
				for _, prefix := range []string{"s:", "hairpin:"} {
					if i == 0 || prefix == path {
						o.dimension(prefix+s.key(), []string{"old", "new"}[i], "service", s.IP, Bytes{10, 1})
					}
				}
				if !h.record(o) {
					t.Fatal("record")
				}
			}
			check := func(want string) {
				t.Helper()
				var out struct{ Services []trafficServiceRow }
				if err := r.Read(context.Background(), "traffic.services", map[string]int64{"from": t0, "to": t0 + 10}, &out); err != nil || len(out.Services) != 1 {
					t.Fatal(err, out)
				}
				row := out.Services[0]
				wan, hairpin := int64(10), int64(5)
				if path == "hairpin:" {
					wan, hairpin = hairpin, wan
				}
				if row.Name != want || row.Seconds != wan || row.HairpinSeconds != hairpin || row.Bytes != (Bytes{uint64(wan * 2), uint64(wan / 5)}) || row.HairpinDown != uint64(hairpin*2) || row.HairpinUp != uint64(hairpin/5) {
					t.Errorf("want %q got %+v", want, row)
				}
			}
			check("new")
			e := h.entities[path+s.key()]
			e.Name = "*"
			h.entities[e.Key] = e
			check("old")
			for _, prefix := range []string{"s:", "hairpin:"} {
				e := h.entities[prefix+s.key()]
				e.Name, e.Seen = prefix+"label", t0+10
				h.entities[e.Key] = e
			}
			check("s:label")
		})
	}
}
