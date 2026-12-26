package main

import (
	"fmt"
	"testing"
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
