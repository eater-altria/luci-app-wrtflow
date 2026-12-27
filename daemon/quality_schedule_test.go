package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestSpeedScheduleCalendar(t *testing.T) {
	for _, tc := range []struct {
		zone, clock string
		hours       int
		from, want  string
	}{
		{"Asia/Shanghai", "03:15", 6, "2026-12-27T01:14:59Z", "2026-12-27T01:15:00Z"},
		{"Asia/Shanghai", "03:15", 6, "2026-12-27T01:15:00Z", "2026-12-27T07:15:00Z"},
		{"Asia/Shanghai", "15:15", 6, "2026-12-27T13:15:00Z", "2026-12-27T19:15:00Z"},
		{"Asia/Kathmandu", "07:30", 24, "2026-12-27T01:46:00Z", "2026-12-28T01:45:00Z"},
		{"America/New_York", "02:30", 24, "2026-03-08T05:00:00Z", "2026-03-09T06:30:00Z"},
		{"America/New_York", "01:30", 24, "2026-11-01T05:30:00Z", "2026-11-02T06:30:00Z"},
	} {
		p := speedSchedule{Zone: tc.zone, Time: tc.clock, EveryHours: tc.hours, Accept: true}
		loc, e := p.validate()
		if e != nil {
			t.Fatal(e)
		}
		c := qualityConfig{Schedule: &p, scheduleZone: loc}
		from, _ := time.Parse(time.RFC3339, tc.from)
		if got := time.Unix(c.nextSpeedRun(from.Unix()), 0).UTC().Format(time.RFC3339); got != tc.want {
			t.Fatalf("%+v got %s", tc, got)
		}
	}
}

func TestSpeedScheduleSettings(t *testing.T) {
	for _, raw := range []string{
		`{"time":"03:00","everyHours":6,"zone":"UTC"}`,
		`{"accept":true,"time":"25:00","everyHours":6,"zone":"UTC"}`,
		`{"accept":true,"time":"03:00","everyHours":0,"zone":"UTC"}`,
		`{"accept":true,"time":"03:00","everyHours":7,"zone":"UTC"}`,
		`{"accept":true,"time":"03:00","everyHours":6,"at":123,"zone":"UTC"}`,
		`{"accept":true,"at":123,"zone":"Local"}`,
		`{"accept":true,"at":123,"zone":"UTC","wan":"wan;cmd"}`,
		`{"accept":true,"at":123,"zone":"UTC","serverId":2147483648}`,
		`{"accept":true,"at":123,"zone":"UTC","args":["--help"]}`,
	} {
		if _, err := qualityValidate([]byte(`{"schedule":` + raw + `}`)); err == nil {
			t.Fatal("accepted", raw)
		}
	}
	now := time.Now().UTC().Truncate(time.Second)
	r := newRuntime(nil, nil)
	r.now = func() time.Time { return now }
	q := &qualityState{}
	r.modules["quality"] = q.module()
	dir := t.TempDir()
	cfg := openSettings(dir, r)
	save := func(p *speedSchedule, rev string, want string) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"module": "quality", "revision": rev, "config": map[string]any{"interval": 45, "targets": []any{}}})
		if p != nil {
			var m map[string]any
			json.Unmarshal(b, &m)
			m["config"].(map[string]any)["schedule"] = p
			b, _ = json.Marshal(m)
		}
		_, err := cfg.handle(true, b)
		if err == nil && want != "" || err != nil && err.Error() != want {
			t.Fatalf("save got %v, want %q", err, want)
		}
	}
	if q.nextRun != 0 {
		t.Fatal("default enabled")
	}
	p := &speedSchedule{Accept: true, At: now.Unix() + 600, Zone: "UTC", WAN: "offline", ServerID: 20}
	rev := cfg.revisions["quality"]
	save(p, "", "config_changed")
	save(&speedSchedule{Accept: true, At: 1, Zone: "UTC"}, rev, "invalid_arguments")
	save(p, rev, "")
	save(nil, rev, "config_changed")
	save(nil, "", "config_changed")
	q = &qualityState{}
	r.modules["quality"] = q.module()
	cfg = openSettings(dir, r)
	if q.nextRun != p.At || q.cfg.Interval != 45 || q.cfg.Enabled {
		t.Fatal("plan not restored independently")
	}
	now = now.Add(10 * time.Minute)
	q.tick(context.Background(), r)
	q.tick(context.Background(), r)
	s := q.speedSnapshot(r, now.Unix())
	if s.NextRun != 0 || !strings.Contains(s.ScheduleError, "WAN") || s.ID != 0 || len(r.Events()) != 1 || q.lastSpeed != 0 {
		t.Fatal("invalid skip", s)
	}
	q = &qualityState{}
	r.modules["quality"] = q.module()
	cfg = openSettings(dir, r)
	if q.nextRun != 0 || q.cfg.Interval != 45 {
		t.Fatal("expired plan rearmed")
	}
	save(nil, cfg.revisions["quality"], "")
	if q.cfg.Schedule != nil || q.nextRun != 0 {
		t.Fatal("still enabled")
	}
}

func TestSpeedScheduleMissedSlot(t *testing.T) {
	r := newRuntime(nil, nil)
	now := time.Date(2026, 12, 27, 2, 58, 0, 0, time.UTC)
	r.now = func() time.Time { return now }
	q := &qualityState{}
	m := q.module()
	v, err := m.Validate([]byte(`{"schedule":{"accept":true,"zone":"UTC","time":"03:00","everyHours":6,"wan":"offline"}}`))
	if err != nil {
		t.Fatal(err)
	}
	m.Apply(r, v)
	now = now.Add(3 * time.Minute)
	q.tick(context.Background(), r)
	if !strings.Contains(q.scheduleError, "错过") || q.nextRun != now.Add(359*time.Minute).Unix() || q.speed.ID != 0 {
		t.Fatal("catch-up", q.scheduleError, q.nextRun)
	}
	now = now.Add(-time.Minute)
	q.tick(context.Background(), r)
	if len(r.Events()) != 1 {
		t.Fatal("replayed after rewind")
	}
	q.lifecycle = context.Background()
	q.lastSpeed = now.Unix() - 299
	if err = q.startSpeed(r, "run", speedRequest{Accept: true}, "", true); err == nil || err.Error() != "speed_cooldown" {
		t.Fatal(err)
	}
	q.speed.Job = "servers"
	if err = q.startSpeed(r, "run", speedRequest{Accept: true}, "", true); err == nil || err.Error() != "speed_busy" {
		t.Fatal(err)
	}
}
