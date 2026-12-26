package main

import (
	"context"
	"fmt"
	"maps"
	"testing"
)

const f10key = "d:02:00:00:00:00:01"

func restartF10(t *testing.T, a *service, c serviceOptions) *service {
	t.Helper()
	checkedF01(t, a.api.state.save(a.r, ""))
	a.disk.perform(diskJob{op: "save", config: a.disk.options.Load()})
	if st := a.disk.info(); st.LastResult != "ok" || st.Written == 0 {
		t.Fatal(st)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	b, e := newService(ctx, c, a.r.now)
	checkedF01(t, e)
	b.startHistory()
	if !b.disk.loaded {
		t.Fatal(b.disk.info())
	}
	return b
}

func checkF10(t *testing.T, a *service, k string, start, end, want int64, live float64, count int) {
	t.Helper()
	q, e := a.r.dashboard(context.Background(), Query{start, end, k})
	if e != nil || q.Covered != want || q.CurrentSeconds != live || q.Total != (Bytes{}) {
		t.Errorf("dashboard: %v coverage=%d current=%v total=%v", e, q.Covered, q.CurrentSeconds, q.Total)
	}
	p := analyticsFixture(t, a.r, analyticsArgs{analyticsRange: analyticsRange{start, end}, BillDay: 1, Zone: "UTC", Keys: []string{k}})
	if len(p.Devices) != count || len(p.Lines) != 2 {
		t.Errorf("devices=%d lines=%d", len(p.Devices), len(p.Lines))
		return
	}
	for _, v := range p.Devices {
		if v.Key == k {
			if v.Covered != want || live == 0 && v.Live != nil {
				t.Errorf("analytics coverage=%d live=%v", v.Covered, v.Live)
			}
			return
		}
	}
	t.Error("missing device")
}

func TestF10Stable(t *testing.T) {
	a, c := isolatedService(t)
	s := t0 + 1185
	o := serviceFrame(s)
	o.Entities = map[string]Entity{}
	o.Values = o.Values[1:]
	for i := 0; i < 513; i++ {
		k := fmt.Sprintf("d:02:00:00:00:%02x:%02x", i/256, i%256)
		o.Entities[k] = Entity{Key: k, Role: "device", Seen: s + 5, Present: true}
		o.Values = append(o.Values, Value{k, Bytes{10, 0}})
	}
	a.server.publish(a.r, o, 5, true)
	lost := maps.Clone(o.Entities)
	for _, d := range a.r.Devices() {
		delete(lost, d.Key)
	}
	if len(lost) != 1 {
		t.Fatal(len(lost))
	}
	blank := serviceFrame(s + 5)
	blank.Entities = nil
	blank.Values = blank.Values[1:]
	a.server.publish(a.r, blank, 5, true)
	for k := range lost {
		checkF10(t, a, k, s+5, s+10, 5, 5, 513)
		next := serviceFrame(s + 10)
		next.Entities = map[string]Entity{k: {Key: k, Role: "device", Seen: s + 15, Present: true}}
		next.Values[0].Key = k
		a.server.publish(a.r, next, 5, true)
		checkF10(t, a, k, s+5, s+10, 5, 0, 513)
		b := restartF10(t, a, c)
		checkF10(t, b, k, s+5, s+10, 5, 0, 513)
		b.r.modules["devices"].Run(context.Background(), b.r)
		checkF10(t, b, k, s+5, s+10, 5, 0, 513)
	}
}

func TestF10Discovery(t *testing.T) {
	for _, prior := range []bool{false, true} {
		t.Run(fmt.Sprint(prior), func(t *testing.T) {
			a, c := isolatedService(t)
			s := t0 + 1185
			want := int64(5)
			if prior {
				a.server.h.entities[f10key] = Entity{Key: f10key, Role: "device", Seen: s - 5}
				a.server.h.add(Frame{s - 10, s - 5, true, []Value{{f10key, Bytes{1, 0}}}})
				want = 10
			}
			for i := int64(0); i < 3; i++ {
				o := serviceFrame(s + 5*i)
				if i == 1 {
					o.Clients = false
				} else {
					o.Entities = nil
					o.Values = o.Values[1:]
				}
				a.server.publish(a.r, o, 5, true)
			}
			checkF10(t, a, f10key, s, s+15, want, 5, 1)
			b := restartF10(t, a, c)
			checkF10(t, b, f10key, s, s+15, want, 0, 1)
			b.r.modules["devices"].Run(context.Background(), b.r)
			checkF10(t, b, f10key, s, s+15, want, 0, 1)
			q := mustQuery(t, b.r.History(), Query{s, s + 15, f10key}, s+15)
			if q.Covered != 10 || q.CurrentSeconds != 0 {
				t.Fatal(q)
			}
		})
	}
}

func TestF10SightingsAcrossSegments(t *testing.T) {
	for _, shards := range []bool{false, true} {
		t.Run(fmt.Sprint(shards), func(t *testing.T) {
			s, h := tmpStore(t), newHistory(3000)
			width := int64(hour)
			if shards {
				width = shardWidth
			}
			for i := int64(0); i < 3; i++ {
				at := t0 + i*width
				o := Observation{Frame: Frame{at, at + 5, i != 1, []Value{{"wan", Bytes{100, 0}}}}}
				if i == 1 {
					o.Entities = map[string]Entity{f10key: {Key: f10key, Role: "device", Seen: at + 5}}
				}
				if !h.record(o) {
					t.Fatal("record failed")
				}
			}
			if shards {
				checkedF01(t, s.check())
				checkedF01(t, s.saveShards(h, t0, h.last()))
			} else {
				checkedF01(t, s.save(h, h.last(), false))
			}
			files, err := s.files()
			checkedF01(t, err)
			if len(files) != 3 {
				t.Fatal(files)
			}
			for i, f := range files {
				a, e := readArchive(f)
				checkedF01(t, e)
				if _, ok := a.Entities[f10key]; ok != (i == 1) {
					t.Fatal("wrong evidence segment", i, a.Entities)
				}
			}
			for _, age := range []int64{3, 91, 366} {
				now := t0 + age*day
				checkedF01(t, s.maintain(h, now))
				b := newHistory(3000)
				checkedF01(t, s.load(b, now))
				if e := b.entities[f10key]; e.discovery() != t0+width+5 || e.Present {
					t.Fatal(age, e)
				}
				r := newRuntime(b.snapshot, nil)
				q, e := r.dashboard(context.Background(), Query{t0, t0 + 2*width + 5, f10key})
				if e != nil || q.Covered != 5 || q.Total != (Bytes{}) || q.CurrentSeconds != 0 {
					t.Fatal(age, q, e)
				}
			}
			b := newHistory(1)
			checkedF01(t, s.load(b, t0+day+width+5))
			if _, ok := b.entities[f10key]; ok {
				t.Fatal("expired unreferenced entity")
			}
		})
	}
}

func TestF10LegacyFirst(t *testing.T) {
	s := tmpStore(t)
	r4file(t, s.dir, t0, 1, 77)
	r4file(t, s.dir, t0+2*hour, 2, 88)
	h := newHistory(90)
	checkedF01(t, s.load(h, t0+3*hour))
	if e := h.entities[f10key]; e.First != t0 || e.Seen != t0+2*hour+5 {
		t.Fatal(e)
	}
	checkedF01(t, s.maintain(h, t0+4*day))
	b := newHistory(90)
	checkedF01(t, s.load(b, t0+4*day))
	if e := b.entities[f10key]; e.First != t0 || e.Seen != t0+2*hour+5 {
		t.Fatal(e)
	}
}

func TestF10SeenThenCount(t *testing.T) {
	s, h := tmpStore(t), newHistory(90)
	for i := int64(0); i < 4; i++ {
		o := serviceFrame(t0 + 5*i)
		switch i {
		case 0, 2:
			o.Clients = false
		case 1:
			o.Values = o.Values[1:]
			o.Entities = nil
		}
		if !h.record(o) {
			t.Fatal("invalid frame")
		}
	}
	if h.entities[f10key].First != t0+5 {
		t.Fatal(h.entities[f10key])
	}
	checkedF01(t, s.save(h, h.last(), false))
	b := newHistory(90)
	checkedF01(t, s.load(b, h.last()))
	if b.entities[f10key].First != t0+5 {
		t.Fatal(b.entities[f10key])
	}
	r := newRuntime(b.snapshot, nil)
	book := &deviceBook{records: map[string]*deviceRecord{}}
	book.seed(r, b)
	if devices := r.Devices(); len(devices) != 1 || devices[0].First != t0+5 {
		t.Fatal(devices)
	}
}

func TestF10SightingsBounded(t *testing.T) {
	h := newHistory(90)
	o := serviceFrame(t0)
	o.Values = o.Values[1:]
	for i := 0; i < maxEntities+1; i++ {
		k := fmt.Sprintf("d:02:00:00:00:%02x:%02x", i/256, i%256)
		o.Entities[k] = Entity{Key: k, Role: "device", Seen: t0 + 5}
	}
	if !h.record(o) || len(h.entities) != maxEntities || !h.limited {
		t.Fatal(len(h.entities), h.limited)
	}
	s := tmpStore(t)
	checkedF01(t, s.save(h, h.last(), false))
	b := newHistory(90)
	checkedF01(t, s.load(b, h.last()))
	if len(b.entities) != maxEntities {
		t.Fatal(len(b.entities))
	}
}

func TestF10CatalogPrecedence(t *testing.T) {
	h := newHistory(90)
	h.entities[f10key] = Entity{Key: f10key, Role: "device", First: t0, Seen: t0 + 30}
	h.add(Frame{t0 + 5, t0 + 10, true, nil})
	r := newRuntime(h.snapshot, nil)
	r.SetDevices([]DeviceInfo{{Key: f10key, First: t0 + 20, Last: t0 + 30}})
	v, e := r.dashboard(context.Background(), Query{t0 + 5, t0 + 10, f10key})
	if e != nil || v.Covered != 0 {
		t.Fatal(v.Covered, e)
	}
	p := analyticsFixture(t, r, analyticsArgs{analyticsRange: analyticsRange{t0 + 5, t0 + 10}, Zone: "UTC", BillDay: 1, Keys: []string{f10key}})
	if len(p.Devices) != 0 || len(p.Lines) != 1 {
		t.Fatal("pre-discovery leak", len(p.Devices), len(p.Lines))
	}
}
