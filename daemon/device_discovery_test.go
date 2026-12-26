package main

import (
	"context"
	"encoding/json"
	"testing"
)

func TestDevicePhysicalDiscovery(t *testing.T) {
	for _, tc := range []struct {
		name              string
		first, seen, want int64
		key               string
	}{
		{"prior discovery", 105, 120, 105, deviceA},
		{"counter start", 115, 120, 115, deviceA},
		{"legacy", 0, 120, 120, deviceA},
		{"negative", -1, 120, 120, deviceA},
		{"future", 121, 120, 120, deviceA},
		{"after observation", 119, 118, 120, deviceA},
		{"different key", 105, 120, 120, deviceB},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, b, _ := deviceFixture()
			s := deviceTick(120, Value{deviceA, Bytes{1, 0}})
			s.Entities = map[string]Entity{deviceA: {Key: tc.key, First: tc.first, Seen: tc.seen}}
			b.sample(r, s)
			d := b.records[deviceA]
			if d.First != tc.want || d.Last != 120 || d.active != 120 || d.Clock.Online != 0 || r.Devices()[0].First != tc.want {
				t.Fatal(d)
			}
		})
	}
}

func TestDeviceDiscoveryCorrectsMemberOnly(t *testing.T) {
	r, b, _ := deviceFixture()
	b.sample(r, deviceTick(120, Value{deviceA, Bytes{1, 0}}, Value{deviceB, Bytes{2, 0}}))
	deviceGroupOp(t, b, r, "merge")
	before := b.views(120, true)[0]
	for _, first := range []int64{105, 115} {
		s := deviceTick(125 + (first - 105))
		s.Entities = map[string]Entity{deviceB: {Key: deviceB, First: first, Seen: s.End}}
		b.sample(r, s)
	}
	v := b.views(135, true)[0]
	if v.First != 105 || v.Last != 120 || v.Revision != before.Revision || b.records[deviceB].active != 120 || b.records[deviceA].First != 120 {
		t.Fatal(v)
	}
	raw, err := json.Marshal(b.snapshot())
	if err != nil || b.restore(raw) != nil {
		t.Fatal("restore")
	}
	deviceGroupOp(t, b, r, "split")
	if b.records[deviceA].First != 120 || b.records[deviceB].First != 105 || b.records[deviceB].Last != 120 {
		t.Fatal("member evidence changed")
	}
}

func TestDeviceDiscoveryIdleCoverage(t *testing.T) {
	a, c := isolatedService(t)
	start := t0 + 1180
	const key = "d:02:00:00:00:00:01"
	check := func(s *service) {
		t.Helper()
		q, err := s.r.dashboard(context.Background(), Query{start + 10, start + 15, key})
		if err != nil || q.Covered != 5 || q.Total != (Bytes{}) {
			t.Fatalf("coverage=%d bytes=%v err=%v", q.Covered, q.Total, err)
		}
		p := analyticsFixture(t, s.r, analyticsArgs{analyticsRange: analyticsRange{start + 10, start + 15}, Zone: "UTC", BillDay: 1, Keys: []string{key}})
		if len(p.Devices) != 1 || p.Devices[0].Covered != 5 || len(p.Lines) != 2 || p.Lines[1].Points[0][4] != 5 {
			t.Fatal("missing idle interval", p.Devices, p.Lines)
		}
	}
	for i := int64(0); i < 4; i++ {
		o := serviceFrame(start + 5*i)
		switch i {
		case 0:
			o.Clients = false
		case 1, 2:
			o.Entities = nil
			o.Values = o.Values[1:]
		case 3:
			// Supply the physical discovery evidence at the Observation boundary.
			e := o.Entities[key]
			e.First = start + 5
			e.IP = ""
			o.Entities[key] = e
		}
		a.server.publish(a.r, o, 5, true)
		if i >= 2 {
			check(a)
		}
	}
	if d := a.r.Devices()[0]; d.First != start+5 || d.Last != start+20 {
		t.Fatal(d)
	}
	check(restartF10(t, a, c))
}
