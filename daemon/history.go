package main

import (
	"context"
	"errors"
	"maps"
	"math"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

const (
	sampleSeconds = int64(5)
	minute        = int64(60)
	hour          = 60 * minute
	day           = 24 * hour
	quarter       = 15 * minute
	maxReadings   = 550000
	maxEntities   = 1024
	maxFrames     = 24000
)

// Frames are half-open time intervals. A missing frame is a gap, never a
// zero-rate sample. Interfaces include idle counters. Idle clients are sparse.
type Bytes struct {
	Down uint64 `json:"down"`
	Up   uint64 `json:"up"`
}

func (b *Bytes) add(v Bytes) {
	b.Down += v.Down
	b.Up += v.Up
}

// Difference of integer prefixes conserves every byte when splitting a bin.
// The divisor never exceeds the length of a calendar month.
func (b Bytes) part(a, z, duration int64) Bytes {
	if a == 0 && z == duration {
		return b
	}
	slice := func(x uint64) uint64 {
		q, r := x/uint64(duration), x%uint64(duration)
		return q*uint64(z-a) + r*uint64(z)/uint64(duration) - r*uint64(a)/uint64(duration)
	}
	return Bytes{slice(b.Down), slice(b.Up)}
}

type Value struct {
	Key string `json:"k"`
	Bytes
}

type Frame struct {
	Start   int64   `json:"a"`
	End     int64   `json:"z"`
	Clients bool    `json:"c"`
	Values  []Value `json:"v"`
}

type Entity struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	Role    string `json:"role"`
	IP      string `json:"ip,omitempty"`
	IPv6    string `json:"ipv6,omitempty"`
	MAC     string `json:"mac,omitempty"`
	First   int64  `json:"first,omitempty"`
	Seen    int64  `json:"seen,omitempty"`
	Present bool   `json:"present,omitempty"`
}

// First is physical evidence, independent of catalog ownership. With
// just one sighting Seen itself is sufficient until the next observation.
func earlierEvidence(a, b int64) int64 {
	if a <= 0 || b > 0 && b < a {
		return b
	}
	return a
}

func (e Entity) discovery() int64 {
	if e.First > 0 {
		return e.First
	}
	return e.Seen
}

func mergeEvidence(old, fresh Entity) Entity {
	if old.Key == "" {
		return fresh
	}
	first := earlierEvidence(old.discovery(), fresh.discovery())
	if old.Seen > fresh.Seen {
		fresh = old
	}
	if strings.HasPrefix(fresh.Key, "d:") {
		fresh.First = first
	}
	return fresh
}

// Sparse devices may come and go without changing client coverage.
func sameCoverage(a, b Frame) bool {
	if a.Clients != b.Clients {
		return false
	}
	x, y := a.Values, b.Values
	for {
		for len(x) > 0 && strings.HasPrefix(x[0].Key, "d:") {
			x = x[1:]
		}
		for len(y) > 0 && strings.HasPrefix(y[0].Key, "d:") {
			y = y[1:]
		}
		if len(x) == 0 || len(y) == 0 {
			return len(x) == len(y)
		}
		if x[0].Key != y[0].Key {
			return false
		}
		x, y = x[1:], y[1:]
	}
}

