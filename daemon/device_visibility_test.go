package main

import (
	"context"
	"testing"
	"time"
)

func TestDeviceRollbackVisibility(t *testing.T) {
	r, b, h := deviceFixture()
	sys := new(systemService)
	sys.options.Store(&systemConfig{Interval: 5})
	ctx := context.Background()
	for _, at := range []int64{1995, 2000} {
		s := deviceTick(at, Value{deviceA, Bytes{10, 0}}, Value{deviceB, Bytes{20, 0}})
		r.latest = s
		h.add(s.Frame)
		b.sample(r, s)
	}
	check := func(now int64, n int, online bool) {
		t.Helper()
		r.now = func() time.Time { return time.Unix(now, 0) }
		result, err := sys.read(ctx, r, "summary", []byte(`{"zone":"UTC"}`))
		if err != nil {
			t.Fatal(err)
		}
		count := result.(map[string]any)["online"].(*int)
		if online && (count == nil || *count != n) || !online && count != nil {
			t.Errorf("at %d unexpected summary online, want known=%v", now, online)
		}
		for _, target := range []string{"devices", deviceB} {
			d, err := r.dashboard(ctx, Query{1990, 2000, target})
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range d.Rows {
				if row.Role == "device" && (row.Present != online || row.Seen > now || row.First > now) {
					t.Errorf("at %d %+v", now, row)
				}
			}
			if target == "devices" && (d.Total.Down != 60 || len(d.Rows) != n) {
				t.Fatalf("history changed: %+v", d)
			}
		}
	}
	check(2000, 2, true)
	deviceGroupOp(t, b, r, "merge")
	check(2000, 1, true)
	check(1999, 1, false)
	check(1000, 1, false)
	// During observe the new sample is visible before the device book is published.
	r.latest = deviceTick(1000)
	check(1999, 1, false)
	r.latest = deviceTick(2000)
	if allocs := testing.AllocsPerRun(100, func() {
		devices, future, valid := r.deviceStatus(1999)
		if !future || !valid || len(devices) != 1 {
			t.Fatal("inconsistent device snapshot")
		}
	}); allocs != 0 {
		t.Errorf("device status allocated %v times per read", allocs)
	}
	deviceGroupOp(t, b, r, "split")
	check(1999, 2, false)
	check(2000, 2, true)
	if b.prev != 2000 || b.records[deviceB].Clock.Online != 5 {
		t.Fatal("read changed clock")
	}
}
