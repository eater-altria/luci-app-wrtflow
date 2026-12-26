package main

import (
	"context"
	"fmt"
	"testing"
	"time"
)

type b16Pair struct {
	Name, Logical, Carrier, Source string
	Session, Underlay              trafficMeter
}
type b16Diagnostics struct {
	PPPoE      []b16Pair
	Issues     []Issue
	Meters     map[string]trafficMeter
	Difference trafficBucket
	CommonWAN  trafficMeter
}

func b16WAN() WANState {
	return WANState{Name: "wan", Known: true, Up: true, Protocol: "pppoe", Device: "pppoe-wan", Carrier: "eth0.35", CounterDevice: "pppoe-wan"}
}
func b16Read(t *testing.T, h *History, wans []WANState, from, to int64) b16Diagnostics {
	t.Helper()
	r := newRuntime(nil, nil)
	views := 0
	r.readView = func(context.Context) (*History, Status, error) { views++; return h, Status{}, nil }
	r.now = func() time.Time { return time.Unix(to, 0) }
	r.latest = Sample{Valid: true, Telemetry: Telemetry{WANs: wans}}
	r.latest.End = to
	var d b16Diagnostics
	if err := r.Read(context.Background(), "traffic.diagnostics", map[string]int64{"from": from, "to": to}, &d); err != nil || views != 1 {
		t.Fatal(err, views)
	}
	return d
}
func (d b16Diagnostics) gaps() int {
	n := 0
	for _, i := range d.Issues {
		if i.Code == "pppoe_gap" {
			n++
		}
	}
	return n
}

func TestTrafficCompareCommon(t *testing.T) {
	h := newHistory(7)
	h.tiers[2] = []Frame{
		{100, 111, false, []Value{{"i:pppoe-wan", Bytes{101, 23}}, {"i:eth0.35", Bytes{200, 12}}}},
		{111, 120, true, []Value{{"i:pppoe-wan", Bytes{1 << 30, 1 << 32}}, {"wan", Bytes{101, 30}}, {"router", Bytes{102, 31}}}},
		{120, 130, true, []Value{{"i:eth0.35", Bytes{1 << 32, 1 << 30}}}},
		{140, 150, false, []Value{{"i:eth0.35", Bytes{}}, {"i:pppoe-wan", Bytes{}}}},
	}
	d := b16Read(t, h, []WANState{b16WAN()}, 103, 147)
	want := b16Pair{"wan", "pppoe-wan", "eth0.35", "logical", trafficMeter{Bytes{74, 17}, 15}, trafficMeter{Bytes{146, 9}, 15}}
	if len(d.PPPoE) != 1 || d.PPPoE[0] != want || d.gaps() != 0 {
		t.Fatalf("pairs=%+v want %+v", d.PPPoE, want)
	}
	if d.CommonWAN != (trafficMeter{Bytes{101, 30}, 9}) || d.Difference != (trafficBucket{103, 147, 9, -1, -1}) || d.Meters["wan"] != d.CommonWAN {
		t.Fatal(d)
	}
	for _, span := range [][3]int64{{111, 140, 0}, {140, 150, 10}} {
		pair := b16Read(t, h, []WANState{b16WAN()}, span[0], span[1]).PPPoE[0]
		if pair.Session != (trafficMeter{Seconds: span[2]}) || pair.Underlay != pair.Session {
			t.Fatal(pair)
		}
	}
}

func TestTrafficCompareGap(t *testing.T) {
	for _, tc := range []struct {
		x, y uint64
		want int
	}{
		{0, 0, 0}, {131071, 0, 0}, {0, 131072, 1}, {1000000, 850001, 0}, {850000, 1000000, 1}, {1000001, 850001, 0},
		{^uint64(0), ^uint64(0) - 200000, 0}, {0, ^uint64(0), 1},
	} {
		h := newHistory(7)
		h.tiers[2] = []Frame{{100, 105, false, []Value{{"i:eth0.35", Bytes{0, tc.y}}, {"i:pppoe-wan", Bytes{0, tc.x}}}}}
		if d := b16Read(t, h, []WANState{b16WAN()}, 100, 105); d.gaps() != tc.want {
			t.Errorf("%+v issues=%+v", tc, d.Issues)
		}
	}
}

func TestTrafficCompareMapping(t *testing.T) {
	w := b16WAN()
	b := w
	b.Name, b.Device, b.CounterDevice = "wan2", "ppp1", "eth0.35"
	h := newHistory(7)
	h.tiers[2] = []Frame{{100, 105, false, []Value{{"i:eth0.35", Bytes{500000, 300000}}, {"i:ppp1", Bytes{0, 2}}, {"i:pppoe-wan", Bytes{1, 0}}, {"i:old", Bytes{9, 9}}}}}
	d := b16Read(t, h, []WANState{w, b, b}, 100, 105)
	if len(d.PPPoE) != 2 || d.PPPoE[0].Session.Down != 1 || d.PPPoE[1].Session.Up != 2 || d.PPPoE[1].Source != "carrier" || d.PPPoE[1].Underlay != d.PPPoE[0].Underlay || d.gaps() != 1 {
		t.Fatal(d)
	}
	for _, source := range []string{"", "old"} {
		w.CounterDevice = source
		pair := b16Read(t, h, []WANState{w}, 100, 105).PPPoE[0]
		if pair.Source != "unavailable" || pair.Session.Down != 1 || pair.Underlay.Down != 500000 {
			t.Fatal(pair)
		}
	}
	for _, field := range []string{"dhcp", "loopback", "same", "missing", "invalid"} {
		v := w
		switch field {
		case "dhcp":
			v.Protocol = "dhcp"
		case "loopback":
			v.Carrier = "lo"
		case "same":
			v.Carrier = v.Device
		case "missing":
			v.Carrier = ""
		case "invalid":
			v.Device = "../bad"
		}
		if got := b16Read(t, h, []WANState{v}, 100, 105); len(got.PPPoE) != 0 || got.gaps() != 0 {
			t.Fatal(field, got)
		}
	}
	var many []WANState
	for i := 0; i < 12; i++ {
		v := w
		v.Name = fmt.Sprintf("wan%d", i)
		many = append(many, v)
	}
	if n := len(b16Read(t, h, many, 100, 105).PPPoE); n != 8 {
		t.Fatal(n)
	}
}