// Rollups never bridge outages or a change in coverage. A device that
// disappears contributes nothing, while a reset interface needs a new baseline.
func roll(dst []Frame, peaks map[int64][]peakRate, f Frame, rates []peakRate, step int64) []Frame {
	original := f

	for f.Start < f.End {
		boundary := f.End
		if step > 0 {
			boundary = (f.Start/step + 1) * step
		} else if step < 0 {
			t := time.Unix(f.Start, 0).UTC()
			boundary = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, time.UTC).Unix()
		}
		end := min(f.End, boundary)
		part := f
		if end != original.End || f.Start != original.Start {
			part = clip(original, f.Start, end)
		}
		f.Start = end
		if step == 0 || len(dst) == 0 || dst[len(dst)-1].End != part.Start || part.Start == bucketStart(part.Start, step) || !sameCoverage(dst[len(dst)-1], part) {
			dst = append(dst, part)
			if len(rates) > 0 {
				peaks[part.Start] = within(rates, part)
			}
			continue
		}
		last := &dst[len(dst)-1]
		peaks[last.Start] = mergeRates(*last, peaks[last.Start], part, within(rates, part))
		// Values are sorted. Keep new arrays independent of the input frames,
		// which may also be used by snapshots and concurrent queries.
		values := make([]Value, 0, max(len(last.Values), len(part.Values)))
		x, y := last.Values, part.Values
		for len(x) > 0 && len(y) > 0 {
			switch {
			case x[0].Key < y[0].Key:
				values = append(values, x[0])
				x = x[1:]
			case x[0].Key > y[0].Key:
				values = append(values, y[0])
				y = y[1:]
			default:
				v := x[0]
				v.add(y[0].Bytes)
				values = append(values, v)
				x = x[1:]
				y = y[1:]
			}
		}
		values = append(values, x...)
		values = append(values, y...)
		last.Values = values
		last.End = end
	}
	return dst
}

var steps = []int64{0, minute, quarter, hour, day, -1}
var ages = []int64{hour, day, 90 * day, 365 * day, 1825 * day}

func bucketStart(t, step int64) int64 {
	if step > 0 {
		return t / step * step
	}
	d := time.Unix(t, 0).UTC()
	return time.Date(d.Year(), d.Month(), 1, 0, 0, 0, 0, time.UTC).Unix()
}

func clip(f Frame, a, z int64) Frame {
	if a == f.Start && z == f.End {
		return f
	}
	values := make([]Value, len(f.Values))
	for i, v := range f.Values {
		values[i] = Value{v.Key, v.part(a-f.Start, z-f.Start, f.End-f.Start)}
	}
	return Frame{a, z, f.Clients, values}
}

type sampleTiming struct {
	start, end int64
	seconds    float64
}

type History struct {
	// Repeated cuts of the oldest interval must use the original denominator.
	retentionBase                      Frame
	restoreBoundary                    int64
	sampleDuration                     float64 // one-shot monotonic input from the sampler
	latestTiming                       sampleTiming
	latestFailed                       bool // transient, invalidates rates without erasing history
	durable                            *atomic.Int64
	pending, uncertain                 *atomic.Int64
	shardEnd, replayEnd                *atomic.Int64
	reserve                            []Frame
	live                               bool
	tiers                              [][]Frame
	entities                           map[string]Entity
	deviceRefs                         map[string]int // transient, built on first expiry or admission pressure
	peaks                              map[int64][]peakRate
	readings, readingLimit, frameLimit int
	retention                          int64
	limited                            bool
}

// A Value and its peak occupy 64 bytes on 64-bit builds. Reserve at
// least 75% of the runtime budget for frames, snapshots, codecs and GC.
func readingBudget(requested int) int {
	if requested <= 0 {
		requested = maxReadings
	}
	return int(min(int64(requested), max(1, debug.SetMemoryLimit(-1)/256)))
}

func newHistory(days int) *History {
	n := 3
	for n < len(steps) && int64(days)*day > ages[n-1] {
		n++
	}
	return &History{shardEnd: new(atomic.Int64), replayEnd: new(atomic.Int64), durable: new(atomic.Int64), pending: new(atomic.Int64), uncertain: new(atomic.Int64), tiers: make([][]Frame, n), retention: int64(days) * day, entities: make(map[string]Entity), peaks: make(map[int64][]peakRate), readingLimit: readingBudget(maxReadings), frameLimit: maxFrames}
}

// The live history and its frozen writer share atomic commit boundaries.
func (h *History) checkpoint() *History {
	h.pending.Store(h.last())
	return h.snapshot()
}

func (h *History) cancelCheckpoint() { h.pending.CompareAndSwap(h.last(), 0) }

