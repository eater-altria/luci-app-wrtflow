package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestA03RestoreQueue(t *testing.T) {
	a, _ := isolatedService(t)
	d := a.disk
	now := t0 + 5
	a.r.now = func() time.Time { return time.Unix(now, 0) }
	a.server.publish(a.r, serviceFrame(t0), 5, true)
	d.perform(diskJob{op: "backup", config: d.options.Load()})
	name := d.info().Backups[0].Name
	now += 5
	a.server.publish(a.r, serviceFrame(t0+5), 5, true)
	_, err := d.write(context.Background(), a.r, "restore", []byte(fmt.Sprintf(`{"name":%q,"confirm":"restore","ref":%q}`, name, d.info().Backups[0].Ref)))
	if err != nil {
		t.Fatal(err)
	}
	now += 5
	a.server.publish(a.r, serviceFrame(t0+10), 5, true)
	d.perform(<-d.jobs)
	h := a.r.History()
	if h.last() != now {
		t.Errorf("restore=%s last=%d want %d latest=%d", d.info().LastResult, h.last()-t0, now-t0, a.r.Latest().End-t0)
	}
}
func TestA03StateShutdown(t *testing.T) {
	for _, mode := range []string{"unmounted", "clock"} {
		t.Run(mode, func(t *testing.T) {
			a, c := isolatedService(t)
			d := a.disk
			a.r.Emit("device.new", "key", "sample", "info")
			if mode == "clock" {
				a.sys.clock.Store(false)
			} else {
				if err := os.Rename(c.history, c.history+".off"); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			done := make(chan struct{})
			d.run(ctx, done)
			if _, e := os.Stat(filepath.Join(c.config, "state", "events.state.gz")); e != nil {
				t.Error("no state", d.info().LastResult, e)
			}
		})
	}
}
func TestA03BackupRetry(t *testing.T) {
	a, _ := isolatedService(t)
	d := a.disk
	c := *d.options.Load()
	c.BackupHours = 2
	d.module().Apply(a.r, c)
	now := t0 + 100
	a.r.now = func() time.Time { return time.Unix(now, 0) }
	d.perform(diskJob{op: "scheduled", config: d.options.Load()})
	if d.info().LastResult != "ok" {
		t.Fatal(d.info())
	}
	now += 2 * hour
	d.store.syncDir = func(string) error { return os.ErrInvalid }
	a.server.publish(a.r, serviceFrame(now-5), 5, true)
	d.perform(diskJob{op: "scheduled", config: d.options.Load()})
	if d.info().NextBackup != now+hour {
		t.Fatal(d.info())
	}
	d.store.syncDir = nil
	now += 60
	d.perform(diskJob{op: "save", config: d.options.Load()})
	if d.info().NextBackup <= now {
		t.Error("retry in", d.info().NextBackup-now)
	}
}
func TestA03QueuedPolicy(t *testing.T) {
	a, _ := isolatedService(t)
	d := a.disk
	old := d.options.Load()
	c := *old
	c.Days = 2
	c.LimitMiB = 32
	d.module().Apply(a.r, c)
	a.server.budgets("standard", c.Days)
	d.loaded = false
	d.perform(diskJob{op: "save", config: old})
	if a.r.History().retention != 2*day || d.info().Limit != 32*MiB {
		t.Error("status days", a.r.Status().Days, "actual days", a.r.History().retention/day, "limit MiB", d.info().Limit/MiB)
	}
}
func TestA03InstallFull(t *testing.T) {
	a, _ := isolatedService(t)
	a.server.publish(a.r, serviceFrame(t0), 5, true)
	h := newHistory(90)
	for i := 0; i < maxEntities; i++ {
		k := fmt.Sprintf("i:%d", i)
		h.entities[k] = Entity{Key: k, Seen: t0}
	}
	a.server.install(h, t0, t0+5)
	if a.r.History().last() != t0+5 {
		t.Error("lost WAN", a.r.History().last())
	}
}
func TestA03JournalTail(t *testing.T) {
	a, c := isolatedService(t)
	d := a.disk
	a.server.publish(a.r, serviceFrame(t0), 5, true)
	d.perform(diskJob{op: "backup", config: d.options.Load()})
	name := d.info().Backups[0].Name
	a.server.publish(a.r, serviceFrame(t0+5), 5, true)
	d.perform(diskJob{op: "save", config: d.options.Load()})
	if e := os.Rename(filepath.Join(c.history, filepath.Base(name)), filepath.Join(c.history, journal)); e != nil {
		t.Fatal(e)
	}
	d.loaded = false
	d.perform(diskJob{op: "reload", config: d.options.Load()})
	if a.r.History().last() != t0+5 {
		t.Errorf("restored disk last=%d live last=%d", d.store.saved-t0, a.r.History().last()-t0)
	}
}
func TestA03Interval(t *testing.T) {
	if _, e := validateSystem([]byte(`{"interval":15}`)); e != nil {
		t.Fatal(e)
	}
	c := clockGuard{}
	_, ok, _, _ := c.elapsed(15, 15.001, 15)
	_, counted := nftDelta(10, 20, 15*time.Second+time.Millisecond)
	if ok != counted {
		t.Errorf("valid=%v nft=%v", ok, counted)
	}
}
func TestA03EventRestart(t *testing.T) {
	a, c := isolatedService(t)
	a.disk.perform(diskJob{op: "save", config: a.disk.options.Load()})
	a.r.Emit("device.new", "k", "hello", "info")
	after := a.r.seq
	b, e := newService(context.Background(), c, a.r.now)
	if e != nil {
		t.Fatal(e)
	}
	b.startHistory()
	got, e := b.api.events(context.Background(), []byte(fmt.Sprintf(`{"after":%d}`, after)))
	if e != nil {
		t.Fatal(e)
	}
	m := got.(map[string]any)
	if !m["reset"].(bool) && len(m["events"].([]Event)) == 0 {
		t.Errorf("cursor %d missed restart %v", after, m)
	}
}
func TestA03ShutdownLastOp(t *testing.T) {
	a, _ := isolatedService(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a.disk.run(ctx, make(chan struct{}))
	s := a.disk.info()
	if s.LastOp != "save" {
		t.Errorf("lastOp=%q result=%q", s.LastOp, s.LastResult)
	}
}

// During a cold boot the old journal lives on a volume that has not yet
// arrived. New samples collected while waiting belong to this boot.
func TestDelayedJournalPreservesColdBootSamples(t *testing.T) {
	a, c := isolatedService(t)
	a.server.publish(a.r, serviceFrame(t0), 5, true)
	a.disk.perform(diskJob{op: "backup", config: a.disk.options.Load()})
	file := filepath.Join(c.history, filepath.Base(a.disk.info().Backups[0].Name))
	if err := os.Rename(file, filepath.Join(c.history, journal)); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(c.history, c.history+".off"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(c.history+".off", c.history); err != nil {
		t.Fatal(err)
	}
	now := t0 + 3*day
	b, err := newService(context.Background(), c, func() time.Time { return time.Unix(now, 0) })
	if err != nil {
		t.Fatal(err)
	}
	b.startHistory()
	if b.disk.loaded {
		t.Fatal("expected storage failure")
	}
	b.server.publish(b.r, serviceFrame(now-5), 5, true)
	if err := os.Remove(c.history); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(c.history+".off", c.history); err != nil {
		t.Fatal(err)
	}
	d := b.disk
	d.perform(diskJob{op: "reload", config: d.options.Load()})
	h := b.r.History()
	result := mustQuery(t, h, Query{t0, now, "wan"}, now)
	if h.last() != now || result.Total.Down != 1100 || result.Covered != 10 || d.info().LastResult != "ok" {
		t.Fatalf("last=%d, bytes=%d coverage=%d status=%s", h.last()-t0, result.Total.Down, result.Covered, d.info().LastResult)
	}
}
