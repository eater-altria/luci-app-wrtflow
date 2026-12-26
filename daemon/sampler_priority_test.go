package main

import (
	"fmt"
	"maps"
	"testing"
)

func f13Key(i int) string { return fmt.Sprintf("d:02:01:00:00:%02x:%02x", i/256, i%256) }
func f13Fill(h *History) {
	for i := 0; len(h.entities) < maxEntities; i++ {
		k := f13Key(i)
		h.entities[k] = Entity{Key: k, Role: "device", Seen: t0 - 200 + int64(i/10)}
	}
}

func TestF13Priority(t *testing.T) {
	h := newHistory(7)
	f13Fill(h)
	// Protect both an old zero-byte column and a discovery measured later in this frame.
	h.add(Frame{Start: t0 - 10, End: t0 - 5, Clients: true, Values: []Value{{Key: f13Key(0)}}})
	for i := 0; i < 3; i++ {
		o := serviceFrame(t0 + int64(i)*5)
		o.dimension(f13Key(1), "second", "device", "", Bytes{1, 2})
		o.dimension("ipv4", "IPv4", "family", "", Bytes{501, 102})
		got, ok := h.recordTraffic(o)
		if !ok || !got.Clients || len(got.Values) != 4 || len(h.entities) != maxEntities || !h.limited {
			t.Fatalf("round %d: %+v limited=%v", i, got, h.limited)
		}
		for _, j := range []int{0, 1, 4} {
			if _, ok := h.entities[f13Key(j)]; !ok {
				t.Fatal("lost", j)
			}
		}
		for _, j := range []int{2, 3} {
			if _, ok := h.entities[f13Key(j)]; ok {
				t.Fatal("did not evict", j)
			}
		}
	}
	q := mustQuery(t, h, Query{t0, t0 + 15, "devices"}, t0+15)
	if q.Covered != 15 || q.Total != (Bytes{1503, 306}) {
		t.Fatal(q.Covered, q.Total)
	}
}

func TestF13First(t *testing.T) {
	for _, prior := range []bool{false, true} {
		h := newHistory(7)
		if prior {
			o := serviceFrame(t0)
			o.Clients = false
			o.Values = o.Values[1:]
			o.Entities[f10key] = Entity{Key: f10key, Role: "device", Seen: t0 + 5}
			if !h.record(o) {
				t.Fatal("metadata")
			}
		}
		o := serviceFrame(t0 + 15)
		o.Entities[f10key] = Entity{Key: f10key, Role: "device", Seen: t0 + 20}
		before := o.Entities[f10key]
		got, ok := h.recordTraffic(o)
		want := t0 + int64(15)
		if prior {
			want = t0 + 5
		}
		if !ok || !got.Clients || got.Entities[f10key].First != want || h.entities[f10key].First != want || o.Entities[f10key] != before {
			t.Fatal(prior, got.Entities, h.entities, o.Entities)
		}
		delete(got.Entities, f10key)
		if o.Entities[f10key] != before {
			t.Fatal("shared sampler map")
		}
	}
}

func TestF13NoMeasuredVictim(t *testing.T) {
	h := newHistory(7)
	f13Fill(h)
	f := Frame{Start: t0 - 5, End: t0, Clients: true}
	for k := range h.entities {
		f.Values = append(f.Values, Value{Key: k, Bytes: Bytes{Down: 1}})
	}
	if !h.add(f) {
		t.Fatal("initial frame")
	}
	for i := 0; i < 3; i++ {
		got, ok := h.recordTraffic(serviceFrame(t0 + int64(i)*5))
		if !ok || got.Clients || !got.Telemetry.Partial || len(got.Values) != 1 || got.Values[0].Key != "wan" || h.entities[f10key].Key != "" || len(h.entities) != maxEntities {
			t.Fatal(got)
		}
	}
}

func TestF13Index(t *testing.T) {
	h := newHistory(7)
	f13Fill(h)
	h.reserve = []Frame{{Start: t0 - 5, End: t0, Clients: true, Values: []Value{{Key: f13Key(0)}}}}
	if victims := h.discoveryVictims(Observation{}); len(victims) != maxEntities-1 || victims[0] != f13Key(1) {
		t.Fatal("reserve lost")
	}
	frozen := h.snapshot()
	h.dropReserve()
	if h.deviceRefs[f13Key(0)] != 0 || frozen.deviceRefs != nil {
		t.Fatal("shared index")
	}
	if victims := frozen.discoveryVictims(Observation{}); len(victims) != maxEntities-1 || victims[0] != f13Key(1) {
		t.Fatal("snapshot lost reserve")
	}
	check := func() {
		t.Helper()
		actual := map[string]int{}
		for _, tier := range h.orderedTiers() {
			for _, f := range tier {
				for _, v := range f.Values {
					actual[v.Key]++
				}
			}
		}
		if !maps.Equal(actual, h.deviceRefs) {
			t.Fatal(actual, h.deviceRefs)
		}
	}
	h.setBudget(20, 6)
	for i := int64(0); i < 80; i++ {
		f := Frame{Start: t0 + i*5, End: t0 + (i+1)*5, Clients: true, Values: []Value{{Key: f13Key(int(i % 3)), Bytes: Bytes{Down: 1}}}}
		if !h.add(f) {
			t.Fatal(i)
		}
		check()
	}
	h.age(t0 + 8*day)
	check()
	if len(h.deviceRefs) != 0 {
		t.Fatal(h.deviceRefs)
	}
}

func TestF13OldestFreshSighting(t *testing.T) {
	h := newHistory(7)
	f13Fill(h)
	o := serviceFrame(t0)
	k := f13Key(0)
	o.Entities[k] = Entity{Key: k, Role: "device", Seen: t0 + 5}
	got, ok := h.recordTraffic(o)
	if !ok || !got.Clients || got.Entities[k].First != t0-200 || h.entities[f13Key(1)].Key != "" || h.entities[k].Seen != t0+5 {
		t.Fatal(got)
	}
}

func TestF13PublishedFirst(t *testing.T) {
	app, _ := isolatedService(t)
	for i := int64(0); i < 4; i++ {
		o := serviceFrame(t0 + i*5)
		e := o.Entities[f10key]
		e.IP = ""
		o.Entities[f10key] = e
		if i == 0 {
			o.Clients = false
		} else if i < 3 {
			o.Values = o.Values[1:]
			o.Entities = nil
		}
		app.server.publish(app.r, o, 5, true)
		if i == 3 {
			got := app.r.Latest()
			if !got.Valid || !got.Clients || got.Entities[f10key].First != t0+5 || got.Entities[f10key].Seen != t0+20 || o.Entities[f10key] != e {
				t.Fatal(got.Entities, o.Entities)
			}
		}
	}
}