func (h *History) snapshot() *History {
	c := *h
	c.deviceRefs = nil // a snapshot can rebuild its own index on demand
	c.reserve = slices.Clone(h.reserve)
	c.entities = maps.Clone(h.entities)
	c.peaks = maps.Clone(h.peaks)
	c.tiers = slices.Clone(h.tiers)
	for i, t := range h.tiers {
		c.tiers[i] = slices.Clone(t)
	}
	return &c
}

func (h *History) setBudget(readings, frames int) {
	if readings <= 0 {
		readings = maxReadings
	}
	if frames <= 0 {
		frames = maxFrames
	}
	h.readingLimit, h.frameLimit = readingBudget(readings), frames
	h.trim(h.last())
}

func (h *History) first() int64 {
	if len(h.reserve) > 0 {
		return h.reserve[0].Start
	}
	for _, t := range h.tiers {
		if len(t) > 0 {
			return t[0].Start
		}
	}
	return 0
}
func (h *History) last() int64 {
	for i := len(h.tiers) - 1; i >= 0; i-- {
		if t := h.tiers[i]; len(t) > 0 {
			return t[len(t)-1].End
		}
	}
	if len(h.reserve) > 0 {
		return h.reserve[len(h.reserve)-1].End
	}
	return 0
}

// Count physical columns, including measured zeroes. Replacements during
// rollup remove their old references and add the actual output columns.
func (h *History) indexDevices(f Frame, delta int) {
	if h.deviceRefs == nil {
		return
	}
	for _, v := range f.Values {
		if !strings.HasPrefix(v.Key, "d:") {
			continue
		}
		if n := h.deviceRefs[v.Key] + delta; n > 0 {
			h.deviceRefs[v.Key] = n
		} else {
			delete(h.deviceRefs, v.Key)
		}
	}
}

func (h *History) pop(t int) (Frame, []peakRate) {
	f := h.tiers[t][0]
	h.readings -= len(f.Values)
	h.indexDevices(f, -1)
	h.tiers[t][0] = Frame{}
	h.tiers[t] = h.tiers[t][1:]
	p := h.peaks[f.Start]
	delete(h.peaks, f.Start)
	return f, p
}

func (h *History) push(t int, f Frame) { h.insert(t, f, nil) }
func (h *History) insert(t int, f Frame, p []peakRate) {
	rows := h.tiers[t]
	step := steps[len(h.tiers)-1-t]
	// Raw frames only append. Only a rollup can replace the previous row.
	from := len(rows)
	if step != 0 && from > 0 {
		from--
		h.indexDevices(rows[from], -1)
		h.readings -= len(rows[from].Values)
	}
	if h.protected(f.Start) {
		rows = append(rows, roll(nil, h.peaks, f, p, step)...)
	} else {
		rows = roll(rows, h.peaks, f, p, step)
	}
	for _, r := range rows[from:] {
		h.indexDevices(r, 1)
		h.readings += len(r.Values)
	}
	h.tiers[t] = rows
}

// Read the pending and uncertain fences before the durable watermark:
// the writer publishes a replacement before releasing either fence.
func (h *History) protected(t int64) bool {
	if t == h.restoreBoundary || t == h.pending.Load() || t == h.uncertain.Load() || t == h.replayEnd.Load() {
		return true
	}
	durable := h.durable.Load()
	if t == durable {
		return true
	}
	if !h.live || t < durable {
		return false
	}
	return t%hour == 0 || t%shardWidth == 0 && t/hour*hour+hour == h.shardEnd.Load()
}

func (h *History) promote(t int) {
	f, p := h.pop(t)
	h.insert(t-1, f, p)
}

// Expiry wins at a coincident tier transition. In particular, retain the
// full minute straddling a one-day cutoff until trim has its denominator.
func (h *History) ageLevel(end, now int64) int {
	level := 0
	for level < len(h.tiers)-1 && ages[level] < h.retention && end <= now-ages[level] {
		level++
	}
	return level
}

