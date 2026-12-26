package main

import (
	"context"
	"fmt"
	"testing"
)

// Two physical counters share one rollup but have different first sightings.
// Compute the expected tail independently from the original integer prefixes.
func TestRetentionPhysicalCounters(t *testing.T) {
	for _, days := range []int{1, 4, 95, 366, 1826} {
		t.Run(fmt.Sprint(days), func(t *testing.T) {
			st, h := tmpStore(t), newHistory(days)
			for i := int64(0); i < 60; i += 5 {
				o := serviceFrame(t0 + i)
				o.Values = []Value{{"wan", Bytes{551, 121}}, {"i:test", Bytes{551, 121}}}
				o.Entities = map[string]Entity{"i:test": {Key: "i:test", Role: "wan", Seen: o.End}}
				if i == 20 || i == 50 {
					key, b := deviceA, Bytes{501, 107}
					if i == 20 {
						key, b = deviceB, Bytes{203, 41}
					}
					o.Entities[key] = Entity{Key: key, Role: "device", Seen: o.End}
					o.Values = append(o.Values, Value{key, b})
				}
				if !h.record(o) {
					t.Fatal(i)
				}
			}
			if days == 4 {
				checkedF01(t, st.check())
				checkedF01(t, st.saveShards(h, t0, h.last()))
				cold := newHistory(days)
				st = &Store{dir: st.dir, limit: st.limit}
				checkedF01(t, st.load(cold, t0+h.retention+15))
				q, err := newRuntime(cold.snapshot, nil).dashboard(context.Background(), Query{t0 + 50, t0 + 60, deviceA})
				if err != nil || q.Total != (Bytes{501, 107}) || q.Covered != 10 {
					t.Fatal("shard recovery", q, err)
				}
			} else {
				checkedF01(t, st.save(h.checkpoint(), h.last(), false))
			}
			now := t0 + h.retention
			h.age(now)
			frozen := h.snapshot()
			check := func(h *History, cut int64) {
				t.Helper()
				if h.first() != t0+cut || h.entities[deviceA].First != t0+50 || h.entities[deviceB].First != t0+20 {
					t.Fatalf("cut %d: inconsistent evidence %d %+v", cut, h.first()-t0, h.entities)
				}
				r := newRuntime(h.snapshot, nil)
				var total Bytes
				for _, tc := range []struct {
					key      string
					first    int64
					down, up uint64
				}{
					{deviceA, 50, 501, 107}, {deviceB, 20, 203, 41}, {"wan", 0, 6612, 1452}, {"i:test", 0, 6612, 1452},
				} {
					start := max(cut, tc.first)
					tail := func(n uint64) uint64 { return n - n*uint64(start-tc.first)/uint64(60-tc.first) }
					want := Bytes{tail(tc.down), tail(tc.up)}
					got, err := r.dashboard(context.Background(), Query{t0, t0 + 60, tc.key})
					if err != nil || got.Total != want || got.Covered != 60-start {
						t.Fatalf("cut=%d %s got %v/%d want %v/%d err=%v", cut, tc.key, got.Total, got.Covered, want, 60-start, err)
					}
					if tc.first > 0 {
						total.add(want)
					}
				}
				r.SetDevices([]DeviceInfo{{Key: deviceA, Members: []string{deviceA, deviceB}, First: t0 + 20}})
				merged, err := r.dashboard(context.Background(), Query{t0, t0 + 60, deviceB})
				if err != nil || merged.Total != total || merged.Covered != 60-max(cut, int64(20)) {
					t.Fatal(cut, merged, err)
				}
			}
			for cut := int64(0); cut < 60; cut++ {
				h.age(now + cut)
				check(h, cut)
				if cut == 15 || cut == 50 || cut == 55 {
					checkedF01(t, st.maintain(h.checkpoint(), now+cut))
					for boot := 0; boot < 2; boot++ {
						cold := newHistory(days)
						disk := &Store{dir: st.dir, limit: st.limit}
						checkedF01(t, disk.load(cold, now+cut))
						check(cold, cut)
						checkedF01(t, disk.save(cold.checkpoint(), now+cut, false))
						cold.age(now + cut + 1)
						check(cold, cut+1)
					}
				}
			}
			check(frozen, 0)
			h.age(now + 60)
			if h.first() != 0 || h.retentionBase.End != 0 {
				t.Fatal("expired frame retained")
			}
		})
	}
}

func TestRetentionLegacyCounter(t *testing.T) {
	for _, first := range []int64{0, t0, t0 + 60} {
		h := newHistory(4)
		h.entities[deviceA] = Entity{Key: deviceA, Role: "device", First: first, Seen: t0 + 60}
		h.push(0, Frame{t0, t0 + 60, true, []Value{{deviceA, Bytes{501, 103}}}})
		h.trim(t0 + 4*day + 30)
		q := mustQuery(t, h, Query{t0, t0 + 60, deviceA}, t0+4*day+30)
		if q.Total != (Bytes{251, 52}) || q.Covered != 30 {
			t.Fatal(first, q)
		}
	}
}

// A measured counter is evidence even without complete client coverage.
func TestRetentionPartialCoverage(t *testing.T) {
	h := newHistory(4)
	h.entities[deviceA] = Entity{Key: deviceA, Role: "device", First: t0 + 50, Seen: t0 + 60}
	h.push(0, Frame{t0, t0 + 60, false, []Value{{deviceA, Bytes{501, 107}}}})
	h.trim(t0 + h.retention + 49)
	q, err := newRuntime(h.snapshot, nil).dashboard(context.Background(), Query{t0, t0 + 60, deviceA})
	if err != nil || q.Total != (Bytes{501, 107}) || q.Covered != 10 {
		t.Fatal(q.Total, q.Covered, err)
	}
}
