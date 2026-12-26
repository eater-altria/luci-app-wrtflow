package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestWANBasisValidation(t *testing.T) {
	for _, raw := range []string{
		`{"pppoeCarriers":{"dsl":"shared"}}`,
		`{"wans":["x"],"lans":["dsl"],"pppoeCarriers":{"dsl":"eth0"}}`,
		`{"wans":["x"],"pppoeCarriers":{"x":"lo"}}`,
		`{"wans":["x","y"],"pppoeCarriers":{"x":"eth0","y":"eth0"}}`,
		`{"wans":["x"],"pppoeCarriers":{"x":"bad;name"}}`,
		`{"wans":["x"],"pppoeCarriers":{"x":2}}`,
	} {
		if _, e := validateTraffic([]byte(raw)); e == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, raw := range []string{`{}`, `{"pppoeCarriers":{},"wans":["dsl"]}`, `{"pppoeCarriers":{"dsl":"eth2.30"},"wans":["dsl"]}`} {
		v, e := validateTraffic([]byte(raw))
		if e != nil {
			t.Fatal(e)
		}
		out, e := json.Marshal(v)
		if e != nil || bytes.Contains(out, []byte("pppoeCarriers")) != bytes.Contains([]byte(raw), []byte("eth2.30")) {
			t.Errorf("bad encoding %s", out)
		}
	}
}