func (h *History) age(now int64) {
	for t := len(h.tiers) - 1; t > 0; t-- {
		level := len(h.tiers) - 1 - t
		if ages[level] >= h.retention {
			break
		}
		cut := now - ages[level]
		for len(h.tiers[t]) > 0 && h.tiers[t][0].End <= cut {
			h.promote(t)
		}
	}
	h.trim(now)
}

// Always slice the original bucket, not its already rounded remainder.
// Device counters may have a shorter byte domain than the shared frame.
// Keep the column order intact for the peak index and frozen snapshots.
func (h *History) retainedTail(cut int64) Frame {
	f := h.retentionBase
	values := make([]Value, len(f.Values))
	for i, v := range f.Values {
		start := f.Start
		if strings.HasPrefix(v.Key, "d:") {
			start = counterStart(f, h.entities[v.Key].First)
		}
		duration := f.End - start
		values[i] = Value{v.Key, v.part(max(cut, start)-start, duration, duration)}
	}
	return Frame{cut, f.End, f.Clients, values}
}

func (h *History) trim(now int64) {
	cut := now - h.retention
	h.reduce(cut)
	if h.retentionBase.End <= cut {
		h.retentionBase = Frame{}
	}
	for _, rows := range h.orderedTiers() {
		if len(rows) == 0 {
			continue
		}
		f := rows[0]
		if f.Start >= cut {
			return
		}
		if h.retentionBase.End != f.End {
			h.retentionBase = f
		}
		row := h.retainedTail(cut)
		p := h.peaks[f.Start]
		delete(h.peaks, f.Start)
		if len(p) > 0 {
			h.peaks[cut] = within(p, row)
		}
		rows[0] = row
		return
	}
}

// Retire whole frames before deciding whether a physical column is still
// referenced. Partial frames keep their references until the last byte expires.
func (h *History) expireFrames(cut int64) int {
	for len(h.reserve) > 0 && h.reserve[0].End <= max(h.durable.Load(), cut) {
		h.dropReserve()
	}
	n := 0
	for t := range h.tiers {
		for len(h.tiers[t]) > 0 && h.tiers[t][0].End <= cut {
			h.pop(t)
		}
		n += len(h.tiers[t])
	}
	return n
}

// Loading may still append to the first rollup. Finish it before clipping.
func (h *History) reduce(cut int64) {
	n := h.expireFrames(cut)
	for h.readings > h.readingLimit || n > h.frameLimit {
		h.limited = true
		// Try coarsening before eviction. Even a lone frame can join a previous bucket.
		moved := false
		for t := 1; t < len(h.tiers); t++ {
			if len(h.tiers[t]) == 0 {
				continue
			}
			before := len(h.tiers[t-1])
			h.promote(t)
			n += len(h.tiers[t-1]) - before - 1
			moved = true
			break
		}
		if !moved {
			// A failed checkpoint may have released its boundary during promotion.
			held := h.protected(h.tiers[0][0].End)
			if rows := h.tiers[0]; !held && len(rows) > 1 {
				x, y := rows[0], rows[1]
				step := steps[len(h.tiers)-1]
				if x.End == y.Start && bucketStart(x.Start, step) == bucketStart(y.Start, step) && sameCoverage(x, y) {
					p := h.peaks[y.Start]
					delete(h.peaks, y.Start)
					merged := roll([]Frame{x}, h.peaks, y, p, step)[0]
					h.indexDevices(x, -1)
					h.indexDevices(y, -1)
					h.indexDevices(merged, 1)
					h.readings += len(merged.Values) - len(x.Values) - len(y.Values)
					rows[0] = Frame{}
					rows[1] = merged
					h.tiers[0] = rows[1:]
					n--
					continue
				}
			}
			f, p := h.pop(0)
			if held && h.live && f.End > h.durable.Load() && len(f.Values) <= maxEntities+1 {
				if len(h.reserve) >= int(hour/shardWidth) {
					h.dropReserve()
				}
				h.indexDevices(f, 1)
				h.reserve = append(h.reserve, f)
				h.peaks[f.Start] = p
			}
			n--
		}
	}
}

