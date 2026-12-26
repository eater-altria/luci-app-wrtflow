package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Frozen dab7f26 fields. Use the old strict decoder and its per-second ID
// rule instead of asking the r2 decoder whether a downgrade is safe.
type projectionR1Point struct {
	ID, Kind, Path string
	At, Micros     int64
	State, Prior   string
	Evidence       uint8
	Fresh          bool
}
type projectionR1History struct {
	Points  []projectionR1Point
	Redials []struct {
		At    int64
		Count int
	}
	Changes []struct {
		At                  int64
		Name, Kind, Address string
	}
	Spans     []qualitySpan
	Speeds    []qualitySpeed
	LastSpeed int64
}

func projectionR1Decode(t *testing.T, raw []byte) projectionR1History {
	t.Helper()
	var old projectionR1History
	if len(raw) > 1<<20 || decodeArgs(raw, &old) != nil {
		t.Fatal("dab7f26 strict schema rejects quality state")
	}
	var at int64
	seen := map[string]bool{}
	for _, p := range old.Points {
		if p.At < at {
			t.Fatal("order")
		}
		if p.At != at {
			clear(seen)
			at = p.At
		}
		if seen[p.ID] || len(seen) >= 8 {
			t.Fatal("r1 duplicate or full second", p)
		}
		seen[p.ID] = true
		switch p.Kind {
		case "tcp", "http", "icmp", "dns":
		default:
			t.Fatal("r1 unsupported probe", p)
		}
	}
	return old
}

func qualityProjectionJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func qualityProjectionFixture() qualityHistory {
	return qualityHistory{
		Redials: []qualityRedial{{At: 10, Count: 2, PPPoE: 1}},
		Changes: []qualityChange{{At: 10, Name: "wan", Kind: "wan.redial", RedialType: "pppoe"}, {At: 10, Name: "wan2", Kind: "wan.redial", RedialType: "other"}},
		Spans:   []qualitySpan{{Start: 10, End: 11}},
		Points: []qualityPoint{
			{qualitySeries: qualitySeries{"a", "tcp", "direct", 9}, At: 10, Micros: 800},
			{qualitySeries: qualitySeries{"b", "dns", "direct", 2}, At: 10, Micros: 700},
			{qualitySeries: qualitySeries{"a", "tcp", "direct", 1}, At: 10, Micros: 3},
			{qualitySeries: qualitySeries{"b", "publicip", "direct", 3}, At: 11, Micros: 5, Public: "changed6"},
			{qualitySeries: qualitySeries{"a", "tcp", "direct", 1}, At: 11, Micros: -1, State: "down", Prior: "up", Evidence: 7},
			{qualitySeries: qualitySeries{"c", "icmp", "direct", 0}, At: 11, Micros: 4},
		},
	}
}
func TestQualityProjectionR1(t *testing.T) {
	h := qualityProjectionFixture()
	base, _ := splitQualityState(h)
	old := projectionR1Decode(t, qualityProjectionJSON(t, base))
	if len(old.Points) != 3 || old.Points[0].Micros != 3 || old.Points[1].Micros != -1 || old.Points[2].ID != "c" || old.Redials[0].Count != 2 || len(old.Changes) != 2 {
		t.Fatal(old)
	}
}

func qualityProjectionRoundTrip(t *testing.T, h qualityHistory) (qualityHistory, qualityExtra) {
	t.Helper()
	original := qualityProjectionJSON(t, h)
	if newQuality().Restore(original) != nil {
		t.Fatal("invalid input fixture", len(original))
	}
	base, delta := splitQualityState(h)
	main, extra := qualityProjectionJSON(t, base), qualityProjectionJSON(t, delta)
	if !bytes.Equal(original, qualityProjectionJSON(t, h)) {
		t.Fatal("split changed snapshot")
	}
	if delta == nil || len(main) > maxModuleState || len(extra) > maxModuleState {
		t.Fatal("projection size", len(main), len(extra))
	}
	projectionR1Decode(t, main)
	if newQuality().Restore(main) != nil {
		t.Fatal("missing evidence prevents loading base")
	}
	joined, err := joinQualityState(main, extra)
	if err != nil || !bytes.Equal(joined, original) || newQuality().Restore(joined) != nil {
		t.Fatal("lossy projection", err)
	}
	t.Logf("source=%d base=%d evidence=%d", len(original), len(main), len(extra))
	return base, delta.(qualityExtra)
}

