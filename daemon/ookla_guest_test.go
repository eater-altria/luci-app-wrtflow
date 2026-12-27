//go:build wrtflow_ookla_guest

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestOoklaGuestFlow(t *testing.T) {
	line, _ := os.ReadFile("/proc/cmdline")
	if !strings.Contains(string(line), "wrtflow_j21=isolated") {
		t.Fatal("only inside the isolated guest")
	}
	if ifaces, err := net.Interfaces(); err != nil || len(ifaces) != 1 || ifaces[0].Flags&net.FlagLoopback == 0 {
		t.Fatal("expected an isolated guest with only loopback", ifaces, err)
	}
	data := []byte(`#!/bin/sh
case " $* " in
 *" --servers "*) echo '{"type":"serverList","servers":[{"id":123,"name":"Example","location":"Paris","country":"France"}]}' ;;
 *" --server-id=123 "*) echo '{"type":"download","download":{"bandwidth":12500000,"progress":0.3}}'
 /bin/sleep 1
 echo '` + ooklaResultJSON + `' ;;
 *" --server-id=456 "*) echo '{"type":"error","message":"Failed to resolve secret.example"}'; exit 1 ;;
 *) exec /bin/sleep 20 ;;
esac
`)
	f, err := os.OpenFile(ooklaPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0755)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(ooklaPath)
	if _, err = f.Write(data); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	// Trust only this fixture in the temporary guest test process.
	original := ooklaBuilds[runtime.GOARCH]
	defer func() { ooklaBuilds[runtime.GOARCH] = original }()
	ooklaBuilds[runtime.GOARCH] = ooklaBuild{binary: fmt.Sprintf("%x", sha256.Sum256(data))}
	r := newRuntime(nil, nil)
	at := time.Now()
	r.now = func() time.Time { return at }
	q := &qualityState{}
	r.modules["quality"] = q.module()
	r.state = &stateStore{dir: t.TempDir()}
	cfg := openSettings(t.TempDir(), r)
	g := gateway{r: r, config: cfg, state: r.state}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	q.lifecycle = ctx
	check := func(op string, args map[string]any, want string) {
		args["revision"] = cfg.revisions["quality"]
		if op != "speedCancel" {
			args["accept"] = true
		}
		body, _ := json.Marshal(args)
		_, err := g.call(ctx, apiRequest{1, "quality." + op, body}, true)
		if err == nil && want != "" || err != nil && err.Error() != want {
			t.Fatal(op, want, err)
		}
	}
	check("speedServers", map[string]any{}, "")
	q.speedWorkers.Wait()
	if len(q.speed.Servers) != 1 || q.speed.Servers[0].ID != 123 {
		t.Fatal(q.speed)
	}
	check("speedRun", map[string]any{"serverId": 123}, "")
	check("speedRun", map[string]any{}, "speed_busy")
	deadline := time.Now().Add(4 * time.Second)
	for {
		status, err := q.read(ctx, r, "speedStatus", []byte("{}"))
		if err != nil {
			t.Fatal(err)
		}
		s := status.(speedStatus)
		if s.Job != "run" || time.Now().After(deadline) {
			t.Fatal("no live samples", s)
		}
		if len(s.Samples) > 0 {
			if s.Samples[0].Down == nil || *s.Samples[0].Down != 100 {
				t.Fatal(s)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	q.speedWorkers.Wait()
	if len(q.Speeds) != 1 || !q.Speeds[0].OK || *q.Speeds[0].Down != 960 {
		t.Fatal(q.speed)
	}
	check("speedRun", map[string]any{}, "speed_cooldown")
	at = at.Add(6 * time.Minute)
	check("speedRun", map[string]any{"serverId": 456}, "")
	q.speedWorkers.Wait()
	if len(q.Speeds) != 2 || q.Speeds[1].OK || !strings.Contains(q.speed.Error, "DNS") || strings.Contains(q.speed.Error, "secret") {
		t.Fatal(q.speed)
	}
	at = at.Add(6 * time.Minute)
	check("speedRun", map[string]any{}, "")
	check("speedCancel", map[string]any{"id": 4}, "")
	q.speedWorkers.Wait()
	if len(q.Speeds) != 2 || len(r.Events()) != 2 {
		t.Fatal(q.speed, r.Events())
	}

	// Advance the daemon clock independently of the guest clock. Leave
	// monitoring disabled so the only child process is the fixture above.
	save := func(schedule map[string]any) {
		t.Helper()
		config := map[string]any{}
		if schedule != nil {
			config["schedule"] = schedule
		}
		body, err := json.Marshal(map[string]any{
			"module": "quality", "revision": cfg.revisions["quality"], "config": config,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := g.call(ctx, apiRequest{1, "config.set", body}, true); err != nil {
			t.Fatal("save schedule", schedule, err)
		}
	}
	tick := func(when time.Time, expectRun bool, wantNext int64) {
		t.Helper()
		at = when
		before, id := len(q.Speeds), q.speed.ID
		q.tick(ctx, r)
		q.speedWorkers.Wait()
		// A second poll of exactly the same slot must not launch another job.
		q.tick(ctx, r)
		q.speedWorkers.Wait()
		if q.nextRun != wantNext {
			t.Fatalf("tick %v: next %d, want %d", at, q.nextRun, wantNext)
		}
		if !expectRun {
			if len(q.Speeds) != before || q.speed.ID != id {
				t.Fatal("unexpected run", at, q.speed)
			}
			return
		}
		if len(q.Speeds) != before+1 || q.speed.ID != id+1 || !q.speed.Scheduled || q.speed.Error != "" {
			t.Fatal("expected exactly one scheduled run", at, q.speed)
		}
		s := q.Speeds[before]
		if !s.Scheduled || !s.OK || s.At != at.Unix() || s.Source != "ookla" || s.ServerID != 123 || s.Down == nil || *s.Down != 960 {
			t.Fatal("scheduled record", s)
		}
	}
	at = at.UTC().Truncate(24 * time.Hour).Add(25 * time.Hour)
	once := at.Add(10 * time.Minute)
	save(map[string]any{"accept": true, "at": once.Unix(), "zone": "UTC", "serverId": 123, "wan": ""})
	tick(once.Add(-time.Second), false, once.Unix())
	tick(once, true, 0)
	tick(once.Add(6*time.Minute), false, 0)

	save(map[string]any{"accept": true, "time": "03:00", "everyHours": 6, "zone": "UTC", "serverId": 123, "wan": ""})
	first := at.Truncate(24 * time.Hour).Add(3 * time.Hour)
	second := first.Add(6 * time.Hour)
	third := second.Add(6 * time.Hour)
	tick(first.Add(-time.Second), false, first.Unix())
	tick(first, true, second.Unix())
	tick(second, true, third.Unix())
	save(nil)
	tick(third, false, 0)
	if q.Speeds[0].Scheduled || q.Speeds[1].Scheduled {
		t.Fatal("manual runs relabeled")
	}
	base, err := r.state.read("quality")
	if err != nil {
		t.Fatal(err)
	}
	restored := &qualityState{}
	if damaged, err := r.state.loadModule("quality", base, restored.restore); err != nil || damaged {
		t.Fatal("restore scheduled results", err, damaged)
	}
	if len(restored.Speeds) != 5 {
		t.Fatal("unexpected persisted history", restored.Speeds)
	}
	for i, s := range restored.Speeds {
		if s.Scheduled != (i >= 2) {
			t.Fatal("scheduled marker lost after restore", i, s)
		}
	}
}
