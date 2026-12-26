package main

import (
	"math"
	"testing"
	"time"
)

func TestTrafficDefaultCounterBounds(t *testing.T) {
	const ceiling = 625_000_000_000
	old := Link{Index: "5", IfLink: "1", Lower: []string{"eth0"}, Role: "wan", Up: true, RX: 100, TX: 10}
	for _, tc := range []struct {
		name    string
		elapsed time.Duration
		rx, tx  uint64
		valid   bool
	}{
		{"idle", time.Second, 0, 0, true},
		{"full duplex", 5 * time.Second, ceiling, ceiling, true},
		{"one byte over", 5 * time.Second, ceiling + 1, 1, false},
		{"upload spike", 5 * time.Second, 0, 1_000_000_000_000, false},
		{"longer valid interval", 8 * time.Second, 1_000_000_000_000, 0, true},
		{"scheduler tolerance", maxCounterElapsed, 2062500000000, 1, true},
		{"late", maxCounterElapsed + 1, 1, 0, false},
		{"zero", 0, 0, 0, false},
		{"backwards", -time.Second, 1, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur := old
			cur.RX += tc.rx
			cur.TX += tc.tx
			got, ok := measuredLink(old, cur, counterLimit{}, tc.elapsed)
			want := Bytes{}
			if tc.valid {
				want = Bytes{tc.rx, tc.tx}
			}
			if ok != tc.valid || got != want {
				t.Errorf("link: %v %v", got, ok)
			}
			for _, delta := range []uint64{tc.rx, tc.tx} {
				if n, valid := (counterLimit{}).delta(0, delta, tc.elapsed); valid != (tc.elapsed > 0 && tc.elapsed <= maxCounterElapsed && delta <= uint64(tc.elapsed)*125) || !valid && n != 0 {
					t.Errorf("delta %d: %d %v", delta, n, valid)
				}
			}
		})
	}
	for _, maxValue := range []uint64{math.MaxUint32, math.MaxUint64} {
		prev, cur := old, old
		prev.RX = maxValue
		cur.RX = 1
		if _, ok := measuredLink(prev, cur, counterLimit{}, time.Second); ok {
			t.Fatal("unknown wrap", maxValue)
		}
	}
	for _, change := range []func(*Link){
		func(l *Link) { l.Index = "6" }, func(l *Link) { l.Up = false }, func(l *Link) { l.Role = "lan" }, func(l *Link) { l.IfLink = "2" }, func(l *Link) { l.Lower = []string{"eth1"} },
	} {
		cur := old
		change(&cur)
		if _, ok := measuredLink(old, cur, counterLimit{}, time.Second); ok {
			t.Fatal("identity changed", cur)
		}
	}
	cur := old
	cur.TX += 125001
	if _, ok := measuredLink(old, cur, counterLimit{64, 1}, time.Second); ok {
		t.Fatal("configured ceiling ignored")
	}
}

func TestTrafficDefaultCounterHistory(t *testing.T) {
	h := newHistory(7)
	var s Sampler
	const base = uint64(3_000_000_000_000)
	for i, rx := range []uint64{base, base + 10, base + 10 + 1_000_000_000_000, base + 13 + 1_000_000_000_000, 2, 9, 12, 16} {
		start := t0 + int64(i)*5
		o := Observation{Frame: Frame{Start: start, End: start + 5}, Entities: map[string]Entity{}}
		if i != 0 {
			s.linksAt = time.Now().Add(-5 * time.Second)
		}
		if i == 6 {
			s.linksAt = time.Now().Add(-time.Minute)
		}
		s.interfaces(&o, nil, []Network{{L3: "eth0"}, {L3: "eth1"}}, map[string]Link{
			"eth0": {Index: "1", Role: "wan", Up: true, RX: rx},
			"eth1": {Index: "2", Role: "wan", Up: true, TX: uint64(i)},
		})
		bad := i == 2 || i == 4 || i == 6
		if o.Telemetry.Partial != bad || bad && (len(o.Telemetry.Issues) != 1 || o.Telemetry.Issues[0].Code != "counter_reset") {
			t.Errorf("sample %d: %+v", i, o)
		}
		if !h.record(o) {
			t.Fatal(i)
		}
	}
	for key, want := range map[string]Bytes{"wan": {24, 4}, "i:eth0": {24, 0}, "i:eth1": {0, 6}} {
		got := mustQuery(t, h, Query{t0, t0 + 40, key}, t0+40)
		seconds := int64(20)
		if key == "i:eth1" {
			seconds = 30
		}
		if got.Covered != seconds || got.Total != want {
			t.Errorf("%s: coverage=%d bytes=%+v", key, got.Covered, got.Total)
		}
	}
}
