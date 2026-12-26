package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func trafficFixtureCommand(t *testing.T, name, output string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/"+name, []byte("#!/bin/sh\nprintf '%s\\n' \"$B03_FIXTURE\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("B03_FIXTURE", output)
	t.Setenv("PATH", dir)
}

func TestTrafficB03Missing(t *testing.T) {
	for _, tc := range []struct {
		field     string
		known, up bool
	}{
		{"", false, false}, {`,"up":null`, false, false}, {`,"up":false`, true, false}, {`,"up":true`, true, true},
	} {
		trafficFixtureCommand(t, "ubus", `{"interface":[{"interface":"wan","l3_device":"eth1"`+tc.field+`}]}`)
		s := Sampler{wanName: "wan", nextHints: time.Now().Add(time.Minute)}
		s.refresh(context.Background(), trafficConfig{}, time.Now())
		o := Observation{Frame: Frame{End: t0}, Entities: map[string]Entity{}}
		l, w := s.selectNetworks(&o, trafficConfig{})
		s.interfaces(&o, l, w, map[string]Link{"eth1": {Index: "1", Up: true, Role: "wan"}})
		r := newRuntime(nil, nil)
		newQuality().Sample(r, Sample{Observation: o, Telemetry: o.Telemetry, Valid: true})
		state := o.Telemetry.WANs[0]
		if state.Known != tc.known || state.Up != tc.up || !tc.known && r.Signals()["quality.wanDown"] > 0 {
			t.Errorf("%q: %+v %+v", tc.field, state, r.Signals())
		}
	}
}

func TestTrafficB03Redial(t *testing.T) {
	r := newRuntime(func() *History { return newHistory(1) }, func() Status { return Status{} })
	openSettings(t.TempDir(), r)
	r.interval = 1
	a := r.modules["alerts"]
	v, e := a.Validate([]byte(`{"rules":[{"id":"r8","name":"redials","target":"wan","level":"critical","count":1,"enabled":true,"conditions":[{"metric":"quality.redials","threshold":2}]}]}`))
	if e != nil {
		t.Fatal(e)
	}
	a.Apply(r, v)
	trafficFixtureCommand(t, "ubus", `{"interface":[{"interface":"wan","up":true,"l3_device":"eth1","uptime":4},{"interface":"lan","up":true,"l3_device":"br-lan","ipv4-address":[{"address":"192.168.3.1","mask":24}]}]}`)
	s := Sampler{wanName: "wan", lanName: "lan", networks: map[string]Network{"wan": {Up: true, L3: "eth1", Uptime: 100}, "lan": relayLAN()}, software: true, nextHints: time.Now().Add(time.Minute), nextNetwork: time.Now().Add(30 * time.Second)}
	s.meter.edge.run = func(string, string, ...string) ([]byte, error) { return nil, errors.New("fixture") }
	s.meter.inet.run = s.meter.edge.run
	for i, up := range []bool{true, false, true, true, true, true, true} {
		s.readDevices = func([]Network, []Network) (map[string]Link, error) {
			return map[string]Link{"eth1": {Index: "1", Up: up, Role: "wan"}, "br-lan": {Index: "2", Up: true, Role: "lan"}}, nil
		}
		if i == 6 {
			s.nextNetwork = time.Time{} // expire the cache without sleeping
		}
		o, e := s.observe(t0 + int64(i))
		if e != nil {
			t.Fatal(e)
		}
		if got := o.Telemetry.WANs[0].Uptime; got != []int64{100, 0, 0, 0, 0, 0, 4}[i] {
			t.Errorf("second %d uptime=%d", i, got)
		}
		r.now = func() time.Time { return time.Unix(o.End, 0) }
		r.observe(Sample{Seconds: 1, Observation: o, Telemetry: o.Telemetry, Valid: true})
	}
	if r.Signals()["quality.redials"] != 1 || r.Signals()["alerts.active"] != 0 {
		t.Errorf("one recovery: %+v", r.Signals())
	}
}