func (h *History) dropReserve() {
	h.indexDevices(h.reserve[0], -1)
	delete(h.peaks, h.reserve[0].Start)
	h.reserve[0] = Frame{}
	h.reserve = h.reserve[1:]
}

func (h *History) add(f Frame) bool {
	duration := h.sampleDuration
	h.sampleDuration = 0
	if f.Start < h.last() || f.Start >= f.End || !validSampleSpan(f.End-f.Start, duration) {
		return false
	}
	if f.Clients {
		for _, v := range f.Values {
			if !strings.HasPrefix(v.Key, "d:") {
				continue
			}
			if e, ok := h.entities[v.Key]; ok && (e.First == 0 || f.Start < e.First) {
				e.First = earlierEvidence(e.discovery(), f.Start)
				h.entities[v.Key] = e
			}
		}
	}
	h.live = true
	f.Values = slices.Clone(f.Values)
	sort.Slice(f.Values, func(i, j int) bool { return f.Values[i].Key < f.Values[j].Key })
	if !(duration > 0) || math.IsInf(duration, 1) {
		duration = float64(f.End - f.Start)
	}
	h.latestTiming = sampleTiming{f.Start, f.End, duration}
	h.latestFailed = false
	h.insert(len(h.tiers)-1, f, sampleRates(f, duration))
	h.age(f.End)
	return true
}

// orderedTiers is the read view for consumers which need cancellable
// iteration. The temporary, immutable reserve precedes normal retention.
func (h *History) orderedTiers() [][]Frame {
	if len(h.reserve) == 0 {
		return h.tiers
	}
	return append([][]Frame{h.reserve}, h.tiers...)
}

func (h *History) visit(start, end int64, fn func(Frame)) {
	for _, tier := range h.orderedTiers() {
		i := sort.Search(len(tier), func(i int) bool { return tier[i].End > start })
		for ; i < len(tier) && tier[i].Start < end; i++ {
			fn(tier[i])
		}
	}
}

type Query struct {
	From   int64  `json:"from"`
	To     int64  `json:"to"`
	Target string `json:"target"`
}

type Row struct {
	Entity
	Bytes
	Icon           string  `json:"icon,omitempty"`
	Recent         Bytes   `json:"recent"`
	CurrentSeconds float64 `json:"currentSeconds"`
}
type Status struct {
	Router        string   `json:"router"`
	WAN           string   `json:"wan"`
	LAN           string   `json:"lan"`
	DeviceError   string   `json:"deviceError,omitempty"`
	Relays        []string `json:"relays,omitempty"`
	IgnoredRelays int      `json:"ignoredRelays,omitempty"`
	StoreError    string   `json:"storeError,omitempty"`
	Offload       bool     `json:"hardwareOffload,omitempty"`
	Saved         int64    `json:"saved"`
	DiskBytes     int64    `json:"diskBytes"`
	DiskLimit     int64    `json:"diskLimit"`
	MemoryLimit   bool     `json:"limited,omitempty"`
	Days          int      `json:"days"`
}
type Result struct {
	Status
	Events *[]Event `json:"events,omitempty"` // dashboard only, present even for an empty window
	Query
	Now            int64      `json:"now"`
	First          int64      `json:"first"`
	Last           int64      `json:"last"`
	Step           int64      `json:"step"`
	Resolution     int64      `json:"resolution"`
	Covered        int64      `json:"covered"`
	ClientSeconds  int64      `json:"clientSeconds"`
	CurrentSeconds float64    `json:"currentSeconds"`
	Total          Bytes      `json:"total"`
	Recent         Bytes      `json:"recent"`
	Series         [][5]int64 `json:"series"` // start, end, down, up, observed seconds
	Rows           []Row      `json:"rows"`
}

func chartStep(span, resolution int64) int64 {
	for _, s := range []int64{5, 10, 15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 10800, 21600, 43200, 86400, 172800} {
		if s >= resolution && span <= s*180 {
			return s
		}
	}
	return max(day*2, resolution)
}

