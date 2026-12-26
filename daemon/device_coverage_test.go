package main

import "testing"

func TestDeviceClientCoverageIndependentOfPartial(t *testing.T) {
	for _, code := range []string{"normal", "inet_starting", "offload", "offload_unknown", "relay", "service_outside", "wan_down"} {
		t.Run(code, func(t *testing.T) {
			r, b, _ := deviceFixture()
			for _, now := range []int64{100, 105, 110} {
				s := deviceTick(now, Value{deviceA, Bytes{1, 0}}, Value{deviceB, Bytes{0, 2}})
				s.Seconds = 5
				partial := code != "normal" && (code != "inet_starting" || now == 105)
				if partial {
					s.Telemetry = Telemetry{Partial: true, Issues: []Issue{{Code: code}}}
					s.Offload = code == "offload"
				}
				b.sample(r, s)
				if partial && (!s.Telemetry.Partial || len(s.Telemetry.Issues) != 1 || s.Telemetry.Issues[0].Code != code) {
					t.Fatal("diagnostic lost")
				}
				if now == 100 {
					deviceGroupOp(t, b, r, "merge")
				}
			}
			if d := r.Devices(); len(d) != 1 || d[0].State != "online" {
				t.Fatal(d)
			}
			for _, c := range []*deviceClock{&b.records[deviceA].Clock, &b.records[deviceB].Clock, b.records[deviceA].Union} {
				if c.Online != 10 || c.Continuous != 10 || c.Known != 10 {
					t.Fatalf("clock = %+v", c)
				}
			}
		})
	}
}

func TestDeviceNoClientCoverageStopsClocks(t *testing.T) {
	for _, reason := range []string{"missing_clients", "lan_partial", "invalid", "unknown_state"} {
		t.Run(reason, func(t *testing.T) {
			r, b, _ := deviceFixture()
			a := Value{deviceA, Bytes{1, 0}}
			b.sample(r, deviceTick(100, a))
			b.sample(r, deviceTick(105, a))
			for _, now := range []int64{110, 115} {
				s := deviceTick(now, a)
				switch reason {
				case "missing_clients", "lan_partial":
					s.Clients = false
					s.Telemetry.Partial = reason == "lan_partial"
				case "invalid":
					s.Valid = false
				case "unknown_state":
					s = deviceTick(now + 100)
				}
				b.sample(r, s)
			}
			d := b.records[deviceA]
			if d.Last != 105 || d.Clock.Online != 5 || d.Clock.Known != 5 || d.Clock.Continuous != 0 {
				t.Fatal(d)
			}
		})
	}
}
