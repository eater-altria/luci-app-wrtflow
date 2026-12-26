package main

import (
	"slices"
	"testing"
)

func TestCarrierExplicitPath(t *testing.T) {
	for _, mode := range []string{"lower", "iflink", "recreate", "dual", "mixed", "multiple", "wrong-vlan-parent"} {
		t.Run(mode, func(t *testing.T) {
			f := newCarrierFixture()
			f.l["eth0.20"] = Link{Up: true, Role: "wan", Index: "5", IfLink: "1"}
			total := Bytes{120, 60}
			if mode == "dual" {
				f.c.WANs = append(f.c.WANs, "second")
				f.s.networks["second"] = Network{Up: true, L3: "eth0.20", Device: "eth0.20"}
				total = Bytes{130, 65}
			}
			p := f.l["ppp0"]
			p.Lower = []string{"eth0.10"}
			f.l["ppp0"] = p
			f.sample(t, nil, "eth0.10", false)
			f.sample(t, &total, "eth0.10", false)
			p = f.l["ppp0"]
			switch mode {
			case "lower", "dual":
				p.Lower = []string{"eth0.20"}
			case "iflink":
				p.Lower = nil
				p.IfLink = "5"
			case "recreate":
				p.Index = "6"
				p.Lower = []string{"eth0.20"}
			case "mixed":
				p.IfLink = "5"
			case "multiple":
				p.Lower = []string{"eth0.10", "eth0.20"}
			case "wrong-vlan-parent":
				p.Lower = []string{"eth0"}
			}
			f.l["ppp0"] = p
			for i := range 3 {
				o := f.sample(t, nil, "", true)
				if !slices.Contains(o.Values, Value{"i:eth0.10", Bytes{120, 60}}) || !slices.Contains(o.Values, Value{"i:eth0.20", Bytes{10, 5}}) || i > 0 && !slices.Contains(o.Values, Value{"i:ppp0", Bytes{80, 40}}) {
					t.Fatal("lost raw interfaces", o.Values)
				}
			}
			p = f.l["ppp0"]
			p.Lower = []string{"eth0.10"}
			p.IfLink = "2"
			f.l["ppp0"] = p
			if o := f.sample(t, nil, "", true); o.Telemetry.WANs[0].Carrier != "eth0.10" {
				t.Fatal("lost carrier mapping during rebuild", o.Telemetry.WANs)
			}
			f.sample(t, &total, "eth0.10", false)
		})
	}
}

func TestCarrierImplicitPath(t *testing.T) {
	for _, idx := range []string{"", "3", "0", "2"} {
		t.Run("iflink-"+idx, func(t *testing.T) {
			f := newCarrierFixture()
			p := f.l["ppp0"]
			p.IfLink = idx
			f.l["ppp0"] = p
			f.sample(t, nil, "eth0.10", false)
			f.sample(t, &Bytes{120, 60}, "eth0.10", false)
			// The session can have an active upper device even when it does
			// not itself report a lower link.
			f.l["upper"] = Link{Up: true, Index: "7", Lower: []string{"ppp0"}}
			f.sample(t, nil, "", true)
			f.sample(t, nil, "", true)
			delete(f.l, "upper")
			f.sample(t, nil, "eth0.10", false)
			f.sample(t, &Bytes{120, 60}, "eth0.10", false)
		})
	}
}

func TestCarrierRebuiltSource(t *testing.T) {
	f := newCarrierFixture()
	f.sample(t, nil, "eth0.10", false)
	f.sample(t, &Bytes{120, 60}, "eth0.10", false)
	l := f.l["eth0.10"]
	l.Index = "13"
	f.l["eth0.10"] = l
	h := newHistory(7)
	for i, source := range []string{"unavailable", "carrier"} {
		var o Observation
		if i == 0 {
			o = f.sample(t, nil, "", true)
		} else {
			o = f.sample(t, &Bytes{120, 60}, "eth0.10", false)
		}
		o.Start = t0 + int64(i)*5
		o.End = o.Start + 5
		if !h.record(o) {
			t.Fatal("lost sample", i)
		}
		d := b16Read(t, h, o.Telemetry.WANs, o.Start, o.End)
		if len(d.PPPoE) != 1 || d.PPPoE[0].Carrier != "eth0.10" || d.PPPoE[0].Source != source || d.Meters["wan"].Seconds != int64(i)*5 {
			t.Errorf("sample %d mapping %+v WAN %+v", i, d.PPPoE, d.Meters["wan"])
		}
	}
}

func TestCarrierUnresolvedIfLink(t *testing.T) {
	for _, mode := range []string{"carrier-rebuilt", "other-removed"} {
		t.Run(mode, func(t *testing.T) {
			f := newCarrierFixture()
			setLower := func(index string) {
				p := f.l["ppp0"]
				p.IfLink = index
				f.l["ppp0"] = p
			}
			setLower("2")
			f.sample(t, nil, "eth0.10", false)
			f.sample(t, &Bytes{120, 60}, "eth0.10", false)
			switch mode {
			case "carrier-rebuilt":
				l := f.l["eth0.10"]
				l.Index = "13"
				f.l["eth0.10"] = l
			case "other-removed":
				f.l["eth0.20"] = Link{Up: true, Index: "5", IfLink: "1", Role: "other"}
				setLower("5")
				f.sample(t, nil, "", true)
				delete(f.l, "eth0.20")
			}
			for i := range 3 {
				o := f.sample(t, nil, "", true)
				if o.Telemetry.WANs[0].Carrier != "eth0.10" {
					t.Fatal("lost carrier mapping")
				}
				if i > 0 && !slices.Contains(o.Values, Value{"i:eth0.10", Bytes{120, 60}}) {
					t.Fatal("lost raw counter", o.Values)
				}
			}
			setLower(f.l["eth0.10"].Index)
			f.sample(t, nil, "", true)
			f.sample(t, &Bytes{120, 60}, "eth0.10", false)
		})
	}
}
