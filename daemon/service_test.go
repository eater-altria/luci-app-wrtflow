package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func isolatedService(t *testing.T) (*service, serviceOptions) {
	t.Helper()
	tmp, err := os.MkdirTemp("/tmp", "wrtflow-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	c := serviceOptions{days: 3650, limit: 16, history: filepath.Join(tmp, "wrtflow"), config: filepath.Join(tmp, "settings"), router: "test"}
	app, err := newService(context.Background(), c, func() time.Time { return time.Unix(t0+1200, 0) })
	if err != nil {
		t.Fatal(err)
	}
	app.startHistory()
	if st := app.disk.info(); st.LastResult != "ok" {
		t.Fatal(st)
	}
	return app, c
}
func serviceFrame(at int64) Observation {
	const key = "d:02:00:00:00:00:01"
	return Observation{Frame: Frame{at, at + 5, true, []Value{{key, Bytes{500, 100}}, {"wan", Bytes{550, 120}}}},
		Entities:  map[string]Entity{key: {Key: key, Name: "Desk", IP: "192.0.2.7", Seen: at + 5, Present: true, Role: "device"}},
		Telemetry: Telemetry{WANs: []WANState{{Name: "uplink", Known: true, Up: true, Device: "uplink0"}}, Rules: true}}
}

func TestFullServiceSocketAndRestart(t *testing.T) {
	app, c := isolatedService(t)
	collector := &Sampler{}
	collector.bindTraffic(app.r)
	if collector.settings == nil || collector.runtime != app.r {
		t.Fatal("collector not bound")
	}
	for _, key := range []string{"system", "storage", "alerts", "traffic", "quality", "integrations", "devices", "analytics"} {
		if _, ok := app.r.modules[key]; !ok {
			t.Errorf("missing %s", key)
		}
		if app.r.modules[key].Validate != nil && app.api.config.values[key] == nil {
			t.Errorf("bad defaults %s", key)
		}
	}
	app.server.publish(app.r, serviceFrame(t0+1195), 4.875, true)
	if !app.r.Latest().Rules || app.r.Signals()["system.collectorFailed"] != 0 {
		t.Fatal("telemetry was not published")
	}
	base := filepath.Dir(c.history)
	data, manage := filepath.Join(base, "data"), filepath.Join(base, "manage")
	closeSockets, err := app.api.listen(data, manage)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSockets()
	exchange := func(path, req, expected string) {
		t.Helper()
		v, err := rpcExchange(path, []byte(req))
		if err != nil || !strings.Contains(string(v), expected) {
			t.Fatalf("%s %v %s", req, err, v)
		}
	}
	exchange(data, `{"from":-60,"to":0,"target":"wan"}`, `"currentSeconds":4.875`)
	exchange(data, `{"version":1,"method":"system.summary","args":{"zone":"Asia/Shanghai"}}`, `"down":550`)
	exchange(data, `{"version":1,"method":"devices.list"}`, "Desk")
	edit := `{"version":1,"method":"devices.update","args":{"keys":["d:02:00:00:00:00:01"],"profile":{"name":"Lab"}}}`
	exchange(data, edit, `"error"`)
	exchange(manage, edit, `"data"`)
	exchange(manage, `{"version":1,"method":"config.set","args":{"module":"system","config":{"interval":9,"profile":"lite"}}}`, `"profile":"lite"`)
	exchange(manage, `{"version":1,"method":"config.set","args":{"module":"storage","config":{"days":183,"limitMiB":22}}}`, `"days":183`)
	if app.api.readerLimit() != 2 {
		t.Fatal("reader limit")
	}
	app.disk.perform(diskJob{op: "save", config: app.disk.options.Load()})
	if st := app.disk.info(); st.LastResult != "ok" || st.LastSave != t0+1200 || st.Written == 0 {
		t.Fatal(st)
	}
	reloaded, err := newService(context.Background(), c, app.r.now)
	if err != nil {
		t.Fatal(err)
	}
	reloaded.startHistory()
	if reloaded.server.snapshot().last() != t0+1200 || reloaded.sys.options.Load().Interval != 9 || reloaded.disk.options.Load().Days != 183 {
		t.Fatal("restart lost state")
	}
	if got := reloaded.r.Devices(); len(got) != 1 || got[0].Name != "Lab" {
		t.Fatalf("lost profile %+v", got)
	}
	if len(reloaded.r.Events()) < 2 {
		t.Fatal("lost events")
	}
}

func TestServiceBackupRestoreGuardrails(t *testing.T) {
	app, c := isolatedService(t)
	d := app.disk
	app.server.publish(app.r, serviceFrame(t0), 5, true)
	call := func(op, args string, want bool) {
		t.Helper()
		_, err := app.api.call(context.Background(), apiRequest{1, "storage." + op, json.RawMessage(args)}, true)
		if (err == nil) != want {
			t.Fatalf("%s %s %v", op, args, err)
		}
		if want {
			if d.queue("backup", "", t0) {
				t.Fatal("accepted concurrent task")
			}
			d.perform(<-d.jobs)
			if st := d.info(); st.LastResult != "ok" {
				t.Fatalf("%s %+v", op, st)
			}
		}
	}
	call("restore", `{"name":"../wrtflow-1-1.wfb","confirm":"restore"}`, false)
	call("maintain", `{}`, false)
	call("backup", `{}`, true)
	saved := d.info().Backups
	if len(saved) != 1 || saved[0].Bytes == 0 {
		t.Fatal(saved)
	}
	app.server.publish(app.r, serviceFrame(t0+5), 5, true)
	call("restore", fmt.Sprintf(`{"name":%q,"ref":%q,"confirm":"delete"}`, saved[0].Name, saved[0].Ref), false)
	call("restore", fmt.Sprintf(`{"name":%q,"ref":%q,"confirm":"restore"}`, saved[0].Name, saved[0].Ref), true)
	if app.r.History().last() != t0+5 || len(d.info().Backups) != 2 {
		t.Fatal("restore or automatic rollback failed")
	}
	call("delete", fmt.Sprintf(`{"name":%q,"ref":%q,"confirm":"delete"}`, saved[0].Name, saved[0].Ref), true)
	if len(d.info().Backups) != 1 {
		t.Fatal("backup delete")
	}
	cfg := *d.options.Load()
	cfg.BackupHours = 12
	cfg.BackupCount = 2
	d.module().Apply(app.r, cfg)
	for n := 0; n < 4; n++ {
		d.perform(diskJob{op: "scheduled", config: d.options.Load()})
	}
	if st := d.info(); st.LastResult != "ok" || len(st.Backups) != 3 || st.NextBackup != app.r.now().Unix()+12*hour {
		t.Fatal(st)
	}
	call("maintain", `{"confirm":"maintain"}`, true)
	link := filepath.Join(c.history, "wrtflow-111-234.wfb")
	if err := os.Symlink(c.config, link); err != nil {
		t.Fatal(err)
	}
	if d.remove(d.options.Load(), "manual/"+filepath.Base(link)) == nil {
		t.Fatal("removed a link")
	}
	for _, v := range []string{`{"days":0}`, `{"limitMiB":4097}`, `{"backupHours":-1}`, `{"backupCount":44}`, `{"backupDir":"/etc"}`, `{"backupDir":"/mnt/a/wrtflow","backupMount":"/mnt/b"}`} {
		if _, err := d.validate([]byte(v)); err == nil {
			t.Error(v)
		}
	}
}

func TestSnapshotRestoreLiveTail(t *testing.T) {
	app, _ := isolatedService(t)
	app.server.publish(app.r, serviceFrame(t0), 5, true)
	frozen := app.server.snapshot()
	app.server.publish(app.r, serviceFrame(t0+5), 5, true)
	if frozen.last() != t0+5 {
		t.Fatal("published snapshot changed")
	}
	app.server.install(newHistory(90), t0+5, t0+10)
	h := app.r.History()
	if h.first() != t0+5 || h.last() != t0+10 {
		t.Fatal("live tail dropped")
	}
	app.server.install(h.snapshot(), 0, t0+10)
	if app.r.History().readings != 2 {
		t.Fatal("overlap replayed twice")
	}
}

func TestConcurrentServiceQueriesAndSave(t *testing.T) {
	app, _ := isolatedService(t)
	var wg sync.WaitGroup
	ctx, cancel := context.WithCancel(context.Background())
	tasks := app.r.run(ctx)
	done := make(chan struct{})
	go app.disk.run(ctx, done)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := 0; k < 100; k++ {
				_, err := app.api.call(ctx, apiRequest{1, "history.query", []byte(`{"from":-600,"to":0,"target":"wan"}`)}, false)
				if err != nil {
					t.Error(err)
				}
				app.disk.info()
			}
		}()
	}
	for i := int64(0); i < 100; i++ {
		app.server.publish(app.r, serviceFrame(t0+i*5), 4.91, true)
		if i%10 == 0 {
			app.disk.queue("save", "", t0)
		}
	}
	wg.Wait()
	cancel()
	tasks.Wait()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("worker leak")
	}
	if st := app.disk.info(); st.LastSave != t0+500 || st.LastResult != "ok" {
		t.Fatal(st)
	}
}

