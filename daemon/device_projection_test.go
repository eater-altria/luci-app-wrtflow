package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func projectionFixture() map[string]deviceRecord {
	_, b, _ := deviceFixture()
	for i := 0; i < 512; i++ {
		k := fmt.Sprintf("d:02:01:00:00:%02x:%02x", i/256, i%256)
		d := &deviceRecord{
			First: 100, Last: 300, LastOnline: 250,
			Profile: deviceProfile{Name: "desk", Group: "office", Note: "private-note", Tags: []string{"test"}, Pinned: true},
			Host:    "private-host", Clock: deviceClock{Online: 60, Known: 90},
		}
		if i%2 == 0 {
			d.Union = d.Clock.clone()
		} else {
			d.Parent = fmt.Sprintf("d:02:01:00:00:%02x:%02x", i/256, i%256-1)
		}
		for j := 0; j < 8; j++ {
			d.Addresses = append(d.Addresses, deviceAddress{
				Key: k, IP: fmt.Sprintf("2001:db8::%d", j+1), At: 200 + int64(j), Since: 100,
				Samples: []int64{105, 110, 115, 120}, Shared: true, SharedChanges: []int64{100, 135, 150},
			})
		}
		b.records[k] = d
	}
	return b.snapshot().(map[string]deviceRecord)
}

// Mirror the record and address fields accepted by dab7f26. In particular,
// its decoder rejects new fields even on just one record in a large book.
type projectedR1Record struct {
	Revision     string `json:"revision,omitempty"`
	UnknownLast  bool   `json:"unknownLast,omitempty"`
	Profile      deviceProfile
	Text64       bool `json:"text64,omitempty"`
	Host, Parent string
	First, Last  int64
	Addresses    []struct {
		Key string `json:"key"`
		IP  string `json:"ip"`
		At  int64  `json:"at"`
	}
	Clock deviceClock
	Union *deviceClock `json:"union,omitempty"`
}

func projectionJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestDeviceProjectionCapacity(t *testing.T) {
	in := projectionFixture()
	orig := projectionJSON(t, in)
	var old map[string]projectedR1Record
	if decodeArgs(orig, &old) == nil {
		t.Fatal("unprojected r2 state unexpectedly accepted by r1")
	}
	base, extra := splitDeviceState(in)
	if !bytes.Equal(orig, projectionJSON(t, in)) {
		t.Fatal("split mutated snapshot")
	}
	b, e := projectionJSON(t, base), projectionJSON(t, extra)
	t.Logf("512 records, main=%d extension=%d joined=%d", len(b), len(e), len(orig))
	if len(b) > maxModuleState || len(e) > maxModuleState || extra == nil {
		t.Fatal("budget")
	}
	old = nil
	if decodeArgs(b, &old) != nil || len(old) != 512 || !bytes.Equal(projectionJSON(t, old), b) {
		t.Fatal("r1 schema mismatch")
	}
	for _, s := range []string{"private-host", "private-note", "desk", "office", "2001:db8", "Profile", "Parent", "union", "revision", "Clock"} {
		if bytes.Contains(e, []byte(s)) {
			t.Fatal("base data duplicated", s)
		}
	}
	for k, d := range in {
		v := old[k]
		if !reflect.DeepEqual(v.Profile, d.Profile) || v.Parent != d.Parent || v.Clock.Online != 60 || len(v.Addresses) != 8 || !reflect.DeepEqual(v.Union, d.Union) {
			t.Fatal(k)
		}
	}
	dir := t.TempDir()
	ss := stateStore{dir: dir}
	if err := ss.write("devices", base); err != nil {
		t.Fatal(err)
	}
	if err := ss.write("devices-extra", extra); err != nil {
		t.Fatal(err)
	}
	rb, err := ss.read("devices")
	if err != nil {
		t.Fatal(err)
	}
	re, err := ss.read("devices-extra")
	if err != nil {
		t.Fatal(err)
	}
	joined, err := joinDeviceState(rb, re)
	if err != nil || !bytes.Equal(joined, orig) {
		t.Fatal("lossy round trip", err)
	}
	restored := new(deviceBook)
	if err := restored.restore(joined); err != nil || len(restored.records) != 512 {
		t.Fatal("module restore", err)
	}
	for _, raw := range []json.RawMessage{nil, []byte("{}")} {
		fallback, err := joinDeviceState(rb, raw)
		if err != nil || !bytes.Equal(fallback, b) {
			t.Fatal("missing extra")
		}
		if err := restored.restore(fallback); err != nil || len(restored.records) != 512 {
			t.Fatal("base restore")
		}
		for k, x := range restored.records {
			if x.LastOnline != 0 || x.Clock.Online != 60 || x.Parent != in[k].Parent || !reflect.DeepEqual(x.Profile, in[k].Profile) {
				t.Fatal("unexpected fallback")
			}
		}
	}
	if _, x := splitDeviceState(base); x != nil {
		t.Fatal("empty extension must be nil")
	}
}

