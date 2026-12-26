package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func firstBackupRef(t *testing.T, d *diskWorker) string {
	t.Helper()
	if len(d.info().Backups) != 1 {
		t.Fatal(d.info())
	}
	v, _ := json.Marshal(d.info().Backups[0])
	var entry struct {
		Ref string `json:"ref"`
	}
	if err := json.Unmarshal(v, &entry); err != nil {
		t.Fatal(err)
	}
	return entry.Ref
}

func TestStorageDirectoryChangeInvalidatesConfirmations(t *testing.T) {
	a, c := isolatedService(t)
	d := a.disk
	root := filepath.Dir(c.history)
	x, y := filepath.Join(root, "a", "wrtflow"), filepath.Join(root, "b", "wrtflow")
	filename := "wrtflow-1735732800-123.wfb"
	for _, dir := range []string{x, y} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, filename), []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	set := func(dir string) {
		args := fmt.Sprintf(`{"module":"storage","config":{"backupDir":%q}}`, dir)
		if _, err := a.api.call(context.Background(), apiRequest{1, "config.set", json.RawMessage(args)}, true); err != nil {
			t.Fatal(err)
		}
	}
	set(x)
	old := d.options.Load()
	d.refresh(old, a.r.now().Unix())
	ref := firstBackupRef(t, d)
	set(y)
	if len(d.info().Backups) > 0 {
		t.Error("new directory exposes old inventory")
	}
	d.refresh(old, a.r.now().Unix())
	if len(d.info().Backups) > 0 {
		t.Error("stale refresh repopulated the list")
	}
	d.refresh(d.options.Load(), a.r.now().Unix())
	if ref == "" || ref == firstBackupRef(t, d) {
		t.Error("no scoped reference")
	}
	for _, op := range []string{"delete", "restore"} {
		for _, bad := range []string{"", ref} {
			args := fmt.Sprintf(`{"name":"manual/%s","confirm":%q,"ref":%q}`, filename, op, bad)
			if _, err := d.write(context.Background(), a.r, op, []byte(args)); err == nil {
				t.Fatalf("%s accepted stale confirmation", op)
			}
		}
	}
	// The same logical name can be replaced while a job is waiting.
	args := fmt.Sprintf(`{"name":"manual/%s","confirm":"delete","ref":%q}`, filename, firstBackupRef(t, d))
	v, err := d.write(context.Background(), a.r, "delete", []byte(args))
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(y, "incoming")
	if err = os.WriteFile(tmp, []byte("replaced"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(tmp, filepath.Join(y, filename)); err != nil {
		t.Fatal(err)
	}
	d.perform(<-d.jobs)
	st := d.info()
	if st.LastResult != "failed" {
		t.Fatal(v, st)
	}
	for _, dir := range []string{x, y} {
		if _, err := os.Stat(filepath.Join(dir, filename)); err != nil {
			t.Fatal("removed changed backup", err)
		}
	}
}

func TestStorageReceiptsSameSecondAndConcurrentReaders(t *testing.T) {
	a, _ := isolatedService(t)
	d := a.disk
	a.server.publish(a.r, serviceFrame(t0), 5, true)
	unique := make(map[string]bool)
	var history []diskStatus
	for i := 0; i < 10; i++ {
		v, err := d.write(context.Background(), a.r, "maintain", []byte(`{"confirm":"maintain"}`))
		if err != nil {
			t.Fatal(err)
		}
		receipt := v.(map[string]any)
		id := receipt["jobId"].(string)
		if receipt["accepted"] != true || id == "" || unique[id] {
			t.Fatalf("ambiguous ID %q", id)
		}
		unique[id] = true
		inflight := d.info()
		history = append(history, inflight)
		if !inflight.Busy || inflight.JobID != id || inflight.Jobs[0].Result != "running" {
			t.Fatal(inflight)
		}
		a.sys.clock.Store(i%2 == 0)
		d.perform(<-d.jobs)
		a.sys.clock.Store(true)
		got := d.info()
		want := "ok"
		if i%2 == 1 {
			want = "failed"
		}
		if len(got.Jobs) != min(i+1, 8) || got.Busy || got.Jobs[0].ID != id || got.Jobs[0].Result != want || got.Jobs[0].At != inflight.LastAt || got.LastResult != want {
			t.Fatal(got)
		}
		if i > 0 && got.Jobs[1].Result == want {
			t.Fatal("overwrote an earlier job")
		}
	}
	for _, snapshot := range history {
		if snapshot.Jobs[0].Result != "running" || snapshot.JobID != snapshot.Jobs[0].ID {
			t.Fatal("published status slice was mutated")
		}
	}
}
