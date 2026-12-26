package main

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

const deviceA = "d:b8:27:eb:00:00:01"
const deviceB = "d:02:00:00:00:00:02"

func deviceFixture() (*Runtime, *deviceBook, *History) {
	h := newHistory(7)
	r := newRuntime(func() *History { return h }, nil)
	r.now = func() time.Time { return time.Unix(2000, 0) }
	return r, &deviceBook{records: map[string]*deviceRecord{}}, h
}
func deviceTick(now int64, values ...Value) Sample {
	return Sample{Observation: Observation{Frame: Frame{Start: now - 5, End: now, Clients: true, Values: values}}, Valid: true}
}
func TestDeviceSignals(t *testing.T) {
	r, b, _ := deviceFixture()
	b.hints = deviceSources(100, []string{"br-lan", "br-guest"}, strings.NewReader("0 "+deviceA[2:]+" 192.168.1.2 pi *\n90 "+deviceB[2:]+" 192.168.1.3 old *"), strings.NewReader("fd00::1 dev br-guest lladdr "+deviceA[2:]+" STALE"), nil)
	b.sample(r, deviceTick(100))
	if len(r.Devices()) != 1 || r.Devices()[0].State != "unknown" || len(b.records[deviceA].Addresses) != 2 {
		t.Fatal(r.Devices())
	}
	b.hints = deviceSources(105, []string{"br-lan", "br-guest"}, nil, strings.NewReader("fd00::1 dev br-guest lladdr "+deviceA[2:]+" STALE"), strings.NewReader("ipv6 10 udp 17 115 src=fd00::1 dst=2001:db8::1 sport=2333 dport=53 [ASSURED]"))
	b.sample(r, deviceTick(105))
	b.sample(r, deviceTick(110))
	d := b.records[deviceA]
	if d.state != "online" || d.Clock.Online != 5 || len(b.hints.hosts[deviceA].connections) != 1 {
		t.Fatal(d)
	}
	b.sample(r, deviceTick(300))
	if d.state != "unknown" || d.Clock.Continuous != 0 {
		t.Fatal(d)
	}
	s := deviceTick(2000)
	s.Valid = false
	b.sample(r, s)
	if d.state != "unknown" {
		t.Fatal(d)
	}
	b.sample(r, deviceTick(2005))
	if d.state != "offline" || d.Clock.Known != 5 {
		t.Fatal(d)
	}
	b.sample(r, deviceTick(2010, Value{deviceA, Bytes{1, 0}}))
	if d.state != "online" || d.Last != 2010 || len(r.events) < 4 {
		t.Fatal(d)
	}
}
func TestDeviceIdentity(t *testing.T) {
	r, b, h := deviceFixture()
	s := deviceTick(2000, Value{deviceA, Bytes{7, 3}}, Value{deviceB, Bytes{3, 7}}, Value{"wan", Bytes{80, 40}})
	b.sample(r, s)
	h.tiers[2] = []Frame{s.Frame}
	ctx := context.Background()
	write := func(op string, keys []string, p any) error {
		a := map[string]any{"keys": keys}
		if p != nil {
			a["profile"] = p
		}
		raw, _ := json.Marshal(a)
		_, e := b.write(ctx, r, op, raw)
		return e
	}
	pair := []string{deviceA, deviceB}
	if write("update", pair, map[string]any{"group": "房间", "pinned": true}) != nil || write("merge", pair, nil) != nil || len(r.Devices()) != 1 {
		t.Fatal(r.Devices())
	}
	for _, p := range []any{map[string]any{"tags": []string{"x", "x"}}, map[string]any{"icon": "<svg>"}, map[string]any{"name": nil}, map[string]any{"unknown": false}} {
		if write("update", pair[:1], p) == nil {
			t.Fatal(p)
		}
	}
	if write("update", pair, map[string]any{"group": "oops"}) == nil || b.records[deviceA].Profile.Group != "房间" {
		t.Fatal("partial update")
	}
	raw, _ := json.Marshal(map[string]any{"key": deviceB, "zone": "UTC", "from": 1996, "to": 1999})
	data, e := b.read(ctx, r, "detail", raw)
	if e != nil {
		t.Fatal(e)
	}
	p := data.(map[string]any)["periods"].(map[string]*devicePeriod)
	if p["selected"].Down != 6 || p["history"].Up != 10 || p["selected"].Rank != 1 || *p["selected"].Share != 100 || p["selected"].PeakAt != 1996 {
		t.Fatal(p["selected"])
	}
	snap, _ := json.Marshal(b.snapshot())
	if b.restore(snap) != nil || b.restore([]byte(`{"bad":null}`)) == nil || write("split", pair[:1], nil) != nil || len(r.Devices()) != 2 || !b.records[deviceB].Profile.Pinned {
		t.Fatal(string(snap))
	}
}
func TestDeviceBudget(t *testing.T) {
	r, b, _ := deviceFixture()
	s := deviceTick(100)
	for i := 0; i < 514; i++ {
		s.Values = append(s.Values, Value{fmt.Sprintf("d:02:00:00:00:%02x:%02x", i/256, i%256), Bytes{1, 1}})
	}
	b.sample(r, s)
	for k, d := range b.records {
		d.Profile = deviceProfile{Name: strings.Repeat("a", 64), Note: strings.Repeat("z", 160), Group: strings.Repeat("b", 32), Kind: "smartphone", Icon: "smartphone"}
		d.Host = strings.Repeat("x", 80)
		for i := 0; i < 8; i++ {
			d.Profile.Tags = append(d.Profile.Tags, fmt.Sprintf("%024d", i))
			d.address(k, fmt.Sprintf("2001:abcd:abcd:abcd:abcd:abcd:abcd:abc%d", i), 1900000000)
		}
		for len(d.Clock.Timeline) < 16 {
			d.Clock.Timeline = append(d.Clock.Timeline, deviceTransition{1900000000, "unknown"})
		}
	}
	first, second := s.Values[0].Key, s.Values[1].Key
	b.records[second].Parent = first
	b.records[second].Profile.Archived = true
	before := b.records
	raw, _ := json.Marshal(b.snapshot())
	t.Log(len(raw))
	if len(b.records) != deviceCapacity || len(raw) > 1<<20 || b.restore(raw) != nil {
		t.Fatal(len(raw))
	}
	for k, d := range before {
		x := b.records[k]
		if x == nil || !reflect.DeepEqual(x.Profile, d.Profile) || x.Parent != d.Parent || len(d.Clock.Timeline) != 16 || len(x.Clock.Timeline) >= 16 {
			t.Fatal(k)
		}
	}
}