func TestQualityProjectionRoundTrip(t *testing.T) {
	h := qualityProjectionFixture()
	base, extra := qualityProjectionRoundTrip(t, h)
	if len(extra.Omitted) != 3 || len(extra.Series) != 1 || extra.Series["a"] != 1 {
		t.Fatal(extra)
	}
	if _, e := splitQualityState(base); e != nil {
		t.Fatal("base should need no extension")
	}
	for _, plain := range []qualityHistory{{}, {Redials: []qualityRedial{}}, base} {
		got, e := splitQualityState(plain)
		if e != nil || !bytes.Equal(qualityProjectionJSON(t, got), qualityProjectionJSON(t, plain)) {
			t.Fatal("r1 state changed")
		}
	}
	for _, mark := range []string{"baseline4", "changed4", "baseline6", "changed6", ""} {
		h.Points[3].Public = mark
		if mark == "" {
			h.Points[3].Micros = -1
		}
		qualityProjectionRoundTrip(t, h)
	}
}

func TestQualityProjectionReject(t *testing.T) {
	h := qualityProjectionFixture()
	b, _ := splitQualityState(h)
	main := qualityProjectionJSON(t, b)
	reject := func(data json.RawMessage) {
		t.Helper()
		if out, err := joinQualityState(main, data); err == nil || out != nil {
			t.Fatalf("accepted corrupt delta (%d bytes)", len(data))
		}
		if !bytes.Equal(main, qualityProjectionJSON(t, b)) || newQuality().Restore(main) != nil {
			t.Fatal("base affected")
		}
	}
	for _, data := range []string{
		`{}`, `{"omitted":[{"notAPoint":true}]}`,
		`{"omitted":[` + strings.Repeat("{},", qualityPointLimit) + `{}]}`,
		`{"spans":[]}`, `{"speeds":[]}`, `{"changes":[]}`, `{"redials":[]}`, `{"points":[]}`, `{"series":{"unknown":1}}`, `{"series":{"a":0}}`, `{"pppoe":[3]}`, `{"pppoe":[-1]}`, `{"pppoe":[1,0]}`, `{"redialTypes":["invalid",""]}`, `{"redialTypes":["other"]}`, `null`, `{}{}`, strings.Repeat(" ", maxModuleState+1)} {
		reject([]byte(data))
	}
	for _, change := range []func(*qualityExtra){
		func(e *qualityExtra) { e.Omitted[0].Index = -1 },
		func(e *qualityExtra) { e.Omitted[1].Index = 0 },
		func(e *qualityExtra) { e.Omitted[2].Index = 99 },
		func(e *qualityExtra) { e.Omitted[0].ID = "injected" },
		func(e *qualityExtra) { e.Omitted[0].At = 20 },
		func(e *qualityExtra) { e.Omitted[2].Public = "secret" },
		func(e *qualityExtra) { e.Omitted[2].ID = "c"; e.Omitted[2].Index = 5 },
		func(e *qualityExtra) { e.Omitted[2].Kind = "http"; e.Omitted[2].Public = "" },
		func(e *qualityExtra) { e.Omitted[0].Series = 1 },
		func(e *qualityExtra) { e.Omitted = make([]qualityExtraPoint, qualityPointLimit) },
	} {
		_, v := splitQualityState(h)
		e := v.(qualityExtra)
		change(&e)
		reject(qualityProjectionJSON(t, e))
	}
	b.Changes[0].Kind = "wan.down"
	main = qualityProjectionJSON(t, b)
	reject([]byte(`{"redialTypes":["pppoe",""]}`))
	if _, err := joinQualityState(qualityProjectionJSON(t, h), []byte(`{"series":{"a":1}}`)); err == nil {
		t.Fatal("r2 base accepted")
	}
}

func projectionFull(public bool) qualityHistory {
	const at int64 = 250000000000
	h := qualityHistory{LastSpeed: at + 64}
	for i := int64(0); i < 4096; i++ {
		h.Spans = append(h.Spans, qualitySpan{at + i, at + i + 1, false, false})
	}
	for i := int64(0); i < 3600; i++ {
		h.Redials = append(h.Redials, qualityRedial{At: at + i, Count: 64, PPPoE: 64})
	}
	for i := int64(0); i < 512; i++ {
		h.Changes = append(h.Changes, qualityChange{At: at + i, Name: strings.Repeat("w", 32), Kind: "wan.redial", RedialType: "pppoe"})
	}
	v := qualityFloat(123456.123456789)
	for i := int64(0); i < 64; i++ {
		h.Speeds = append(h.Speeds, qualitySpeed{at + i, qualityLimit, qualityLimit, v, v, v, v, true})
	}
	for i := int64(0); i < qualityPointLimit; i++ {
		p := qualityPoint{qualitySeries: qualitySeries{strings.Repeat("q", 24), "http", "direct", ^uint32(0)}, At: at + i, Micros: 86400e6, State: "down", Prior: "down", Evidence: 255, Fresh: true}
		if public {
			p.Kind = "publicip"
			p.Public = "baseline6"
		}
		h.Points = append(h.Points, p)
	}
	return h
}

