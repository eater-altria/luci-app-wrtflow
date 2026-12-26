package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func deviceEvidenceDetail(t *testing.T, r *Runtime, b *deviceBook) map[string]any {
	t.Helper()
	data, err := b.read(context.Background(), r, "detail", json.RawMessage(`{"key":"`+deviceA+`","from":100,"to":105,"zone":"UTC"}`))
	if err != nil {
		t.Fatal(err)
	}
	return data.(map[string]any)
}
func TestDeviceEvidenceOnline(t *testing.T) {
	r, b, _ := deviceFixture()
	b.hints = deviceSources(100, nil, strings.NewReader("0 "+deviceA[2:]+" 192.0.2.1 phone"), nil, nil)
	b.sample(r, deviceTick(100))
	check := func(now int64, key string, want int64) {
		t.Helper()
		for _, v := range b.views(now, true) {
			if v.Key == key {
				raw, _ := json.Marshal(v)
				var got struct{ LastOnline int64 }
				if json.Unmarshal(raw, &got) != nil || got.LastOnline != want {
					t.Errorf("at %d online=%d want %d", now, got.LastOnline, want)
				}
				return
			}
		}
		t.Fatal("missing member")
	}
	check(100, deviceA, 0)
	b.sample(r, deviceTick(105, Value{deviceA, Bytes{1, 0}}))
	b.sample(r, deviceTick(110, Value{deviceB, Bytes{1, 0}}))
	deviceGroupOp(t, b, r, "merge")
	check(110, deviceA, 110)
	check(107, deviceA, 105)
	raw, _ := json.Marshal(b.snapshot())
	_, b, _ = deviceFixture()
	if err := b.restore(raw); err != nil {
		t.Fatal(err)
	}
	check(120, deviceA, 110)
	deviceGroupOp(t, b, r, "split")
	check(120, deviceA, 105)
	check(120, deviceB, 110)
	b.sample(r, deviceTick(108))
	check(120, deviceB, 0)
	check(120, deviceA, 105)
	b.sample(r, deviceTick(90))
	check(120, deviceA, 0)
}
func TestDeviceEvidenceChanges(t *testing.T) {
	r, b, h := deviceFixture()
	const ip = "192.0.2.1"
	const key = "s:tcp:443:443:" + ip
	h.tiers[2] = []Frame{{Start: 100, End: 105, Values: []Value{{key, Bytes{1, 0}}}}}
	for i, addr := range []string{ip, ip, "192.0.2.2", ip, ip} {
		s := deviceTick(105+5*int64(i), Value{deviceA, Bytes{1, 0}})
		s.Entities = map[string]Entity{deviceA: {IP: addr, IPv6: "2001:db8::1"}}
		b.sample(r, s)
	}
	raw, _ := json.Marshal(b.snapshot())
	_, b, _ = deviceFixture()
	if err := b.restore(raw); err != nil {
		t.Fatal(err)
	}
	a := b.records[deviceA].Addresses
	var ips []string
	for _, x := range a {
		if strings.Contains(x.IP, ".") {
			ips = append(ips, x.IP)
		}
	}
	if len(a) != 4 || strings.Join(ips, ",") != "192.0.2.1,192.0.2.2,192.0.2.1" {
		t.Errorf("lost changes %+v", a)
	}
	if got := deviceEvidenceDetail(t, r, b)["serviceEvidence"].(map[string]int64)[key]; got != 105 {
		t.Errorf("lost early service evidence %d", got)
	}
}
func TestDeviceEvidenceConnections(t *testing.T) {
	r, b, _ := deviceFixture()
	const flow = "ipv4 2 tcp 6 500 ESTABLISHED src=192.0.2.1 dst=192.0.2.9 sport=1 dport=80 [ASSURED]\n"
	for _, n := range []int{0, 12, 13} {
		b.hints = deviceSources(2000, nil, strings.NewReader("0 "+deviceA[2:]+" 192.0.2.1 phone"), nil, strings.NewReader(strings.Repeat(flow, n)))
		b.sample(r, deviceTick(2000))
		d := deviceEvidenceDetail(t, r, b)
		if d["connectionCount"] != n || d["connectionsTruncated"] != (n > 12) || len(d["connections"].([]string)) != min(n, 12) {
			t.Errorf("n=%d count=%v truncated=%v", n, d["connectionCount"], d["connectionsTruncated"])
		}
	}
	b.hints.at = 1900
	if _, ok := deviceEvidenceDetail(t, r, b)["connectionCount"]; ok {
		t.Fatal("stale count")
	}
}

