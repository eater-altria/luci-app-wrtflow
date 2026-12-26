package main

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestAlertProtectedFrames(t *testing.T) {
	const key = "d:02:00:00:00:00:01"
	const boundary int64 = 1788480000
	h := newHistory(90)
	h.setBudget(2, 1)
	h.entities[key] = Entity{Key: key, Role: "device", Seen: boundary + 5}
	for i, b := range []uint64{940, 60} {
		end := boundary + int64(i)*5
		if !h.add(Frame{end - 5, end, true, []Value{{key, Bytes{Down: b}}, {"wan", Bytes{Down: b}}}}) {
			t.Fatal("frame")
		}
	}
	if len(h.reserve) != 1 {
		t.Fatal("expected a protected frame")
	}
	check := func(stage string, history *History) {
		now := boundary + 5
		e := alertEval{ctx: context.Background(), h: history.snapshot(), t: time.Unix(now, 0), devices: []DeviceInfo{{Key: key, Members: []string{key}, Group: "home"}}, meters: map[string]alertMeter{}, cache: map[alertSpan]alertBin{}}
		rules := []alertRule{}
		for _, target := range []string{"wan", key, "g:home"} {
			rules = append(rules, alertRule{Target: target, Conditions: []alertCondition{{Metric: "bytes", Direction: "down", Window: "24h", Threshold: 1000}}})
		}
		e.aggregate(rules)
		for _, q := range rules {
			raw := q.Target
			if raw == "g:home" {
				raw = key
			}
			result, err := history.query(Query{now - 86400, now, raw}, Status{}, now)
			if err != nil || result.Total.Down != 1000 || result.Covered != 10 {
				t.Fatalf("%s %s query %v %v %d", stage, raw, err, result.Total, result.Covered)
			}
			bin := e.bin(q.Target, now-86400, now)
			if yes, known := e.match(q); !yes || !known || bin.b != result.Total || bin.seconds != result.Covered {
				t.Errorf("%s %s alert=%+v matched=%v known=%v", stage, q.Target, bin, yes, known)
			}
		}
	}
	check("pressure", h)
	store := &Store{dir: t.TempDir(), limit: 16 * MiB}
	store.syncDir = func(string) error { return os.ErrInvalid }
	if err := store.save(h.checkpoint(), h.last(), false); err == nil {
		t.Fatal("expected directory sync failure")
	}
	check("failed", h)
	store.syncDir = nil
	if err := store.save(h.checkpoint(), h.last(), false); err != nil {
		t.Fatal(err)
	}
	check("saved", h)
	cold := newHistory(90)
	if err := (&Store{dir: store.dir, limit: store.limit}).load(cold, h.last()); err != nil {
		t.Fatal(err)
	}
	check("reloaded", cold)
}