func TestTrafficCompareYearAndRetention(t *testing.T) {
	midnight := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	h := newHistory(1)
	h.push(2, Frame{midnight - 8, midnight + 5, false, []Value{{"i:eth0.35", Bytes{31, 41}}, {"i:pppoe-wan", Bytes{29, 37}}}})
	read := func(from, to int64) b16Pair {
		return b16Read(t, h, []WANState{b16WAN()}, midnight+from, midnight+to).PPPoE[0]
	}
	whole, left, right := read(-6, 3), read(-6, 0), read(0, 3)
	if whole.Session != (trafficMeter{Bytes{20, 26}, 9}) || whole.Underlay != (trafficMeter{Bytes{22, 28}, 9}) {
		t.Fatal(whole)
	}
	for _, m := range [][3]trafficMeter{{whole.Session, left.Session, right.Session}, {whole.Underlay, left.Underlay, right.Underlay}} {
		sum := m[1]
		sum.add(m[2].Bytes)
		sum.Seconds += m[2].Seconds
		if sum != m[0] {
			t.Fatal(m)
		}
	}
	tail := read(-3, 5)
	h.trim(midnight + day - 5)
	h.trim(midnight + day - 3)
	if got := read(-8, 5); got != tail || got.Session.Seconds != 8 {
		t.Fatal(got, tail)
	}
}

func TestTrafficCompareWindowGap(t *testing.T) {
	h := newHistory(1)
	h.tiers[2] = []Frame{
		{100, 105, false, []Value{{"i:eth0.35", Bytes{131072, 0}}, {"i:pppoe-wan", Bytes{}}}},
		{105, 110, false, []Value{{"i:pppoe-wan", Bytes{131072, 0}}, {"i:eth0.35", Bytes{}}}},
	}
	for _, tc := range [][3]int64{{100, 105, 1}, {100, 104, 0}, {105, 110, 1}, {100, 110, 0}} {
		if d := b16Read(t, h, []WANState{b16WAN()}, tc[0], tc[1]); d.gaps() != int(tc[2]) {
			t.Fatal(tc, d)
		}
	}
}

func b16Load(n int) ([]WANState, []Value) {
	var wans []WANState
	var values []Value
	for i := 0; i < n; i++ {
		w := b16WAN()
		w.Name = fmt.Sprintf("dsl%d", i)
		w.Device = fmt.Sprintf("ppp%d", i)
		w.Carrier = fmt.Sprintf("eth0.%d", i)
		w.CounterDevice = w.Carrier
		wans = append(wans, w)
		values = append(values, Value{"i:" + w.Device, Bytes{uint64(i + 1), 1}}, Value{"i:" + w.Carrier, Bytes{uint64(i + 9), 2}})
	}
	return wans, values
}

func TestTrafficCompareEight(t *testing.T) {
	wans, values := b16Load(8)
	h := newHistory(7)
	h.tiers[2] = []Frame{{100, 105, false, values}, {105, 110, false, values[:15]}}
	d := b16Read(t, h, wans, 100, 110)
	if len(d.PPPoE) != 8 {
		t.Fatal(d)
	}
	for i, p := range d.PPPoE {
		n := uint64(2)
		if i == 7 {
			n = 1
		}
		if p.Session.Down != uint64(i+1)*n || p.Underlay.Down != uint64(i+9)*n || p.Session.Seconds != int64(5*n) || p.Session.Seconds != p.Underlay.Seconds {
			t.Fatal(i, p)
		}
	}
}

func BenchmarkTrafficCompare(b *testing.B) {
	wans, values := b16Load(8)
	for _, frames := range []int{96, 4096} {
		h := newHistory(7)
		for i := int64(0); i < int64(frames); i++ {
			h.tiers[2] = append(h.tiers[2], Frame{100 + 5*i, 105 + 5*i, false, values})
		}
		r := newRuntime(func() *History { return h }, nil)
		cfg := new(trafficSettings)
		raw := []byte(fmt.Sprintf(`{"from":100,"to":%d}`, 100+frames*5))
		for _, count := range []int{0, 1, 8} {
			r.latest.Telemetry.WANs = wans[:count]
			b.Run(fmt.Sprintf("frames=%d/pairs=%d", frames, count), func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if _, err := cfg.readTraffic(context.Background(), r, "diagnostics", raw); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