func TestDeviceEvidenceLegacyAndWeak(t *testing.T) {
	r, b, _ := deviceFixture()
	if err := b.restore(json.RawMessage(`{"` + deviceA + `":{"First":90,"Last":95,"Addresses":[{"key":"` + deviceA + `","ip":"192.0.2.1","at":95}]}}`)); err != nil {
		t.Fatal(err)
	}
	if b.views(100, true)[0].LastOnline != 0 {
		t.Fatal("inferred activity from old record")
	}
	for _, tc := range []struct {
		at    int64
		state string
		want  int64
	}{{100, "STALE", 0}, {105, "REACHABLE", 105}, {110, "STALE", 105}} {
		b.hints = deviceSources(tc.at, []string{"lan"}, nil, strings.NewReader("192.0.2.1 dev lan lladdr "+deviceA[2:]+" "+tc.state), nil)
		b.sample(r, deviceTick(tc.at))
		v := b.views(tc.at, true)[0]
		if v.LastOnline != tc.want || v.Last != tc.at {
			t.Fatal(v)
		}
	}
	b.hints = deviceSources(115, nil, strings.NewReader("0 "+deviceA[2:]+" 192.0.2.1 phone"), nil, nil)
	b.sample(r, deviceTick(115))
	raw, _ := json.Marshal(b.snapshot())
	if err := b.restore(raw); err != nil {
		t.Fatal(err)
	}
	v := b.views(115, true)[0]
	if v.Last != 115 || v.LastOnline != 105 || v.State != "unknown" {
		t.Fatal(v)
	}
	if _, ok := deviceEvidenceDetail(t, r, b)["connectionCount"]; ok {
		t.Fatal("missing source returned zero")
	}
}

func TestDeviceEvidenceMergedAndPartial(t *testing.T) {
	r, b, _ := deviceFixture()
	leases := "0 " + deviceA[2:] + " 192.0.2.1 phone\n0 " + deviceB[2:] + " 192.0.2.2 laptop"
	const flow = "ipv4 2 tcp 6 500 ESTABLISHED src=192.0.2.1 dst=192.0.2.9 sport=1 dport=80 [ASSURED]\n"
	flows := strings.Repeat(flow, 8) + strings.Repeat(strings.Replace(flow, "192.0.2.1", "192.0.2.2", 1), 7)
	b.hints = deviceSources(2000, nil, strings.NewReader(leases), nil, strings.NewReader(flows))
	b.sample(r, deviceTick(2000))
	deviceGroupOp(t, b, r, "merge")
	check := func(n int, partial bool) {
		t.Helper()
		d := deviceEvidenceDetail(t, r, b)
		if d["connectionCount"] != n || d["connectionsTruncated"] != (n > 12) || d["connectionsIncomplete"] != partial || len(d["connections"].([]string)) != min(12, n) {
			t.Fatalf("count=%v partial=%v", d["connectionCount"], d["connectionsIncomplete"])
		}
	}
	check(15, false)
	b.hints = deviceSources(2000, nil, strings.NewReader(leases), nil, strings.NewReader(strings.Repeat(flow, deviceReadLimit/len(flow)+2)))
	check(deviceReadLimit/len(flow), true)
	b.hints = deviceSources(2000, nil, strings.NewReader(strings.Split(leases, "\n")[0]), nil, strings.NewReader(flows))
	check(8, true)
	deviceGroupOp(t, b, r, "split")
	check(8, false)
	b.hints = deviceSources(2000, nil, nil, nil, strings.NewReader(flows))
	if _, ok := deviceEvidenceDetail(t, r, b)["connectionCount"]; ok {
		t.Fatal("no IP mapping returned zero")
	}
}

