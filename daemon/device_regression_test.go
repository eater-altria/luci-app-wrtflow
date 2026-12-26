package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func deviceGroupOp(t *testing.T, b *deviceBook, r *Runtime, op string) {
	t.Helper()
	keys := []string{deviceA}
	if op == "merge" {
		keys = append(keys, deviceB)
	}
	raw, _ := json.Marshal(map[string]any{"keys": keys})
	if _, err := b.write(context.Background(), r, op, raw); err != nil {
		t.Fatal(err)
	}
}
func TestDeviceSplitClocks(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprint(restart), func(t *testing.T) {
			r, b, _ := deviceFixture()
			a, c := Value{deviceA, Bytes{1, 0}}, Value{deviceB, Bytes{1, 0}}
			b.sample(r, deviceTick(100, a, c))
			deviceGroupOp(t, b, r, "merge")
			for i := int64(105); i <= 300; i += 5 {
				b.sample(r, deviceTick(i, c))
			}
			if restart {
				raw, _ := json.Marshal(b.snapshot())
				b = new(deviceBook)
				if b.restore(raw) != nil {
					t.Fatal("restore")
				}
			}
			if v := b.views(300, true)[0]; v.Online != 200 || v.Known != 200 {
				t.Fatal(v)
			}
			deviceGroupOp(t, b, r, "split")
			if x, y := b.records[deviceA], b.records[deviceB]; x.Clock.Online != 90 || x.Clock.Known != 90 || y.Clock.Online != 200 {
				t.Fatal(x.Clock, y.Clock)
			}
		})
	}
}
func TestDeviceMissingFrames(t *testing.T) {
	for _, end := range []int64{115, 105} {
		r, b, _ := deviceFixture()
		a := Value{deviceA, Bytes{1, 0}}
		b.sample(r, deviceTick(100, a))
		s := deviceTick(end, a)
		if end == 105 {
			s.Seconds = 2
		}
		b.sample(r, s)
		if v := b.records[deviceA].Clock; v.Online > 2 || v.Known > 2 || v.Continuous > 2 {
			t.Errorf("%d %+v", end, v)
		}
	}
}
func TestDeviceInvalidEvidence(t *testing.T) {
	r, b, _ := deviceFixture()
	s := deviceTick(120, Value{deviceA, Bytes{1, 0}})
	s.Valid = false
	b.sample(r, s)
	b.sample(r, deviceTick(125))
	if len(r.Devices()) > 0 || len(r.Events()) > 0 {
		t.Fatal(r.Devices(), r.Events())
	}
}
func TestDeviceHintTimes(t *testing.T) {
	r, b, _ := deviceFixture()
	b.hints = deviceSources(130, []string{"lan"}, nil, strings.NewReader("fd00::1 dev lan lladdr "+deviceA[2:]+" STALE"), nil)
	b.sample(r, deviceTick(130))
	b.sample(r, deviceTick(170))
	if a := b.records[deviceA].Addresses[0]; a.At != 130 {
		t.Fatal(a)
	}
}
func TestDeviceExpanded(t *testing.T) {
	c := deviceSources(130, []string{"lan"}, nil, strings.NewReader("fd00::1 dev lan lladdr "+deviceA[2:]+" STALE"), strings.NewReader("ipv6 10 udp 17 115 src=FD00:0000:0000:0000:0000:0000:0000:0001 dst=2001:0DB8::01 sport=2333 dport=53 [ASSURED]"))
	if h := c.hosts[deviceA]; !h.reachable || len(h.connections) != 1 || !strings.Contains(h.connections[0], "2001:db8::1") {
		t.Fatal(h)
	}
}
func TestDeviceCurvePrefixes(t *testing.T) {
	r, b, h := deviceFixture()
	s := deviceTick(100, Value{deviceA, Bytes{1, 0}}, Value{deviceB, Bytes{1, 0}})
	h.tiers[2] = []Frame{s.Frame}
	b.sample(r, s)
	deviceGroupOp(t, b, r, "merge")
	raw, _ := json.Marshal(map[string]any{"key": deviceA, "zone": "UTC", "from": 95, "to": 100})
	d, err := b.read(context.Background(), r, "detail", raw)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(d.(map[string]any)["series"])
	if string(got) != "[0,0,0,0,2]" {
		t.Fatal(string(got))
	}
}
func TestDeviceCompactList(t *testing.T) {
	r, b, _ := deviceFixture()
	for i := 0; i < 500; i++ {
		k := fmt.Sprintf("d:02:00:00:00:%02x:%02x", i/256, i%256)
		d := &deviceRecord{First: 100, Last: 100, state: "online", Profile: deviceProfile{Name: strings.Repeat("n", 64), Note: strings.Repeat("x", 160), Group: strings.Repeat("g", 32), Kind: "smartphone", Icon: "smartphone"}}
		for j := 0; j < 8; j++ {
			d.Profile.Tags = append(d.Profile.Tags, fmt.Sprintf("%024d", j))
			d.address(k, fmt.Sprintf("2001:abcd:abcd:abcd:abcd:abcd:abcd:abc%d", j), 1900000000)
		}
		for j := 0; j < 16; j++ {
			d.Clock.Timeline = append(d.Clock.Timeline, deviceTransition{1900000000, "unknown"})
		}
		b.records[k] = d
	}
	data, e := b.read(context.Background(), r, "list", []byte("{}"))
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(data)
	t.Log(len(raw))
	if len(raw) > 1<<20 || strings.Contains(string(raw), `"timeline"`) {
		t.Fatal("oversized list")
	}
}

