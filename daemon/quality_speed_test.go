package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func legacySample(at int64, v *float64) qualitySpeed {
	return qualitySpeed{At: at, DownBytes: 4 << 20, UpBytes: 4 << 20, Down: v, Up: v, Idle: v, Loaded: v, OK: true}
}

func TestSpeedSettingsMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "quality.json")
	old := json.RawMessage(`{"interval":35,"enabled":true,"targets":[{"kind":"http","id":"monitor","url":"https://example.org/ping"}],"speed":{"enabled":true,"minutes":60,"download":{"url":"https://retired.invalid/secret"}}}`)
	disk, _ := json.Marshal(privateRecord{1, old})
	if err := writePrivate(path, disk); err != nil {
		t.Fatal(err)
	}
	if _, err := qualityValidate(old); err == nil {
		t.Fatal("retired fields accepted by API")
	}
	for i := 0; i < 2; i++ {
		r := newRuntime(nil, nil)
		cfg := openSettings(dir, r)
		got, err := os.ReadFile(path)
		if err != nil || strings.Contains(string(got), "speed") || strings.Contains(string(got), "secret") {
			t.Fatal("persisted obsolete settings", err)
		}
		var q qualityConfig
		if decodeArgs(cfg.values["quality"], &q) != nil || !q.Enabled || q.Interval != 35 || len(q.Targets) != 1 || q.Targets[0].URL != "https://example.org/ping" {
			t.Fatal("lost probes", q)
		}
	}
}

func TestSpeedTaskBoundaries(t *testing.T) {
	r := newRuntime(nil, nil)
	now := r.now().Unix()
	r.latest = Sample{Valid: true, Telemetry: Telemetry{WANs: []WANState{
		{Name: "wan", Device: "eth0", Up: true, Known: true},
		{Name: "backup", Device: "pppoe-wan", Up: true, Known: true},
		{Name: "lan", Device: "lo", Up: true, Known: true},
		{Name: "gone", Device: "eth1", Known: true},
		{Name: "bad", Device: "--help", Known: true, Up: true},
	}}}
	r.latest.End = now
	names, devices := speedInterfaces(r, now)
	if !slices.Equal(names, []string{"wan", "backup"}) || devices["backup"] != "pppoe-wan" {
		t.Fatal(names, devices)
	}
	if names, _ := speedInterfaces(r, now+301); len(names) > 0 {
		t.Fatal("stale interfaces")
	}
	q := &qualityState{}
	for _, tc := range []struct{ op, args, want string }{
		{"speedRun", `{}`, "speed_consent"},
		{"speedServers", `{"wan":"backup"}`, "speed_consent"},
		{"speedInstall", `{}`, "speed_consent"},
		{"speedRun", `{"accept":true,"wan":"eth0"}`, "speed_wan"},
		{"speedRun", `{"accept":true,"serverId":-1}`, "invalid_arguments"},
		{"speedRun", `{"accept":true,"serverId":2147483648}`, "invalid_arguments"},
		{"speedRun", `{"accept":true,"args":"--help"}`, "invalid_arguments"},
		{"speedInstall", `{"accept":true,"url":"http://localhost"}`, "invalid_arguments"},
		{"speedCancel", `{"id":0}`, "invalid_arguments"},
		{"speedStatus", `{}`, "unknown_method"},
	} {
		_, err := q.write(context.Background(), r, tc.op, []byte(tc.args))
		if err == nil || err.Error() != tc.want {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	if _, err := q.read(context.Background(), r, "speedRun", []byte("{}")); err != errMethod {
		t.Fatal(err)
	}
	if _, err := q.read(context.Background(), r, "speedStatus", []byte("{}")); err != nil {
		t.Fatal(err)
	}
}

func TestSpeedProgressAndPersistence(t *testing.T) {
	r := newRuntime(nil, nil)
	q := &qualityState{}
	r.modules["quality"] = q.module()
	r.state = &stateStore{dir: t.TempDir()}
	old := legacySample(100, qualityFloat(3))
	if q.restore(qualityProjectionJSON(t, qualityHistory{Speeds: []qualitySpeed{old}})) != nil || q.Speeds[0].Source != "legacy" {
		t.Fatal(q.Speeds)
	}
	q.lastSpeed = 500
	q.speed = speedStatus{ID: 1, Job: "run", WAN: "backup"}
	for i := 0; i < 300; i++ {
		q.recordProgress(ooklaProgress{Phase: "download", Down: qualityFloat(float64(i))})
	}
	s := q.speedSnapshot(r, 520)
	if s.Cooldown != 280 || len(s.Samples) != 240 || *s.Samples[0].Down != 60 || s.Job != "run" {
		t.Fatal(s.Cooldown, len(s.Samples))
	}
	m := qualitySpeed{Server: "Example", ServerID: 22, DownBytes: 5 << 30, UpBytes: 8 << 20, Down: qualityFloat(50), Up: qualityFloat(20), DownLoaded: qualityFloat(21), UpLoaded: qualityFloat(9), Idle: qualityFloat(6)}
	q.finishSpeed(context.Background(), r, nil, m, nil)
	if q.speed.Job != "" || !q.speed.Result.OK || q.speed.Error != "" {
		t.Fatal(q.speed)
	}
	base, err := r.state.read("quality")
	if err != nil || strings.Contains(string(base), "ookla") || strings.Contains(string(base), "legacy") {
		t.Fatal(err, string(base))
	}
	restored := &qualityState{}
	if damaged, err := r.state.loadModule("quality", base, restored.restore); err != nil || damaged {
		t.Fatal(err, damaged)
	}
	if len(restored.Speeds) != 2 || restored.Speeds[0].Source != "legacy" || restored.lastSpeed != 500 {
		t.Fatal(restored.Speeds)
	}
	got := restored.Speeds[1]
	if !got.OK || got.Source != "ookla" || got.WAN != "backup" || got.DownBytes != 5<<30 || *got.UpLoaded != 9 {
		t.Fatal(got)
	}
}

func TestSpeedTaskTermination(t *testing.T) {
	r := newRuntime(nil, nil)
	task, stop := context.WithCancel(context.Background())
	defer stop()
	q := &qualityState{stopSpeed: stop, speed: speedStatus{Job: "run", ID: 2}, lastSpeed: 1000}
	if _, err := q.write(task, r, "speedCancel", []byte(`{"id":1}`)); err == nil || task.Err() != nil {
		t.Fatal("stale cancellation")
	}
	if _, err := q.write(task, r, "speedCancel", []byte(`{"id":2}`)); err != nil || task.Err() == nil {
		t.Fatal(err)
	}
	q.finishSpeed(task, r, nil, qualitySpeed{}, task.Err())
	if len(r.Events()) != 0 || q.speed.Job != "" || len(q.Speeds) != 0 {
		t.Fatal("cancelled run recorded")
	}
	q.speed = speedStatus{Job: "run", ID: 3}
	q.finishSpeed(context.Background(), r, nil, qualitySpeed{}, errors.New("DNS unavailable"))
	if q.speed.Error != "DNS unavailable" || len(q.Speeds) != 1 || q.Speeds[0].OK || q.Speeds[0].Source != "ookla" || len(r.Events()) != 1 {
		t.Fatal(q.speed)
	}
	timed, cancel := context.WithTimeout(context.Background(), -time.Second)
	defer cancel()
	q.speed = speedStatus{Job: "servers", ID: 4}
	q.finishSpeed(timed, r, nil, qualitySpeed{}, timed.Err())
	if !strings.Contains(q.speed.Error, "超时") || len(q.Speeds) != 1 {
		t.Fatal(q.speed)
	}
}
