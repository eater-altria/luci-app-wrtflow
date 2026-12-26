package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestReviewBEdge(t *testing.T) {
	for _, mode := range []string{"reset", "fullStart"} {
		t.Run(mode, func(t *testing.T) {
			n := relayLAN()
			spec, _ := rulesFor(n)
			var m Meter
			count := 100
			full := mode == "fullStart"
			m.edge.run = func(input, bin string, args ...string) ([]byte, error) {
				if input != "" {
					return nil, nil
				}
				var items strings.Builder
				size := 1
				if count < 0 {
					size = 0
				}
				if full {
					size = setCapacity
				}
				for i := 0; i < size; i++ {
					if i > 0 {
						items.WriteByte(',')
					}
					fmt.Fprintf(&items, `{"elem":{"val":{"concat":["02:01:02:03:%02x:%02x","192.168.3.2"]},"counter":{"bytes":%d},"expires":1799000}}`, i/256, i%256, count)
				}
				rules := strings.Repeat(`,{"rule":{}}`, strings.Count(spec, " return\n")+strings.Count(spec, "jump "))
				return []byte(fmt.Sprintf(`{"nftables":[{"table":{"name":"wrtflow","family":"netdev","handle":3,"comment":"wrtflow-v1"}},{"chain":{"name":"from_lan"}},{"chain":{"name":"to_lan"}},{"chain":{"name":"rx0","dev":"br-lan"}},{"chain":{"name":"tx0","dev":"br-lan"}},{"set":{"name":"up4","elem":[%s]}},{"set":{"name":"down4"}},{"set":{"name":"up6"}},{"set":{"name":"down6"}}%s]}`, items.String(), rules)), nil
			}
			m.sample([]Network{n}, "1", nil, nil)
			full = false
			count = 7
			if mode == "fullStart" {
				count = 110
			}
			delta, _, status := m.sample([]Network{n}, "1", nil, nil)
			if delta != nil || status == "" {
				t.Errorf("status=%q delta=%v", status, delta)
			}
			if mode == "reset" && status != "reset" || mode == "fullStart" && status != "starting" {
				t.Fatal(status)
			}
			count += 3
			key := Pair{"02:01:02:03:00:00", "192.168.3.2"}
			if got, _, st := m.sample([]Network{n}, "1", nil, nil); st != "" || got[key].Up != 3 {
				t.Fatal(st, got)
			}
			count = -1
			if got, _, st := m.sample([]Network{n}, "1", nil, nil); st != "" || len(got) != 0 {
				t.Fatal(st, got)
			}
			count = 6
			if got, _, st := m.sample([]Network{n}, "1", nil, nil); st != "" || got[key].Up != 6 {
				t.Fatal("recreated element", st, got)
			}

		})
	}
}
func TestReviewBEntity(t *testing.T) {
	h := newHistory(7)
	h.entities[hostA] = Entity{Key: hostA, Seen: t0}
	for i := 1; i < maxEntities; i++ {
		k := fmt.Sprintf("i:%d", i)
		h.entities[k] = Entity{Key: k, Seen: t0}
	}
	o := Observation{Frame: Frame{Start: t0, End: t0 + 5, Clients: true}, Entities: map[string]Entity{}}
	o.dimension(hostA, "A", "device", "", Bytes{10, 0})
	o.dimension(hostB, "B", "device", "", Bytes{20, 0})
	o.Values = append(o.Values, Value{"wan", Bytes{30, 0}})
	h.record(o)
	q := mustQuery(t, h, Query{t0, t0 + 5, "devices"}, t0+5)
	r := newRuntime(func() *History { return h }, nil)
	var report struct{ Meters map[string]trafficMeter }
	if err := r.Read(context.Background(), "traffic.diagnostics", map[string]int64{"from": t0, "to": t0 + 5}, &report); err != nil {
		t.Fatal(err)
	}
	if q.Covered != report.Meters["devices"].Seconds {
		t.Errorf("old=%d bytes, %ds diagnostics=%+v original=%+v", q.Total.Down, q.Covered, report.Meters["devices"], o.Values)
	}
}
func TestReviewBClear(t *testing.T) {
	n := nftOwner{family: "inet", handle: 4, spec: "owned", run: func(string, string, ...string) ([]byte, error) { return nil, errors.New("timeout") }}
	n.sync("inet", "", "", nil)
	if n.handle == 0 {
		t.Error("forgot handle before deletion")
	}
}
func TestReviewBStack(t *testing.T) {
	s := Sampler{}
	w := []Network{{L3: "eth0", Device: "eth0"}, {L3: "eth0.10", Device: "eth0.10"}}
	for i := uint64(0); i < 2; i++ {
		o := Observation{Entities: map[string]Entity{}}
		s.interfaces(&o, nil, w, map[string]Link{"eth0": {Index: "1", Up: true, Role: "wan", RX: i * 100}, "eth0.10": {Index: "2", Up: true, Role: "wan", RX: i * 100}})
		for _, v := range o.Values {
			if v.Key == "wan" && v.Down > 100 {
				t.Error(v, o.Telemetry.Issues)
			}
		}
	}
}
func TestReviewBExcluded(t *testing.T) {
	s := Sampler{wanName: "wan", lanName: "lan", networks: map[string]Network{"wan": {Up: true, L3: "ppp0", Device: "eth1"}, "lan": relayLAN()}}
	var o Observation
	_, w := s.selectNetworks(&o, trafficConfig{Exclude: []string{"eth1"}})
	if len(w) == 0 {
		t.Error("WAN lost", o.Telemetry)
	}
}
func TestReviewBNoPrefix(t *testing.T) {
	n := Network{Up: true, L3: "br-guest"}
	spec, e := edgeRules([]Network{relayLAN(), n}, nil, nil)
	if e == nil && !strings.Contains(spec, `iifname "br-guest"`) {
		t.Error("no guest match, still eligible for full coverage")
	}
}