func TestEventDeliveryBurst(t *testing.T) {
	r := isolatedRuntime()
	received := make(chan uint64, 650)
	r.modules["test"] = Module{Event: func(r *Runtime, e Event) { received <- e.ID }}
	for i := 0; i < 600; i++ {
		r.Emit("device.new", fmt.Sprint(i), "discovery", "info")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	wg := r.run(ctx)
	for i := 1; i <= 600; i++ {
		select {
		case id := <-received:
			if id != uint64(i) {
				t.Fatal("out of order", i, id)
			}
		case <-ctx.Done():
			t.Fatalf("lost burst at %d", i)
		}
	}
	cancel()
	wg.Wait()
	if len(r.Events()) != 256 {
		t.Fatal("history bound lost")
	}
	for i := 0; i < 5000; i++ {
		r.Emit("device.new", fmt.Sprint(i), "discovery", "info")
	}
	if r.Signals()["runtime.eventDrops"] <= 0 {
		t.Fatal("excess notices dropped silently")
	}
}

func TestRejectManagementDuringClockChange(t *testing.T) {
	app, _ := isolatedService(t)
	app.sys.clock.Store(false)
	if _, err := app.disk.write(context.Background(), app.r, "backup", []byte("{}")); err == nil || errors.Is(err, errMethod) {
		t.Fatal(err)
	}
}

func TestDashboardLogicalIdentityAndMissingCounters(t *testing.T) {
	app, _ := isolatedService(t)
	app.server.publish(app.r, serviceFrame(t0), 5, true)
	wan := app.server.snapshot()
	a, b, c := "d:02:00:00:00:00:02", "d:02:00:00:00:00:01", "d:02:00:00:00:00:03"
	app.r.SetDevices([]DeviceInfo{{Key: a, Name: "Machine", State: "online", Members: []string{a, b}, First: t0}, {Key: c, Name: "New", State: "unknown", Members: []string{c}, First: t0 + 500}})
	fetch := func(target string) Result {
		args, _ := json.Marshal(Query{t0, t0 + 15, target})
		out, err := app.api.call(context.Background(), apiRequest{1, "history.dashboard", args}, false)
		if err != nil {
			t.Fatal(err)
		}
		return out.(Result)
	}
	for _, target := range []string{a, b, "devices"} {
		q := fetch(target)
		if q.Target != target || q.Total.Down != 500 || q.Total.Up != 100 || q.Series[0][2] != 500 || q.Covered != 5 {
			t.Error(target, q)
		}
	}
	q := fetch("wan")
	if q.Total.Down != 550 || len(q.Rows) == 0 || q.Rows[0].Key != a || q.Rows[0].Down != 500 {
		t.Error(q)
	}
	if idle := fetch(c); idle.Covered != 0 {
		t.Errorf("unknown pre-discovery interval counted %+v", idle)
	}
	if _, ok := wan.entities[a]; ok {
		t.Error("rewrote archive")
	}
	if raw, err := wan.query(Query{t0, t0 + 15, b}, Status{}, t0+25); err != nil || raw.Total.Down != 500 {
		t.Error(raw, err)
	}
}

func TestGatewayRejectsDuplicateSettings(t *testing.T) {
	app, _ := isolatedService(t)
	for _, input := range []string{
		`{"version":1,"method":"config.set","args":{"module":"integrations","config":{"webhook":{"enabled":false,"enabled":true,"url":"https://example.invalid"}}}}`,
		`{"version":1,"method":"config.set","args":{"module":"system","config":{"interval":3,"inter\u0076al":4}}}`,
		`{"version":1,"method":"config.set","args":{"module":"system","config":{"profile":"advanced"},"config":{}}}`,
	} {
		output := app.api.response(context.Background(), []byte(input), true)
		if !strings.Contains(string(output), "invalid_arguments") {
			t.Errorf("duplicate accepted %s", output)
		}
	}
}
