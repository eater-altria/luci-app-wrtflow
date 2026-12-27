package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestRevisionBindsMaskedSavesAndConfirmations(t *testing.T) {
	a, _ := isolatedService(t)
	call := func(method, args string, write bool) apiResponse {
		t.Helper()
		q := fmt.Sprintf(`{"version":1,"method":%q,"args":%s}`, method, args)
		buf := a.api.response(context.Background(), []byte(q), write)
		if strings.Contains(string(buf), "private-") {
			t.Fatal("secret returned")
		}
		var out apiResponse
		if err := json.Unmarshal(buf, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	read := func(s string) string {
		t.Helper()
		out := call(s, `{}`, false)
		if out.Error != "" {
			t.Fatal(out.Error)
		}
		rev, _ := out.Data.(map[string]any)["revision"].(string)
		return rev
	}
	mod := func(host string) string {
		t.Helper()
		reply := call("config.set", fmt.Sprintf(`{"module":"integrations","config":{"mqtt":{"id":"boxA","url":"mqtt://private-%s.invalid:1883","enabled":true}}}`, host), true)
		if reply.Error != "" {
			t.Fatal(reply.Error)
		}
		rev, _ := reply.Data.(map[string]any)["revision"].(string)
		return rev
	}
	first := mod("a")
	second := mod("b")
	if first == "" || second == first || read("integrations.summary") != second {
		t.Fatal("revision not bound to the broker")
	}
	for _, revision := range []string{"", first} {
		change := fmt.Sprintf(`{"module":"integrations","config":{"mqtt":{"enabled":true,"url":"********","id":"boxA","cleanup":true}},"revision":%q}`, revision)
		if out := call("config.set", change, true); out.Error != "config_changed" {
			t.Fatalf("stale save accepted: %+v", out)
		}
		if out := call("integrations.confirmCleanup", fmt.Sprintf(`{"ref":"abc","confirm":"verified","revision":%q}`, revision), true); out.Error != "config_changed" {
			t.Fatal(out.Error)
		}
	}
	if read("integrations.summary") != second {
		t.Fatal("stale request changed version")
	}
	move := fmt.Sprintf(`{"module":"integrations","config":{"mqtt":{"enabled":true,"url":"mqtt://private-c.invalid:1883","id":"boxC","cleanup":true}},"revision":%q}`, second)
	if out := call("config.set", move, true); out.Error != "invalid_arguments" || read("integrations.summary") != second {
		t.Fatal("cleanup retargeted an unseen broker")
	}
	for _, method := range []string{"quality.speedRun", "quality.speedInstall", "quality.speedServers", "quality.speedCancel", "alerts.test", "alerts.ack", "alerts.mute"} {
		for _, args := range []string{`{}`, `{"revision":"stale"}`} {
			if result := call(method, args, true); result.Error != "config_changed" {
				t.Errorf("%s: accepted unversioned or stale action: %s", method, result.Error)
			}
		}
	}
	change := fmt.Sprintf(`{"module":"integrations","config":{"mqtt":{"enabled":true,"url":"********","id":"boxA","cleanup":true}},"revision":%q}`, second)
	if out := call("config.set", change, true); out.Error != "" {
		t.Fatal(out.Error)
	}
	if read("integrations.summary") == second {
		t.Fatal("revision did not advance")
	}
	for _, method := range []string{"alerts.status", "alerts.history", "quality.summary"} {
		module, _, _ := strings.Cut(method, ".")
		get := call("config.get", fmt.Sprintf(`{"module":%q}`, module), false)
		if rev := read(method); rev == "" || get.Data.(map[string]any)["revision"] != rev {
			t.Fatalf("%s not bound to displayed settings", method)
		}
	}
	storage := read("storage.status")
	cfg := call("config.get", `{"module":"storage"}`, false).Data.(map[string]any)
	if storage == "" || cfg["revision"] != storage {
		t.Fatal("storage inventory not bound to settings")
	}
	if out := call("config.set", `{"module":"storage","config":{"days":42}}`, true); out.Error != "" {
		t.Fatal(out.Error)
	}
	if storage == read("storage.status") {
		t.Fatal("stale storage version")
	}
	for _, op := range []string{"maintain", "backup", "restore", "delete"} {
		if out := call("storage."+op, fmt.Sprintf(`{"revision":%q}`, storage), true); out.Error != "config_changed" {
			t.Fatal(op, out.Error)
		}
	}
}