func TestQualityProjectionBudget(t *testing.T) {
	for _, public := range []bool{true, false} {
		b, e := qualityProjectionRoundTrip(t, projectionFull(public))
		if len(b.Points)+len(e.Omitted) != qualityPointLimit || public != (len(b.Points) == 0) {
			t.Fatal("points duplicated or lost")
		}
		extra := qualityProjectionJSON(t, e)
		if bytes.Contains(extra, []byte("spans")) || bytes.Contains(extra, []byte("speeds")) || !public && len(extra) > 20<<10 {
			t.Fatal("duplicated base data")
		}
	}
}

func TestQualityProjectionRedialFallback(t *testing.T) {
	rule := alertTestRule()
	rule.Conditions[0].Metric = "quality.pppoeRedials"
	rule.Conditions[0].Threshold = 2
	r, alerts, now := alertFixture(t, alertConfig{Rules: []alertRule{rule}})
	r.order = []string{"quality", "alerts"}
	h := qualityProjectionFixture()
	h.Redials[0].At = *now
	for i := range h.Changes {
		h.Changes[i].At = *now
	}
	ss := stateStore{dir: t.TempDir()}
	if err := ss.saveModule("quality", h); err != nil {
		t.Fatal(err)
	}
	main, err := ss.read("quality")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := ss.read("quality-extra")
	var rec stateEvidence
	if err != nil || decodeArgs(raw, &rec) != nil || rec.Base != stateDigest(main) {
		t.Fatal("missing evidence", err)
	}
	var e qualityExtra
	if decodeArgs(rec.Evidence, &e) != nil || len(e.PPPoE) != 1 || e.PPPoE[0] != 1 {
		t.Fatal("invalid fixture")
	}
	e.PPPoE[0] = 2
	rec.Evidence = qualityProjectionJSON(t, e)
	if err := ss.write("quality-extra", rec); err != nil {
		t.Fatal(err)
	}
	fresh := stateStore{dir: ss.dir}
	fresh.load(r)
	restored := r.modules["quality"].Snapshot().(qualityHistory)
	if !bytes.Equal(qualityProjectionJSON(t, restored), main) {
		t.Error("contradictory supplement installed")
	}
	after, err := fresh.read("quality")
	if err != nil || !bytes.Equal(main, after) {
		t.Error("base changed", err)
	}
	if _, err := os.Stat(filepath.Join(ss.dir, "quality-extra.state.gz.damaged")); err != nil {
		t.Error("rejected supplement not isolated", err)
	}
	events := r.Events()
	if len(events) != 1 || events[0].Kind != "system.storage" || events[0].Key != "quality-extra" {
		t.Error("missing storage warning", events)
	}
	*now += 5
	s := Sample{Valid: true, Seconds: 5, Telemetry: Telemetry{WANs: []WANState{{Name: "wan", Known: true, Up: true, Protocol: "pppoe"}}}}
	s.Start, s.End = *now-5, *now
	r.observe(s)
	sig := r.Signals()
	fired := alerts.Snapshot().(alertSnapshot)
	t.Logf("redials=%v pppoe=%v active=%d alerts=%d", sig["quality.redials"], sig["quality.pppoeRedials"], fired.Active, len(fired.Alerts))
	if sig["quality.redials"] != 2 || sig["quality.pppoeRedials"] != 0 || fired.Active != 0 || len(fired.Alerts) != 0 {
		t.Error("false alert or lost redials")
	}
}