func (h *History) query(q Query, status Status, now int64) (Result, error) {
	return h.queryContext(context.Background(), q, status, now, nil)
}

func (h *History) queryContext(ctx context.Context, q Query, status Status, now int64, idx *dashboardIndex) (Result, error) {
	last := h.last()
	if q.To == 0 {
		q.To = last
		if last == 0 {
			q.To = now
		}
	}
	if q.From < 0 {
		q.From += q.To
	}
	if q.From < 1 || q.To <= q.From || q.To-q.From > day*93 || q.To > now+day || len(q.Target) > 64 {
		return Result{}, errors.New("invalid_time")
	}
	if q.Target != "wan" && q.Target != "devices" {
		if _, ok := h.entities[q.Target]; !ok {
			return Result{}, errors.New("unknown_target")
		}
	}
	if idx != nil {
		if err := idx.fallback(ctx, h, q); err != nil {
			return Result{}, err
		}
	}
	r := Result{Query: q, Status: status, Now: now, First: h.first(), Last: last, Resolution: sampleSeconds, Rows: []Row{}}
	r.MemoryLimit = h.limited
	rows := make(map[string]*Row, len(h.entities))
	var undiscovered map[string]bool
	for k, e := range h.entities {
		if k != "wan" {
			rows[k] = &Row{Entity: e}
			if idx != nil && idx.first[k] >= q.To {
				if undiscovered == nil {
					undiscovered = make(map[string]bool)
				}
				undiscovered[k] = true
			}
		}
	}
	// Do not manufacture zeros before installation, or inflate speeds across
	// reboots. Clip only the graph domain, never the requested totals.
	lo, hi := max(q.From, r.First), min(q.To, last)
	if hi <= lo {
		lo = q.From
		hi = q.To
	}
	h.visit(q.From, q.To, func(f Frame) { r.Resolution = max(r.Resolution, f.End-f.Start) })
	r.Step = chartStep(hi-lo, r.Resolution)
	monthly := r.Resolution > 2*day
	if monthly {
		r.Step = 31 * day
	}
	r.Series = make([][5]int64, 0, (hi-lo)/r.Step+2)
	for a := lo; a < hi; {
		z := (a/r.Step + 1) * r.Step
		if monthly {
			d := time.Unix(a, 0).UTC()
			z = time.Date(d.Year(), d.Month()+1, 1, 0, 0, 0, 0, time.UTC).Unix()
		}
		z = min(hi, z)
		r.Series = append(r.Series, [5]int64{a, z})
		a = z
	}
	clients := q.Target == "devices" || strings.HasPrefix(q.Target, "d:")
	// Dense frames are sorted by physical key. Reuse each column's identity
	// only while its key matches. Sparse and re-ordered frames fall back to
	// normal lookup without sharing any mutable state between requests.
	type column struct {
		physical string
		row      *Row
		selected bool
		first    int64
	}
	var small [64]column
	columns := small[:]
	allDevices := q.Target == "devices"
	point := 0
	h.visit(q.From, q.To, func(f Frame) {
		if ctx.Err() != nil {
			return
		}
		visible := clients && f.Clients
		evidence := f.End
		a, z := max(q.From, f.Start), min(q.To, f.End)
		for r.Series[point][1] <= a {
			point++
		}
		if f.Clients {
			r.ClientSeconds += z - a
		}
		var selected, selectedRecent Bytes
		var elapsed float64
		recent := !h.latestFailed && f.End == last && q.To >= last && now >= last && now-last <= sampleSeconds*3
		if recent {
			// A short rollup can end at the live sample's timestamp but
			// contains more bytes than that sample alone.
			if t := h.latestTiming; t.start == f.Start && t.end == f.End && t.seconds > 0 {
				elapsed = t.seconds
			}
			recent = validSampleSpan(f.End-f.Start, elapsed)
		}
		if recent {
			if elapsed == 0 {
				elapsed = float64(f.End - f.Start)
			}
			if f.Clients {
				for key, row := range rows {
					if row.Role == "device" && (idx == nil || idx.first[key] < f.End && idx.first[key] < q.To) {
						row.CurrentSeconds = elapsed
					}
				}
			}
		}
		if len(f.Values) > len(columns) {
			columns = make([]column, max(len(f.Values), len(h.entities)+1, 2*len(columns)))
		}
		split := r.Series[point][1] < z
		for i, v := range f.Values {
			c := &columns[i]
			if c.physical != v.Key {
				key := v.Key
				if idx != nil && len(idx.owner) > 0 {
					if owner := idx.owner[key]; owner != "" {
						key = owner
					}
				}
				*c = column{v.Key, rows[key], (key == q.Target && !allDevices) || (allDevices && strings.HasPrefix(key, "d:")), 0}
				if idx != nil && strings.HasPrefix(v.Key, "d:") {
					c.first = idx.physical[v.Key].First
				}
			}
			start := counterStart(f, c.first)
			x := max(a, start)
			if x >= z {
				continue
			}
			if len(undiscovered) != 0 {
				key := v.Key
				if owner := idx.owner[key]; owner != "" {
					key = owner
				}

				// A raw counter can precede an end-of-frame discovery.
				delete(undiscovered, key)
			}
			// Clip per entity first, including integer rounding, so that the
			// device breakdown, graph and CSV always agree exactly.
			clipped := v.Bytes
			if x != start || z != f.End {
				clipped = v.part(x-start, z-start, f.End-start)
			}
			if row := c.row; row != nil {
				row.add(clipped)
				if recent {
					row.Recent.add(v.Bytes)
					row.CurrentSeconds = elapsed
				}
			}
			if c.selected {
				evidence = min(evidence, start)
				selected.add(clipped)
				if recent {
					selectedRecent.add(v.Bytes)
				}
				visible = true
				// Most frames fit entirely in one point. For frames that span
				// a boundary, slice the original integers independently for
				// every member, never a rounded or merged subtotal.
				if split {
					for i, at := point, x; at < z; i++ {
						p := &r.Series[i]
						if p[1] <= at {
							continue
						}
						end := min(z, p[1])
						part := v.part(at-start, end-start, f.End-start)
						p[2] += int64(part.Down)
						p[3] += int64(part.Up)
						at = end
					}
				}
			}
		}
		if !visible {
			return
		}
		// Only infer an idle device after discovery. A measured member
		// counter is direct evidence even if discovery came at frame end.
		if idx != nil && !allDevices {
			a = max(a, min(evidence, idx.first[q.Target]))
			if a >= z {
				return
			}
			for r.Series[point][1] <= a {
				point++
			}
		}
		if recent {
			r.Recent = selectedRecent
			r.CurrentSeconds = elapsed
		}
		r.Covered += z - a
		r.Total.add(selected)
		if p := &r.Series[point]; p[1] >= z {
			if !split {
				p[2] += int64(selected.Down)
				p[3] += int64(selected.Up)
			}
			p[4] += z - a
			return
		}
		for i := point; a < z; i++ {
			p := &r.Series[i]
			end := min(z, p[1])
			p[4] += end - a
			a = end
		}
	})
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	for _, row := range rows {
		if undiscovered[row.Key] {
			continue
		}
		if row.Present || row.Up+row.Down > 0 || row.Key == q.Target || (row.Seen >= q.From && row.Seen <= q.To) {
			r.Rows = append(r.Rows, *row)
		}
	}
	sort.Slice(r.Rows, func(i, j int) bool {
		a, b := r.Rows[i], r.Rows[j]
		if a.Up+a.Down != b.Up+b.Down {
			return a.Up+a.Down > b.Up+b.Down
		}
		return a.Key < b.Key
	})
	return r, nil
}

func combine(dst []Frame, f Frame, step int64) []Frame {
	return roll(dst, make(map[int64][]peakRate), f, nil, step)
}
