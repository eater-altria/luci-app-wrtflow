package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func deviceGateway(t *testing.T) (*gateway, *deviceBook) {
	t.Helper()
	r, b, _ := deviceFixture()
	r.modules["devices"] = Module{Read: b.read, Write: b.write, Snapshot: b.snapshot, Restore: b.restore}
	return &gateway{r: r, state: &stateStore{dir: t.TempDir()}}, b
}

type deviceReply struct {
	Error string
	Data  struct {
		Devices []struct{ Key, Revision string }
		Device  struct{ Key, Revision string }
		Total   int
		Catalog string
	}
}

func deviceRequest(t *testing.T, g *gateway, op string, args any, want string) deviceReply {
	t.Helper()
	raw, _ := json.Marshal(args)
	req, _ := json.Marshal(apiRequest{1, "devices." + op, raw})
	body := g.response(context.Background(), req, op != "list" && op != "detail")
	if op == "list" && want == "" && len(body) > 100000 {
		t.Logf("page response %d bytes", len(body))
	}
	var v deviceReply
	if json.Unmarshal(body, &v) != nil || v.Error != want {
		t.Fatalf("%s error=%q want=%q size=%d", op, v.Error, want, len(body))
	}
	return v
}
func TestDeviceExpected(t *testing.T) {
	g, b := deviceGateway(t)
	b.sample(g.r, deviceTick(100, Value{deviceA, Bytes{1, 0}}, Value{deviceB, Bytes{1, 0}}))
	versions := func() map[string]string {
		m := map[string]string{}
		for _, d := range deviceRequest(t, g, "list", struct{}{}, "").Data.Devices {
			if d.Revision == "" {
				t.Fatal("missing revision")
			}
			m[d.Key] = d.Revision
		}
		return m
	}
	old := versions()
	b.sample(g.r, deviceTick(105, Value{deviceA, Bytes{99, 0}}))
	if versions()[deviceA] != old[deviceA] {
		t.Fatal("sampling conflict")
	}
	read := func(key string) string {
		return deviceRequest(t, g, "detail", map[string]any{"key": key, "zone": "UTC", "from": 95, "to": 105}, "").Data.Device.Revision
	}
	if read(deviceA) != old[deviceA] {
		t.Fatal("detail version")
	}
	args := map[string]any{"keys": []string{deviceA}, "profile": map[string]string{"note": "B"}}
	deviceRequest(t, g, "update", args, "")
	now := versions()
	if now[deviceA] == old[deviceA] || now[deviceB] != old[deviceB] {
		t.Fatal("profile revision")
	}
	deviceRequest(t, g, "update", args, "")
	if versions()[deviceA] != now[deviceA] {
		t.Fatal("no-op")
	}
	args["keys"] = []string{deviceB, deviceA}
	args["expected"] = old
	deviceRequest(t, g, "update", args, "device_changed")
	if b.records[deviceB].Profile.Note != "" {
		t.Fatal("partial update")
	}
	delete(args, "profile")
	deviceRequest(t, g, "merge", args, "device_changed")
	args["expected"] = now
	deviceRequest(t, g, "merge", args, "")
	merged := versions()
	if merged[deviceB] == now[deviceB] || read(deviceA) != merged[deviceB] {
		t.Fatal("merged revision")
	}
	deviceRequest(t, g, "merge", args, "device_changed")
	args["keys"] = []string{deviceB}
	args["expected"] = map[string]string{deviceB: now[deviceB]}
	deviceRequest(t, g, "split", args, "device_changed")
	args["expected"] = merged
	deviceRequest(t, g, "split", args, "")
	if versions()[deviceA] == now[deviceA] || versions()[deviceB] == merged[deviceB] {
		t.Fatal("split revision")
	}
	for _, bad := range []any{nil, map[string]string{}, map[string]string{deviceA: now[deviceA]}} {
		args["expected"] = bad
		deviceRequest(t, g, "split", args, "invalid_arguments")
	}
}

