package main

import (
	"context"
	"crypto/sha256"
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

func TestRestartBeforeListenerKeepsOneKernelEvent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test-id")
	start := func(identity string) *Runtime {
		t.Helper()
		if err := os.WriteFile(path, []byte(identity+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		r := isolatedRuntime()
		r.state = &stateStore{dir: dir}
		r.state.load(r)
		r.seq += 65536
		recordBoot(r, path)
		return r
	}
	const a = "62716b04-bf52-4983-9332-02456fb81c18"
	const b = "bd3248fa-92fa-410f-91c4-88ac36e298ff"
	first := start(a)
	first.Emit("system.start", "", "start", "info")
	if err := first.state.save(first, ""); err != nil {
		t.Fatal(err)
	}
	interrupted := start(b)
	// Loss of the process before bindSocket, without its final checkpoint.
	for _, r := range []*Runtime{interrupted, start(b), start(b)} {
		if got := r.Events(); len(got) != 2 || got[0].Kind != "system.start" || got[1].Kind != "system.reboot" {
			t.Errorf("kernel reboot was lost or repeated after an interrupted start: %#v", got)
		}
	}
}

func TestRebootJournalSurvivesEitherInterruption(t *testing.T) {
	const id = "bc7adc07-fa02-4823-b48c-64f84e02e86c"
	for _, eventSaved := range []bool{false, true} {
		dir := t.TempDir()
		path := filepath.Join(dir, "boot-id")
		if err := os.WriteFile(path, []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
		r := isolatedRuntime()
		r.state = &stateStore{dir: dir}
		r.Emit("system.reboot", "", "earlier reboot", "info")
		digest := sha256.Sum256([]byte(id))
		p := pendingReboot{Digest: digest[:], After: r.seq}
		if err := r.state.write("boot", p); err != nil {
			t.Fatal(err)
		}
		if eventSaved {
			r.Emit("system.reboot", "", "new reboot", "info")
		}
		if err := r.state.save(r, ""); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 3; i++ {
			retry := isolatedRuntime()
			retry.state = &stateStore{dir: dir}
			retry.state.load(retry)
			retry.seq += 65536
			recordBoot(retry, path)
			events := retry.Events()
			if len(events) != 2 || events[1].Kind != "system.reboot" || events[1].ID <= p.After ||
				eventSaved && events[1].Message != "new reboot" {
				t.Fatalf("saved=%v restart=%d events=%+v", eventSaved, i, events)
			}
		}
	}
}

// A second process can start after its clock was set back. It must
// publish above the interrupted process's cursor, even before another
// crash between the event checkpoint and the final boot receipt.
func TestRebootJournalRollbackAfterSecondInterruption(t *testing.T) {
	dir := t.TempDir()
	const id = "70ed5abd-75f9-45b0-802f-9b7461851847"
	path := filepath.Join(dir, "id")
	if err := os.WriteFile(path, []byte(id), 0600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(id))
	pending := pendingReboot{Digest: digest[:], After: 10000000000}
	start := func() *Runtime {
		r := isolatedRuntime()
		r.state = &stateStore{dir: dir}
		r.state.load(r)
		r.seq = max(r.seq+65536, pending.After-3600000000)
		r.bootCursor = r.seq
		recordBoot(r, path)
		return r
	}
	ss := &stateStore{dir: dir}
	if err := ss.write("boot", pending); err != nil {
		t.Fatal(err)
	}
	second := start()
	if second.seq <= pending.After || second.bootCursor < pending.After {
		t.Errorf("cursor regressed: %d/%d", second.seq, second.bootCursor)
	}
	// Recreate the journal that would remain following the second interruption.
	if err := (&stateStore{dir: dir}).write("boot", pending); err != nil {
		t.Fatal(err)
	}
	third := start()
	if got := third.Events(); len(got) != 1 || got[0].Kind != "system.reboot" || !validEvents(got) {
		t.Errorf("expected one recovered reboot, got %+v", got)
	}
	pending.After = 1<<53 - 1
	if err := (&stateStore{dir: dir}).write("boot", pending); err != nil {
		t.Fatal(err)
	}
	pending.After = 10000000000
	if r := start(); !validEvents(r.Events()) || r.seq >= 1<<53-1<<20 {
		t.Fatal("unsafe cursor in receipt was trusted")
	}
}

func TestInvalidRebootJournalPreservesEventHistory(t *testing.T) {
	const id = "920763cd-6956-46ff-bddc-a8eb93af459b"
	digest := sha256.Sum256([]byte(id))
	for _, value := range []any{map[string]any{"digest": digest[:]}, pendingReboot{Digest: digest[:]}, pendingReboot{digest[:], 1<<53 - 1<<20 - 1}, pendingReboot{digest[:], 1<<53 - 1<<20 - 2}, pendingReboot{digest[:], ^uint64(0)}} {
		dir := t.TempDir()
		path := filepath.Join(dir, "id")
		if err := os.WriteFile(path, []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
		s := &stateStore{dir: dir}
		original := Event{ID: 11, At: t0, Kind: "wan.up", Level: "info"}
		if err := s.write("events", []Event{original}); err != nil {
			t.Fatal(err)
		}
		if err := s.write("boot", value); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 4; i++ {
			r := isolatedRuntime()
			r.state = &stateStore{dir: dir}
			r.state.load(r)
			r.seq += 1 << 16
			r.bootCursor = r.seq
			recordBoot(r, path)
			r.Emit("system.start", "", "start", "info")
			if err := r.state.save(r, ""); err != nil {
				t.Fatal(err)
			}
			got := r.Events()
			if len(got) != 2+i || got[0] != original || !validEvents(got) {
				t.Fatalf("invalid journal %+v contaminated earlier history: %+v", value, got)
			}
		}
	}
}

func TestRecoveredBootCanAdvancePastCalendarCeiling(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "id")
	const a = "99183031-6956-46ff-bddc-a8eb93af459b"
	const b = "91ae6e68-c4d9-4ce6-8797-c9ce8b569fa5"
	receipt := func(id string, after uint64) {
		t.Helper()
		digest := sha256.Sum256([]byte(id))
		if e := os.WriteFile(path, []byte(id), 0600); e != nil {
			t.Fatal(e)
		}
		ss := &stateStore{dir: dir}
		if e := ss.write("boot", pendingReboot{digest[:], after}); e != nil {
			t.Fatal(e)
		}
	}
	resume := func() *Runtime {
		r := isolatedRuntime()
		r.state = &stateStore{dir: dir}
		r.state.load(r)
		r.seq += 1 << 16
		recordBoot(r, path)
		return r
	}
	receipt(a, 7258118400000000)
	first := resume()
	first.Emit("system.start", "", "start", "info")
	if err := first.state.save(first, ""); err != nil {
		t.Fatal(err)
	}
	receipt(b, first.seq+1<<16)
	for i := 0; i < 2; i++ {
		got := resume().Events()
		if len(got) != 3 || got[0].Kind != "system.reboot" || got[2].Kind != "system.reboot" || !validEvents(got) {
			t.Fatal(got)
		}
	}
}

func TestInterruptedBootAfterStartupWarning(t *testing.T) {
	const id = "96b63f4b-88b2-4e56-bd24-ff1899cd44cf"
	path := filepath.Join(t.TempDir(), "id")
	if err := os.WriteFile(path, []byte(id), 0600); err != nil {
		t.Fatal(err)
	}
	for _, warnings := range []int{1, 18, 256, 257} {
		dir := t.TempDir()
		ss := &stateStore{dir: dir}
		previous := Event{ID: 7258118400000002, At: t0, Kind: "system.start", Level: "info"}
		if err := ss.write("events", []Event{previous}); err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256([]byte(id))
		// A failed module may have emitted a warning before recordBoot.
		// This process stopped after saving its receipt but before events.
		after := previous.ID + 1<<16 + uint64(warnings)
		if err := ss.write("boot", pendingReboot{digest[:], after}); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			r := isolatedRuntime()
			r.state = &stateStore{dir: dir}
			r.state.load(r)
			r.seq += 1 << 16
			recordBoot(r, path)
			got := r.Events()
			if warnings > 256 {
				if len(got) != 1 || got[0] != previous {
					t.Fatal("invalid cursor trusted", got)
				}
			} else if len(got) != 2 || got[0] != previous || got[1].Kind != "system.reboot" || got[1].ID <= after || !validEvents(got) {
				t.Errorf("warnings=%d attempt=%d: %+v", warnings, i, got)
			}
		}
	}
}

func TestCurrentStartupWarningsCannotAuthorizeOldCursor(t *testing.T) {
	const id = "03d9340b-c936-414d-aeb2-4ca18d9c3ea3"
	path := filepath.Join(t.TempDir(), "id")
	if err := os.WriteFile(path, []byte(id), 0600); err != nil {
		t.Fatal(err)
	}
	for _, gap := range []uint64{256, 257, 65537} {
		dir := t.TempDir()
		ss := &stateStore{dir: dir}
		last := Event{ID: 7258118400000002, At: t0, Kind: "system.start", Level: "info"}
		if err := ss.write("events", []Event{last}); err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256([]byte(id))
		if err := ss.write("boot", pendingReboot{digest[:], last.ID + 65536 + gap}); err != nil {
			t.Fatal(err)
		}
		r := isolatedRuntime()
		r.state = &stateStore{dir: dir}
		r.state.load(r)
		r.Emit("system.storage", "devices", "storage warning", "warning")
		r.seq += 65536
		r.Emit("system.config", "quality", "config warning", "warning")
		recordBoot(r, path)
		events := r.Events()
		want := 3
		if gap == 256 {
			want++
		}
		if len(events) != want || events[0] != last || (events[len(events)-1].Kind == "system.reboot") != (gap == 256) {
			t.Errorf("unexpected events at gap %d: %+v", gap, events)
		}
	}
}
