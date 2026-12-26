package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func setupExternalBackup(t *testing.T) (*service, storageConfig) {
	a, c := isolatedService(t)
	a.server.publish(a.r, serviceFrame(t0), 5, true)
	d := a.disk
	cfg := *d.options.Load()
	cfg.BackupDir = filepath.Join(filepath.Dir(c.history), "drive", "wrtflow")
	cfg.BackupHours = 24
	saveBackupPolicy(t, a, cfg)
	return a, cfg
}
func runBackupJob(d *diskWorker, op string) diskStatus {
	d.perform(diskJob{op: op, config: d.options.Load()})
	return d.info()
}
func TestExternalBackupSwap(t *testing.T) {
	for _, op := range []string{"backup", "scheduled"} {
		t.Run(op, func(t *testing.T) {
			a, c := setupExternalBackup(t)
			d := a.disk
			if st := runBackupJob(d, op); st.LastResult != "ok" {
				t.Fatal(st)
			}
			alt, dir := "scheduled", c.BackupDir
			if op == "scheduled" {
				alt = "backup"
				dir = filepath.Join(dir, "scheduled", "wrtflow")
			}
			if st := runBackupJob(d, alt); st.LastResult != "ok" {
				t.Fatal(st)
			}
			checkedF01(t, os.Rename(dir, dir+".off"))
			checkedF01(t, os.Mkdir(dir, 0700))
			if e := d.checkSource(dir); e == nil {
				t.Fatal("guard missed replacement")
			}
			st := runBackupJob(d, op)
			fs, e := filepath.Glob(filepath.Join(dir, "*.wfb"))
			checkedF01(t, e)
			t.Log(op, st.LastResult, st.BackupProblem, len(fs))
			if len(fs) > 0 {
				t.Error("wrote backup to rejected directory")
			}
		})
	}
}
func TestExternalBackupPending(t *testing.T) {
	a, c := setupExternalBackup(t)
	d := a.disk
	if st := runBackupJob(d, "scheduled"); st.LastResult != "ok" {
		t.Fatal(st)
	}
	checkedF01(t, os.Rename(c.BackupDir, c.BackupDir+".off"))
	if !d.queue("scheduled", "", t0+1200) {
		t.Fatal("busy")
	}
	c.LimitMiB++
	saveBackupPolicy(t, a, c)
	d.perform(<-d.jobs)
	st := d.info()
	t.Log(st.LastResult, st.BackupProblem, st.LastBackupFailure, st.NextBackup-(t0+1200), a.r.Signals()["backup.failed"])
	if st.LastResult != "failed" || st.BackupProblem != "scheduled" || st.LastBackupFailure == 0 {
		t.Error("same destination failed job not recorded")
	}
}
func TestExternalBackupGone(t *testing.T) {
	a, c := setupExternalBackup(t)
	d := a.disk
	if st := runBackupJob(d, "backup"); st.LastResult != "ok" {
		t.Fatal(st)
	}
	checkedF01(t, os.Rename(c.BackupDir, c.BackupDir+".off"))
	st := runBackupJob(d, "save")
	t.Log(st.LastResult, st.BackupProblem, st.Problem, len(st.Backups))
	if st.BackupProblem == "" {
		t.Error("known directory disappeared without warning")
	}
}
func TestExternalBackupTiming(t *testing.T) {
	for offset := int64(1); offset <= 4; offset++ {
		t.Run(fmt.Sprint(offset), func(t *testing.T) {
			a, _ := isolatedService(t)
			h := newHistory(90)
			raw03(h, t0, 111)
			a.server.publish(a.r, serviceFrame(t0+offset), 6.25, true)
			now := t0 + offset + 5
			a.server.install(h, 0, now)
			q := mustQuery(t, a.r.History(), Query{t0, now, "wan"}, now)
			down, _, at, _ := h.peak(t0+5, now, "wan")
			t.Log(q.Total, q.Covered, q.Recent, q.CurrentSeconds, down, at)
			if q.Total.Down != 111+uint64(offset)*110 || q.Covered != offset+5 || q.Recent.Down != uint64(offset)*110 || math.Abs(q.CurrentSeconds-1.25*float64(offset)) > 1e-8 || at != 0 {
				t.Error("timing")
			}
			s := tmpStore(t)
			checkedF01(t, s.save(h.checkpoint(), now, false))
			c := coldF(t, s, now)
			r := mustQuery(t, c, Query{t0, now, "wan"}, now)
			if q.Total != r.Total || q.Covered != r.Covered || r.CurrentSeconds != float64(offset) {
				t.Error("restart", r.Total, r.Covered, r.CurrentSeconds)
			}
		})
	}
}
func saveBackupPolicy(t *testing.T, a *service, c storageConfig) {
	v, e := json.Marshal(map[string]any{"module": "storage", "config": c})
	checkedF01(t, e)
	_, e = a.api.call(context.Background(), apiRequest{1, "config.set", v}, true)
	checkedF01(t, e)
}
func TestExternalBackupReadIdentity(t *testing.T) {
	for _, op := range []string{"delete", "restore"} {
		t.Run(op, func(t *testing.T) {
			a, c := setupExternalBackup(t)
			d := a.disk
			if st := runBackupJob(d, "backup"); st.LastResult != "ok" {
				t.Fatal(st)
			}
			f := d.info().Backups[0]
			base := filepath.Base(f.Name)
			_, e := d.write(context.Background(), a.r, op, []byte(fmt.Sprintf(`{"name":%q,"ref":%q,"confirm":%q}`, f.Name, f.Ref, op)))
			checkedF01(t, e)
			checkedF01(t, os.Rename(c.BackupDir, c.BackupDir+".off"))
			checkedF01(t, os.Mkdir(c.BackupDir, 0700))
			path := filepath.Join(c.BackupDir, base)
			checkedF01(t, os.Rename(filepath.Join(c.BackupDir+".off", base), path))
			d.perform(<-d.jobs)
			st := d.info()
			_, e = os.Stat(path)
			if st.LastResult != "failed" || e != nil || len(st.Backups) != 0 || st.BackupProblem != "inventory" {
				t.Error(st, e)
			}
		})
	}
}