func TestDeviceGatewayPages(t *testing.T) {
	g, b := deviceGateway(t)
	b.vendors = deviceOUIRows(strings.NewReader("001122 "+strings.Repeat("&", 96)), []string{"00:11:22"})
	for i := 0; i < 512; i++ {
		k := fmt.Sprintf("d:00:11:22:00:%02x:%02x", i/256, i%256)
		p := deviceProfile{Name: strings.Repeat("&", 64), Group: strings.Repeat("&", 32), Note: strings.Repeat("&", 160)}
		for j := 0; j < 8; j++ {
			p.Tags = append(p.Tags, fmt.Sprintf("%d%s", j, strings.Repeat("&", 23)))
		}
		b.records[k] = &deviceRecord{First: 95, Last: 100, state: "unknown", Profile: p}
	}
	deviceRequest(t, g, "list", struct{}{}, "response_limit")
	if err := g.state.save(g.r, "devices"); err != nil {
		t.Fatal(err)
	}
	raw, err := g.state.read("devices")
	if err != nil || b.restore(raw) != nil {
		t.Fatal("restore", err)
	}
	deviceRequest(t, g, "list", struct{}{}, "response_limit")
	t.Logf("state %d bytes", len(raw))
	var last, catalog string
	for offset := 0; offset < 512; offset += 128 {
		d := deviceRequest(t, g, "list", map[string]int{"limit": 128, "offset": offset}, "").Data
		if len(d.Devices) != 128 || d.Total != 512 || d.Catalog == "" || offset > 0 && catalog != d.Catalog {
			t.Fatal(offset)
		}
		catalog = d.Catalog
		for _, x := range d.Devices {
			if x.Key <= last || x.Revision == "" {
				t.Fatal(x.Key)
			}
			last = x.Key
		}
	}
	for _, args := range []map[string]int{{"limit": 0}, {"limit": 129}, {"offset": -1}, {"offset": 513}} {
		deviceRequest(t, g, "list", args, "invalid_arguments")
	}
}

func TestDeviceNotSaved(t *testing.T) {
	g, b := deviceGateway(t)
	b.sample(g.r, deviceTick(100, Value{deviceA, Bytes{1, 0}}, Value{deviceB, Bytes{1, 0}}))
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	g.state.dir = file
	deviceRequest(t, g, "merge", map[string]any{"keys": []string{deviceA, deviceB}}, "state_not_saved")
	if b.records[deviceB].Parent != deviceA {
		t.Fatal("memory")
	}
}

func TestDeviceConcurrentExpected(t *testing.T) {
	g, b := deviceGateway(t)
	b.sample(g.r, deviceTick(100, Value{deviceA, Bytes{1, 0}}))
	first := deviceRequest(t, g, "list", map[string]int{"limit": 1}, "").Data
	rev := first.Devices[0].Revision
	results := make(chan error, 2)
	for _, note := range []string{"left", "right"} {
		args, _ := json.Marshal(map[string]any{"keys": []string{deviceA}, "expected": map[string]string{deviceA: rev}, "profile": map[string]string{"note": note}})
		go func() {
			_, err := b.write(context.Background(), g.r, "update", args)
			results <- err
		}()
	}
	a, c := <-results, <-results
	if a == nil {
		a, c = c, a
	}
	if c != nil || a == nil || a.Error() != "device_changed" {
		t.Fatal(a, c)
	}
	next := deviceRequest(t, g, "list", map[string]int{"limit": 1}, "").Data
	if next.Catalog == first.Catalog || next.Devices[0].Revision == rev {
		t.Fatal("stale catalog")
	}
	if err := g.state.save(g.r, "devices"); err != nil {
		t.Fatal(err)
	}
	raw, err := g.state.read("devices")
	if err != nil || b.restore(raw) != nil {
		t.Fatal("restore")
	}
	b.sample(g.r, deviceTick(105, Value{deviceA, Bytes{22, 10}}, Value{deviceB, Bytes{1, 1}}))
	last := deviceRequest(t, g, "list", map[string]int{"limit": 2}, "").Data
	if next.Catalog == last.Catalog {
		t.Fatal("missing new device")
	}
	for _, d := range last.Devices {
		if d.Key == deviceA && d.Revision != next.Devices[0].Revision {
			t.Fatal("sampling or restore changed revision")
		}
	}
}
