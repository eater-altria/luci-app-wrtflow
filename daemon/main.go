package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"sync"
	"syscall"
	"time"
)

const runDir = "/var/run/wrtflow"
const socketPath = runDir + "/data.sock"

func logErr(what string, err error) {
	if err != nil {
		log.Printf("%s: %v", what, err)
	}
}

type Server struct {
	sync.RWMutex
	h, cached *History
	status    Status
}

func (s *Server) currentStatus() Status {
	s.RLock()
	defer s.RUnlock()
	return s.status
}

// Readers share one immutable view per sample. Slow exports and archive
// compression never retain a read lock while iterating over measurements.
func (s *Server) snapshot() *History {
	s.Lock()
	defer s.Unlock()
	return s.cachedHistory()
}

func (s *Server) readView(ctx context.Context) (*History, Status, error) {
	if err := queryLock(ctx, s); err != nil {
		return nil, Status{}, err
	}
	defer s.Unlock()
	return s.cachedHistory(), s.status, nil
}

func (s *Server) cachedHistory() *History {
	if s.cached == nil {
		s.cached = s.h.snapshot()
	}
	return s.cached
}

func (s *Server) budgets(profile string, days int) {
	s.Lock()
	defer s.Unlock()
	s.applyBudget(profile, days)
}

func (s *Server) applyBudget(profile string, days int) {
	p := profiles[profile]
	if n := len(newHistory(days).tiers) - len(s.h.tiers); n > 0 {
		s.h.tiers = append(make([][]Frame, n), s.h.tiers...)
	}
	s.status.Days = days
	s.h.retention = int64(days) * day
	s.h.setBudget(p.Readings, p.Frames)
	s.cached = nil
}

func (s *Server) publish(r *Runtime, o Observation, elapsed float64, valid bool) {
	s.Lock()
	if valid {
		s.h.sampleDuration = elapsed
		o, valid = s.h.recordTraffic(o)
		s.cached = nil
	}
	if !valid {
		if !s.h.latestFailed {
			s.h.latestFailed = true
			s.cached = nil
		}
		o.Values = nil
		o.Clients = false
		elapsed = 0
	}
	st := &s.status
	st.LAN, st.WAN = o.LAN, o.WAN
	st.DeviceError, st.Offload = o.DeviceError, o.Offload
	st.Relays, st.IgnoredRelays = o.Relays, o.IgnoredRelays
	st.MemoryLimit = s.h.limited
	current := *st
	s.Unlock()
	sample := Sample{Observation: o, Telemetry: o.Telemetry, Seconds: elapsed, Valid: valid}
	publishSystem(r, sample, current)
	r.observe(sample)
}

type serviceOptions struct {
	lan, wan, history, mount, config, router string
	days, limit                              int
	relays                                   relayConfig
}
type service struct {
	server *Server
	sys    *systemService
	disk   *diskWorker
	api    *gateway
	r      *Runtime
}