func TestDeviceFiveHundred(t *testing.T) {
	r, b, _ := deviceFixture()
	s := deviceTick(1900000000)
	for i := 0; i < 500; i++ {
		s.Values = append(s.Values, Value{fmt.Sprintf("d:02:00:00:00:%02x:%02x", i/256, i%256), Bytes{1, 2}})
	}
	b.sample(r, s)
	s.End += 5
	s.Start += 5
	b.sample(r, s)
	if len(r.Devices()) != 500 {
		t.Fatal(len(r.Devices()))
	}
	for _, d := range r.Devices() {
		if d.State != "online" || b.records[d.Key].Clock.Online != 5 {
			t.Fatal(d)
		}
	}
	first, second := s.Values[0].Key, s.Values[1].Key
	raw, _ := json.Marshal(map[string]any{"keys": []string{first, second}})
	if _, e := b.write(context.Background(), r, "merge", raw); e != nil {
		t.Fatal(e)
	}
	for k, d := range b.records {
		d.Profile = deviceProfile{Name: k, Group: "family", Note: strings.Repeat("n", 160), Pinned: true, Archived: k == second, Tags: []string{"home"}}
	}
	raw, _ = json.Marshal(b.snapshot())
	restored := new(deviceBook)
	if restored.restore(raw) != nil || len(restored.records) != 500 || len(restored.groups()) != 499 || restored.records[second].Parent != first {
		t.Fatal("membership")
	}
	for k, v := range restored.records {
		if v.Profile.Name != k || !v.Profile.Pinned || v.Profile.Archived != (k == second) || v.Clock.Online != 5 {
			t.Fatal(k)
		}
	}
	restored.sample(r, s)
	if len(r.Devices()) != 499 || restored.records[first].state != "online" {
		t.Fatal("resume")
	}
}
