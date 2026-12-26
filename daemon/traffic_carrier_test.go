package main

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"
)

type carrierFixture struct {
	s Sampler
	c trafficConfig
	l map[string]Link
}

func newCarrierFixture() *carrierFixture {
	return &carrierFixture{
		s: Sampler{networks: map[string]Network{
			"dsl": {Name: "dsl", Up: true, Protocol: "pppoe", Device: "eth0.10", L3: "ppp0"},
			"lan": relayLAN(),
		}},
		c: trafficConfig{WANs: []string{"dsl"}, LANs: []string{"lan"}, Carriers: map[string]string{"dsl": "eth0.10"}},
		l: map[string]Link{
			"eth0":    {Index: "1", Up: true, Role: "other"},
			"eth0.10": {Index: "2", IfLink: "1", Up: true, Role: "wan"},
			"ppp0":    {Index: "3", Up: true, Role: "wan"},
			"br-lan":  {Index: "4", Up: true, Role: "lan"},
		},
	}
}

func (f *carrierFixture) sample(t *testing.T, want *Bytes, source string, conflict bool) Observation {
	t.Helper()
	for k, l := range f.l {
		d := uint64(10)
		if k == "eth0.10" {
			d = 120
		} else if k == "ppp0" {
			d = 80
		}
		l.RX += d
		l.TX += d / 2
		f.l[k] = l
	}
	f.s.config = &f.c
	o := Observation{Entities: map[string]Entity{}}
	ls, ws := f.s.selectNetworks(&o, f.c)
	f.s.linksAt = time.Now().Add(-5 * time.Second)
	wan, _, _ := f.s.interfaces(&o, ls, ws, maps.Clone(f.l))
	st := o.Telemetry.WANs[0]
	if st.Up && st.Device == "ppp0" && (!slices.Contains(wan, "ppp0") || o.WAN != "ppp0") {
		t.Fatal("lost logical path", wan)
	}
	if st.CounterDevice != source {
		t.Errorf("counter %q want %q", st.CounterDevice, source)
	}
	if slices.ContainsFunc(o.Telemetry.Issues, func(i Issue) bool { return i.Code == "pppoe_conflict" }) != conflict {
		t.Errorf("issues %v", o.Telemetry.Issues)
	}
	count := 0
	for _, v := range o.Values {
		if v.Key == "wan" {
			count++
			if want == nil || v.Bytes != *want {
				t.Errorf("unexpected WAN %v want %v", v.Bytes, want)
			}
		}
	}
	if count > 1 || want != nil && count == 0 {
		t.Errorf("WAN count %d want %v", count, want)
	}
	return o
}

func TestCarrierSwitch(t *testing.T) {
	f := newCarrierFixture()
	f.c.Carriers = nil
	f.sample(t, nil, "ppp0", false)
	o := f.sample(t, &Bytes{80, 40}, "ppp0", false)
	if o.Telemetry.WANs[0].Carrier != "eth0.10" {
		t.Error("missing carrier")
	}
	epoch := f.s.lastWAN
	f.c.Carriers = map[string]string{"dsl": "eth0.10"}
	f.sample(t, nil, "eth0.10", false)
	o = f.sample(t, &Bytes{120, 60}, "eth0.10", false)
	if f.s.lastWAN != epoch || !slices.Contains(o.Values, Value{"i:ppp0", Bytes{80, 40}}) || !slices.Contains(o.Values, Value{"i:eth0.10", Bytes{120, 60}}) {
		t.Fatal(o.Values)
	}
	for i, k := range []string{"ppp0", "eth0.10"} {
		l := f.l[k]
		l.Index = []string{"31", "32"}[i]
		f.l[k] = l
		if o := f.sample(t, nil, "", true); o.Telemetry.WANs[0].Carrier != "eth0.10" {
			t.Fatal("lost carrier mapping during rebuild", o.Telemetry.WANs)
		}
		f.sample(t, &Bytes{120, 60}, "eth0.10", false)
	}
	f.c.Carriers = nil
	f.sample(t, nil, "ppp0", false)
	f.sample(t, &Bytes{80, 40}, "ppp0", false)
}

