//go:build wrtflow_preview

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The preview binary is built from tests only. It observes deterministic
// synthetic counters through the production service, never netifd or nft.
func TestBrowserFixture(t *testing.T) { runPreview(t, false) }

// Only the transport harness requests a stable snapshot across RPC clients.
func TestTransportSnapshot(t *testing.T) { runPreview(t, true) }

func runPreview(t *testing.T, frozen bool) {
	dir := os.Getenv("WRTFLOW_PREVIEW_DIR")
	if dir == "" {
		t.Skip("run through tools/preview-live.mjs")
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm() != 0700 || !strings.HasPrefix(filepath.Base(dir), "wf-preview-") {
		t.Fatal("not a private fixture")
	}
	size, err := strconv.Atoi(os.Getenv("WRTFLOW_PREVIEW_COUNT"))
	if err != nil || size < 0 || size > 500 {
		t.Fatal("bad fixture size")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	app, now, tick := previewSampler(t, ctx, dir, size, time.Now, frozen)
	closeClients, err := app.api.listen(filepath.Join(dir, "read.sock"), filepath.Join(dir, "write.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer closeClients()
	done := make(chan struct{})
	// Disk commands use the real worker. Background checkpointing is
	// intentionally disabled for ephemeral, synthetic data.
	go func() {
		defer close(done)
		check := time.NewTicker(250 * time.Millisecond)
		defer check.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-check.C:
				if app.disk.rescan.Load() {
					app.disk.refresh(app.disk.options.Load(), app.r.now().Unix())
				}
			case job := <-app.disk.jobs:
				app.disk.perform(job)
			}
		}
	}()
	fmt.Println("WRTFLOW_PREVIEW_EPOCH", now)
	fmt.Println("WRTFLOW_PREVIEW_READY")
	go func() { var b [1]byte; _, _ = os.Stdin.Read(b[:]); cancel() }()
	timer := time.NewTicker(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			<-done
			return
		case <-timer.C:
			tick()
		}
	}
}

// Freezing the query endpoint alone cannot prevent a new sample from
// compacting the last bucket and changing its historical byte allocation.
func previewSampler(t *testing.T, ctx context.Context, dir string, size int, clock func() time.Time, frozen bool) (*service, int64, func()) {
	t.Helper()
	if frozen {
		anchor := clock()
		clock = func() time.Time { return anchor }
	}
	app, frame, now := seedBrowserFixture(t, ctx, dir, size, clock)
	return app, now, func() {
		if !frozen && size > 0 {
			app.server.publish(app.r, frame(now, 5), 5, true)
			now += 5
		}
	}
}

func seedBrowserFixture(t *testing.T, ctx context.Context, dir string, size int, clock func() time.Time) (*service, func(int64, int64) Observation, int64) {
	t.Helper()
	c := serviceOptions{days: 3650, limit: 16, history: filepath.Join(dir, "wrtflow"), config: filepath.Join(dir, "config"), router: "WRTFlow Lab"}
	app, err := newService(ctx, c, clock)
	if err != nil {
		t.Fatal(err)
	}
	app.startHistory()
	config := func(module, value string) {
		req := fmt.Sprintf(`{"version":1,"method":"config.set","args":{"module":%q,"config":%s}}`, module, value)
		if out := string(app.api.response(ctx, []byte(req), true)); !strings.Contains(out, `"data"`) {
			t.Fatal(module, out)
		}
	}
	config("system", `{"profile":"standard","upMbps":100,"downMbps":1000}`)
	config("traffic", `{"revision":1,"wans":["uplink"],"lans":["home"],"lanTotal":true,"services":[{"name":"媒体服务","proto":"tcp","ip":"192.0.2.2","port":8080,"external":8443}]}`)
	config("alerts", `{"rules":[{"id":"link","name":"外网离线","target":"wan","level":"critical","count":1,"enabled":true,"conditions":[{"metric":"quality.wanDown","threshold":1}]}]}`)
	labels := []string{"家庭存储", "书房电脑", "客厅电视", "游戏主机", "平板电脑", "影音服务器", "智能音箱", "楼上接入点", "工作手机", "打印机"}
	frame := func(start, width int64) Observation {
		f := Observation{Frame: Frame{Start: start, End: start + width, Clients: true}, LAN: "br-home", WAN: "ppp-demo", Entities: map[string]Entity{}}
		f.Telemetry = Telemetry{Rules: true, IPv6: true, LANs: []string{f.LAN}, WANs: []WANState{{Name: "uplink", Known: true, Up: true, Device: f.WAN, Index: "7", Protocol: "pppoe", IPv4: "192.0.2.200", IPv6: "2001:db8::1"}}}
		add := func(k, role, name string, v Bytes) {
			f.Entities[k] = Entity{Key: k, Role: role, Name: name, Seen: f.End, Present: true}
			f.Values = append(f.Values, Value{k, v})
		}
		var sum Bytes
		for i := 0; i < size; i++ {
			mac := fmt.Sprintf("02:20:26:00:%02x:%02x", i/256, i%256)
			k := "d:" + mac
			name := fmt.Sprintf("家庭终端 %03d", i+1)
			if i < len(labels) {
				name = labels[i]
			} else if i == 10 {
				name = "书房的超长设备名称－" + strings.Repeat("LongDevice", 6)
			}
			v := Bytes{uint64(width * (9000000 + int64(i+1)*12503 + start*301%5000000) / (int64(i+1) * int64(i+1))), uint64(width * (900000 + int64(i+1)*907 + start*59%700000) / (int64(i+1) * int64(i+1)))}
			if (start/30+int64(i))%7 == 2 {
				v.Down /= 9
			}
			if start/5%43 == 0 {
				v.Up *= 3
			}
			f.Entities[k] = Entity{Key: k, Name: name, Role: "device", IP: fmt.Sprintf("192.0.%d.%d", 2+i/240, 2+i%240), MAC: mac, IPv6: fmt.Sprintf("2001:db8::%x", i+1), Seen: f.End, Present: true}
			f.Values = append(f.Values, Value{k, v})
			sum.add(v)
		}
		v6 := Bytes{sum.Down / 6, sum.Up / 7}
		add("ipv6", "family", "IPv6", v6)
		add("ipv4", "family", "IPv4", Bytes{sum.Down - v6.Down, sum.Up - v6.Up})
		add("lan", "lan", "局域网", Bytes{sum.Up / 3, sum.Down / 4})
		add("i:br-home", "lan", "br-home", Bytes{sum.Up, sum.Down})
		add("s:tcp:8443:8080:192.0.2.2", "service", "媒体服务", Bytes{sum.Down / 25, sum.Up / 8})
		add("hairpin:tcp:8443:8080:192.0.2.2", "service", "媒体服务", Bytes{sum.Up / 12, sum.Down / 13})
		router := Bytes{uint64(560 * width), uint64(117 * width)}
		add("router", "router", "路由器", router)
		sum.add(router)
		sum.Down += uint64(width * 2000)
		add("i:ppp-demo", "wan", "ppp-demo", sum)
		f.Values = append(f.Values, Value{"wan", sum})
		return f
	}
	now := clock().Unix()
	if size > 0 {
		h := app.server.h
		for at := now - 35*day; at < now-hour; at += 3 * hour {
			v := frame(at, min(3*hour, now-hour-at))
			for k, e := range v.Entities {
				h.entities[k] = mergeEvidence(h.entities[k], e)
			}
			slices.SortFunc(v.Values, func(a, b Value) int { return strings.Compare(a.Key, b.Key) })
			h.insert(len(h.tiers)-4, v.Frame, sampleRates(v.Frame, float64(v.End-v.Start)))
			h.trim(now)
		}
		for at := now - hour; at < now; at += 5 {
			if at == now-270 || at == now-265 {
				continue
			}
			v := frame(at, 5)
			if at < now-600 {
				h.record(v)
				continue
			}
			if at >= now-210 && at < now-185 {
				v.Telemetry.WANs[0].Up = false
				v.Values = slices.DeleteFunc(v.Values, func(x Value) bool { return x.Key == "wan" || strings.HasPrefix(x.Key, "i:ppp") })
			}
			app.server.publish(app.r, v, 5, true)
		}
		for i, group := range []string{"影音", "办公", "影音", "娱乐"} {
			if i >= size {
				break
			}
			req := fmt.Sprintf(`{"version":1,"method":"devices.update","args":{"keys":["d:02:20:26:00:00:%02x"],"profile":{"group":%q,"pinned":%t}}}`, i, group, i == 0)
			if out := string(app.api.response(ctx, []byte(req), true)); !strings.Contains(out, `"data"`) {
				t.Fatal(out)
			}
		}
	}
	return app, frame, now
}

// The host validator reads the real API responses without opening sockets.
func TestTransportFixed(t *testing.T) {
	if os.Getenv("WRTFLOW_TRANSPORT_FIXED") != "1" {
		t.Skip("run tests/router-transport-fixed.py")
	}
	for _, size := range []int{10, 80, 200, 500} {
		for _, mode := range []string{"frozen", "live"} {
			t.Run(strconv.Itoa(size)+"/"+mode, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				const epoch = 1788481234
				wall := int64(epoch)
				app, now, tick := previewSampler(t, ctx, t.TempDir(), size, func() time.Time { return time.Unix(wall, 0) }, mode == "frozen")
				h := app.server.h
				crosses := false
				h.visit(now-hour, now, func(f Frame) {
					if f.Start < now-hour && f.End > now-hour {
						crosses = true
					}
				})
				if size >= 200 && !crosses {
					t.Fatal("hour must start inside a compacted frame")
				}
				for i := 0; i < size; i++ {
					key := fmt.Sprintf("d:02:20:26:00:%02x:%02x", i/256, i%256)
					if first := h.entities[key].discovery(); first != epoch-35*day+3*hour {
						t.Fatalf("%s first=%d", key, first)
					}
				}
				for _, phase := range []string{"before", "after"} {
					if phase == "after" {
						wall += 5
						tick()
					}
					want := wall
					if mode == "frozen" {
						want = epoch
					}
					if app.r.now().Unix() != want || app.r.Latest().End != want {
						t.Fatalf("clock=%d latest=%d want=%d", app.r.now().Unix(), app.r.Latest().End, want)
					}
					for index, method := range []string{"history.dashboard", "devices.list", "analytics.report", "analytics.report"} {
						args := map[string]any{"from": now - hour, "to": now}
						switch method {
						case "history.dashboard":
							args["target"] = "wan"
						case "devices.list":
							args = map[string]any{}
						case "analytics.report":
							args["zone"] = "UTC"
							keys := []string{}
							if index == 3 {
								for i := 0; i < 6; i++ {
									keys = append(keys, fmt.Sprintf("d:02:20:26:00:00:%02x", i))
								}
							}
							args["keys"] = keys
						}
						req, err := json.Marshal(map[string]any{"version": 1, "method": method, "args": args})
						if err != nil {
							t.Fatal(err)
						}
						fmt.Printf("FIXED %s %s %d %d %s %s\n", mode, phase, size, epoch, req, app.api.response(ctx, req, false))
					}
				}
			})
		}
	}
}