func TestTrafficWrapBounds(t *testing.T) {
	for _, tc := range []struct {
		bits                 int
		rate, old, cur, want uint64
		ok                   bool
	}{
		{32, 1000, math.MaxUint32 - 4, 7, 12, true},
		{64, 1000, math.MaxUint64 - 4, 7, 12, true},
		{32, 1000, 100, 7, 0, false},
		{64, 1000, 100, 7, 0, false},
		{0, 0, math.MaxUint64, 1, 0, false},
		{32, 10000, math.MaxUint32, 0, 0, false},
		{32, 100, math.MaxUint32 + 1, 0, 0, false},
		{32, 1, 0, 625001, 0, false},
		{64, 1, 0, 625000, 625000, true},
	} {
		l := counterLimit{tc.bits, tc.rate}
		d, ok := l.delta(tc.old, tc.cur, 5*time.Second)
		if d != tc.want || ok != tc.ok {
			t.Fatal(tc, d, ok)
		}
	}
	for _, raw := range []string{`{"counterLimits":{"eth0":{"bits":16,"maxMbps":10}}}`, `{"counterLimits":{"eth0":{"bits":32,"maxMbps":0}}}`, `{"counterLimits":{"eth0":{"bits":64,"maxMbps":1000001}}}`} {
		if _, err := validateTraffic([]byte(raw)); err == nil {
			t.Fatal(raw)
		}
	}
	if v, ok := nftDelta(math.MaxUint64, 2, time.Second); !ok || v != 3 {
		t.Fatal(v, ok)
	}
}

func TestTrafficHistoryAdmission(t *testing.T) {
	h := newHistory(7)
	for i := 0; i < maxEntities; i++ {
		k := fmt.Sprintf("i:%d", i)
		h.entities[k] = Entity{Key: k, Seen: t0}
	}
	o := Observation{Frame: Frame{Start: t0, End: t0 + 5, Clients: true}, Entities: map[string]Entity{}}
	o.dimension("ipv4", "IPv4", "family", "", Bytes{30, 0})
	o.dimension(hostA, "A", "device", "", Bytes{30, 0})
	o.Values = append(o.Values, Value{"wan", Bytes{30, 0}})
	before := slices.Clone(o.Values)
	admitted, ok := h.recordTraffic(o)
	if !ok || admitted.Clients || !admitted.Telemetry.Partial || len(admitted.Values) != 1 || admitted.Values[0].Key != "wan" || !slices.Equal(before, o.Values) || !o.Clients || o.Telemetry.Partial {
		t.Fatal(admitted, o)
	}
	if q := mustQuery(t, h, Query{t0, t0 + 5, "devices"}, t0+5); q.Covered != 0 || q.Total != (Bytes{}) {
		t.Fatal(q)
	}
}

