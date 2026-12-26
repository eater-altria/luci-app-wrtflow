package main

import (
	"context"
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
