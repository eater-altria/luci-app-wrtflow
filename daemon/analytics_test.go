package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"strconv"
	"testing"
	"time"
)

func analyticsFixture(t *testing.T, r *Runtime, q analyticsArgs) *analyticsReport {
	t.Helper()
	raw, _ := json.Marshal(q)
	v, e := analyticsRead(context.Background(), r, "report", raw)
	if e != nil {
		t.Fatal(e)
	}
	return v.(*analyticsReport)
}
func TestAnalyticsCoverage(t *testing.T) {
	h := newHistory(30)
	const a = int64(1711929600)
	for i := int64(0); i < 22; i++ {
		x := a + i*quarter
		if i == 3 {
			x++
		}
		h.tiers[0] = append(h.tiers[0], Frame{x, a + (i+1)*quarter, true, []Value{{"wan", Bytes{uint64(i+1) * 900, 900}}, {"d:a", Bytes{1, 3}}, {"d:b", Bytes{2, 4}}, {"i:x", Bytes{10, 20}}}})
	}
	r := newRuntime(func() *History { return h }, nil)
	r.now = func() time.Time { return time.Unix(a+22*quarter, 0) }
	r.bandwidth = [2]float64{1, 0}
	r.SetDevices([]DeviceInfo{{Key: "d:a", Members: []string{"d:b", "d:b"}, Group: "home"}, {Key: "d:c", Members: []string{"d:b"}, Group: "home"}})
	r.latest = Sample{Valid: true, Seconds: 5, Observation: Observation{Frame: h.tiers[0][21]}}
	q := analyticsArgs{analyticsRange: analyticsRange{a, a + 22*quarter}, Zone: "UTC", BillDay: 1, Keys: []string{"d:a", "i:x"}, Compare: &analyticsRange{a - 100, a}}
	p := analyticsFixture(t, r, q)
	c := p.Current
	if c.Measured != nil || p.Lines[0].Measured != nil {
		t.Fatal("legacy data has no measured peak")
	}
	if c.Windows != 21 || c.P95.Down != 21 || c.P95.Total != 22 || c.Peak.Total != 23 || c.Covered != 19799 || c.Util["down"] <= 0 || len(c.Util) != 1 || p.Previous.Amount != nil {
		t.Fatal(c)
	}
	if p.Devices[0].Amount.Total != 220 || *p.Devices[0].Share != 100 || p.Groups[0].Amount.Total != 220 || p.Groups[0].Live.Total != 2 || p.Interfaces[0].Live.Total != 6 || p.Lines[1].Points[3][4] != 899 || p.Lines[1].Points[0][2] != 3 {
		t.Fatalf("%+v", p.Devices[0])
	}
	r.SetDevices(nil)
	q.From += 1
	q.To = a + quarter - 1
	p = analyticsFixture(t, r, q)
	if !p.Fallback || len(p.Devices) != 2 || p.Current.P95 != nil || p.Current.Amount.Down != 898 || p.Heat[0].Down != 898 || p.Calendar["2024-04-01"].Down != 898 {
		t.Fatal(p.Current)
	}
}
func TestAnalyticsCalendar(t *testing.T) {
	loc, _ := time.LoadLocation("America/New_York")
	for _, tc := range []struct {
		m                 time.Month
		d, h, slot, count int
	}{{3, 10, 23, 2, 0}, {11, 3, 25, 1, 7200}} {
		start := time.Date(2024, tc.m, tc.d, 0, 0, 0, 0, loc)
		a, z := start.Unix(), start.AddDate(0, 0, 1).Unix()
		h := newHistory(5)
		for x := a; x < z; x += quarter {
			h.tiers[0] = append(h.tiers[0], Frame{x, x + quarter, false, []Value{{"wan", Bytes{900, 0}}}})
		}
		r := newRuntime(func() *History { return h }, nil)
		r.now = func() time.Time { return time.Unix(z, 0) }
		p := analyticsFixture(t, r, analyticsArgs{analyticsRange: analyticsRange{a, z}, Zone: loc.String(), BillDay: tc.d})
		if p.Heat[144+tc.slot].Covered != int64(tc.count) || p.Calendar[start.Format("2006-01-02")].Covered != int64(tc.h)*hour || (p.Billing.Estimate != nil) != (tc.h >= 24) {
			t.Fatal(tc)
		}
	}
	for _, y := range []int{2023, 2024} {
		b := analyticsBill(time.Date(y, 3, 1, 12, 0, 0, 0, loc), 31)
		if time.Unix(b.From, 0).In(loc).Day() != y-2023+28 || time.Unix(b.To, 0).In(loc).Day() != 31 {
			t.Fatal(b)
		}
	}
}
func TestAnalyticsReject(t *testing.T) {
	r := newRuntime(func() *History { return newHistory(1) }, nil)
	for _, raw := range []string{`{}`, `{"from":1,"to":2,"zone":"../UTC"}`, `{"from":1,"to":2,"zone":"UTC","keys":["wan"]}`, `{"from":1,"to":2,"zone":"UTC","billDay":32}`, `{"from":1,"to":2,"zone":"UTC","other":true}`, `{"from":1,"to":99999999,"zone":"UTC"}`} {
		if _, err := analyticsRead(context.Background(), r, "report", []byte(raw)); err != errInvalid {
			t.Fatal(raw, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := analyticsRead(ctx, r, "report", []byte(`{"from":1,"to":2,"zone":"UTC"}`)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	p := analyticsFixture(t, r, analyticsArgs{analyticsRange: analyticsRange{1, 30000000}, Zone: "UTC", BillDay: 1})
	if p.Current.Amount != nil || len(p.Lines[0].Points) > 240 || p.Billing.Estimate != nil {
		t.Fatal(p.Current)
	}
}

func TestAnalyticsIdentityScope(t *testing.T) {
	h := newHistory(7)
	for i := 0; i < 1024; i++ {
		k := "d:outside" + strconv.Itoa(i)
		h.entities[k] = Entity{Key: k, Seen: 201}
	}
	h.tiers[2] = []Frame{{100, 105, true, []Value{{"wan", Bytes{1, 0}}, {"d:member", Bytes{2, 3}}}}}
	r := newRuntime(func() *History { return h }, nil)
	r.now = func() time.Time { return time.Unix(201, 0) }
	r.SetDevices([]DeviceInfo{
		{Key: "d:future", First: 105, Last: 201, Group: "outside"},
		{Key: "d:past", First: 1, Last: 99, Group: "outside"},
		{Key: "d:idle", First: 95, Last: 110, Group: "home"},
		{Key: "d:main", Members: []string{"d:member"}, Group: "home"},
	})
	r.latest = Sample{Valid: true, Seconds: 5, Observation: Observation{Frame: Frame{196, 201, true, []Value{{"d:main", Bytes{5, 9}}}}}}
	q := analyticsArgs{analyticsRange: analyticsRange{100, 105}, Zone: "UTC", BillDay: 1}
	p := analyticsFixture(t, r, q)
	if len(p.Devices) != 2 || len(p.Groups) != 1 || p.Devices[0].Key != "d:main" || p.Devices[0].Amount.Total != 5 || p.Devices[1].Key != "d:idle" || p.Devices[1].Amount.Total != 0 || p.Devices[0].Live != nil || p.Groups[0].Live != nil {
		t.Errorf("devices=%d groups=%d", len(p.Devices), len(p.Groups))
	}
	h.tiers[2][0].Clients = false
	h.tiers[2][0].Values = h.tiers[2][0].Values[:1]
	p = analyticsFixture(t, r, q)
	if len(p.Devices)+len(p.Groups) != 0 {
		t.Errorf("WAN-only query returned %d identities", len(p.Devices))
	}
}
func TestAnalyticsResolutionScope(t *testing.T) {
	h := newHistory(7)
	h.tiers[2] = []Frame{{100, 105, true, []Value{{"wan", Bytes{2, 3}}}}, {105, 1005, false, []Value{{"i:x", Bytes{1, 2}}}}}
	r := newRuntime(func() *History { return h }, nil)
	q := analyticsArgs{analyticsRange: analyticsRange{100, 1005}, Zone: "UTC", BillDay: 1, Compare: &analyticsRange{100, 1005}}
	for _, step := range []int64{5, 900} {
		p := analyticsFixture(t, r, q)
		if p.Current.Resolution != 5 || p.Previous.Resolution != 5 || p.Step != step {
			t.Errorf("WAN %d previous %d step %d want %d", p.Current.Resolution, p.Previous.Resolution, p.Step, step)
		}
		q.Keys = []string{"i:x"}
	}
}
func TestAnalyticsMidnight(t *testing.T) {
	for _, tc := range []struct {
		zone, edge string
		day        int
	}{
		{"America/Sao_Paulo", "2018-11-04T01:00:00-02:00", 4},
		{"America/Havana", "2020-11-01T00:00:00-04:00", 1},
	} {
		l, err := time.LoadLocation(tc.zone)
		if err != nil {
			t.Fatal(err)
		}
		edge, err := time.Parse(time.RFC3339, tc.edge)
		if err != nil {
			t.Fatal(err)
		}
		if analyticsBill(edge.Add(-time.Second).In(l), tc.day).To != edge.Unix() || analyticsBill(edge.In(l), tc.day).From != edge.Unix() {
			t.Error(tc)
		}
	}
}

func TestAnalyticsEvidenceAndGap(t *testing.T) {
	h := newHistory(7)
	h.entities["d:alias"] = Entity{Seen: 102}
	h.entities["d:gap"] = Entity{Seen: 108}
	h.tiers[2] = []Frame{{100, 105, true, nil}, {110, 115, true, nil}}
	r := newRuntime(func() *History { return h }, nil)
	r.SetDevices([]DeviceInfo{{Key: "d:main", Members: []string{"d:alias"}}, {Key: "d:gap", First: 105, Last: 109}})
	r.now = func() time.Time { return time.Unix(115, 0) }
	r.latest = Sample{Valid: true, Seconds: 10, Observation: Observation{Frame: Frame{95, 105, true, []Value{{"d:alias", Bytes{20, 0}}}}}}
	p := analyticsFixture(t, r, analyticsArgs{analyticsRange: analyticsRange{100, 115}, Zone: "UTC", BillDay: 1})
	if len(p.Devices) != 1 || p.Devices[0].Key != "d:main" || p.Devices[0].Live != nil || p.Devices[0].Covered != 10 {
		t.Fatal(p.Devices)
	}
}

func TestAnalyticsSavedPeak(t *testing.T) {
	const a = int64(1711929600)
	h := newHistory(7)
	if _, ok := any(h).(analyticsPeakIndex); !ok {
		t.Skip("storage peak index unavailable")
	}
	for i := int64(0); i < 2; i++ {
		x := a + i*5
		if !h.add(Frame{x, x + 5, true, []Value{{"wan", Bytes{uint64(500 - i*500), uint64(i * 250)}}, {"d:a", Bytes{uint64(400 - i*400), 0}}, {"d:b", Bytes{uint64(i * 300), 0}}, {"i:x", Bytes{uint64(i * 50), 0}}}}) {
			t.Fatal("add")
		}
	}
	r := newRuntime(func() *History { return h }, nil)
	r.SetDevices([]DeviceInfo{{Key: "d:a", Members: []string{"d:a", "d:b"}}})
	q := analyticsArgs{analyticsRange: analyticsRange{a, a + 10}, Compare: &analyticsRange{a + 5, a + 10}, Keys: []string{"d:a", "i:x"}, Zone: "UTC", BillDay: 1}
	for _, rolled := range []bool{false, true} {
		if rolled {
			h.age(a + 2*hour)
		}
		raw, _ := json.Marshal(analyticsFixture(t, r, q))
		var report struct {
			Current, Previous struct {
				Measured struct {
					Down, Up     float64
					DownAt, UpAt int64
				}
			}
			Lines []struct {
				Measured *struct{ Down float64 }
				Peak     *analyticsTriple
				Merged   bool
			}
		}
		if err := json.Unmarshal(raw, &report); err != nil {
			t.Fatal(err)
		}
		m := report.Current.Measured
		if m.Down != 100 || m.Up != 50 || m.DownAt != a || m.UpAt != a+5 || report.Previous.Measured.UpAt != a+5 || report.Previous.Measured.DownAt == a {
			t.Errorf("rolled %v: %+v", rolled, m)
		}
		row := report.Lines[1]
		want := 80.
		if rolled {
			want = 70
		}
		if !row.Merged || row.Measured != nil || row.Peak == nil || row.Peak.Total != want {
			t.Errorf("merged %+v want %v", row, want)
		}
		if m := report.Lines[2].Measured; m == nil || m.Down != 10 {
			t.Errorf("interface %+v", m)
		}
	}
}

func TestAnalyticsStaleOverlays(t *testing.T) {
	const a = "d:02:00:00:00:00:01"
	const b = "d:02:00:00:00:00:02"
	h := newHistory(7)
	h.tiers[2] = []Frame{
		{100, 105, false, []Value{{"i:wan", Bytes{1, 0}}, {"wan", Bytes{1, 0}}}},
		{105, 110, true, []Value{{b, Bytes{8, 0}}, {"i:wan", Bytes{9, 0}}, {"wan", Bytes{9, 0}}}},
	}
	r := newRuntime(func() *History { return h }, nil)
	r.SetDevices([]DeviceInfo{{Key: a, Members: []string{a, b}, Name: "PrivatePhone", First: 106, Last: 110}})
	q := analyticsArgs{analyticsRange: analyticsRange{100, 105}, Zone: "UTC", BillDay: 1, Keys: []string{a, "i:wan", "i:gone"}}
	p := analyticsFixture(t, r, q)
	if len(p.Lines) != 2 || p.Lines[1].Key != "i:wan" || p.Current.Amount.Down != 1 || len(p.Devices) != 0 {
		t.Fatal(p.Lines)
	}
	q.analyticsRange = analyticsRange{105, 110}
	q.Keys = []string{b, a, "i:wan"}
	p = analyticsFixture(t, r, q)
	if len(p.Lines) != 3 || p.Lines[1].Key != a || p.Lines[1].Points[0][2] != 8 {
		t.Fatal(p.Lines)
	}
	r.SetDevices([]DeviceInfo{{Key: a, First: 200, Last: 200}, {Key: b}})
	p = analyticsFixture(t, r, q)
	if len(p.Lines) != 3 || p.Lines[1].Key != b {
		t.Fatal(p.Lines)
	}
	for _, keys := range [][]string{{a, a}, {"d:bad"}, {"i:"}, {"s:bad"}} {
		q.Keys = keys
		raw, _ := json.Marshal(q)
		if _, err := analyticsRead(context.Background(), r, "report", raw); err != errInvalid {
			t.Fatal(keys, err)
		}
	}
}
func TestAnalyticsGroupLabels(t *testing.T) {
	h := newHistory(7)
	h.tiers[2] = []Frame{{100, 105, true, []Value{{"d:a", Bytes{940, 0}}, {"d:b", Bytes{60, 0}}}}}
	r := newRuntime(func() *History { return h }, nil)
	r.SetDevices([]DeviceInfo{{Key: "d:a", Group: "未分组"}, {Key: "d:b"}})
	p := analyticsFixture(t, r, analyticsArgs{analyticsRange: analyticsRange{100, 105}, Zone: "UTC", BillDay: 1})
	if len(p.Groups) != 2 || p.Groups[0].Name != "未分组" || p.Groups[0].Name == p.Groups[1].Name || p.Groups[1].Key != "g:" || p.Groups[1].Amount.Total != 60 {
		t.Fatal(p.Groups[0].Name, p.Groups[1].Name)
	}
}

func TestAnalyticsProtectedHistory(t *testing.T) {
	h, store := sampleHistory(), tmpStore(t)
	h.setBudget(2, 1)
	boundary := t0 + hour
	for i, n := range []uint64{940, 60} {
		start := boundary - 5 + int64(i)*5
		if !h.add(Frame{start, start + 5, true, []Value{{hostA, Bytes{n, 5}}, {"wan", Bytes{n, 5}}}}) {
			t.Fatal("invalid fixture")
		}
	}
	if len(h.reserve) != 1 {
		t.Fatal("expected one protected frame")
	}
	check := func(stage string, source *History) {
		t.Helper()
		r := newRuntime(source.snapshot, nil)
		r.now = func() time.Time { return time.Unix(boundary+5, 0) }
		q := analyticsArgs{analyticsRange: analyticsRange{boundary - 5, boundary + 5}, Compare: &analyticsRange{boundary - 5, boundary}, Zone: "UTC", BillDay: 1, Keys: []string{hostA}}
		p := analyticsFixture(t, r, q)
		if p.Current.Covered != 10 || p.Current.Amount.Down != 1000 || p.Previous.Covered != 5 || p.Previous.Amount.Down != 940 || p.Billing.Covered != 10 || p.Billing.Amount.Down != 1000 || len(p.Devices) != 1 || p.Devices[0].Amount.Down != 1000 || p.Groups[0].Covered != 10 {
			t.Errorf("%s: WAN %v, covered %d", stage, p.Current.Amount, p.Current.Covered)
		}
		if len(p.Lines) != 2 {
			t.Fatalf("%s missing overlay", stage)
		}
		for _, line := range p.Lines {
			var n, sec uint64
			for _, pt := range line.Points {
				n += pt[2]
				sec += pt[4]
			}
			if n != 1000 || sec != 10 {
				t.Errorf("%s %s %d/%d", stage, line.Key, n, sec)
			}
		}
		var heat, calendar uint64
		for _, cell := range p.Heat {
			heat += cell.Down
		}
		for _, cell := range p.Calendar {
			calendar += cell.Down
		}
		if heat != 1000 || calendar != 1000 {
			t.Errorf("%s heat/calendar %d/%d", stage, heat, calendar)
		}
	}
	check("before", h)
	store.syncDir = func(string) error { return errors.New("simulated sync failure") }
	if err := store.save(h.checkpoint(), h.last(), false); err == nil {
		t.Fatal("save should fail")
	}
	if h.durable.Load() >= boundary || len(h.reserve) != 1 {
		t.Fatal("failed sync advanced protected checkpoint")
	}
	check("failed", h)
	store.syncDir = nil
	if err := store.save(h.checkpoint(), h.last(), false); err != nil {
		t.Fatal(err)
	}
	if h.durable.Load() != h.last() {
		t.Fatal("retry did not confirm checkpoint")
	}
	check("saved", h)
	restored := newHistory(90)
	if err := store.load(restored, h.last()); err != nil {
		t.Fatal(err)
	}
	check("reloaded", restored)
}
func TestAnalyticsNoSyntheticWindows(t *testing.T) {
	h := newHistory(365)
	h.tiers[0] = []Frame{{t0, t0 + day, false, []Value{{"wan", Bytes{86400, 0}}}}}
	p := analyticsFixture(t, newRuntime(h.snapshot, nil), analyticsArgs{analyticsRange: analyticsRange{t0, t0 + day}, Zone: "UTC", BillDay: 1})
	if p.Current.P95 != nil || p.Current.Windows != 0 || p.Current.Covered != day || p.Step < day {
		t.Fatalf("coarse frame generated %d windows", p.Current.Windows)
	}
}

func TestAnalyticsFullRetentionWithReserve(t *testing.T) {
	h := newHistory(90)
	h.reserve = []Frame{{t0 - 5, t0, false, []Value{{"wan", Bytes{940, 0}}}}}
	for i := int64(0); i < maxFrames; i++ {
		a := t0 + i*5
		h.tiers[2] = append(h.tiers[2], Frame{a, a + 5, false, []Value{{"wan", Bytes{60, 0}}}})
	}
	r := newRuntime(h.snapshot, nil)
	q := analyticsArgs{analyticsRange: analyticsRange{t0 - 5, t0 + 5}, Zone: "UTC", BillDay: 1}
	p := analyticsFixture(t, r, q)
	if p.Current.Covered != 10 || p.Current.Amount.Down != 1000 {
		t.Fatal(p.Current)
	}
	h.tiers[2] = append(h.tiers[2], Frame{})
	raw, _ := json.Marshal(q)
	if _, err := analyticsRead(context.Background(), r, "report", raw); err != analyticsLimit {
		t.Fatal(err)
	}
}

func TestAnalyticsAdvancedShortQuery(t *testing.T) {
	app, _ := isolatedService(t)
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(profiles["advanced"].HeapMiB * MiB))
	app.server.budgets("advanced", 90)
	h := app.server.h
	const start = int64(1735732800)
	const now = start + 1100
	app.r.now = func() time.Time { return time.Unix(now, 0) }
	v := []Value{{"wan", Bytes{500, 100}}}
	for i := 0; i < 500; i++ {
		k := fmt.Sprintf("d:02:00:00:00:%02x:%02x", i/256, i%256)
		v = append(v, Value{k, Bytes{1, 1}})
		h.entities[k] = Entity{Key: k, Role: "device", Seen: now - 1}
	}
	for a := start; a < now; a++ {
		if !h.add(Frame{a, a + 1, true, v}) {
			t.Fatal(a)
		}
	}
	if h.readings != 551100 || h.readings > h.readingLimit {
		t.Fatal(h.readings, h.readingLimit)
	}
	dashboard, err := app.r.dashboard(context.Background(), Query{now - 60, now, "wan"})
	if err != nil || dashboard.Total != (Bytes{30000, 6000}) || dashboard.Covered != 60 {
		t.Fatal(err, dashboard.Total, dashboard.Covered)
	}
	t.Logf("readings %d/%d dashboard %v covered %d", h.readings, h.readingLimit, dashboard.Total, dashboard.Covered)
	q := analyticsArgs{
		analyticsRange: analyticsRange{now - 60, now}, Zone: "UTC", BillDay: 1,
		Compare: &analyticsRange{start, start + quarter}, Keys: []string{v[1].Key},
	}
	raw, _ := json.Marshal(q)
	data, err := app.api.call(context.Background(), apiRequest{1, "analytics.report", raw}, false)
	if err != nil {
		t.Fatal(err)
	}
	p := data.(*analyticsReport)
	if p.Current.Covered != 60 || p.Current.Amount.Down != 30000 || p.Current.Amount.Up != 6000 ||
		len(p.Devices) != 500 || len(p.Lines) != 2 || p.Billing.Covered != 1100 || p.Billing.Amount.Down != 550000 ||
		p.Previous.Windows != 1 || p.Previous.P95 != nil || p.Current.Windows != 0 {
		t.Fatal(p.Current, p.Previous, p.Billing, len(p.Devices))
	}
}

func TestAnalyticsAdvancedMonth(t *testing.T) {
	h := newHistory(90)
	p := profiles["advanced"]
	h.setBudget(p.Readings, p.Frames)
	const start = int64(1735689600)
	const now = start + 30*day
	for a := start; a < now; {
		step, tier := int64(quarter), 0
		if a >= start+12*day {
			step, tier = minute, 1
		}
		h.tiers[tier] = append(h.tiers[tier], Frame{a, a + step, false, []Value{{"wan", Bytes{uint64(step) * 2, uint64(step)}}}})
		h.readings++
		a += step
	}
	if h.readings <= maxFrames || h.readings > h.frameLimit {
		t.Fatal(h.readings, h.frameLimit)
	}
	r := newRuntime(h.snapshot, nil)
	r.now = func() time.Time { return time.Unix(now, 0) }
	q := analyticsArgs{analyticsRange: analyticsRange{start, now}, Compare: &analyticsRange{start, start + 20*quarter}, Zone: "UTC", BillDay: 1}
	report := analyticsFixture(t, r, q)
	c, b := report.Current, report.Billing
	if c.Windows != 2880 || c.P95 == nil || c.P95.Total != 3 || report.Previous.P95 == nil || report.Previous.P95.Total != 3 ||
		b.Covered != 30*day || b.Amount.Total != float64(90*day) || b.Estimate == nil ||
		b.Estimate.Total != float64(93*day) || len(report.Lines[0].Points) > 240 {
		t.Fatal(c, report.Previous, b)
	}
	q.From = now - minute
	q.Compare.To -= quarter
	short := analyticsFixture(t, r, q)
	if short.Current.Covered != minute || short.Current.Amount.Total != 180 || short.Current.P95 != nil ||
		short.Previous.Windows != 19 || short.Previous.P95 != nil || short.Billing.Covered != b.Covered ||
		*short.Billing.Amount != *b.Amount || *short.Billing.Estimate != *b.Estimate {
		t.Fatal(short.Current, short.Previous, short.Billing)
	}
}

func TestAnalyticsDisjointScanLimits(t *testing.T) {
	h := newHistory(90)
	h.readingLimit = 2
	h.tiers[0] = []Frame{
		{100, 200, false, []Value{{"wan", Bytes{100, 0}}}},
		{200, 300, false, make([]Value, 4097)},
		{300, 400, false, []Value{{"wan", Bytes{200, 0}}}},
	}
	r := newRuntime(h.snapshot, nil)
	r.now = func() time.Time { return time.Unix(1735689600, 0) }
	q := analyticsArgs{analyticsRange: analyticsRange{350, 400}, Compare: &analyticsRange{100, 150}, Zone: "UTC", BillDay: 1}
	p := analyticsFixture(t, r, q)
	if p.Current.Amount.Down != 100 || p.Previous.Amount.Down != 50 || p.Billing.Covered != 0 {
		t.Fatal(p)
	}
	reject := func() {
		t.Helper()
		raw, _ := json.Marshal(q)
		if _, err := analyticsRead(context.Background(), r, "report", raw); err != analyticsLimit {
			t.Fatal(err)
		}
	}
	h.readingLimit = 1
	reject()
	q.Compare = &analyticsRange{300, 325}
	p = analyticsFixture(t, r, q)
	if p.Current.Amount.Down != 100 || p.Previous.Amount.Down != 50 {
		t.Fatal(p)
	}
	h.readingLimit = maxReadings
	q.From = 200
	reject()
	q.From = 350
	r.SetDevices(make([]DeviceInfo, 4097))
	reject()
	r.SetDevices(nil)
	// Individually bounded frames must not bypass the combined output limit.
	q.From = 100
	h.tiers[0] = []Frame{{100, 200, true, nil}, {200, 300, true, nil}}
	for i := 0; i < 4097; i++ {
		frame := &h.tiers[0][i/4096]
		frame.Values = append(frame.Values, Value{fmt.Sprintf("d:%04d", i), Bytes{1, 1}})
	}
	reject()
}

func TestAnalyticsDiscoveryCoverage(t *testing.T) {
	r, book, h := deviceFixture()
	for _, s := range []Sample{deviceTick(105, Value{deviceB, Bytes{80, 0}}), deviceTick(200, Value{deviceA, Bytes{100, 0}})} {
		book.sample(r, s)
		if !h.add(s.Frame) {
			t.Fatal(s)
		}
	}
	q := analyticsArgs{analyticsRange: analyticsRange{100, 200}, Zone: "UTC", BillDay: 1, Keys: []string{deviceA}}
	p := analyticsFixture(t, r, q)
	detail := deviceSelected(t, r, book, 100, 200)
	if p.Devices[0].Covered != 5 || p.Devices[0].Covered != detail.Seconds || p.Groups[0].Covered != 10 || p.Lines[1].Points[0][4] != 0 || p.Lines[1].Points[19][4] != 5 {
		t.Fatalf("device %d detail %d group %d first %v", p.Devices[0].Covered, detail.Seconds, p.Groups[0].Covered, p.Lines[1].Points[0])
	}
}
func TestAnalyticsDiscoveryUnion(t *testing.T) {
	h := newHistory(7)
	h.tiers[2] = []Frame{{100, 105, true, nil}, {105, 110, true, []Value{{"d:a", Bytes{3, 0}}, {"d:alias", Bytes{2, 0}}, {"d:b", Bytes{1, 0}}}}, {110, 115, true, nil}, {115, 120, true, nil}}
	r := newRuntime(h.snapshot, nil)
	r.SetDevices([]DeviceInfo{{Key: "d:a", Members: []string{"d:alias"}, First: 113, Last: 120}, {Key: "d:b", First: 116, Last: 120}})
	p := analyticsFixture(t, r, analyticsArgs{analyticsRange: analyticsRange{100, 120}, Zone: "UTC", BillDay: 1, Keys: []string{"d:a", "d:b"}})
	if p.Devices[0].Covered != 12 || p.Devices[1].Covered != 9 || p.Groups[0].Covered != 12 || p.Lines[1].Points[1][2] != 5 || p.Lines[1].Points[2][4] != 2 || p.Lines[2].Points[3][4] != 4 {
		t.Fatalf("coverage %d %d %d points %v", p.Devices[0].Covered, p.Devices[1].Covered, p.Groups[0].Covered, p.Lines[1].Points)
	}
}

func TestAnalyticsSeenWithoutCounters(t *testing.T) {
	h := newHistory(7)
	for a := int64(100); a < 115; a += 5 {
		o := Observation{Frame: Frame{a, a + 5, a != 105, nil}}
		if a == 105 {
			o.Entities = map[string]Entity{deviceA: {Key: deviceA, Role: "device", Seen: 110}}
			o.Values = []Value{{deviceA, Bytes{4, 2}}}
		}
		admitted, ok := h.recordTraffic(o)
		if !ok || len(admitted.Values) != 0 {
			t.Fatal(admitted)
		}
	}
	r := newRuntime(h.snapshot, nil)
	q := analyticsArgs{analyticsRange: analyticsRange{100, 115}, Zone: "UTC", BillDay: 1, Keys: []string{deviceA}}
	for _, catalog := range [][]DeviceInfo{nil, {{Key: deviceB, Members: []string{deviceA}}}} {
		r.SetDevices(catalog)
		if catalog != nil {
			q.Keys = []string{deviceB}
		}
		for _, seen := range []int64{110, 113} {
			e := h.entities[deviceA]
			e.Seen = seen
			h.entities[deviceA] = e
			p := analyticsFixture(t, r, q)
			want := 115 - seen
			if p.Devices[0].Covered != want || p.Groups[0].Covered != want || p.Lines[1].Points[0][4] != 0 || p.Lines[1].Points[2][4] != uint64(want) {
				t.Errorf("seen=%d catalog=%d coverage=%d group=%d points=%v", seen, len(catalog), p.Devices[0].Covered, p.Groups[0].Covered, p.Lines[1].Points)
			}
		}
	}
}

func TestAnalyticsGroupDeviceIndexes(t *testing.T) {
	h := newHistory(7)
	h.tiers[2] = []Frame{{100, 105, true, []Value{{"d:a", Bytes{1, 0}}, {"d:alias", Bytes{5, 0}}, {"d:b", Bytes{9, 0}}, {"d:c", Bytes{4, 0}}}}}
	r := newRuntime(h.snapshot, nil)
	r.SetDevices([]DeviceInfo{{Key: "d:a", Members: []string{"d:a", "d:alias"}, Group: "desk"}, {Key: "d:b"}, {Key: "d:c", Group: "desk"}, {Key: "d:future", Group: "desk", First: 200}})
	p := analyticsFixture(t, r, analyticsArgs{analyticsRange: analyticsRange{100, 105}, Zone: "UTC", BillDay: 1})
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var output struct {
		Groups []struct {
			Key           string
			DeviceIndexes []int
		}
	}
	if err = json.Unmarshal(raw, &output); err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, g := range output.Groups {
		for _, i := range g.DeviceIndexes {
			got[g.Key] = append(got[g.Key], p.Devices[i].Key)
		}
	}
	if len(p.Devices) != 3 || len(got) != 2 || fmt.Sprint(got["g:desk"]) != "[d:a d:c]" || fmt.Sprint(got["g:"]) != "[d:b]" {
		t.Fatalf("groups=%v devices=%d", got, len(p.Devices))
	}
}