func TestTrafficB03Stale(t *testing.T) {
	h := newHistory(7)
	r := newRuntime(func() *History { return h }, func() Status { return Status{} })
	sys := new(systemService)
	for _, tc := range []struct {
		intv int
		age  int64
	}{{1, 4}, {1, 5}, {1, 10}, {15, 16}, {15, 32}, {15, 33}, {5, -1}} {
		r.interval = int64(tc.intv)
		sys.options.Store(&systemConfig{Interval: tc.intv})
		r.now = func() time.Time { return time.Unix(t0+tc.age, 0) }
		r.observe(Sample{Valid: true, Observation: Observation{Frame: Frame{End: t0}}})
		var out struct{ Issues []Issue }
		if e := r.Read(context.Background(), "traffic.diagnostics", map[string]int64{"from": t0 - 5, "to": t0}, &out); e != nil {
			t.Fatal(e)
		}
		stale := func(a []Issue) bool {
			for _, x := range a {
				if x.Code == "stale" {
					return true
				}
			}
			return false
		}
		if a, b := stale(sys.health(r, Status{})), stale(out.Issues); a != b || b != (tc.age < 0 || tc.age > int64(2*tc.intv+2)) {
			t.Errorf("%+v system stale=%v traffic stale=%v", tc, a, b)
		}
	}
}

func TestTrafficB03Flags(t *testing.T) {
	trafficFixtureCommand(t, "uci", `firewall.@defaults[0].flow_offloading='true'
firewall.@defaults[0].flow_offloading_hw='yes'`)
	for _, tc := range []struct {
		raw         string
		on, unknown bool
	}{
		{"1", true, false}, {"'ON'", true, false}, {"true", true, false}, {"yes", true, false},
		{"0", false, false}, {"'off'", false, false}, {"false", false, false}, {"no", false, false},
		{"'maybe'", false, true}, {"", false, true},
	} {
		sw, hw, unknown := offloadFlags("firewall.defaults.flow_offloading=" + tc.raw + "\nfirewall.defaults.flow_offloading_hw='1'")
		if sw != tc.on || !hw || unknown != tc.unknown {
			t.Error(tc, sw, hw, unknown)
		}
	}
	s := Sampler{}
	s.refresh(context.Background(), trafficConfig{}, time.Now())
	if !s.software || !s.offload || s.unknownDefaults {
		t.Errorf("sw=%v hw=%v unknown=%v", s.software, s.offload, s.unknownDefaults)
	}
}

func TestTrafficB03DiscoverRepeated(t *testing.T) {
	data := []byte(fmt.Sprintf(`{"values":{"a":{"name":"%s","proto":"%sudp icmp","dest_ip":"192.168.1.3","src_dport":"80"}}}`, strings.Repeat(" ", 32768)+"name", strings.Repeat("tcp ", 512)))
	allocs := testing.AllocsPerRun(2, func() {
		var counts serviceCounts
		list, err := counts.discover(data)
		if err != nil || len(list) != 2 || list[0].Name != "name" || counts.duplicate != 511 || counts.invalid != 1 {
			t.Fatal(list, counts, err)
		}
	})
	t.Logf("repeated protocol allocations: %g", allocs)
	if allocs > 150 {
		t.Errorf("repeated protocol allocations: %g", allocs)
	}
}

func TestTrafficB03Retry(t *testing.T) {
	calls := 0
	owner := nftOwner{run: func(string, string, ...string) ([]byte, error) { calls++; return nil, errors.New("transient") }}
	f := func(tableSnapshot) bool { return true }
	owner.sync("inet", "old", "eth0#1", f)
	calls = 0
	owner.sync("inet", "old", "eth0#1", f)
	if calls != 0 {
		t.Fatal("unchanged failed rules must back off")
	}
	_, status := owner.sync("inet", "new", "eth0#1", f)
	if calls == 0 {
		t.Errorf("calls=%d status=%s retry=%v", calls, status, time.Until(owner.retry))
	}
	calls = 0
	owner.sync("inet", "new", "eth0#2", f)
	if calls == 0 {
		t.Fatal("new generation was throttled")
	}
	owner.sync("inet", "", "eth0#2", f)
	calls = 0
	owner.sync("inet", "new", "eth0#2", f)
	if calls == 0 {
		t.Fatal("re-enabled rules were throttled")
	}
}
