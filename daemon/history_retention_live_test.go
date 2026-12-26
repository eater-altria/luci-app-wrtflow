package main

import (
	"context"
	"testing"
)

func f16Idle(at int64) Observation {
	o := serviceFrame(at)
	o.Values = o.Values[1:]
	o.Entities = nil
	return o
}

func TestF16LiveRetention(t *testing.T) {
	st, h := tmpStore(t), newHistory(3000)
	for i := int64(0); i < 60; i += 5 {
		o := f16Idle(t0 + i)
		if i == 20 {
			o = serviceFrame(t0 + i)
			o.Values[0].Bytes = Bytes{2001, 403}
		}
		if !h.record(o) {
			t.Fatal(i)
		}
	}
	now := t0 + 4*day
	checkedF01(t, st.save(h, h.last(), false))
	checkedF01(t, st.maintain(h, now+60))
	load := func(cut int64) *History {
		cold := newHistory(4)
		disk := &Store{dir: st.dir, limit: st.limit}
		checkedF01(t, disk.load(cold, now+cut))
		return cold
	}
	live := load(0)
	var restarted *History
	for cut := int64(5); cut <= 60; cut += 5 {
		if _, ok := live.recordTraffic(f16Idle(now + cut - 5)); !ok {
			t.Fatal(cut)
		}
		if cut == 60 {
			if _, ok := live.entities[f10key]; ok || live.deviceRefs[f10key] != 0 {
				t.Fatal("expired column retained")
			}
			break
		}
		start := max(cut, int64(20))
		tail := func(n uint64) uint64 { return n - n*uint64(start-20)/40 }
		want := Bytes{tail(2001), tail(403)}
		views := []*History{live, load(cut)}
		if restarted != nil {
			if !restarted.record(f16Idle(now + cut - 5)) {
				t.Fatal("restart", cut)
			}
			views = append(views, restarted)
		}
		if cut == 30 || cut == 45 {
			checkedF01(t, st.save(live.checkpoint(), now+cut, false))
			restarted = load(cut)
			if restarted.last() != now+cut {
				t.Fatal("missing saved sample", cut)
			}
			views = append(views, restarted)
		}
		for _, view := range views {
			r := newRuntime(view.snapshot, nil)
			q, err := r.dashboard(context.Background(), Query{t0 + start, t0 + 60, f10key})
			if err != nil || q.Total != want || q.Covered != 60-start || view.entities[f10key].First != t0+20 {
				t.Errorf("cut %d live=%v got %v/%d want %v first=%d err=%v", cut, view == live, q.Total, q.Covered, want, view.entities[f10key].First, err)
			}
		}
	}
}

func TestF16ProtectedMember(t *testing.T) {
	h := newHistory(4)
	now := t0 + h.retention
	key := f13Key(0)
	f13Fill(h)
	h.entities[key] = Entity{Key: key, Role: "device", First: t0 + 20, Seen: t0 + 25}
	for k, e := range h.entities {
		if k != key {
			e.Seen = now
			h.entities[k] = e
		}
	}
	h.reserve = []Frame{{t0, t0 + 60, true, []Value{{key, Bytes{500, 100}}}}}
	// A new counter needs a slot while the old member only exists in the reserve.
	got, ok := h.recordTraffic(serviceFrame(now + 25))
	if !ok || !got.Clients || h.entities[key].First != t0+20 || len(h.entities) != maxEntities || h.deviceRefs[key] != 1 {
		t.Fatal("lost reserved member", h.entities[key], len(h.entities), h.deviceRefs[key])
	}
	h.durable.Store(t0 + 60)
	if !h.record(f16Idle(now+30)) || h.deviceRefs[key] != 0 || h.entities[key].Key != "" {
		t.Fatal("reserve not released")
	}
}

func TestF16ReturnDuringFirstCut(t *testing.T) {
	h := newHistory(4)
	now := t0 + h.retention
	h.entities[f10key] = Entity{Key: f10key, Role: "device", First: t0 + 20, Seen: t0 + 25}
	h.push(0, Frame{t0, t0 + 60, true, []Value{{f10key, Bytes{2000, 400}}}})
	got, ok := h.recordTraffic(serviceFrame(now + 25))
	if !ok || got.Entities[f10key].First != t0+20 || h.entities[f10key].Seen != now+30 {
		t.Fatal(got.Entities)
	}
	r := newRuntime(h.snapshot, nil)
	r.SetDevices([]DeviceInfo{{Key: deviceA, Members: []string{deviceA, f10key}, First: t0 + 20}})
	q, err := r.dashboard(context.Background(), Query{t0 + 30, t0 + 60, deviceA})
	if err != nil || q.Total != (Bytes{1500, 300}) || q.Covered != 30 {
		t.Fatal(q.Total, q.Covered, err)
	}
}