func TestTrafficCleanupRetry(t *testing.T) {
	n := nftOwner{family: "inet", handle: 4, spec: "own"}
	attempts := 0
	n.run = func(_ string, _ string, args ...string) ([]byte, error) {
		if args[0] == "delete" {
			attempts++
			if attempts == 1 {
				return nil, errors.New("timeout")
			}
			return nil, nil
		}
		return []byte(`{"nftables":[{"table":{"family":"inet","name":"wrtflow","comment":"wrtflow-v1","handle":4}}]}`), nil
	}
	if _, status := n.sync("inet", "", "", nil); status != "cleanup" || n.handle != 4 {
		t.Fatal(status, n)
	}
	n.cleanupAt = time.Time{}
	n.sync("inet", "", "", nil)
	if attempts != 2 || n.handle != 0 {
		t.Fatal(attempts, n)
	}
}

func TestTrafficRevision(t *testing.T) {
	r := newRuntime(nil, nil)
	m := r.modules["traffic"]
	m.Apply(r, trafficConfig{})
	first, err := m.Validate([]byte(`{"revision":1,"autoServices":true}`))
	if err != nil {
		t.Fatal(err)
	}
	m.Apply(r, first)
	if _, err = m.Validate([]byte(`{"revision":1,"lanTotal":true}`)); err == nil || err.Error() != "config_conflict" {
		t.Fatal(err)
	}
	if _, err = m.Validate([]byte(`{"revision":2,"autoServices":true,"lanTotal":true}`)); err != nil {
		t.Fatal(err)
	}
}

func TestTrafficFailureSignals(t *testing.T) {
	r := newRuntime(nil, nil)
	s := Sampler{nextNetwork: time.Now().Add(time.Hour), readDevices: func([]Network, []Network) (map[string]Link, error) { return nil, errors.New("fixture") }}
	s.bindTraffic(r)
	o, err := s.observe(t0)
	if err == nil || !o.Telemetry.Partial || r.Signals()["traffic.failed"] != 1 || r.Signals()["traffic.partial"] != 1 {
		t.Fatal(o, r.Signals())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := trafficCommand(ctx, "", "/bin/sleep", "3"); err == nil || time.Since(start) > time.Second {
		t.Fatal(err, time.Since(start))
	}
	o, err = s.observeContext(ctx, t0+5)
	if !errors.Is(err, context.DeadlineExceeded) || !o.Telemetry.Partial || len(o.Values) > 0 {
		t.Fatal(err, o)
	}
	s.nextNetwork = time.Now().Add(time.Hour)
	s.readDevices = func([]Network, []Network) (map[string]Link, error) { return map[string]Link{}, nil }
	o, err = s.observe(t0 + 10)
	if err != nil || r.Signals()["traffic.failed"] != 0 || !o.Telemetry.Partial {
		t.Fatal(err, o)
	}
}

func TestTrafficTopologyGraph(t *testing.T) {
	links := map[string]Link{"br": {Index: "8", Lower: []string{"vlan"}}, "vlan": {Index: "3", IfLink: "2"}, "eth": {Index: "2", IfLink: "2"}, "sibling": {Index: "5", IfLink: "2"}}
	lower := wanAncestors([]Network{{L3: "br"}, {L3: "eth"}, {L3: "sibling"}}, links)
	if !lower["eth"] || !lower["vlan"] || lower["br"] || lower["sibling"] {
		t.Fatal(lower)
	}
}

func TestTrafficAsymmetricService(t *testing.T) {
	spec, _ := inetRules([]string{"wan", "backup"}, []string{"lan"}, []serviceSpec{{"server", "192.168.3.2", "tcp", 80, 8000}}, nil, nil, []string{"wan"})
	if !strings.Contains(spec, `iifname { "wan" } oifname { "lan" } ct status dnat ct direction original`) || !strings.Contains(spec, `iifname { "lan" } oifname { "wan" } ct status dnat ct direction reply`) || strings.Contains(strings.Split(spec, "chain forwarded")[1], "backup") || !strings.Contains(spec, `iifname { "wan", "backup" } counter name d0`) {
		t.Fatal(spec)
	}
}