func TestDeviceProjectionSparse(t *testing.T) {
	a := deviceAddress{Key: deviceA, IP: "2001:db8::1", At: 100}
	c := a
	c.At = 130
	c.Since = 120
	c.Samples = []int64{125}
	c.SharedChanges = []int64{120, 150}
	mid := deviceAddress{Key: deviceA, IP: "2001:db8::2", At: 110, Shared: true}
	in := map[string]deviceRecord{
		deviceA: {First: 100, Last: 150, Addresses: []deviceAddress{a, mid, c}},
		deviceB: {First: 90, Last: 100, LastOnline: 95},
	}
	orig := projectionJSON(t, in)
	base, extra := splitDeviceState(in)
	b, e := projectionJSON(t, base), projectionJSON(t, extra)
	raw, err := joinDeviceState(b, e)
	if err != nil || !bytes.Equal(orig, raw) || new(deviceBook).restore(raw) != nil {
		t.Fatal("reused IP, sparse address or lastOnline lost")
	}
	partial := projectionJSON(t, map[string]any{deviceB: map[string]int{"o": 95}})
	got, err := joinDeviceState(b, partial)
	if err != nil {
		t.Fatal(err)
	}
	v := new(deviceBook)
	if v.restore(got) != nil || v.records[deviceB].LastOnline != 95 || v.records[deviceA].Addresses[1].Shared {
		t.Fatal("sparse extension")
	}
}

func TestDeviceProjectionCorrupt(t *testing.T) {
	in := map[string]deviceRecord{
		deviceA: {First: 100, Last: 200, Profile: deviceProfile{Name: "keep"}, Addresses: []deviceAddress{{Key: deviceA, IP: "2001:db8::1", At: 170}, {Key: deviceA, IP: "2001:db8::2", At: 180}}},
		deviceB: {First: 100, Last: 200},
	}
	b := projectionJSON(t, in)
	check := func(data string) {
		t.Helper()
		got, err := joinDeviceState(b, []byte(data))
		if err == nil || !bytes.Equal(got, b) || !bytes.Equal(b, projectionJSON(t, in)) || new(deviceBook).restore(got) != nil {
			t.Fatal("corrupt extension changed base or accepted", len(data))
		}
	}
	for _, bad := range []string{
		`null`,
		`{"o":250}`,
		`{"o":99}`,
		`{"Profile":{"name":"overwrite"}}`,
		`{"a":[{"i":0,"h":true}]}`,
		`{"a":[{"i":3,"h":true}]}`,
		`{"a":[{"i":1,"h":true},{"i":1,"s":120}]}`,
		`{"a":[{"i":1,"s":170}]}`,
		`{"a":[{"i":1,"p":[120]}]}`,
		`{"a":[{"i":1,"s":100,"p":[110,110]}]}`,
		`{"a":[{"i":1,"s":100,"p":[101,102,103,104,105]}]}`,
		`{"a":[{"i":1,"c":[170,169]}]}`,
		`{"a":[{"i":1,"c":[170,171,172,173,174]}]}`,
		`{"a":[{"i":1,"ip":"overwrite"}]}`,
	} {
		check(`{"` + deviceB + `":{"o":150},"` + deviceA + `":` + bad + `}`)
	}
	for _, bad := range []string{"{", "null", "[]", "{}{}", strings.Repeat(" ", maxModuleState) + "{}", `{"d:02:00:00:00:00:03":{"o":110}}`} {
		check(bad)
	}
}

func TestDeviceProjectionBounds(t *testing.T) {
	in := projectionFixture()
	main, extra := splitDeviceState(in)
	b, e := projectionJSON(t, main), projectionJSON(t, extra)
	for _, tc := range []struct{ base, extra json.RawMessage }{
		{bytes.Repeat([]byte(" "), maxModuleState+1), e},
		{projectionJSON(t, in), e},
		{b, append(e[:len(e)-1:len(e)-1], []byte(`,"d:02:02:00:00:00:01":{"o":100}}`)...)},
		{b, []byte(`{"` + deviceA + `":{"a":[` + strings.Repeat("{},", 5000) + `{}]}}`)},
	} {
		got, err := joinDeviceState(tc.base, tc.extra)
		if err == nil || !bytes.Equal(got, tc.base) {
			t.Fatal("invalid projection accepted")
		}
	}
	// Both files fit separately, but the module must reject an oversized join.
	for k, d := range main {
		d.Host = strings.Repeat("&", 96)
		d.Profile.Note = strings.Repeat("&", 96)
		main[k] = d
	}
	large := projectionJSON(t, main)
	if len(large) > maxModuleState || new(deviceBook).restore(large) != nil {
		t.Fatalf("invalid base fixture %d", len(large))
	}
	if got, err := joinDeviceState(large, e); err == nil || !bytes.Equal(got, large) {
		t.Fatal("oversized combined state accepted")
	}
}

func BenchmarkDeviceProjectionSplit(b *testing.B) {
	in := projectionFixture()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		main, extra := splitDeviceState(in)
		if len(main) != 512 || extra == nil {
			b.Fatal("incomplete projection")
		}
	}
}

func TestDeviceProjectionSharedRollback(t *testing.T) {
	const a, b = "2001:db8::1", "2001:db8::2"
	d := deviceRecord{First: 100, Last: 120, LastOnline: 105}
	d.observeAddresses(deviceA, []string{a, b}, 100)
	d.address(deviceA, a, 105)
	d.observeAddresses(deviceA, []string{a}, 120)
	base, extra := splitDeviceState(map[string]deviceRecord{deviceA: d})
	raw, err := joinDeviceState(projectionJSON(t, base), projectionJSON(t, extra))
	if err != nil {
		t.Fatal(err)
	}
	r, book, _ := deviceFixture()
	if err = book.restore(raw); err != nil {
		t.Fatal(err)
	}
	book.sample(r, deviceTick(105))
	restored := book.records[deviceA]
	restored.observeAddresses(deviceA, []string{a, b}, 140)
	if len(restored.Addresses) != 2 || restored.LastOnline != 105 {
		t.Fatal("rollback lost co-observation evidence")
	}
}