func TestCarrierConflicts(t *testing.T) {
	for _, name := range []string{"wrong", "dhcp", "missing", "down", "lan", "other", "shared", "ancestor", "child", "bridge", "alias", "unknown", "same", "duplicate index", "unmanaged"} {
		t.Run(name, func(t *testing.T) {
			f := newCarrierFixture()
			n := f.s.networks["dsl"]
			switch name {
			case "wrong":
				f.c.Carriers["dsl"] = "eth0"
			case "dhcp":
				n.Protocol = "dhcp"
			case "missing":
				delete(f.l, "eth0.10")
			case "down":
				l := f.l[n.Device]
				l.Up = false
				f.l[n.Device] = l
			case "lan":
				f.s.networks["lan"] = Network{Up: true, L3: "br-lan", Device: n.Device}
			case "other":
				f.s.networks["other"] = Network{Up: true, L3: n.Device}
			case "shared":
				f.s.networks["other"] = Network{Up: true, Protocol: "pppoe", L3: "ppp1", Device: n.Device}
			case "ancestor":
				f.s.networks["other"] = Network{Up: true, L3: "eth0"}
			case "child":
				f.s.networks["other"] = Network{Up: true, L3: "eth0.10.20"}
			case "bridge":
				f.l["br-lan"] = Link{Up: true, Index: "4", Lower: []string{n.Device}, Role: "lan"}
			case "alias":
				f.s.networks["other"] = Network{Up: true, L3: n.L3}
			case "unknown":
				n.Up = false // missing up decodes to false with upUnknown set
				n.upUnknown = true
			case "same":
				n.Device = n.L3
			case "duplicate index":
				f.l["alias"] = Link{Up: true, Index: "2"}
			case "unmanaged":
				f.l["vlan"] = Link{Up: true, Index: "5", IfLink: "2"}
			}
			f.s.networks["dsl"] = n
			f.sample(t, nil, "", true)
			f.sample(t, nil, "", true)
		})
	}
}

func TestCarrierSiblings(t *testing.T) {
	f := newCarrierFixture()
	f.s.networks["second"] = Network{Up: true, L3: "eth0.20", Device: "eth0.20"}
	f.l["eth0.20"] = Link{Index: "5", IfLink: "1", Up: true, Role: "wan"}
	f.c.WANs = append(f.c.WANs, "second")
	f.sample(t, nil, "eth0.10", false)
	f.sample(t, &Bytes{130, 65}, "eth0.10", false)
	f.s.networks["extra"] = Network{Up: true, L3: "eth0.10"}
	f.sample(t, nil, "", true)
	delete(f.s.networks, "extra")
	f.sample(t, nil, "eth0.10", false)
	f.sample(t, &Bytes{130, 65}, "eth0.10", false)
	f.s.networks["dsl"] = Network{}
	f.sample(t, nil, "", false)
	f.sample(t, &Bytes{10, 5}, "", false)
}

func TestCarrierNetifdNames(t *testing.T) {
	for _, tc := range []struct {
		name     string
		conflict bool
	}{
		{"dsl", true}, {"guest-network", true}, {"unrelated-network", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCarrierFixture()
			other := Network{Name: tc.name, Up: true, L3: "eth0.10"}
			if !tc.conflict {
				other.L3 = "eth0.20"
			}
			lan := relayLAN()
			lan.Name = "lan"
			f.s.indexNetworks([]Network{other, lan, f.s.networks["dsl"]}, f.c.Carriers)
			if tc.conflict {
				f.sample(t, nil, "", true)
				f.sample(t, nil, "", true)
			} else {
				f.sample(t, nil, "eth0.10", false)
				f.sample(t, &Bytes{120, 60}, "eth0.10", false)
			}
		})
	}
}

