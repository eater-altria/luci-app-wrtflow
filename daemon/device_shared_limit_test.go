package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeviceSharedLimitRollback(t *testing.T) {
	const a, b = "2001:db8::1", "2001:db8::2"
	for _, counter := range []string{a, b} {
		for _, restart := range []bool{false, true} {
			for _, mode := range []string{"rollback", "real", "four", "five"} {
				t.Run(fmt.Sprint(mode, "-", counter[len(counter)-1:], "-", restart), func(t *testing.T) {
					r, book, _ := deviceFixture()
					sample := func(at int64, ips ...string) {
						var lines strings.Builder
						for _, ip := range ips {
							fmt.Fprintf(&lines, "%s dev lan lladdr %s STALE\n", ip, deviceA[2:])
						}
						book.hints = deviceSources(at, []string{"lan"}, nil, strings.NewReader(lines.String()), nil)
						book.sample(r, deviceTick(at))
					}
					roundtrip := func() {
						t.Helper()
						if !restart {
							return
						}
						raw, e := json.Marshal(book.snapshot())
						if e != nil {
							t.Fatal(e)
						}
						next := new(deviceBook)
						if e = next.restore(raw); e != nil {
							t.Fatal(e)
						}
						x, _ := json.Marshal(book.records[deviceA].Addresses)
						y, _ := json.Marshal(next.records[deviceA].Addresses)
						if !bytes.Equal(x, y) {
							t.Fatal("roundtrip")
						}
						book = next
					}
					sample(100, a, b)
					s := deviceTick(105)
					s.Entities = map[string]Entity{}
					s.clients(map[Pair]Bytes{{MAC: deviceA[2:], IP: counter}: {1, 0}}, nil, nil)
					book.sample(r, s)
					sample(120, a)
					if mode == "four" || mode == "five" {
						sample(130, a, b)
						sample(140, a)
					}
					if mode == "five" {
						sample(150, a, b)
					}
					roundtrip()
					want := 2
					if mode != "real" {
						book.sample(r, deviceTick(105))
						for _, addr := range book.records[deviceA].Addresses {
							if !addr.Shared || addr.At > 105 {
								t.Fatalf("invalid membership after rollback: %+v", addr)
							}
						}
						roundtrip()
					} else {
						want = 3
					}
					sample(160, a, b)
					roundtrip()
					detail := deviceEvidenceDetail(t, r, book)
					v := detail["device"].(deviceView)
					if len(v.Addresses) != want {
						t.Fatalf("want %d got %d %+v", want, len(v.Addresses), v.Addresses)
					}
				})
			}
		}
	}
}

func TestDeviceSharedLimitAnchor(t *testing.T) {
	for _, initial := range []bool{true, false} {
		t.Run(fmt.Sprint(initial), func(t *testing.T) {
			a := deviceAddress{Key: deviceA, IP: "2001:db8::1", Since: 100, At: 300}
			if initial {
				a.setShared(100, true)
			}
			for at := int64(120); at <= 260; at += 10 {
				a.setShared(at, !a.Shared)
				if len(a.SharedChanges) > 4 {
					t.Fatal("unbounded transitions")
				}
				if a.asOf(105).Shared != initial {
					t.Errorf("after %d lost initial membership", at)
				}
				if a.asOf(120).Shared == initial || (at >= 130 && a.asOf(129).Shared == initial) {
					t.Errorf("after %d lost first transition", at)
				}
				if !initial && at >= 130 && a.asOf(130).Shared {
					t.Errorf("after %d lost end of first shared interval", at)
				}
				if a.asOf(at).Shared != a.Shared || a.asOf(at-1).Shared == a.Shared {
					t.Fatal("latest boundary lost", at)
				}
				if initial && at == 150 {
					for _, ts := range []int64{105, 119, 120, 129, 130, 139, 140, 149, 150} {
						want := ts < 120 || ts >= 130 && ts < 140 || ts >= 150
						if got := a.asOf(ts).Shared; got != want {
							t.Errorf("at %d shared=%v want=%v", ts, got, want)
						}
					}
				}
			}
		})
	}
}

func TestDeviceSharedDelayedStart(t *testing.T) {
	const a, b = "2001:db8::1", "2001:db8::2"
	for _, disk := range []bool{false, true} {
		for _, counter := range []string{a, b} {
			for _, at := range []int64{100, 109, 110, 115, 119, 120, 129, 140, 149, 150} {
				t.Run(fmt.Sprintf("disk=%t/counter=%s/at=%d", disk, counter[len(counter)-1:], at), func(t *testing.T) {
					r, book, _ := deviceFixture()
					r.order = []string{"devices"}
					restart := func() {
						t.Helper()
						if !disk {
							return
						}
						ss := stateStore{dir: t.TempDir()}
						r.modules["devices"] = Module{Snapshot: book.snapshot}
						if err := ss.save(r, "devices"); err != nil {
							t.Fatal(err)
						}
						next := new(deviceBook)
						r.modules["devices"] = Module{Restore: next.restore}
						(&stateStore{dir: ss.dir}).load(r)
						if next.records[deviceA] == nil || next.records[deviceA].Profile.Name != "desk" {
							t.Fatal("lost profile")
						}
						book = next
					}
					sample := func(now int64, ips ...string) {
						var lines strings.Builder
						for _, ip := range ips {
							fmt.Fprintf(&lines, "%s dev lan lladdr %s STALE\n", ip, deviceA[2:])
						}
						book.hints = deviceSources(now, []string{"lan"}, nil, strings.NewReader(lines.String()), nil)
						book.sample(r, deviceTick(now))
					}
					sample(100, a)
					book.records[deviceA].Profile.Name = "desk"
					sample(110, a, b)
					s := deviceTick(115)
					s.Entities = map[string]Entity{}
					s.clients(map[Pair]Bytes{{MAC: deviceA[2:], IP: counter}: {1, 0}}, nil, nil)
					book.sample(r, s)
					sample(120, a)
					sample(130, a, b)
					sample(140, a)
					sample(150, a, b)
					restart()
					if at < 150 {
						book.sample(r, deviceTick(at))
					}
					restart()
					wantShared := at >= 110 && at < 120 || at == 150
					for _, addr := range book.records[deviceA].Addresses {
						if len(addr.SharedChanges) > 4 {
							t.Fatal("too many changes")
						}
						if addr.IP == a && addr.Shared != wantShared {
							t.Errorf("shared=%t want %t", addr.Shared, wantShared)
						}
					}
					sample(160, a, b)
					restart()
					want := 2
					if at >= 120 {
						want++
					}
					if at >= 140 {
						want++
					}
					got := deviceEvidenceDetail(t, r, book)["device"].(deviceView)
					if len(got.Addresses) != want {
						t.Errorf("got %d address records want %d", len(got.Addresses), want)
					}
				})
			}
		}
	}
}

func TestDeviceSharedMissingSupplementUnchanged(t *testing.T) {
	ss, r, _ := deviceStateFixture(t)
	if err := os.Remove(filepath.Join(ss.dir, "devices-extra.state.gz")); err != nil {
		t.Fatal(err)
	}
	if err := ss.save(r, "devices"); err != nil {
		t.Fatal(err)
	}
	fresh, _, _ := deviceFixture()
	(&stateStore{dir: ss.dir}).load(fresh)
	d := fresh.modules["devices"].Snapshot().(map[string]deviceRecord)[deviceA]
	if d.LastOnline != 100 || len(d.Addresses) != 1 || !d.Addresses[0].Shared {
		t.Fatal("unchanged evidence not recreated")
	}
}
