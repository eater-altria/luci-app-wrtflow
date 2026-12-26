package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestDeviceSharedRollback(t *testing.T) {
	const a, b = "2001:db8::1", "2001:db8::2"
	for _, tc := range []struct {
		name                           string
		remove, rollback, restartFirst bool
		want                           int
	}{
		{"stable", false, false, false, 2},
		{"discardFuture", true, true, false, 2},
		{"restoreBeforeRollback", true, true, true, 2},
		{"realRemoval", true, false, false, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, book, _ := deviceFixture()
			sample := func(at int64, ips ...string) {
				var lines strings.Builder
				for _, ip := range ips {
					lines.WriteString(ip + " dev lan lladdr " + deviceA[2:] + " STALE\n")
				}
				book.hints = deviceSources(at, []string{"lan"}, nil, strings.NewReader(lines.String()), nil)
				book.sample(r, deviceTick(at))
			}
			restart := func() {
				t.Helper()
				r.order = []string{"devices"}
				r.modules["devices"] = Module{Snapshot: book.snapshot}
				dir := t.TempDir()
				if err := (&stateStore{dir: dir}).save(r, "devices"); err != nil {
					t.Fatal(err)
				}
				book = new(deviceBook)
				r.modules["devices"] = Module{Restore: book.restore}
				(&stateStore{dir: dir}).load(r)
				if len(book.records) != 1 || book.records[deviceA].Profile.Name != "desk" {
					t.Fatal("profile lost")
				}
			}
			sample(100, a, b)
			book.records[deviceA].Profile.Name = "desk"
			s := deviceTick(105)
			s.Entities = map[string]Entity{}
			s.clients(map[Pair]Bytes{{MAC: deviceA[2:], IP: a}: {1, 0}}, nil, nil)
			book.sample(r, s)
			if tc.remove {
				sample(120, a)
			}
			if tc.restartFirst {
				restart()
			}
			if tc.rollback {
				for _, addr := range book.views(105, true)[0].Addresses {
					if !addr.Shared {
						t.Errorf("lost sharing in projection at 105 for %s", addr.IP)
					}
				}
				book.sample(r, deviceTick(105))
			}
			restart()
			sample(140, a, b)
			restart()
			v := deviceEvidenceDetail(t, r, book)["device"].(deviceView)
			if len(v.Addresses) != tc.want {
				t.Fatalf("got %d rows want %d", len(v.Addresses), tc.want)
			}
			if tc.want == 2 {
				for _, addr := range v.Addresses {
					if addr.Since != 100 || addr.At != 140 || !addr.Shared {
						t.Fatal(addr)
					}
				}
			}
		})
	}
}

func TestDeviceSharedFutureAddition(t *testing.T) {
	const a, b = "2001:db8::1", "2001:db8::2"
	d := deviceRecord{First: 100, Last: 120}
	d.observeAddresses(deviceA, []string{a}, 100)
	d.observeAddresses(deviceA, []string{a, b}, 120)
	if d.Addresses[0].asOf(105).Shared {
		t.Fatal("future membership survived rollback")
	}
	raw, _ := json.Marshal(map[string]deviceRecord{deviceA: d})
	book := new(deviceBook)
	if err := book.restore(raw); err != nil {
		t.Fatal(err)
	}
	r, _, _ := deviceFixture()
	book.sample(r, deviceTick(105))
	if v := book.records[deviceA].Addresses; len(v) != 1 || v[0].Shared {
		t.Fatal(v)
	}
}

func TestDeviceSharedLegacyAndLimits(t *testing.T) {
	const ip = "2001:db8::1"
	legacy := deviceAddress{Key: deviceA, IP: ip, At: 100, Shared: true}
	restore := func(a deviceAddress) (*deviceBook, error) {
		raw, err := json.Marshal(map[string]deviceRecord{deviceA: {First: 100, Last: 300, Addresses: []deviceAddress{a}}})
		if err != nil {
			t.Fatal(err)
		}
		b := new(deviceBook)
		return b, b.restore(raw)
	}
	b, err := restore(legacy)
	if err != nil {
		t.Fatal(err)
	}
	d := b.records[deviceA]
	d.observeAddresses(deviceA, []string{ip}, 120)
	if !d.Addresses[0].asOf(105).Shared || d.Addresses[0].Shared {
		t.Fatal("legacy sharing lost")
	}
	for _, timestamps := range [][]int64{{99}, {120, 120}, {130, 120}, {253402300800}, {100, 101, 102, 103, 104}} {
		invalid := legacy
		invalid.SharedChanges = timestamps
		if _, err = restore(invalid); err == nil {
			t.Fatal("accepted invalid transitions", timestamps)
		}
	}
	for i := int64(121); i <= 200; i++ {
		ips := []string{ip}
		if i%2 == 1 {
			ips = append(ips, "2001:db8::2")
		}
		d.observeAddresses(deviceA, ips, i)
	}
	a := d.Addresses[len(d.Addresses)-1]
	if a.IP != ip || len(a.SharedChanges) > deviceSharedLimit || !a.asOf(199).Shared || a.asOf(198).Shared {
		t.Fatal(a)
	}
	if _, err = restore(a); err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(b.views(199, true)); strings.Contains(string(raw), "sharedChanges") {
		t.Fatal("internal changes leaked")
	}
}

func TestDeviceSharedCapacity(t *testing.T) {
	_, b, _ := deviceFixture()
	const start = 1900000000
	var parent string
	for i := 0; i < 512; i++ {
		k := fmt.Sprintf("d:02:00:00:00:%02x:%02x", i/256, i%256)
		p := deviceProfile{Name: strings.Repeat("&", 64), Note: strings.Repeat("<", 160), Group: strings.Repeat(">", 32), Pinned: true, Kind: "smartphone", Icon: "smartphone"}
		for j := 0; j < 8; j++ {
			p.Tags = append(p.Tags, fmt.Sprintf("%d%s", j, strings.Repeat("&", 23)))
		}
		d := &deviceRecord{First: start, Last: start + 100, LastOnline: start + 99, Profile: p, Host: strings.Repeat("&", 96)}
		d.revision()
		for j := 0; j < 16; j++ {
			d.Clock.Timeline = append(d.Clock.Timeline, deviceTransition{start + int64(j), "unknown"})
		}
		for j := 0; j < 8; j++ {
			a := deviceAddress{Key: k, IP: fmt.Sprintf("2001:abcd:abcd:abcd:abcd:abcd:abcd:abc%d", j), At: start + 90, Since: start, Samples: []int64{start + 1, start + 2, start + 3, start + 4}}
			for n := int64(0); n < deviceSharedLimit; n++ {
				a.setShared(start+n*10, !a.Shared)
			}
			d.Addresses = append(d.Addresses, a)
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
	t.Logf("512 profiles with bounded membership history: %d bytes", len(raw))
	restored := new(deviceBook)
	if err != nil || len(raw) > 1<<20 || restored.restore(raw) != nil || len(restored.records) != 512 {
		t.Fatal("capacity or restore")
	}
	for k, d := range b.records {
		x := restored.records[k]
		if x == nil || !reflect.DeepEqual(d.Profile, x.Profile) || x.Parent != d.Parent || x.LastOnline != d.LastOnline || len(x.Addresses) == 0 || len(x.Addresses[0].SharedChanges) != deviceSharedLimit || len(d.Addresses) != 8 {
			t.Fatal("lost evidence or profile", k)
		}
	}
}
