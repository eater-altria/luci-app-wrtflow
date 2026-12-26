package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDeviceRecoveryState(t *testing.T) {
	for _, mode := range []string{"normal", "rollback", "legacy", "merged"} {
		t.Run(mode, func(t *testing.T) {
			r, _, _ := deviceFixture()
			m := r.modules["devices"]
			m.Sample(r, deviceTick(100, Value{deviceA, Bytes{1, 0}}, Value{deviceB, Bytes{1, 0}}))
			if _, err := m.Write(context.Background(), r, "update", json.RawMessage(`{"keys":["`+deviceA+`"],"profile":{"name":"desk"}}`)); err != nil {
				t.Fatal(err)
			}
			if mode == "merged" {
				if _, err := m.Write(context.Background(), r, "merge", json.RawMessage(`{"keys":["`+deviceA+`","`+deviceB+`"]}`)); err != nil {
					t.Fatal(err)
				}
			}
			// Inject a lease through the same book methods used by the runtime.
			_, b, _ := deviceFixture()
			raw, _ := json.Marshal(m.Snapshot())
			if err := b.restore(raw); err != nil {
				t.Fatal(err)
			}
			b.hints = deviceSources(110, nil, strings.NewReader("0 "+deviceA[2:]+" 192.0.2.1 phone"), nil, nil)
			b.sample(r, deviceTick(110))
			if mode != "normal" {
				if v := b.views(105, true); len(v) == 0 {
					t.Fatal("missing projection")
				} else {
					for _, d := range v {
						if d.Key == deviceA && d.Last != 100 {
							t.Errorf("before rollback sample last=%d", d.Last)
						}
					}
				}
				b.sample(r, deviceTick(105))
				if got := b.records[deviceA]; got.Last != 100 || got.LastOnline != 100 {
					t.Errorf("inconsistent discovery before save: %+v", got)
				}
			}
			ss := stateStore{dir: t.TempDir()}
			m.Snapshot = b.snapshot
			r.modules["devices"] = m
			if mode == "legacy" {
				old := b.snapshot().(map[string]deviceRecord)
				d := old[deviceA]
				d.Last = 0
				d.UnknownLast = true
				old[deviceA] = d
				if err := ss.write("devices", old); err != nil {
					t.Fatal(err)
				}
			} else if err := ss.save(r, "devices"); err != nil {
				t.Fatal(err)
			}
			fresh, _, _ := deviceFixture()
			(&stateStore{dir: ss.dir}).load(fresh)
			got := fresh.modules["devices"].Snapshot().(map[string]deviceRecord)
			_, err := os.Stat(filepath.Join(ss.dir, "devices.state.gz.damaged"))
			if !os.IsNotExist(err) || len(got) != 2 {
				t.Fatalf("records=%d quarantined=%v", len(got), err == nil)
			}
			want := int64(100)
			if mode == "normal" {
				want = 110
			}
			if d := got[deviceA]; d.Profile.Name != "desk" || d.Last != want || d.LastOnline != 100 || got[deviceB].Last != 100 || (got[deviceB].Parent == deviceA) != (mode == "merged") {
				t.Fatal(got)
			}
		})
	}
}

func TestDeviceRecoveryRejectInvalid(t *testing.T) {
	for _, bad := range []deviceRecord{
		{UnknownLast: true, First: 10, LastOnline: 9},
		{UnknownLast: true, First: 10, LastOnline: 253402300800},
		{UnknownLast: true, LastOnline: 10},
		{UnknownLast: true, First: 10, Last: 15, LastOnline: 10},
		{First: 10, Last: 15, LastOnline: 16},
	} {
		raw, err := json.Marshal(map[string]deviceRecord{deviceA: bad})
		if err != nil {
			t.Fatal(err)
		}
		if new(deviceBook).restore(raw) == nil {
			t.Fatalf("accepted inconsistent evidence %+v", bad)
		}
	}
}

func TestDeviceRecoveryIPv6(t *testing.T) {
	t.Run("continuous", func(t *testing.T) { checkStableIPv6(t, false) })
	t.Run("restart", func(t *testing.T) { checkStableIPv6(t, true) })
}

func checkStableIPv6(t *testing.T, restart bool) {
	r, b, _ := deviceFixture()
	const a = "2001:db8::1"
	const c = "2001:db8::2"
	neigh := func(at int64, ips ...string) {
		var lines strings.Builder
		for _, ip := range ips {
			lines.WriteString(ip + " dev lan lladdr " + deviceA[2:] + " STALE\n")
		}
		b.hints = deviceSources(at, []string{"lan"}, nil, strings.NewReader(lines.String()), nil)
	}
	for at := int64(100); at <= 180; at += 5 {
		if at%20 == 0 {
			neigh(at, a, c)
		}
		s := deviceTick(at)
		s.Entities = map[string]Entity{}
		s.clients(map[Pair]Bytes{{MAC: deviceA[2:], IP: a}: {20, 0}}, nil, nil)
		b.sample(r, s)
		if restart && at == 135 {
			// Restart between neighbor dumps, when only one endpoint has newer traffic.
			raw, err := json.Marshal(b.snapshot())
			if err != nil {
				t.Fatal(err)
			}
			b = new(deviceBook)
			if err = b.restore(raw); err != nil {
				t.Fatal(err)
			}
		}
	}
	v := deviceEvidenceDetail(t, r, b)["device"].(deviceView)
	if len(v.Addresses) != 2 {
		t.Fatalf("stable addresses generated %d rows", len(v.Addresses))
	}
	for _, addr := range v.Addresses {
		if addr.Since != 100 || addr.At != 180 {
			t.Fatal(addr)
		}
	}
	neigh(200, a)
	b.sample(r, deviceTick(200))
	neigh(220, a, c)
	b.sample(r, deviceTick(220))
	if len(b.records[deviceA].Addresses) != 3 {
		t.Fatal("lost removal and return")
	}
}

func TestDeviceRecoverySampleSpan(t *testing.T) {
	for _, mono := range []float64{15.001, 16.5, 0, 14.9, 16.501} {
		r, _, h := deviceFixture()
		r.order = []string{"devices"}
		srv := &Server{h: h}
		r.now = func() time.Time { return time.Unix(2000, 0) }
		srv.publish(r, deviceTick(1984, Value{deviceA, Bytes{1, 0}}).Observation, 5, true)
		s := deviceTick(2000, Value{deviceA, Bytes{15001, 0}})
		s.Start = 1984
		srv.publish(r, s.Observation, mono, true)
		data, err := r.modules["devices"].Read(context.Background(), r, "detail", json.RawMessage(`{"key":"`+deviceA+`","from":1984,"to":2000,"zone":"UTC"}`))
		if err != nil {
			t.Fatal(err)
		}
		v := data.(map[string]any)
		d := v["device"].(deviceView)
		p := v["periods"].(map[string]*devicePeriod)["current"]
		if mono >= 15 && mono <= 16.5 {
			if d.Online != 16 || d.Continuous != 16 || p.Seconds != 16 || p.RateSeconds != mono || p.Down != 15001 {
				t.Fatalf("mono=%v online=%d current=%+v", mono, d.Online, p)
			}
		} else if d.Online != 0 || d.Continuous != 0 || p.RateSeconds != 0 {
			t.Fatalf("invalid mono=%v", mono)
		}
	}
}
