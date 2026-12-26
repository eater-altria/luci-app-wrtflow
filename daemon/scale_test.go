//go:build wrtflow_scale && (linux || darwin)

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"
)

type scalePoint struct {
	at    time.Time
	cpu   int64
	rss   int64
	alloc uint64
	gc    uint32
}

func scaleMeter(t *testing.T) scalePoint {
	t.Helper()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	var u syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
		t.Fatal(err)
	}
	rss := int64(u.Maxrss)
	if runtime.GOOS == "linux" {
		rss *= 1024
	}
	return scalePoint{time.Now(), u.Utime.Nano() + u.Stime.Nano(), rss, m.TotalAlloc, m.NumGC}
}

type scaleStats map[string]any

func (p scalePoint) since(start scalePoint) scaleStats {
	wall := p.at.Sub(start.at)
	cpu := p.cpu - start.cpu
	return scaleStats{
		"wall_ms":                float64(wall) / 1e6,
		"cpu_ms":                 float64(cpu) / 1e6,
		"cpu_pct_one_core":       100 * float64(cpu) / float64(wall),
		"process_peak_rss_bytes": p.rss,
		"allocated_bytes":        p.alloc - start.alloc,
		"gc_cycles":              p.gc - start.gc,
	}
}

func scaleTimes(ns []int64) scaleStats {
	sort.Slice(ns, func(i, j int) bool { return ns[i] < ns[j] })
	q := func(p int) float64 { return float64(ns[(len(ns)*p+99)/100-1]) / 1e6 }
	var sum int64
	for _, n := range ns {
		sum += n
	}
	return scaleStats{
		"samples": len(ns),
		"mean_ms": float64(sum) / float64(len(ns)) / 1e6,
		"p50_ms":  q(50),
		"p95_ms":  q(95),
		"p99_ms":  q(99),
		"max_ms":  q(100),
	}
}

func scaleRequests(t *testing.T, path string, clients, n int, expected Bytes) scaleStats {
	t.Helper()
	const perMethod = 100
	methods := []string{"system.summary", "history.query"}
	payload := [][]byte{
		[]byte(`{"version":1,"method":"system.summary","args":{"zone":"UTC"}}`),
		[]byte(`{"version":1,"method":"history.query","args":{"from":-3600,"to":0,"target":"wan"}}`),
	}
	type response struct {
		Version int    `json:"version"`
		Error   string `json:"error"`
		Data    struct {
			Online  int               `json:"online"`
			Today   periodBytes       `json:"today"`
			Total   Bytes             `json:"total"`
			Covered int64             `json:"covered"`
			Rows    []json.RawMessage `json:"rows"`
		} `json:"data"`
	}
	type result struct {
		ns   int64
		size int
		err  error
	}
	samples := make([]result, perMethod*len(methods))
	var ready, done sync.WaitGroup
	ready.Add(clients)
	done.Add(clients)
	start := make(chan struct{})
	for c := 0; c < clients; c++ {
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			for j := 0; j < len(samples)/clients; j++ {
				i := c*(len(samples)/clients) + j
				k := j % len(methods)
				begin := time.Now()
				buf, err := rpcExchange(path, payload[k])
				elapsed := time.Since(begin)
				var v response
				if err == nil {
					err = json.Unmarshal(buf, &v)
				}
				badSummary := k == 0 && (v.Data.Online != n || v.Data.Today.Bytes != expected || v.Data.Today.Covered != hour)
				badHistory := k == 1 && (len(v.Data.Rows) != n || v.Data.Total != expected || v.Data.Covered != hour)
				if err == nil && (v.Version != 1 || v.Error != "" || badSummary || badHistory) {
					err = fmt.Errorf("%s: %q online=%d rows=%d today=%v total=%v covered=%d", methods[k], v.Error, v.Data.Online, len(v.Data.Rows), v.Data.Today, v.Data.Total, v.Data.Covered)
				}
				samples[i] = result{elapsed.Nanoseconds(), len(buf), err}
			}
		}()
	}
	ready.Wait()
	before := scaleMeter(t)
	close(start)
	done.Wait()
	after := scaleMeter(t)
	report := after.since(before)
	report["clients"] = clients
	report["requests_per_second"] = float64(len(samples)) / after.at.Sub(before.at).Seconds()
	for k, method := range methods {
		var timings []int64
		size := 0
		for i := k; i < len(samples); i += len(methods) {
			s := samples[i]
			if s.err != nil {
				t.Fatal(s.err)
			}
			timings = append(timings, s.ns)
			size += s.size
		}
		stats := scaleTimes(timings)
		stats["response_bytes"] = size
		report[method] = stats
	}
	return report
}

