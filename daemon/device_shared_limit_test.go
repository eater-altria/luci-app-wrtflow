package main

import (
	"bytes"
	"encoding/json"
	"fmt"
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
