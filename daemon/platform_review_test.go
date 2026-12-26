package main

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestConcurrentBurstBeforeConsumption(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	r := isolatedRuntime()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan uint64, 1800)
	r.modules["test"] = Module{Event: func(_ *Runtime, e Event) { got <- e.ID }}
	wg := r.run(ctx)
	runtime.Gosched()
	for i := 0; i < 130; i++ {
		r.Emit("wan.up", "k", "m", "info")
	}
	timer := time.After(time.Second)
	for i := 1; i <= 130; i++ {
		select {
		case id := <-got:
			if id != uint64(i) {
				t.Fatal(i, id)
			}
		case <-timer:
			t.Fatal("event dispatcher stopped at", i)
		}
	}
	cancel()
	wg.Wait()
}

func TestNestedMaskedProbeRouting(t *testing.T) {
	app, _ := isolatedService(t)
	set := func(s string) string {
		_, rev, err := app.api.config.record(context.Background(), "quality")
		if err != nil {
			t.Fatal(err)
		}
		return string(app.api.response(context.Background(), []byte(`{"version":1,"method":"config.set","args":{"module":"quality","revision":"`+rev+`","config":`+s+`}}`), true))
	}
	if v := set(`{"targets":[{"id":"probe","kind":"http","url":"http://probe.invalid/private?q=fixture"}]}`); !strings.Contains(v, "data") || strings.Contains(v, "fixture") {
		t.Fatal("private URL or invalid response")
	}
	v := set(`{"targets":[{"id":"probe","kind":"http","url":"********","proxy":{"url":"http://proxy.invalid:8888"}}]}`)
	if !strings.Contains(v, "missing_secret") {
		t.Fatal("proxy changed without resupplying the target")
	}
	var c qualityConfig
	if json.Unmarshal(app.api.config.values["quality"], &c) != nil || len(c.Targets) != 1 || c.Targets[0].Proxy.URL != "" {
		t.Fatal("failed request applied")
	}
	invalid := app.api.response(context.Background(), []byte(`{"version":1,"method":"config.set","args":{"module":"system","config":{"saveMinutes":15,"\u017FaveMinutes":5}}}`), true)
	if !strings.Contains(string(invalid), "invalid_arguments") {
		t.Fatal("Unicode duplicate accepted")
	}
}

func TestMissingLatestClientSample(t *testing.T) {
	app, _ := isolatedService(t)
	app.server.publish(app.r, serviceFrame(t0+1190), 5, true)
	gap := serviceFrame(t0 + 1195)
	gap.Clients = false
	gap.Values = gap.Values[1:]
	app.server.publish(app.r, gap, 5, true)
	for _, target := range []string{"d:02:00:00:00:00:01", "devices", "wan"} {
		q, e := app.r.dashboard(context.Background(), Query{-10, 0, target})
		want := 0.0
		if target == "wan" {
			want = 5
		}
		if e != nil || q.CurrentSeconds != want {
			t.Errorf("target=%s got %g, want %g", target, q.CurrentSeconds, want)
		}
	}
}
