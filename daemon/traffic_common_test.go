package main

import (
	"context"
	"testing"
)

func TestTrafficCommonWAN(t *testing.T) {
	r, _, h := deviceFixture()
	h.entities[deviceA] = Entity{Key: deviceA, First: 107, Role: "device"}
	h.tiers[2] = []Frame{
		{100, 111, true, []Value{{"wan", Bytes{101, 23}}, {"router", Bytes{10, 1}}, {deviceA, Bytes{105, 4}}, {"unattributed", Bytes{33, 11}}, {"ipv6", Bytes{22, 11}}, {"s:tcp:443:443:192.168.1.2", Bytes{88, 88}}}},
		{111, 120, false, []Value{{"wan", Bytes{900, 900}}, {"router", Bytes{9, 9}}}},
		{120, 130, true, []Value{{"wan", Bytes{200, 200}}}},
		{130, 140, true, []Value{{"router", Bytes{100, 100}}}},
		{140, 150, true, []Value{{"wan", Bytes{}}, {"router", Bytes{10, 20}}}},
	}
	type result struct {
		CommonWAN  *trafficMeter
		Difference trafficBucket
		Meters     map[string]trafficMeter
		History    []trafficBucket
	}
	read := func(a, b int64) result {
		t.Helper()
		var d result
		if err := r.Read(context.Background(), "traffic.diagnostics", map[string]int64{"from": a, "to": b}, &d); err != nil || d.CommonWAN == nil {
			t.Fatalf("[%d,%d) commonWAN=%v err=%v", a, b, d.CommonWAN, err)
		}
		if d.CommonWAN.Seconds != d.Difference.Seconds {
			t.Fatal(d)
		}
		return d
	}
	d := read(103, 147)
	if *d.CommonWAN != (trafficMeter{Bytes{74, 17}, 15}) || d.Meters["wan"] != (trafficMeter{Bytes{1174, 1117}, 34}) || d.Meters["unattributed"] != (trafficMeter{Bytes{24, 8}, 8}) || d.Difference.Down != -46 || d.Difference.Up != -2 {
		t.Fatalf("%+v %+v", *d.CommonWAN, d)
	}
	var sum trafficMeter
	for _, b := range d.History {
		part := read(b.From, b.To)
		if part.Difference != b {
			t.Fatal(part, b)
		}
		sum.add(part.CommonWAN.Bytes)
		sum.Seconds += part.CommonWAN.Seconds
	}
	if sum != *d.CommonWAN {
		t.Fatal(sum, *d.CommonWAN)
	}
	for _, span := range [][2]int64{{111, 140}, {150, 160}} {
		if v := read(span[0], span[1]); *v.CommonWAN != (trafficMeter{}) {
			t.Fatal(v)
		}
	}
	if zero := read(140, 150); *zero.CommonWAN != (trafficMeter{Seconds: 10}) || zero.Difference.Down != -10 {
		t.Fatal(zero)
	}
}
