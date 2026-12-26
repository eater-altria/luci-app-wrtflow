package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestIntegrationUsernameGateway(t *testing.T) {
	app, _ := isolatedService(t)
	ctx := context.Background()
	const a = "mqtts://fixture-a.invalid:8883"
	const b = "mqtt://fixture-b.invalid:1883"
	call := func(url, user, password string, cleanup bool, want string) {
		t.Helper()
		_, rev, err := app.api.config.record(ctx, "integrations")
		if err != nil {
			t.Fatal(err)
		}
		q := `{"version":1,"method":"config.get","args":{"module":"integrations"}}`
		if url != "" {
			q = fmt.Sprintf(`{"version":1,"method":"config.set","args":{"module":"integrations","revision":%q,"config":{"mqtt":{"enabled":true,"url":%q,"username":%q,"password":%q,"cleanup":%t}}}}`, rev, url, user, password, cleanup)
		}
		buf := app.api.response(ctx, []byte(q), url != "")
		if strings.Contains(string(buf), "fixture-") {
			t.Errorf("gateway exposed private MQTT fields (write=%t)", url != "")
		}
		var out struct {
			Error string
			Data  struct {
				Config   intConfig
				Revision string
			}
		}
		if json.Unmarshal(buf, &out) != nil || out.Error != want {
			t.Fatalf("error %q, want %q", out.Error, want)
		}
		if want != "" {
			_, after, _ := app.api.config.record(ctx, "integrations")
			if rev != after {
				t.Fatal("rejected write changed configuration")
			}
			return
		}
		m := out.Data.Config.MQTT
		if m.URL != mask || m.Username != mask || m.Password != mask || out.Data.Revision == "" {
			t.Error("expected three masked fields and revision")
		}
	}
	call(a, "fixture-user", "fixture-value", false, "")
	call("", "", "", false, "")
	call(mask, mask, mask, false, "")
	call(b, mask, "", false, "missing_secret")
	call(b, "fixture-next", mask, false, "missing_secret")
	call(mask, "fixture-next", mask, true, "invalid_arguments")
	call(mask, mask, "fixture-next", true, "invalid_arguments")
	call(b, "fixture-next", "fixture-replacement", false, "")
	call(mask, mask, mask, true, "")
	raw, _, _ := app.api.config.record(ctx, "integrations")
	var c intConfig
	if json.Unmarshal(raw, &c) != nil || c.MQTT.Username != "fixture-next" || c.MQTT.Password != "fixture-replacement" || !c.MQTT.Cleanup {
		t.Fatal("masked cleanup did not retain new credentials")
	}
	if canonicalPrivateKey("UserName") || !secretKey("UserName") {
		t.Fatal("case alias not protected")
	}
}