func newService(ctx context.Context, c serviceOptions, now func() time.Time) (*service, error) {
	if err := (&Store{dir: c.config}).check(); err != nil {
		return nil, errors.New("invalid configuration directory")
	}
	if err := ensurePrivate(c.config); err != nil {
		return nil, err
	}
	s := &Server{h: newHistory(c.days), status: Status{Router: cleanName(c.router), Days: c.days, DeviceError: "starting", DiskLimit: int64(c.limit) * MiB}}
	r := newRuntime(s.snapshot, s.currentStatus)
	r.readView = s.readView
	r.now = now
	start := now()
	sys := &systemService{started: start.Unix()}
	sys.clock.Store(start.Year() >= 2020 && start.Year() <= 2200)
	state := &stateStore{dir: filepath.Join(c.config, "state")}
	r.state = state
	if err := ensurePrivate(state.dir); err != nil {
		return nil, err
	}
	disk := &diskWorker{server: s, r: r, sys: sys, state: state, store: &Store{dir: c.history, mountPoint: c.mount, limit: int64(c.limit) * MiB},
		defaults: storageConfig{Days: c.days, LimitMiB: c.limit, BackupCount: 3},
		jobs:     make(chan diskJob, 1), status: diskStatus{Path: c.history, Backups: []backupEntry{}}}
	r.modules["system"], r.modules["storage"] = sys.module(), disk.module()
	r.order = append(r.order, "system", "storage")
	state.load(r)
	// A client can have seen events newer than the last checkpoint. Start a
	// fresh cursor range after every restart, also on systems without an RTC.
	r.seq = max(r.seq+1<<16, uint64(time.Now().UnixMicro()))
	r.bootCursor = r.seq
	config := openSettings(c.config, r)
	if sys.options.Load() == nil || disk.options.Load() == nil {
		return nil, errInvalid
	}
	s.budgets(sys.options.Load().Profile, disk.options.Load().Days)
	g := &gateway{r: r, config: config, state: state, life: ctx, stream: make(chan struct{}, 1), readerLimit: func() int { return profiles[sys.options.Load().Profile].Readers }}
	return &service{s, sys, disk, g, r}, nil
}

func (app *service) startHistory() {
	recordBoot(app.r, "/proc/sys/kernel/random/boot_id")
	if app.sys.clock.Load() {
		app.disk.perform(diskJob{op: "reload", config: app.disk.options.Load(), at: app.r.now().Unix()})
	}
	app.r.Emit("system.start", "", "采集服务已启动", "info")
}

// Stop accepting clients before joining request handlers. This avoids a
// WaitGroup Add racing with Wait while procd restarts the service.
func (g *gateway) listen(read, write string) (func(), error) {
	a, err := bindSocket(read)
	if err != nil {
		return nil, err
	}
	b, err := bindSocket(write)
	if err != nil {
		a.Close()
		return nil, err
	}
	var listeners sync.WaitGroup
	listeners.Add(2)
	go func() { defer listeners.Done(); g.accept(a, false, 8) }()
	go func() { defer listeners.Done(); g.accept(b, true, 2) }()
	return func() {
		a.Close()
		b.Close()
		listeners.Wait()
		g.group.Wait()
	}, nil
}