func TestCarrierRecoveryToLogical(t *testing.T) {
	f := newCarrierFixture()
	f.s.networks["other"] = Network{Up: true, L3: "eth0.10"}
	f.sample(t, nil, "", true)
	f.c.Carriers = nil
	f.sample(t, nil, "ppp0", false)
	f.sample(t, &Bytes{80, 40}, "ppp0", false)
}

func TestCarrierHistory(t *testing.T) {
	f := newCarrierFixture()
	f.c.Carriers = nil
	h := newHistory(7)
	r := newRuntime(h.snapshot, nil)
	r.now = func() time.Time { return time.Unix(t0+30, 0) }
	f.sample(t, nil, "ppp0", false)
	for i := range 4 {
		var o Observation
		switch i {
		case 0:
			o = f.sample(t, &Bytes{80, 40}, "ppp0", false)
		case 1:
			f.c.Carriers = map[string]string{"dsl": "eth0.10"}
			o = f.sample(t, nil, "eth0.10", false)
		case 2:
			o = f.sample(t, &Bytes{120, 60}, "eth0.10", false)
		case 3:
			f.s.networks["extra"] = Network{Up: true, L3: "eth0.10"}
			o = f.sample(t, nil, "", true)
		}
		o.Start = t0 + 5*int64(i)
		o.End = o.Start + 5
		o.Clients = true
		o.dimension("router", "router", "router", "", Bytes{})
		if !h.record(o) {
			t.Fatalf("frame %d lost", i)
		}
	}
	for key, want := range map[string]trafficMeter{"wan": {Bytes{200, 100}, 10}, "i:ppp0": {Bytes{320, 160}, 20}, "i:eth0.10": {Bytes{480, 240}, 20}} {
		got := mustQuery(t, h, Query{t0, t0 + 20, key}, t0+20)
		if got.Total != want.Bytes || got.Covered != want.Seconds {
			t.Errorf("%s got %v %d", key, got.Total, got.Covered)
		}
	}
	var report struct {
		CommonWAN  trafficMeter
		Difference trafficBucket
	}
	if err := r.Read(context.Background(), "traffic.diagnostics", map[string]int64{"from": t0, "to": t0 + 20}, &report); err != nil || report.CommonWAN != (trafficMeter{Bytes{200, 100}, 10}) || report.Difference.Seconds != 10 {
		t.Error(report, err)
	}
}

func TestCarrierDualPPP(t *testing.T) {
	f := newCarrierFixture()
	f.s.networks["second"] = Network{Up: true, L3: "ppp1", Device: "eth0.20", Protocol: "pppoe"}
	f.l["eth0.20"] = Link{Index: "5", IfLink: "1", Up: true, Role: "wan"}
	f.l["ppp1"] = Link{Index: "6", Up: true, Role: "wan", Lower: []string{"eth0.20"}}
	f.c.WANs = append(f.c.WANs, "second")
	f.c.Carriers["second"] = "eth0.20"
	f.sample(t, nil, "eth0.10", false)
	o := f.sample(t, &Bytes{130, 65}, "eth0.10", false)
	if o.Telemetry.WANs[1].CounterDevice != "eth0.20" {
		t.Fatal(o.Telemetry.WANs)
	}
	f.s.networks["second"] = Network{Up: true, L3: "ppp1", Device: "eth0.10", Protocol: "pppoe"}
	f.sample(t, nil, "", true)
	f.sample(t, nil, "", true)
}

func TestCarrierSessionRename(t *testing.T) {
	f := newCarrierFixture()
	f.sample(t, nil, "eth0.10", false)
	f.sample(t, &Bytes{120, 60}, "eth0.10", false)
	n := f.s.networks["dsl"]
	n.L3 = "ppp9"
	f.s.networks["dsl"] = n
	delete(f.l, "ppp0")
	f.l["ppp9"] = Link{Up: true, Index: "99", Role: "wan"}
	if o := f.sample(t, nil, "", true); o.Telemetry.WANs[0].Carrier != "eth0.10" {
		t.Fatal("lost carrier mapping during rebuild", o.Telemetry.WANs)
	}
	f.sample(t, &Bytes{120, 60}, "eth0.10", false)
}
