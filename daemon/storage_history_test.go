package main

import "testing"

func TestStorageLongHistory(t *testing.T) {
	h := newHistory(3000)
	h.entities = sampleHistory().entities
	for i := t0; i < t0+120; i += 5 {
		if i == t0+60 {
			continue
		}
		f := testFrame(i)
		if i == t0+20 {
			f.Values[2].Down = 1000
			f.Values[3].Down = 2000
		}
		if i == t0+30 {
			f.Values[2].Up = 500
			f.Values[4].Down = 1500
		}
		h.add(f)
	}
	copy := h.snapshot()
	for i, age := range []int64{hour, day, 90 * day, 365 * day, 1825 * day} {
		h.age(t0 + age + 120)
		if len(h.tiers[4-i]) == 0 {
			t.Fatal(i)
		}
		r := mustQuery(t, h, Query{t0, t0 + 120, "wan"}, t0+age+120)
		if r.Covered != 115 || r.Total.Down != 22*105+1000 {
			t.Fatal(r)
		}
		d, u, a, b := h.peak(t0, t0+120, "wan")
		if d != 200 || u != 100 || a != t0+20 || b != t0+30 {
			t.Fatal(d, u, a, b)
		}
		d, _, _, _ = h.peak(t0, t0+120, "devices")
		if d != 2053.0/5 {
			t.Fatal(d)
		}
	}
	delete(h.entities, hostA)
	if copy.entities[hostA].Key == "" || len(copy.tiers[5]) != 23 {
		t.Fatal("snapshot changed", copy.entities, len(copy.tiers[5]))
	}
	copy.setBudget(20, 4)
	if !copy.limited || copy.readings > 20 || copy.first() != t0 {
		t.Fatal(copy.readings, copy.first())
	}
}
