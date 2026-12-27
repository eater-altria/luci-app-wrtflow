package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var errMethod = errors.New("unknown_method")
var errInvalid = errors.New("invalid_arguments")

// Strict decoding is shared by settings and API methods. No silent trailing objects.
func decodeArgs(data json.RawMessage, out any) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' || !utf8.Valid(data) {
		return errInvalid
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(out) != nil || d.Decode(new(any)) != io.EOF {
		return errInvalid
	}
	return nil
}

type WANState struct {
	Name          string `json:"name"`
	Device        string `json:"device"`
	Carrier       string `json:"carrier,omitempty"`
	CounterDevice string `json:"counterDevice,omitempty"`
	Index         string `json:"index"`
	Up            bool   `json:"up"`
	Known         bool   `json:"known"`
	IPv4          string `json:"ipv4,omitempty"`
	IPv6          string `json:"ipv6,omitempty"`
	Protocol      string `json:"protocol,omitempty"`
	Uptime        int64  `json:"uptime,omitempty"`
	// Netifd still reported an online session when the carrier failed.
	carrierDown bool
}

type Telemetry struct {
	WANs            []WANState `json:"wans"`
	LANs            []string   `json:"lans"`
	SoftwareOffload bool       `json:"softwareOffload"`
	IPv6            bool       `json:"ipv6"`
	Rules           bool       `json:"rules"`
	Partial         bool       `json:"partial"`
	Issues          []Issue    `json:"issues,omitempty"`
}

