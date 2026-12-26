package main

import (
	"errors"
	"fmt"
	"math"
	"testing"
)

const t0 = int64(20700) * day
const hostA = "d:02:01:02:03:04:05"
const hostB = "d:02:01:02:03:04:06"

func mustQuery(t *testing.T, h *History, q Query, now int64) Result {
	t.Helper()
	r, err := h.query(q, Status{}, now)
	if err != nil {
		t.Fatal(err)
	}
	var sum Bytes
	var covered int64
	for _, p := range r.Series {
		if p[0] >= p[1] || p[4] > p[1]-p[0] || p[4] < 0 {
			t.Fatal("invalid chart bin", p)
		}
		sum.add(Bytes{uint64(p[2]), uint64(p[3])})
		covered += p[4]
	}
	if sum != r.Total || covered != r.Covered || len(r.Series) > 181 {
		t.Fatalf("chart disagrees: %v %v %d %d %d", sum, r.Total, covered, r.Covered, len(r.Series))
	}
	return r
}

func sampleHistory() *History {
	h := newHistory(90)
	for _, k := range []string{hostA, hostB, "i:br-lan", "i:eth0"} {
		h.entities[k] = Entity{Key: k, Seen: t0 + 10}
	}
	return h
}

func testFrame(start int64) Frame {
	v := []Value{{"i:eth0", Bytes{111, 22}}, {"i:br-lan", Bytes{110, 20}}, {"wan", Bytes{105, 20}}, {hostA, Bytes{51, 9}}, {hostB, Bytes{53, 11}}}
	return Frame{Start: start, End: start + 5, Clients: true, Values: v}
}

func TestTimeSlices(t *testing.T) {
	for _, n := range []uint64{0, 1, 13423, 4294967802, math.MaxUint64 - 1} {
		b := Bytes{n, n}
		var all Bytes
		for i := int64(0); i < 900; i++ {
			all.add(b.part(i, i+1, 900))
		}
		if all != b {
			t.Fatalf("split lost bytes: %v / %v", all, b)
		}
	}
	h := sampleHistory()
	h.add(testFrame(t0))
	h.add(testFrame(t0 + 5))
	h.add(testFrame(t0 + 20))
	for target, want := range map[string]Bytes{"wan": {315, 60}, "devices": {312, 60}, hostA: {153, 27}, "i:br-lan": {330, 60}} {
		r := mustQuery(t, h, Query{-60, 0, target}, h.last())
		if r.Total != want || r.Covered != 15 || r.Series[2][4] != 0 || r.CurrentSeconds != 5 {
			t.Fatalf("%s totals or gap: %#v", target, r)
		}
	}
	r := mustQuery(t, h, Query{t0 + 1, t0 + 8, "devices"}, h.last())
	var sum Bytes
	for _, row := range r.Rows {
		if row.Key == hostA || row.Key == hostB {
			sum.add(row.Bytes)
		}
	}
	if sum != r.Total {
		t.Fatalf("device sum mismatch: got %v want %v", r.Total, sum)
	}
	if h.add(testFrame(t0 + 20)) {
		t.Fatal("duplicate frame counted")
	}
	if h.add(Frame{Start: t0 + 25, End: t0 + 999}) {
		t.Fatal("large clock jump accepted")
	}
	if r = mustQuery(t, h, Query{t0 - 3600, t0, "wan"}, h.last()); r.Covered != 0 || r.Total != (Bytes{}) {
		t.Fatal("pre-install data invented")
	}
	for _, q := range []Query{{t0, t0, "wan"}, {t0, t0 - 10, "wan"}, {t0 - 94*day, t0, "wan"}, {t0, t0 + 5, "i:unknown"}} {
		if _, err := h.query(q, Status{}, h.last()); err == nil {
			t.Fatal("invalid query accepted", q)
		}
	}
}
func TestInterfaceDirectionAndReset(t *testing.T) {
	links := parseLinks("Inter-\n  lo: 100 2 3 4 5 6 7 8 9 0 0 0 0 0 0 0\n eth0: 5000000001 1 0 0 0 0 0 0 2210 2 0 0 0 0 0 0\n bad line")
	if len(links) != 1 || links["eth0"].RX != 5000000001 {
		t.Fatal(links)
	}
	l1 := Link{Index: "3", Role: "wan", RX: 5000000000, TX: 2000}
	l2 := links["eth0"]
	l2.Index = "3"
	l2.Role = "wan"
	if v, ok := linkDelta(l1, l2); !ok || v != (Bytes{1, 210}) {
		t.Fatal("WAN", v)
	}
	l1.Role, l2.Role = "lan", "lan"
	if v, ok := linkDelta(l1, l2); !ok || v != (Bytes{210, 1}) {
		t.Fatal("LAN", v)
	}
	l2.TX = 12
	if v, _ := linkDelta(l1, l2); v.Up != 1 || v.Down != 12 {
		t.Fatal("reset", v)
	}
	l2.Index = "6"
	if _, ok := linkDelta(l1, l2); ok {
		t.Fatal("replacement NIC must establish a baseline")
	}
}

