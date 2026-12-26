package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// A separate channel supplies only validation and delivery. The shared
// worker still owns timeouts, batching, cancellation and accounting.
func TestAlertChannelExtension(t *testing.T) {
	const kind = "relay"
	validate := func(c alertChannel) bool { return !c.Enabled || c.Token != "" }
	calls := 0
	send := func(ctx context.Context, c alertChannel, msg string) (bool, bool) {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 8*time.Second || msg != "one\ntwo" || c.Kind != kind {
			t.Fatal("unexpected delivery")
		}
		calls++
		return true, false
	}
	if !registerAlertHTTPS(kind, validate, send) {
		t.Fatal("registration")
	}
	defer delete(alertSenders, kind)
	defer delete(alertExtensions, kind)
	if registerAlertHTTPS(kind, validate, send) || registerAlertHTTPS("smtp", validate, send) || registerAlertHTTPS("bad kind", validate, send) || registerAlertHTTPS("empty", nil, send) {
		t.Fatal("invalid extension")
	}
	c := alertChannel{Kind: kind, URL: "https://relay.invalid/notify", Token: "fixture", Enabled: true}
	for _, bad := range []alertChannel{
		{Kind: kind, URL: c.URL, Enabled: true},
		{Kind: kind, URL: "http://relay.invalid", Token: c.Token, Enabled: true},
		{Kind: kind, URL: c.URL, Token: "********", Enabled: true},
		{Kind: kind, URL: c.URL, Token: "x\ny", Enabled: true},
		{Kind: kind, URL: c.URL, Password: "x", Enabled: true},
	} {
		if bad.valid() {
			t.Fatal("accepted invalid channel")
		}
	}
	raw, _ := json.Marshal(alertConfig{Channels: []alertChannel{c}})
	if _, err := validateAlerts(raw); err != nil {
		t.Fatal(err)
	}
	a := &alertEngine{}
	if !a.sendBatch(context.Background(), newRuntime(nil, nil), alertSenders, []alertChannel{c}, []alertJob{{msg: "one"}, {kind: kind, msg: "two"}, {kind: "ha", msg: "three"}}) || a.Sent != 1 || calls != 1 {
		t.Fatal("extension delivery")
	}
}