type Issue struct {
	Level   string `json:"level"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Advice  string `json:"advice"`
}

// Sample is immutable after publication. Seconds uses the monotonic clock.
type Sample struct {
	Observation
	Telemetry
	Seconds float64
	Valid   bool
}

type DeviceInfo struct {
	Icon     string   `json:"-"` // owner profile, projected only on logical dashboard rows
	Key      string   `json:"key"`
	Name     string   `json:"name"`
	Group    string   `json:"group"`
	State    string   `json:"state"` // online, offline, unknown
	Members  []string `json:"members"`
	First    int64    `json:"first"`
	Last     int64    `json:"last"`
	Archived bool     `json:"archived"`
}

type Event struct {
	ID      uint64 `json:"id"`
	At      int64  `json:"at"`
	Kind    string `json:"kind"`
	Key     string `json:"key"`
	Message string `json:"message"`
	Level   string `json:"level"`
	// Ephemeral, sanitized evidence for the ordered alert dispatcher only.
	evidence string
}

type Operation func(context.Context, *Runtime, string, json.RawMessage) (any, error)
type Module struct {
	Validate func(json.RawMessage) (any, error)
	// CheckChange runs only on an explicit update, after resolving masks
	// and normalizing input, before writing or applying the new settings.
	CheckChange func(previous json.RawMessage, next any) error
	Apply       func(*Runtime, any)
	Read        Operation
	Write       Operation
	Sample      func(*Runtime, Sample)
	Event       func(*Runtime, Event)
	Run         func(context.Context, *Runtime)
	Snapshot    func() any
	Restore     func(json.RawMessage) error
}

var factories = map[string]func() Module{}

func register(name string, factory func() Module) {
	if _, exists := factories[name]; exists {
		panic("duplicate wrtflow module: " + name)
	}
	factories[name] = factory
}

type Runtime struct {
	mu         sync.RWMutex
	history    func() *History
	status     func() Status
	readView   func(context.Context) (*History, Status, error)
	latest     Sample
	devices    []DeviceInfo
	devicesAt  int64
	signals    map[string]map[string]float64
	events     []Event
	seq        uint64
	bootCursor uint64
	notices    chan Event
	backlog    []Event
	dropped    uint64
	changed    chan struct{}
	modules    map[string]Module
	order      []string
	interval   int64
	bandwidth  [2]float64
	now        func() time.Time
	state      *stateStore
}

// Checkpoint persists the module's public state before it performs an
// irreversible remote publication. Call with no module locks held.
func (r *Runtime) Checkpoint(name string) error {
	if r.state == nil {
		return nil
	}
	if r.modules[name].Snapshot == nil {
		return errMethod
	}
	return r.state.save(r, name)
}

// A runtime belongs to a single process or isolated test. Registration runs at init only.
func newRuntime(history func() *History, status func() Status) *Runtime {
	r := &Runtime{
		history: history, status: status, modules: map[string]Module{},
		signals: map[string]map[string]float64{}, notices: make(chan Event, 128), changed: make(chan struct{}), now: time.Now,
	}
	for key, factory := range factories {
		r.modules[key] = factory()
		r.order = append(r.order, key)
	}
	priority := map[string]int{"devices": -4, "quality": -3, "alerts": -2, "integrations": -1}
	sort.Slice(r.order, func(i, j int) bool {
		a, b := r.order[i], r.order[j]
		if priority[a] != priority[b] {
			return priority[a] < priority[b]
		}
		return a < b
	})
	return r
}

func (r *Runtime) History() *History { return r.history() }
func (r *Runtime) Status() Status    { return r.status() }

// View returns the history snapshot and its matching status in one critical
// section. Standalone modules can also run on an immutable fixture directly.
func (r *Runtime) View(ctx context.Context) (*History, Status, error) {
	if r.readView != nil {
		return r.readView(ctx)
	}
	var h *History
	var st Status
	if r.history != nil {
		h = r.History()
	}
	if r.status != nil {
		st = r.Status()
	}
	return h, st, ctx.Err()
}

// No goroutine remains queued on the lock after a query deadline. The
// common uncontended case allocates no timer.
func queryLock(ctx context.Context, lock interface{ TryLock() bool }) error {
	return acquireUntil(ctx, lock.TryLock)
}

func acquireUntil(ctx context.Context, try func() bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if try() {
		return nil
	}
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			if try() {
				return nil
			}
		}
	}
}
func (r *Runtime) Latest() Sample { r.mu.RLock(); defer r.mu.RUnlock(); return r.latest }
func (r *Runtime) SampleInterval() int64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.interval < 1 {
		return sampleSeconds
	}
	return r.interval
}
func (r *Runtime) Bandwidth() (downMbps, upMbps float64) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.bandwidth[0], r.bandwidth[1]
}
func (r *Runtime) SetDevices(v []DeviceInfo) { r.setDevicesAt(v, 0) }

func (r *Runtime) setDevicesAt(v []DeviceInfo, at int64) {
	next := append([]DeviceInfo(nil), v...)
	for i := range next {
		next[i].Members = append([]string(nil), v[i].Members...)
	}
	r.mu.Lock()
	r.devices, r.devicesAt = next, at
	r.mu.Unlock()
}

// Devices returns an immutable snapshot. Callers sort a copy, never this slice.
func (r *Runtime) Devices() []DeviceInfo { r.mu.RLock(); defer r.mu.RUnlock(); return r.devices }

// The latest sample and device publication advance in separate steps.
// Read both timestamps under one lock, sharing the immutable catalog.
func (r *Runtime) deviceStatus(now int64) (devices []DeviceInfo, future, valid bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.devices, now < r.devicesAt || now < r.latest.End, r.latest.Valid
}

func (r *Runtime) SetSignals(source string, values map[string]float64) {
	next := make(map[string]float64, len(values))
	for k, v := range values {
		next[k] = v
	}
	r.mu.Lock()
	r.signals[source] = next
	r.mu.Unlock()
}
func (r *Runtime) Signals() map[string]float64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]float64)
	for source, values := range r.signals {
		for k, v := range values {
			out[source+"."+k] = v
		}
	}
	return out
}
func (r *Runtime) Events() []Event {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]Event(nil), r.events...)
}

func (r *Runtime) Emit(kind, key, message, level string) {
	r.emit(Event{Kind: kind, Key: key, Message: message, Level: level})
}

func (r *Runtime) emit(e Event) {
	if e.Level != "critical" && e.Level != "warning" {
		e.Level = "info"
	}
	e.Kind, e.Key, e.Message = cleanName(e.Kind), cleanName(e.Key), cleanName(e.Message)
	r.mu.Lock()
	r.seq++
	e.ID, e.At = r.seq, r.now().Unix()
	if len(r.events) >= 256 {
		copy(r.events, r.events[1:])
		r.events = r.events[:255]
	}
	saved := e
	saved.evidence = ""
	r.events = append(r.events, saved)
	close(r.changed)
	r.changed = make(chan struct{})
	// A fresh neighbour dump can report the entire network in one round.
	// Keep the common path small, in order, and never block an observer.
	if len(r.backlog) == 0 && len(r.notices) < cap(r.notices) {
		r.notices <- e
	} else if len(r.backlog) < 2048 {
		r.backlog = append(r.backlog, e)
	} else {
		r.dropped++
		r.signals["runtime"] = map[string]float64{"eventDrops": float64(r.dropped)}
	}
	r.mu.Unlock()
}

func (r *Runtime) observe(s Sample) {
	r.mu.Lock()
	r.latest = s
	r.mu.Unlock()
	for _, k := range r.order {
		if onSample := r.modules[k].Sample; onSample != nil {
			onSample(r, s)
		}
	}
}

func (r *Runtime) run(ctx context.Context) *sync.WaitGroup {
	var wg sync.WaitGroup
	for _, k := range r.order {
		if fn := r.modules[k].Run; fn != nil {
			wg.Add(1)
			go func() { defer wg.Done(); fn(ctx, r) }()
		}
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case e := <-r.notices:
				r.mu.Lock()
				// The sender can refill the freed slot before we acquire mu.
				// In that case the next receive will make room for the backlog.
				if len(r.backlog) > 0 && len(r.notices) < cap(r.notices) {
					r.notices <- r.backlog[0]
					r.backlog[0] = Event{}
					r.backlog = r.backlog[1:]
					if len(r.backlog) == 0 {
						r.backlog = nil
					}
				}
				r.mu.Unlock()
				for _, k := range r.order {
					if fn := r.modules[k].Event; fn != nil {
						fn(r, e)
					}
				}
			}
		}
	}()
	return &wg
}

// Read allows a module to consume another module's documented read API.
func (r *Runtime) Read(ctx context.Context, method string, args, out any) error {
	name, op, ok := strings.Cut(method, ".")
	handler := r.modules[name].Read
	if !ok || handler == nil {
		return errMethod
	}
	if args == nil {
		args = struct{}{}
	}
	input, err := json.Marshal(args)
	if err != nil {
		return errInvalid
	}
	value, err := handler(ctx, r, op, input)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, out)
}
