package main

import (
	"context"
	"fmt"
	"testing"
)

func TestDashboardSplitMergedPointRounding(t *testing.T) {
	r, b, h := deviceFixture()
	r.status = func() Status { return Status{} }
	s := deviceTick(107, Value{deviceA, Bytes{1, 9}}, Value{deviceB, Bytes{1, 9}})
	b.sample(r, s)
	h.add(s.Frame)
	deviceGroupOp(t, b, r, "merge")
	for _, key := range []string{deviceA, deviceB, "devices"} {
		for _, left := range []int64{102, 103} {
			full, err := r.dashboard(context.Background(), Query{left, 107, key})
			if err != nil || len(full.Series) != 2 {
				t.Fatal(err, full)
			}
			var sum Bytes
			for _, p := range full.Series {
				q, e := r.dashboard(context.Background(), Query{p[0], p[1], key})
				if e != nil || p[2] != int64(q.Total.Down) || p[3] != int64(q.Total.Up) || p[4] != q.Covered {
					t.Errorf("%s plotted %v standalone %v %v", key, p, q.Total, e)
				}
				sum.add(q.Total)
			}
			if sum != full.Total {
				t.Errorf("sum %v total %v", sum, full.Total)
			}
		}
	}
}

func TestDashboardExcludeUndiscoveredRows(t *testing.T) {
	r, b, h := deviceFixture()
	r.status = func() Status { return Status{} }
	for _, s := range []Sample{deviceTick(105, Value{deviceB, Bytes{80, 0}}), deviceTick(200, Value{deviceA, Bytes{100, 0}})} {
		b.sample(r, s)
		h.add(s.Frame)
	}
	v, err := r.dashboard(context.Background(), Query{100, 105, "devices"})
	if err != nil || len(v.Rows) != 1 || v.Rows[0].Key != deviceB {
		t.Fatalf("historical row leak %v %+v", err, v.Rows)
	}
	// A raw observation can predate the first discovery timestamp.
	v, err = r.dashboard(context.Background(), Query{195, 198, "devices"})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range v.Rows {
		if row.Key == deviceA && row.Down == 60 {
			return
		}
	}
	t.Fatalf("first sample missing %+v", v.Rows)
}

func TestDashboardShiftingColumns(t *testing.T) {
	h := newHistory(90)
	const n = 160
	keys := make([]string, n)
	index := &dashboardIndex{owner: map[string]string{}}
	for i := range keys {
		keys[i] = fmt.Sprintf("d:%04d", i)
		if i%7 == 1 {
			index.owner[keys[i]] = keys[0]
		} else {
			h.entities[keys[i]] = Entity{Key: keys[i], Role: "device", Present: true}
		}
	}
	for _, target := range []string{"wan", "devices", keys[0], keys[89]} {
		frames := newHistory(90)
		frames.entities = h.entities
		var want, latest Bytes
		for f := 0; f < 68; f++ {
			start := t0 + int64(f)*5
			frame := Frame{Start: start, End: start + 5, Clients: true}
			latest = Bytes{}
			var all Bytes
			for i, k := range keys {
				if (i+f)%11 == 0 || f%13 == 0 && i > 35 {
					continue
				}
				v := Bytes{uint64(i*5 + f), uint64(i + f*7)}
				frame.Values = append(frame.Values, Value{k, v})
				all.add(v)
				if target == "devices" || target == "wan" || k == target || index.owner[k] == target {
					want.add(v)
					latest.add(v)
				}
			}
			frame.Values = append(frame.Values, Value{"wan", all})
			if !frames.add(frame) {
				t.Fatal(f)
			}
		}
		result, err := frames.queryContext(context.Background(), Query{t0, t0 + 340, target}, Status{}, t0+340, index)
		if err != nil || result.Total != want || result.Covered != 340 || result.Recent != latest {
			t.Fatal(target, err, result.Total, want, result.Covered, result.Recent, latest)
		}
	}
}

func TestDashboardDiscoveryInsideFrame(t *testing.T) {
	r, _, h := deviceFixture()
	r.SetDevices([]DeviceInfo{{Key: deviceA, Members: []string{deviceA}, First: 1998, State: "online"}})
	h.add(Frame{1993, 2000, true, []Value{{deviceB, Bytes{7, 0}}}})
	for _, test := range [][3]int64{{1993, 1995, 0}, {1993, 1998, 0}, {1993, 2000, 2}, {1999, 2000, 1}} {
		q, err := r.dashboard(context.Background(), Query{test[0], test[1], deviceA})
		if err != nil || q.Covered != test[2] {
			t.Errorf("%v coverage=%d, want %d, %v", test, q.Covered, test[2], err)
		}
		for _, p := range q.Series {
			if want := max(int64(0), p[1]-max(p[0], int64(1998))); p[4] != want {
				t.Errorf("point=%v want %d", p, want)
			}
		}
	}
}

func TestFailedSampleClearsCurrentRatesWithoutLosingHistory(t *testing.T) {
	a, _ := isolatedService(t)
	a.server.publish(a.r, serviceFrame(t0+1190), 4.875, true)
	before := a.r.History()
	a.server.publish(a.r, serviceFrame(t0+1195), 0, false)
	for _, target := range []string{"wan", "devices", "d:02:00:00:00:00:01"} {
		q := Query{-10, 0, target}
		assertResult := func(v Result, err error) {
			if err != nil || v.CurrentSeconds != 0 || v.Recent != (Bytes{}) || v.Total.Down == 0 || v.Covered != 5 {
				t.Errorf("%s current %+v/%g total %+v covered %ds err %v", target, v.Recent, v.CurrentSeconds, v.Total, v.Covered, err)
			}
			for _, row := range v.Rows {
				if row.CurrentSeconds != 0 || row.Recent != (Bytes{}) {
					t.Errorf("stale current for %s", row.Key)
				}
			}
		}
		assertResult(a.r.dashboard(context.Background(), q))
		assertResult(a.r.History().queryContext(context.Background(), q, Status{}, t0+1200, nil))
		if v := mustQuery(t, before, q, t0+1200); v.CurrentSeconds != 4.875 {
			t.Error("older immutable view was modified")
		}
	}
	a.server.publish(a.r, serviceFrame(t0+1195), 5, true)
	v, err := a.r.dashboard(context.Background(), Query{-10, 0, "wan"})
	if err != nil || v.CurrentSeconds != 5 || v.Recent.Down != 550 || v.Total.Down != 1100 {
		t.Errorf("did not recover %+v, %v", v, err)
	}
}
