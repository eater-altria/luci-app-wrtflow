package main

import (
	"context"
	"encoding/json"
	"testing"
)

func TestDashboardIconFromCurrentOwner(t *testing.T) {
	app, _ := isolatedService(t)
	app.server.publish(app.r, serviceFrame(t0), 5, true)
	const member = "d:02:00:00:00:00:01"
	const primary = "d:02:00:00:00:00:02"
	b := &deviceBook{records: map[string]*deviceRecord{
		member:  {First: t0, Last: t0 + 5, Parent: primary, Profile: deviceProfile{Icon: "smartphone"}},
		primary: {First: t0, Last: t0 + 5, Profile: deviceProfile{Kind: "server", Icon: "lightbulb"}},
	}}
	for _, icon := range []string{"lightbulb", "server", ""} {
		b.publish(app.r)
		for _, target := range []string{"wan", "devices", primary, member} {
			v, err := app.r.dashboard(context.Background(), Query{t0, t0 + 10, target})
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(v.Rows)
			if err != nil {
				t.Fatal(err)
			}
			var rows []struct{ Role, Key, Icon string }
			if err = json.Unmarshal(data, &rows); err != nil {
				t.Fatal(err)
			}
			seen := 0
			for _, row := range rows {
				if row.Role == "device" {
					seen++
					if row.Icon != icon {
						t.Errorf("icon for target %s was %q, expected %q", target, row.Icon, icon)
					}
				} else if row.Icon != "" {
					t.Error("icon leaked to non-device")
				}
			}
			if seen != 1 {
				t.Errorf("target %s devices %d", target, seen)
			}
		}
		if b.records[primary].Profile.Icon != "" {
			b.records[primary].Profile.Icon = ""
		} else {
			b.records[primary].Profile.Kind = ""
		}
	}
}
