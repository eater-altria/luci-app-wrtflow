package main

import (
	"testing"
	"time"
)

func TestTrafficIntervalTolerance(t *testing.T) {
	elapsed := 15*time.Second + time.Millisecond
	for _, bits := range []int{32, 64} {
		limit := counterLimit{bits, 1}
		old := Link{Index: "1", Role: "wan", RX: 100, TX: 1}
		cur := old
		cur.RX += 1875125
		cur.TX += 10
		if got, ok := measuredLink(old, cur, limit, elapsed); !ok || got != (Bytes{1875125, 10}) {
			t.Errorf("%d-bit low rate rejected: %v %v", bits, got, ok)
		}
		cur.RX++
		if _, ok := measuredLink(old, cur, limit, elapsed); ok {
			t.Errorf("%d-bit physical ceiling ignored", bits)
		}
	}
	for _, tc := range []struct {
		dt   time.Duration
		want bool
	}{
		{elapsed, true}, {16500 * time.Millisecond, true}, {16500*time.Millisecond + 1, false}, {time.Minute, false}, {0, false}, {-time.Second, false},
	} {
		if _, ok := nftDelta(70, 80, tc.dt); ok != tc.want {
			t.Errorf("nft elapsed %s valid=%v", tc.dt, ok)
		}
		if _, ok := (counterLimit{64, 1}).delta(70, 80, tc.dt); ok != tc.want {
			t.Errorf("interface elapsed %s valid=%v", tc.dt, ok)
		}
	}
}

func TestTrafficIntervalPhysicalCeiling(t *testing.T) {
	for _, tc := range []struct {
		dt          time.Duration
		mbps, bytes uint64
	}{
		{15*time.Second + time.Nanosecond, 1, 1875001},
		{16500 * time.Millisecond, 1000000, 2062500000000},
	} {
		l := counterLimit{64, tc.mbps}
		if d, ok := l.delta(0, tc.bytes, tc.dt); !ok || d != tc.bytes {
			t.Fatal(tc, d, ok)
		}
		if _, ok := l.delta(0, tc.bytes+1, tc.dt); ok {
			t.Fatal("excess", tc)
		}
	}
}
