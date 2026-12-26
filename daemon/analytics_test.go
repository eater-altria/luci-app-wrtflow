package main

import (
	"context"
	"encoding/json"
	"errors"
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