func TestQualityProjectionRedialBounds(t *testing.T) {
	for _, tc := range []struct {
		name     string
		total    int
		kinds    []string
		min, max int
	}{
		{"complete", 2, []string{"pppoe", "other"}, 1, 1},
		{"unconfirmed", 3, []string{"pppoe", "other", ""}, 1, 1},
		{"partial", 4, []string{"pppoe", "other"}, 1, 3},
		{"only-other", 3, []string{"other"}, 0, 2},
		{"only-pppoe", 3, []string{"pppoe"}, 1, 3},
		{"expired-detail", 3, nil, 0, 3},
		{"impossible-total", 1, []string{"pppoe", "other"}, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := qualityProjectionFixture()
			h.Redials[0].Count = tc.total
			h.Changes = []qualityChange{{At: 9, Name: "old", Kind: "wan.redial", RedialType: "pppoe"}, {At: 10, Name: "wan", Kind: "wan.up"}}
			for i, kind := range tc.kinds {
				h.Changes = append(h.Changes, qualityChange{At: 10, Name: []string{"a", "b", "c"}[i], Kind: "wan.redial", RedialType: kind})
			}
			main, delta := splitQualityState(h)
			for n := -1; n <= tc.total; n++ {
				e := delta.(qualityExtra)
				if n < 0 {
					e.PPPoE = nil
				} else {
					e.PPPoE = []int{n}
				}
				raw, err := joinQualityState(qualityProjectionJSON(t, main), qualityProjectionJSON(t, e))
				valid := max(n, 0) >= tc.min && max(n, 0) <= tc.max
				if (err == nil) != valid || !valid && raw != nil || valid && newQuality().Restore(raw) != nil {
					t.Errorf("count %d expected valid=%v, got %v", n, valid, err)
				}
			}
		})
	}
}

func TestQualityProjectionRedialClock(t *testing.T) {
	r := newRuntime(nil, nil)
	q := new(qualityState)
	sample := func(at int64, up bool) {
		r.now = func() time.Time { return time.Unix(at, 0) }
		s := Sample{Valid: true}
		s.End = at
		for _, p := range []string{"pppoe", "dhcp", ""} {
			s.Telemetry.WANs = append(s.Telemetry.WANs, WANState{Name: "wan" + p, Known: true, Up: up, Protocol: p})
		}
		q.sample(r, s)
	}
	sample(1000, false)
	sample(1005, true)
	sample(1010, false)
	sample(1015, true)
	sample(1007, true)
	if len(q.Redials) != 1 || q.Redials[0] != (qualityRedial{At: 1005, Count: 3, PPPoE: 1}) {
		t.Fatal(q.Redials)
	}
	qualityProjectionRoundTrip(t, q.module().Snapshot().(qualityHistory))
	sample(4605, true)
	if len(q.Redials) != 0 || len(q.Changes) == 0 {
		t.Fatal("expected change history to outlive hourly counters")
	}
	qualityProjectionRoundTrip(t, q.module().Snapshot().(qualityHistory))
	sample(1010, false)
	sample(1015, true)
	if len(q.Redials) != 1 || q.Redials[0].At != 1015 {
		t.Fatal("expired counter was revived")
	}
	qualityProjectionRoundTrip(t, q.module().Snapshot().(qualityHistory))
}

func TestQualityProjectionRedialDelayed(t *testing.T) {
	r := newRuntime(nil, nil)
	q := new(qualityState)
	sample := func(at int64, carrierDown bool, age int64) {
		r.now = func() time.Time { return time.Unix(at, 0) }
		s := Sample{Valid: true}
		s.End = at
		s.Telemetry.WANs = []WANState{{Name: "wan", Protocol: "pppoe", Known: true, Up: !carrierDown, carrierDown: carrierDown, Uptime: age}}
		q.sample(r, s)
	}
	sample(100, false, 100)
	sample(105, true, 0)
	sample(110, false, 0)
	if len(q.Redials) != 1 || q.Redials[0].PPPoE != 0 || q.Changes[len(q.Changes)-1].RedialType != "other" {
		t.Fatal(q.Redials, q.Changes)
	}
	qualityProjectionRoundTrip(t, q.module().Snapshot().(qualityHistory))
	// IP churn may retire the recovery detail before uptime confirms it.
	for i := 0; i < 512; i++ {
		q.Changes = qualityTail(q.Changes, qualityChange{At: 111 + int64(i/64), Name: "wan", Kind: "wan.ip", Address: "192.0.2.1"}, 512)
	}
	sample(120, false, 1)
	if len(q.Redials) != 1 || q.Redials[0] != (qualityRedial{At: 110, Count: 1, PPPoE: 1}) || q.Changes[0].At <= 110 {
		t.Fatal(q.Redials)
	}
	qualityProjectionRoundTrip(t, q.module().Snapshot().(qualityHistory))
}
