package main

import (
	"errors"
	"testing"
	"time"
)

func TestTrafficTopologyRetry(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		software, hardware, unknown bool
		fault                       string
	}{
		{"software missing second WAN", true, false, false, "wan_unknown"},
		{"hardware offline second WAN", false, true, false, "wan_down"},
		{"both missing guest link", true, true, false, "lan_link"},
		{"hardware missing guest prefix", false, true, false, "no_prefix"},
		{"no offload missing WAN", false, false, false, "wan_unknown"},
		{"software alone", true, false, false, ""},
		{"hardware alone", false, true, false, ""},
		{"unreadable offload flags alone", false, false, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &trafficConfig{WANs: []string{"wan"}, LANs: []string{"lan"}}
			start := time.Now()
			normal := start.Add(30 * time.Second)
			s := Sampler{settings: &trafficSettings{}, config: cfg, nextNetwork: normal, nextHints: start.Add(time.Minute), software: tc.software, offload: tc.hardware, unknownDefaults: tc.unknown, networks: map[string]Network{"wan": {Up: true, L3: "eth1"}, "lan": relayLAN()}}
			switch tc.fault {
			case "wan_unknown", "wan_down":
				cfg.WANs = append(cfg.WANs, "backup")
				if tc.fault == "wan_down" {
					s.networks["backup"] = Network{}
				}
			case "lan_link", "no_prefix":
				cfg.LANs = append(cfg.LANs, "guest")
				guest := Network{Up: true, L3: "br-guest"}
				if tc.fault == "lan_link" {
					guest.IPv4 = []Address{{"10.0.0.1", 24}}
				}
				s.networks["guest"] = guest
			}
			s.settings.current.Store(cfg)
			s.readDevices = func([]Network, []Network) (map[string]Link, error) {
				links := map[string]Link{"eth1": {Index: "1", Up: true, Role: "wan"}, "br-lan": {Index: "2", Up: true, Role: "lan"}}
				if tc.fault == "no_prefix" {
					links["br-guest"] = Link{Index: "3", Up: true, Role: "lan"}
				}
				return links, nil
			}
			s.meter.edge.run = func(string, string, ...string) ([]byte, error) { return nil, errors.New("fixture") }
			s.meter.inet.run = s.meter.edge.run
			o, err := s.observe(t0)
			if err != nil {
				t.Fatal(err)
			}
			if tc.fault == "" {
				if s.nextNetwork != normal {
					t.Fatal("offload warning shortened refresh interval")
				}
				return
			}
			found := false
			for _, issue := range o.Telemetry.Issues {
				if issue.Code == tc.fault {
					found = true
				}
			}
			if !found {
				t.Fatal(o.Telemetry)
			}
			if s.nextNetwork.Before(start.Add(5*time.Second)) || s.nextNetwork.After(time.Now().Add(5*time.Second)) {
				t.Errorf("retry scheduled in %s", s.nextNetwork.Sub(start))
			}
			// Sampling more frequently than the retry interval must not postpone it.
			earlier := time.Now().Add(3 * time.Second)
			s.nextNetwork = earlier
			if _, err := s.observe(t0 + 1); err != nil || s.nextNetwork != earlier {
				t.Errorf("pending retry moved: %v, %v", s.nextNetwork.Sub(earlier), err)
			}
		})
	}
}
