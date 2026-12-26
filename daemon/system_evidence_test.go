package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKernelClockEvidence(t *testing.T) {
	for _, tc := range []struct {
		code   int
		status int
		err    error
		want   string
	}{
		{0, 0, nil, "synchronized"}, {1, 16, nil, "synchronized"}, {5, 0, nil, "unsynchronized"},
		{0, 0x40, nil, "unsynchronized"}, {2, 0x1000, nil, "unsynchronized"},
		{6, 0, nil, "unknown"}, {0, 0, errors.New("unavailable"), "unknown"},
	} {
		if got := clockEvidence(tc.code, tc.status, tc.err); got != tc.want {
			t.Errorf("state %+v => %s", tc, got)
		}
	}
	app, _ := isolatedService(t)
	var answer struct{ TimeSync string }
	if e := app.r.Read(context.Background(), "system.status", struct{}{}, &answer); e != nil || answer.TimeSync != kernelSyncStatus() {
		t.Error(answer, e)
	}
	var summary struct{ Interval, SaveMinutes int }
	if e := app.r.Read(context.Background(), "system.summary", struct{}{}, &summary); e != nil || summary.Interval != 5 || summary.SaveMinutes != 15 {
		t.Error(summary, e)
	}
}

func TestRebootEvidence(t *testing.T) {
	const first = "a28a9ec3-37a9-4897-81be-2a8c2b71016a"
	const second = "a1234567-37a9-4897-81be-2a8c2b71016a"
	path := filepath.Join(t.TempDir(), "boot-id")
	dir := t.TempDir()
	run := func(value string, want bool) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		r := isolatedRuntime()
		r.state = &stateStore{dir: dir}
		recordBoot(r, path)
		events := r.Events()
		if (len(events) > 0) != want || want && (len(events) != 1 || events[0].Kind != "system.reboot") {
			t.Errorf("events %+v", events)
		}
		if data, _ := json.Marshal(events); strings.Contains(string(data), first) || strings.Contains(string(data), second) {
			t.Error("identifier in public event")
		}
	}
	run("", false)
	run(first, false)
	st, err := os.Stat(filepath.Join(dir, "boot.state.gz"))
	if err != nil {
		t.Fatal(err)
	}
	run(first, false)
	run("broken", false)
	same, err := os.Stat(filepath.Join(dir, "boot.state.gz"))
	if err != nil || !os.SameFile(st, same) {
		t.Error("unnecessary write on service restart")
	}
	run(second, true)
	run(second, false)
	if err := os.WriteFile(filepath.Join(dir, "boot.state.gz"), []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	run(first, false)
	run(second, true)
}
