package main

import (
	"context"
	"testing"
	"time"
)

func TestMonotonicIntervalsAndClockStep(t *testing.T) {
	c := new(clockGuard)
	for _, row := range []struct {
		wall    int64
		elapsed float64
		want    bool
		stable  bool
		rebase  bool
	}{
		{5, 4.98, true, true, false},
		{10, 10.03, true, true, false},
		{60, 60, false, true, false},
		{86400, 5, false, false, false},
		{5, 5, false, false, false},
		{5, 5, false, true, true},
		{5, 5, true, true, false},
		{-300, 4.95, false, false, false},
		{5, 5, false, false, false},
		{5, 5, false, true, true},
		{5, 5, true, true, false},
	} {
		elapsed, ok, stable, rebase := c.elapsed(row.wall, row.elapsed, 5)
		if ok != row.want || stable != row.stable || rebase != row.rebase || (ok && elapsed != row.elapsed) {
			t.Error(row, elapsed, ok, stable, rebase)
		}
	}
	if _, ok, stable, _ := c.check(time.Unix(0, 0), 5); ok || stable {
		t.Fatal("accepted RTC before NTP")
	}
}

func TestCivilSummaryMissingAndShortDays(t *testing.T) {
	z, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		t.Fatal(err)
	}
	if got := time.Unix(civilStart(2018, 11, 4, z), 0).In(z); got.Day() != 4 || got.Hour() != 1 {
		t.Fatal(got)
	}
	z, err = time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	if civilStart(2024, 3, 11, z)-civilStart(2024, 3, 10, z) != 23*3600 {
		t.Fatal("short day")
	}
	if civilStart(2024, 11, 4, z)-civilStart(2024, 11, 3, z) != 25*3600 {
		t.Fatal("long day")
	}
	h := sampleHistory()
	today, month, err := systemPeriods(context.Background(), h, time.Unix(t0, 0))
	if err != nil || today != nil || month != nil {
		t.Fatal(today, month, err)
	}
	h.add(testFrame(t0 - 5))
	h.add(testFrame(t0))
	today, month, err = systemPeriods(context.Background(), h, time.Unix(t0+5, 0).UTC())
	if err != nil || today == nil || month == nil || today.Covered != 5 || today.Down != 105 || month.Covered != 10 {
		t.Fatal(today, month, err)
	}
}
func TestProfilesAndSettings(t *testing.T) {
	for _, raw := range []string{`{"profile":"invalid"}`, `{"profile":"standard","interval":0}`, `{"interval":60}`, `{"downMbps":-1}`, `{"saveMinutes":0}`, `{"saveMinutes":1441}`} {
		if _, err := validateSystem([]byte(raw)); err == nil {
			t.Fatal("accepted invalid options", raw)
		}
	}
	for _, p := range []string{"lite", "standard", "advanced"} {
		c, err := validateSystem([]byte(`{"profile":"` + p + `"}`))
		if err != nil || c.(systemConfig).Interval != 5 || profiles[p].Readings < 10000 {
			t.Fatal(c, err)
		}
	}
}

func TestReportedHistoryCapacity(t *testing.T) {
	for name, budget := range profiles {
		if int64(budget.Readings) != budget.HeapMiB*MiB/256 {
			t.Errorf("%s advertised %d readings for %d MiB", name, budget.Readings, budget.HeapMiB)
		}
	}
}
func TestMigrationHealthAdvice(t *testing.T) {
	a, _ := isolatedService(t)
	for _, key := range []string{"migration.failed", "migration.recoveryRequired", ""} {
		m := map[string]float64{}
		if key != "" {
			m["failed"] = 1
		}
		if key == "migration.recoveryRequired" {
			m["recoveryRequired"] = 1
		}
		a.r.SetSignals("migration", m)
		found := ""
		for _, issue := range a.sys.health(a.r, a.server.currentStatus()) {
			if issue.Code != "migration.recoveryRequired" && issue.Code != "migration.failed" {
				continue
			}
			if issue.Level != "critical" || issue.Message == "" || issue.Advice == "" || found != "" {
				t.Fatal(issue)
			}
			found = issue.Code
		}
		if found != key {
			t.Errorf("expected %q, got %q", key, found)
		}
	}
}

func TestSystemHistoryUsage(t *testing.T) {
	a, _ := isolatedService(t)
	a.server.publish(a.r, serviceFrame(t0+1195), 5, true)
	v, e := a.sys.read(context.Background(), a.r, "status", []byte("{}"))
	if e != nil {
		t.Fatal(e)
	}
	item := v.(map[string]any)
	usage := item["historyUsage"].(map[string]int)
	if usage["readings"] != 2 || usage["readingLimit"] != a.server.h.readingLimit || usage["frames"] != 1 || usage["reservedFrames"] != 0 || usage["frameLimit"] != a.server.h.frameLimit || item["interval"] != 5 || item["saveMinutes"] != 15 {
		t.Fatal(usage, item["interval"], item["saveMinutes"])
	}
}

func TestProtectedFrameNoLongerPendingAfterSave(t *testing.T) {
	a, _ := isolatedService(t)
	h := sampleHistory()
	h.setBudget(2, 1)
	a.server.h = h
	a.server.cached = nil
	for i, n := range []uint64{940, 60} {
		start := t0 + hour - 5 + int64(i)*5
		if !h.add(Frame{start, start + 5, true, []Value{{hostA, Bytes{n, 5}}, {"wan", Bytes{n, 5}}}}) {
			t.Fatal("sample rejected")
		}
	}
	check := func(want int) {
		t.Helper()
		v, e := a.sys.read(context.Background(), a.r, "status", []byte("{}"))
		if e != nil {
			t.Fatal(e)
		}
		usage := v.(map[string]any)["historyUsage"].(map[string]int)
		if got := usage["reservedFrames"]; got != want {
			t.Fatalf("frames awaiting save = %d, want %d, durable %d", got, want, h.durable.Load())
		}
	}
	check(1)
	if _, e := a.disk.save(a.disk.options.Load(), h.last(), false); e != nil {
		t.Fatal(e)
	}
	check(0)
}
