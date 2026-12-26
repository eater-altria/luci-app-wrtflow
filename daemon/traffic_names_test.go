package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestTrafficIdentifierRoundTrip(t *testing.T) {
	for _, name := range []string{"token", "Token", "Id", "username", "URL", "password"} {
		t.Run(name, func(t *testing.T) {
			app, _ := isolatedService(t)
			check := func(method, next string, revision uint64) {
				t.Helper()
				packet := fmt.Sprintf(`{"version":1,"method":"config.%s","args":{"module":"traffic"%s}}`, method, next)
				resp := app.api.response(context.Background(), []byte(packet), method == "set")
				var result struct {
					Error string
					Data  struct{ Config trafficConfig }
				}
				if json.Unmarshal(resp, &result) != nil || result.Error != "" {
					t.Fatalf("%s returned %s", method, resp)
				}
				cfg := result.Data.Config
				if cfg.Revision != revision || cfg.Carriers[name] != "eth0.10" || cfg.Counters["secret"].Bits != 64 || len(cfg.Local["AccessKey"]) != 1 {
					t.Fatalf("identifier remapped: %s", resp)
				}
			}
			for rev := uint64(1); rev <= 2; rev++ {
				next := fmt.Sprintf(`,"config":{"revision":%d,"wans":[%q],"pppoeCarriers":{%q:"eth0.10"},"lans":["AccessKey"],"localCIDRs":{"AccessKey":["192.0.2.0/24"]},"counterLimits":{"secret":{"bits":64,"maxMbps":1000}},"lanTotal":%t}`, rev, name, name, rev == 2)
				check("set", next, rev)
				check("get", "", rev)
			}
		})
	}
}

func TestTrafficIdentifierRejectsInvalidValues(t *testing.T) {
	app, _ := isolatedService(t)
	for _, input := range []string{`"********"`, `null`, `{"token":"other"}`, `"lo"`, `""`, `"has spaces"`} {
		args := fmt.Sprintf(`{"module":"traffic","config":{"revision":1,"wans":["token"],"pppoeCarriers":{"token":%s}}}`, input)
		if _, err := app.api.config.handle(true, json.RawMessage(args)); err == nil {
			t.Fatal("invalid carrier", input)
		}
	}
	raw := json.RawMessage(`{"pppoeCarriers":{"token":"sensitive"},"counterLimits":{"secret":"sensitive"},"localCIDRs":{"password":"sensitive"}}`)
	out, err := secretJSON(raw, nil, true)
	if err != nil || strings.Contains(string(out), "sensitive") || strings.Count(string(out), mask) != 3 {
		t.Fatal("unexpected masking outside traffic")
	}
}