func (app *service) collect(ctx context.Context, collector *Sampler) {
	collector.bindTraffic(app.r)
	defer collector.meter.clear()
	c := clockGuard{}
	var prior *systemConfig
	var storage *storageConfig
	wasGap := false
	for ctx.Err() == nil {
		sys := app.sys.options.Load()
		policy := app.disk.options.Load()
		if sys != prior || storage != policy {
			if prior == nil || sys.Profile != prior.Profile {
				debug.SetMemoryLimit(profiles[sys.Profile].HeapMiB * MiB)
			}
			app.server.budgets(sys.Profile, policy.Days)
			prior, storage = sys, policy
		}
		start := time.Now()
		nextInterval := sys.Interval
		elapsed, valid, stable, rebase := c.check(start, nextInterval)
		if rebase {
			app.disk.rebase.Store(true)
		}
		app.sys.clock.Store(stable)
		round, cancel := context.WithTimeout(ctx, 4*time.Second)
		o, err := collector.observeContext(round, start.Unix())
		cancel()
		if ctx.Err() != nil {
			return
		}
		valid = valid && err == nil
		if !valid && !wasGap && o.Start > 0 {
			app.r.Emit("system.gap", "", "采样中断或系统时间变化，缺失区间未计为零流量", "warning")
		}
		wasGap = !valid
		app.server.publish(app.r, o, elapsed, valid)
		// Use monotonic deadlines. Skip over missed intervals without producing
		// back-to-back tiny samples or retrying failed external tools in a loop.
		period := time.Duration(nextInterval) * time.Second
		wait := period - time.Since(start)%period
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func serve(args []string) error {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	c := serviceOptions{config: privateOptions}
	flags.StringVar(&c.lan, "lan", "lan", "logical LAN")
	flags.StringVar(&c.wan, "wan", "wan", "logical WAN")
	flags.StringVar(&c.history, "history", "/usr/lib/wrtflow", "private history directory")
	flags.StringVar(&c.mount, "mount", "", "expected history mount")
	flags.IntVar(&c.days, "days", 3650, "retention days")
	flags.IntVar(&c.limit, "limit", 16, "disk limit MiB")
	flags.Func("relay", "router relay backend: protocol,IP,port (repeatable)", c.relays.add)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || len(c.history) > 240 || !validStorage(c.history) || !validMount(c.history, c.mount) || !validNetwork.MatchString(c.lan) || !validNetwork.MatchString(c.wan) || c.days < 1 || c.days > 36500 || c.limit < 1 || c.limit > 4096 {
		return errors.New("invalid wrtflow configuration")
	}
	syscall.Umask(0077)
	if err := ensurePrivate(runDir); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(runDir, "daemon.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_NB|syscall.LOCK_EX) != nil {
		return errors.New("wrtflow is already running")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	c.router, _ = os.Hostname()
	app, err := newService(ctx, c, time.Now)
	if err != nil {
		return err
	}
	debug.SetMemoryLimit(profiles[app.sys.options.Load().Profile].HeapMiB * MiB)
	app.startHistory()
	closeClients, err := app.api.listen(socketPath, adminSocket)
	if err != nil {
		return err
	}
	tasks := app.r.run(ctx)
	// The final checkpoint follows all in-flight configuration and state writes.
	lifetime, finish := context.WithCancel(context.Background())
	done := make(chan struct{})
	go app.disk.run(lifetime, done)
	app.collect(ctx, &Sampler{lanName: c.lan, wanName: c.wan, relays: c.relays})
	closeClients()
	tasks.Wait()
	finish()
	<-done
	return nil
}
func request(args []string) error {
	if len(args) != 3 {
		return errors.New("expected from to target")
	}
	from, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil {
		return err
	}
	to, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil {
		return err
	}
	c, err := net.DialTimeout("unix", socketPath, time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if err = json.NewEncoder(c).Encode(Query{From: from, To: to, Target: args[2]}); err != nil {
		return err
	}
	buf, err := io.ReadAll(io.LimitReader(c, 2*MiB))
	if err != nil {
		return err
	}
	if !json.Valid(buf) {
		return errors.New("no data")
	}
	_, err = os.Stdout.Write(buf)
	return err
}

// A trailing line delimiter is transport framing, not part of the JSON
// budget. Read one extra byte to reject truncated or oversized inputs.
func readCommandFrame(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxRequest+2))
	if err != nil {
		return nil, err
	}
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	if len(b) > maxRequest {
		return nil, errInvalid
	}
	return b, nil
}

func main() {
	log.SetFlags(0)
	if len(os.Args) >= 2 {
		var err error
		switch os.Args[1] {
		case "serve":
			if err = serve(os.Args[2:]); err != nil {
				log.Fatal(err)
			}
			return
		case "query":
			err = request(os.Args[2:])
		case "rpcd":
			err = rpcPlugin(os.Args[2:], os.Stdin, os.Stdout)
		case "api", "manage":
			path := socketPath
			if os.Args[1] == "manage" {
				path = adminSocket
			}
			var req, resp []byte
			if req, err = readCommandFrame(os.Stdin); err == nil {
				if resp, err = rpcExchange(path, req); err == nil {
					_, err = os.Stdout.Write(append(resp, '\n'))
				}
			}
		default:
			log.Fatal("unknown command")
		}
		if err != nil {
			fmt.Println(`{"error":"unavailable"}`)
			os.Exit(1)
		}
		return
	}
	fmt.Fprintln(os.Stderr, "usage: wrtflow serve [options] | query FROM TO TARGET | api | manage | rpcd list")
	os.Exit(2)
}