func TestDeviceAlternatingMembers(t *testing.T) {
	r, b, _ := deviceFixture()
	a, c := Value{deviceA, Bytes{1, 0}}, Value{deviceB, Bytes{1, 0}}
	b.sample(r, deviceTick(100, a, c))
	deviceGroupOp(t, b, r, "merge")
	for i := int64(105); i <= 500; i += 5 {
		active := a
		if (i-105)/100%2 == 0 {
			active = c
		}
		b.sample(r, deviceTick(i, active))
	}
	if v := b.views(500, true)[0]; v.Online != 400 || v.Continuous != 400 || v.Known != 400 {
		t.Fatal(v)
	}
	deviceGroupOp(t, b, r, "split")
	for _, d := range b.records {
		if d.Clock.Online >= 400 || d.Clock.Online < 300 {
			t.Fatal(d.Clock)
		}
	}
}

func TestDeviceUnionBudget(t *testing.T) {
	_, b, _ := deviceFixture()
	var parent string
	for i := 0; i < deviceCapacity; i++ {
		k := fmt.Sprintf("d:02:00:00:00:%02x:%02x", i/256, i%256)
		d := &deviceRecord{First: 100, Last: 1900000000, Host: strings.Repeat("h", 96), Profile: deviceProfile{Name: strings.Repeat("n", 64), Note: strings.Repeat("x", 160), Group: strings.Repeat("g", 32), Kind: "smartphone", Icon: "smartphone"}}
		for j := 0; j < 8; j++ {
			d.Profile.Tags = append(d.Profile.Tags, fmt.Sprintf("%024d", j))
			d.address(k, fmt.Sprintf("2001:abcd:abcd:abcd:abcd:abcd:abcd:abc%d", j), 1900000000)
		}
		for j := 0; j < 16; j++ {
			d.Clock.Timeline = append(d.Clock.Timeline, deviceTransition{1900000000, "unknown"})
		}
		if i%2 == 0 {
			parent = k
			d.Union = d.Clock.clone()
			d.Union.Known = 200
			d.Union.Online = 100
		} else {
			d.Parent = parent
		}
		b.records[k] = d
	}
	raw, _ := json.Marshal(b.snapshot())
	t.Log(len(raw))
	if len(raw) > 1<<20 || b.restore(raw) != nil || len(b.groups()) != 256 {
		t.Fatal("snapshot")
	}
	for _, d := range b.records {
		if d.Parent == "" && (d.Union == nil || d.Union.Online != 100 || d.Clock.Online != 0) {
			t.Fatal("clocks")
		}
	}
}
