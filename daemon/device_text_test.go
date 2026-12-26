package main

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestDeviceProfileTextBytes(t *testing.T) {
	r, b, _ := deviceFixture()
	b.sample(r, deviceTick(105, Value{deviceA, Bytes{1, 0}}))
	for _, tc := range []struct {
		k    string
		v    any
		want bool
	}{
		{"name", strings.Repeat("A&B", 9), true},
		{"name", strings.Repeat("甲", 21) + "&", true},
		{"name", strings.Repeat("甲", 22), false},
		{"note", strings.Repeat("<", 160), true},
		{"note", strings.Repeat("书", 54), false},
		{"group", strings.Repeat(">", 32), true},
		{"group", strings.Repeat("甲", 11), false},
		{"tags", []string{strings.Repeat("&", 24)}, true},
		{"tags", []string{strings.Repeat("书", 9)}, false},
	} {
		raw, _ := json.Marshal(map[string]any{"keys": []string{deviceA}, "profile": map[string]any{tc.k: tc.v}})
		_, err := b.write(context.Background(), r, "update", raw)
		if (err == nil) != tc.want {
			t.Errorf("%s accepted=%v want=%v", tc.k, err == nil, tc.want)
		}
	}
}

func TestDeviceEscapedSnapshotBudget(t *testing.T) {
	_, b, _ := deviceFixture()
	var parent string
	for i := 0; i < deviceCapacity; i++ {
		k := fmt.Sprintf("d:02:00:00:00:%02x:%02x", i/256, i%256)
		p := deviceProfile{Name: strings.Repeat("&", 64), Note: strings.Repeat("<", 160), Group: strings.Repeat(">", 32), Pinned: true}
		for j := 0; j < 8; j++ {
			p.Tags = append(p.Tags, fmt.Sprintf("%d%s", j, strings.Repeat("&", 23)))
		}
		d := &deviceRecord{First: 100, Last: 200, Host: strings.Repeat("&", 96), Profile: p}
		for j := 0; j < 16; j++ {
			d.Clock.Timeline = append(d.Clock.Timeline, deviceTransition{150, "unknown"})
		}
		for j := 0; j < 8; j++ {
			d.address(k, fmt.Sprintf("2001:abcd:abcd:abcd:abcd:abcd:abcd:abc%d", j), 190)
		}
		if i%2 == 0 {
			parent = k
			d.Union = d.Clock.clone()
		} else {
			d.Parent = parent
		}
		b.records[k] = d
	}
	raw, err := json.Marshal(b.snapshot())
	t.Logf("snapshot bytes: %d", len(raw))
	restored := new(deviceBook)
	if err != nil || len(raw) > 1<<20 || restored.restore(raw) != nil {
		t.Fatal("budget or restore")
	}
	for k, d := range b.records {
		x := restored.records[k]
		if x == nil || !reflect.DeepEqual(x.Profile, d.Profile) || x.Host != d.Host || x.Parent != d.Parent || len(d.Clock.Timeline) != 16 || len(d.Addresses) != 8 {
			t.Fatal(k)
		}
	}
}

func TestDeviceInvalidEncodedProfile(t *testing.T) {
	_, b, _ := deviceFixture()
	for _, name := range []string{"bad!", "/w==", strings.Repeat("QUFB", 22)} {
		raw, _ := json.Marshal(map[string]deviceRecord{deviceA: {Text64: true, First: 1, Last: 2, Profile: deviceProfile{Name: name}}})
		if b.restore(raw) == nil || len(b.records) != 0 {
			t.Fatal("invalid text accepted")
		}
	}
}