func TestDeviceEvidenceAddressLimit(t *testing.T) {
	d := deviceRecord{First: 100, Last: 200}
	for i := int64(100); i <= 120; i++ {
		d.observeAddresses(deviceA, []string{"2001:db8::1", "2001:db8::2", "192.0.2.1"}, i)
	}
	if len(d.Addresses) != 3 {
		t.Fatal("simultaneous addresses churned")
	}
	for _, a := range d.Addresses {
		if a.Since != 100 || a.At != 120 || len(a.Samples) != 4 {
			t.Fatal(a)
		}
	}
	for i := int64(121); i <= 150; i++ {
		d.address(deviceA, []string{"2001:db8::a", "2001:db8::b"}[i%2], i)
	}
	if len(d.Addresses) != 8 || d.Addresses[0].IP != "192.0.2.1" {
		t.Fatal(d.Addresses)
	}
}

func TestDeviceEvidenceRollbackAddress(t *testing.T) {
	r, b, _ := deviceFixture()
	for _, at := range []int64{100, 105, 110} {
		s := deviceTick(at, Value{deviceA, Bytes{1, 0}})
		s.Entities = map[string]Entity{deviceA: {IP: "192.0.2.1"}}
		b.sample(r, s)
	}
	for _, compact := range []bool{true, false} {
		a := b.inventory(107, true, compact)[0].Addresses
		if len(a) != 1 || a[0].At != 105 || a[0].Since != 100 {
			t.Fatal(a)
		}
	}
	b.sample(r, deviceTick(107))
	raw, _ := json.Marshal(b.snapshot())
	if err := b.restore(raw); err != nil {
		t.Fatal(err)
	}
	a := b.records[deviceA].Addresses
	if len(a) != 1 || a[0].At != 105 || a[0].Since != 100 || len(a[0].Samples) != 0 {
		t.Fatal(a)
	}
}

func TestDeviceEvidenceSnapshotBudget(t *testing.T) {
	_, b, _ := deviceFixture()
	const start = 1900000000
	for i := 0; i < deviceCapacity; i++ {
		k := fmt.Sprintf("d:02:00:00:00:%02x:%02x", i/256, i%256)
		d := &deviceRecord{First: start, Last: start + 48, LastOnline: start + 48, Host: strings.Repeat("&", 96), Profile: deviceProfile{Name: strings.Repeat("&", 64), Note: strings.Repeat("<", 160), Group: strings.Repeat(">", 32)}}
		for j := 0; j < 8; j++ {
			d.Profile.Tags = append(d.Profile.Tags, fmt.Sprintf("%d%s", j, strings.Repeat("&", 23)))
			for n := 0; n < 6; n++ {
				d.address(k, fmt.Sprintf("2001:abcd:abcd:abcd:abcd:abcd:abcd:abc%d", j), start+int64(j*6+n))
			}
		}
		b.records[k] = d
	}
	raw, err := json.Marshal(b.snapshot())
	t.Logf("512 profiles with online and address evidence, %d bytes", len(raw))
	restored := new(deviceBook)
	if err != nil || len(raw) > 1<<20 || restored.restore(raw) != nil || len(restored.records) != deviceCapacity {
		t.Fatal("snapshot budget or restore")
	}
	for k, d := range restored.records {
		if d.LastOnline != start+48 || len(d.Addresses) == 0 || len(b.records[k].Addresses[0].Samples) != 4 || len(d.Profile.Tags) != 8 {
			t.Fatal("lost data")
		}
	}
}
