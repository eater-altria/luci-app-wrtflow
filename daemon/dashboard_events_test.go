package main

import (
	"context"
	"encoding/json"
	"testing"
)

func TestDashboardEventsRespectResolvedWindow(t *testing.T) {
	app, _ := isolatedService(t)
	app.server.publish(app.r, serviceFrame(t0), 5, true)
	app.r.events = []Event{
		{ID: 1, At: t0 - 1, Kind: "earlier"},
		{ID: 2, At: t0, Kind: "system.reboot"},
		{ID: 3, At: t0 + 4, Kind: "wan.down"},
		{ID: 4, At: t0 + 5, Kind: "wan.up"},
		{ID: 5, At: t0 + 1201, Kind: "future"},
	}
	for _, target := range []string{"wan", "devices", "d:02:00:00:00:00:01"} {
		for _, w := range []struct {
			from, to int64
			want     []uint64
		}{
			{-5, 0, []uint64{2, 3}},
			{t0 + 5, t0 + 1300, []uint64{4}},
			{t0 + 6, t0 + 1300, []uint64{}},
		} {
			v, err := app.r.dashboard(context.Background(), Query{w.from, w.to, target})
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(v)
			var data struct{ Events []Event }
			if json.Unmarshal(raw, &data) != nil || data.Events == nil || len(data.Events) != len(w.want) {
				t.Errorf("%s window %+v, unexpected events %+v", target, w, data.Events)
				continue
			}
			for i, id := range w.want {
				if id != data.Events[i].ID {
					t.Fatalf("got %+v", data.Events)
				}
			}
		}
	}
	got, err := app.server.h.query(Query{t0, t0 + 5, "wan"}, Status{}, t0+10)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(got)
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields["events"] != nil {
		t.Error("legacy query exposed events")
	}
}