func TestBackendScale(t *testing.T) {
	if os.Getenv("WRTFLOW_SCALE") != "1" {
		t.Skip("opt-in synthetic scale test")
	}
	n, _ := strconv.Atoi(os.Getenv("WRTFLOW_SCALE_DEVICES"))
	if n != 10 && n != 80 && n != 200 && n != 500 {
		t.Fatal("use tools/scale-benchmark.sh")
	}
	budget := profiles["standard"]
	oldLimit := debug.SetMemoryLimit(budget.HeapMiB * MiB)
	defer debug.SetMemoryLimit(oldLimit)
	dir := t.TempDir()
	const epoch int64 = 1735732800 // 2025-01-01 12:00 UTC
	now := epoch
	h := newHistory(90)
	h.setBudget(budget.Readings, budget.Frames)
	st := Status{Router: "synthetic", Days: 90, WAN: "wan", LAN: "lan"}
	store := &Store{dir: filepath.Join(dir, "history"), limit: 16 * MiB}
	if err := store.load(h, now); err != nil {
		t.Fatal(err)
	}
	r := newRuntime(h.snapshot, func() Status { return st })
	r.now = func() time.Time { return time.Unix(now, 0) }
	sys := &systemService{started: epoch}
	sys.clock.Store(true)
	r.modules["system"] = sys.module()
	r.order = []string{"devices", "quality", "alerts", "system"}
	cfg := openSettings(filepath.Join(dir, "settings"), r)
	pairs := make([]Pair, n)
	hints := make(map[string]Host, n)
	delta := make(map[Pair]Bytes, n)
	for i := range pairs {
		p := Pair{MAC: fmt.Sprintf("02:00:00:00:%02x:%02x", i/256, i%256), IP: fmt.Sprintf("198.18.%d.%d", i/250+2, i%250+1)}
		pairs[i] = p
		hints[p.MAC] = Host{Name: fmt.Sprintf("synthetic-%03d", i), IP: p.IP}
	}
	var expected Bytes
	var rounds, archives []int64
	var saves []scaleStats
	var growth int64
	begin := scaleMeter(t)
	for step := 1; step <= int(hour/sampleSeconds); step++ {
		now += sampleSeconds
		var total Bytes
		for i, p := range pairs {
			x := uint64(step*1009 + i*7919)
			b := Bytes{Down: 1024 + x%65521, Up: 128 + (x*31)%8191}
			total.add(b)
			delta[p] = b
		}
		expected.add(total)
		start := time.Now()
		o := Observation{Frame: Frame{Start: now - sampleSeconds, End: now, Clients: true, Values: []Value{{"wan", total}}}, Entities: make(map[string]Entity, n), LAN: "lan", WAN: "wan"}
		o.clients(delta, nil, hints)
		if !h.record(o) {
			t.Fatal("sample rejected")
		}
		s := Sample{Observation: o, Valid: true, Seconds: float64(sampleSeconds), Telemetry: Telemetry{WANs: []WANState{{Name: "wan", Known: true, Up: true}}}}
		publishSystem(r, s, st)
		r.observe(s)
		rounds = append(rounds, time.Since(start).Nanoseconds())
		if now%quarter == 0 {
			prev := store.writtenBytes
			start = time.Now()
			if err := store.save(h.checkpoint(), now, false); err != nil {
				t.Fatal(err)
			}
			elapsed := time.Since(start)
			archives = append(archives, elapsed.Nanoseconds())
			store.status(&st, nil)
			// All four checkpoints replace the same UTC hour segment.
			info, err := os.Stat(filepath.Join(store.dir, fileName(epoch, hour)))
			if err != nil {
				t.Fatal(err)
			}
			growth = info.Size()
			if growth != store.writtenBytes-prev {
				t.Fatal("unexpected archive size")
			}
			saves = append(saves, scaleStats{
				"elapsed_ms": float64(elapsed) / 1e6, "written_bytes": store.writtenBytes - prev,
				"file_bytes": growth, "quota_bytes": store.usage,
			})
		}
	}
	collected := scaleMeter(t)
	if len(r.Devices()) != n || store.saved != now || store.usage <= 0 || store.pruned {
		t.Fatal("incomplete synthetic history")
	}
	path := filepath.Join(dir, "r.sock")
	listener, err := bindSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	g := &gateway{r: r, config: cfg, life: context.Background(), stream: make(chan struct{}, 1)}
	stopped := make(chan struct{})
	go func() { defer close(stopped); g.accept(listener, false, budget.Readers) }()
	defer func() { listener.Close(); <-stopped; g.group.Wait() }()
	var api []scaleStats
	for _, clients := range []int{1, 4} {
		api = append(api, scaleRequests(t, path, clients, n, expected))
	}
	end := scaleMeter(t)
	restored := newHistory(90)
	check := &Store{dir: store.dir, limit: store.limit}
	if err := check.load(restored, now); err != nil {
		t.Fatal(err)
	}
	result, err := restored.query(Query{From: -hour, Target: "wan"}, st, now)
	if err != nil || check.damaged || result.Total != expected || result.Covered != hour || len(result.Rows) != n {
		t.Fatalf("archive round trip failed: %v", err)
	}
	report := scaleStats{
		"benchmark":            "wrtflow-scale-v1",
		"devices":              n,
		"go":                   runtime.Version(),
		"os":                   runtime.GOOS,
		"arch":                 runtime.GOARCH,
		"gomaxprocs":           runtime.GOMAXPROCS(0),
		"simulated_seconds":    hour,
		"profile":              "standard",
		"reading_limit":        h.readingLimit,
		"limited":              h.limited,
		"ingest_and_archive":   collected.since(begin),
		"sample":               scaleTimes(rounds),
		"archive":              scaleTimes(archives),
		"checkpoints":          saves,
		"written_bytes":        store.writtenBytes,
		"storage_growth_bytes": growth,
		"quota_bytes":          store.usage,
		"api":                  api,
		"total":                end.since(begin),
		"restored":             true,
	}
	buf, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println(string(buf))
}