func TestDualStackMAC(t *testing.T) {
	const mac = "02:01:02:03:04:05"
	a, b, c := Pair{mac, "192.168.1.35"}, Pair{mac, "192.168.1.60"}, Pair{mac, "2001:db8::4"}
	o := Observation{Frame: Frame{Start: t0, End: t0 + 5, Clients: true}, Entities: map[string]Entity{}}
	o.clients(map[Pair]Bytes{a: {500, 12}, b: {400, 5}, c: {200, 1}}, map[Pair]int64{a: 150, b: 160, c: 135}, map[string]Host{mac: {Name: "Laptop"}})
	h := newHistory(1)
	h.record(o)
	r := mustQuery(t, h, Query{-60, 0, hostA}, h.last())
	if r.Total != (Bytes{1100, 18}) || len(r.Rows) != 1 || r.Rows[0].IP != b.IP || r.Rows[0].IPv6 != c.IP || r.Rows[0].Name != "Laptop" {
		t.Fatal(r)
	}
}
func TestTable(t *testing.T) {
	lan := Network{L3: "br-lan", Up: true, IPv4: []Address{{"192.168.1.1", 24}}, IPv6: []Address{{"fe80::1", 64}, {"2001:db8::1", 64}}}
	rules, err := rulesFor(lan)
	if err != nil || len(rules) < 400 {
		t.Fatal(err, rules)
	}
	lan.L3 = "unsafe name"
	if _, err := rulesFor(lan); err == nil {
		t.Fatal("invalid interface passed")
	}
	data := []byte(`{"nftables":[{"table":{"name":"wrtflow","handle":23,"comment":"wrtflow-v1"}},{"chain":{"name":"from_lan"}},{"chain":{"name":"to_lan"}},{"rule":{}},{"rule":{}},{"set":{"name":"up4","elem":[{"elem":{"val":{"concat":["02:01:02:03:04:05","192.168.1.35"]},"counter":{"packets":5,"bytes":5043287377},"expires":900}}]}},{"set":{"name":"down4","elem":[{"elem":{"val":{"concat":["02:01:02:03:04:05","192.168.1.35"]},"counter":{"bytes":1298},"expires":124}}]}}]}`)
	s, err := parseTable(data)
	k := Pair{"02:01:02:03:04:05", "192.168.1.35"}
	if err != nil || !s.Complete || s.Data[k] != (Bytes{1298, 5043287377}) || s.Fresh[k] != 900 {
		t.Fatal(s, err)
	}
	if _, err = parseTable([]byte(`{"nftables":[{"table":{"name":"wrtflow","handle":23}}]}`)); !errors.Is(err, errForeign) {
		t.Fatal("unowned table should be refused")
	}
}

func TestRollups(t *testing.T) {
	h := sampleHistory()
	const end = t0 + 4*day + 1275
	for i := t0; i < end; i += 5 {
		if !h.add(testFrame(i)) {
			t.Fatal(i)
		}
	}
	count := uint64((end - t0) / 5)
	r := mustQuery(t, h, Query{t0, end, "wan"}, end)
	if r.Covered != end-t0 || r.Total != (Bytes{count * 105, count * 20}) || r.Resolution != 900 {
		t.Fatalf("rollup %v resolution %v", r.Total, r.Resolution)
	}
	n := 0
	for i, rows := range h.tiers {
		if len(rows) == 0 {
			t.Fatal("missing tier", i)
		}
		for _, row := range rows {
			n += len(row.Values)
		}
	}
	if n != h.readings {
		t.Fatal("memory accounting", n, h.readings)
	}
	for target, step := range map[string]int64{"wan": 5, hostA: 5, "devices": 5} {
		if r := mustQuery(t, h, Query{-600, 0, target}, end); r.Resolution != step {
			t.Fatal(target, r.Resolution)
		}
	}
}

func Benchmark90DayQuery(b *testing.B) {
	h := newHistory(90)
	var columns []Value
	for i := 0; i < 48; i++ {
		key := fmt.Sprintf("d:%d", i)
		columns = append(columns, Value{key, Bytes{128, 63625}})
		h.entities[key] = Entity{Key: key, Role: "device"}
	}
	for t := t0; t < t0+90*day; t += quarter {
		h.push(0, Frame{t, t + quarter, true, columns})
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.query(Query{-90 * day, 0, "devices"}, Status{}, h.last())
	}
}
