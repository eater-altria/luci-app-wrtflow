package main

import (
	"context"
	"math"
	"math/big"
	"slices"
	"strings"
	"time"
)

func alertStart(t time.Time, w string) int64 {
	y, m, d := t.Date()
	switch w {
	case "week":
		d -= (int(t.Weekday()) + 6) % 7
	case "month":
		d = 1
	case "24h":
		return t.Unix() - 86400
	case "30d":
		return t.Unix() - 30*86400
	}
	// Normalize a week crossing a month in UTC before resolving local time.
	// A zone may skip or repeat midnight. Find the first second of the date.
	date := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	y, m, d = date.Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, t.Location())
	atOrAfter := func(at int64) bool {
		yy, mm, dd := time.Unix(at, 0).In(t.Location()).Date()
		return yy > y || yy == y && (mm > m || mm == m && dd >= d)
	}
	if atOrAfter(start.Unix()) && !atOrAfter(start.Unix()-1) {
		return start.Unix()
	}
	lo, hi := date.Unix()-36*3600, date.Unix()+36*3600
	for lo < hi {
		mid := lo + (hi-lo)/2
		if atOrAfter(mid) {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return lo
}

type alertMeter struct {
	keys    map[string]bool
	offline int
	wan     bool
}

func alertMembers(target string, devices []DeviceInfo) alertMeter {
	m := alertMeter{map[string]bool{}, -1, target == "wan"}
	if m.wan {
		m.keys["wan"] = true
		return m
	}
	// A stored MAC stays the rule and history key. Resolve its current
	// logical device for this evaluation only, so splits take effect too.
	group, grouped := strings.CutPrefix(target, "g:")
	for _, d := range devices {
		if d.Archived {
			continue
		}
		if grouped {
			if group == "" || d.Group != group {
				continue
			}
		} else if d.Key != target && !slices.Contains(d.Members, target) {
			continue
		}
		m.keys[d.Key] = true
		for _, k := range d.Members {
			m.keys[k] = true
		}
		switch d.State {
		case "offline":
			m.offline = 1
		case "online":
			m.offline = 0
		}
		if !grouped {
			break
		}
	}
	return m
}
func (m alertMeter) sum(f Frame, start, end int64) (Bytes, int64) {
	lo, hi := max(start, f.Start), min(end, f.End)
	if lo >= hi || len(m.keys) == 0 || !m.wan && !f.Clients {
		return Bytes{}, 0
	}
	var b Bytes
	known := !m.wan
	for _, v := range f.Values {
		if m.keys[v.Key] {
			known = true
			b.add(v.Bytes.part(lo-f.Start, hi-f.Start, f.End-f.Start))
		}
	}
	if !known {
		return Bytes{}, 0
	}
	return b, hi - lo
}
func alertAmount(b Bytes, dir string) float64 {
	if dir == "up" {
		return float64(b.Up)
	}
	if dir == "down" {
		return float64(b.Down)
	}
	return float64(b.Up) + float64(b.Down)
}

type alertBin struct {
	b       Bytes
	seconds int64
}
type alertSpan struct {
	target     string
	start, end int64
}
type alertEval struct {
	ctx     context.Context
	h       *History
	t       time.Time
	sample  Sample
	signals map[string]float64
	devices []DeviceInfo
	meters  map[string]alertMeter
	cache   map[alertSpan]alertBin
}

// Each interval walks the history once, regardless of the number of targets.
func (e *alertEval) aggregate(rules []alertRule) {
	t := e.t.Unix()
	windows := map[[2]int64]map[string]bool{}
	for _, q := range rules {
		if _, ok := e.meters[q.Target]; !ok {
			e.meters[q.Target] = alertMembers(q.Target, e.devices)
		}
		add := func(lo, hi int64) {
			w := [2]int64{lo, hi}
			if windows[w] == nil {
				windows[w] = map[string]bool{}
			}
			windows[w][q.Target] = true
		}
		for _, c := range q.Conditions {
			switch c.Metric {
			case "bytes":
				add(alertStart(e.t, c.Window), t)
			case "deviation":
				add(t-7200, t-3600)
				add(t-3600, t)
			}
		}
	}
	for w, targets := range windows {
		e.aggregateWindow(targets, w[0], w[1])
	}
}
func (e *alertEval) aggregateWindow(targets map[string]bool, start, end int64) {
	// A physical counter can extend the catalog lifetime within this
	// frame. Aggregate all matching members before counting its coverage.
	type windowBin struct {
		alertBin
		first, coveredFrom int64
	}
	byKey := map[string][]*windowBin{}
	bins := map[string]*windowBin{}
	var clients []*windowBin
	for target := range targets {
		bin := new(windowBin)
		bins[target] = bin
		m := e.meters[target]
		for key := range m.keys {
			byKey[key] = append(byKey[key], bin)
		}
		if m.wan || len(m.keys) == 0 || e.h == nil {
			continue
		}
		for _, device := range e.devices {
			if !device.Archived && m.keys[device.Key] {
				bin.first = earlierEvidence(bin.first, device.First)
			}
		}
		if bin.first == 0 {
			for key := range m.keys {
				bin.first = earlierEvidence(bin.first, e.h.entities[key].First)
			}
		}
		clients = append(clients, bin)
	}
	if e.h != nil && len(byKey) > 0 {
		for _, tier := range e.h.orderedTiers() {
			for i := len(tier) - 1; i >= 0; i-- {
				f := tier[i]
				if f.End <= start {
					break
				}
				if i%128 == 0 && e.ctx.Err() != nil {
					return
				}
				lo, hi := max(start, f.Start), min(end, f.End)
				if lo >= hi {
					continue
				}
				if f.Clients {
					for _, c := range clients {
						c.coveredFrom = max(lo, c.first)
					}
				}
				for _, v := range f.Values {
					dest := byKey[v.Key]
					if len(dest) == 0 || !f.Clients && v.Key != "wan" {
						continue
					}
					at := f.Start
					if v.Key != "wan" {
						at = counterStart(f, e.h.entities[v.Key].First)
					}
					x := max(lo, at)
					if x >= hi {
						continue
					}
					b := v.Bytes.part(x-at, hi-at, f.End-at)
					for _, bin := range dest {
						bin.b.add(b)
						if v.Key == "wan" {
							bin.seconds += hi - lo
						} else if x < bin.coveredFrom {
							bin.coveredFrom = x
						}
					}
				}
				if f.Clients {
					for _, c := range clients {
						c.seconds += max(int64(0), hi-c.coveredFrom)
					}
				}
			}
		}
	}
	for target, bin := range bins {
		e.cache[alertSpan{target, start, end}] = bin.alertBin
	}
}
func (e *alertEval) bin(key string, start, end int64) alertBin {
	span := alertSpan{key, start, end}
	if _, ok := e.cache[span]; !ok {
		e.aggregateWindow(map[string]bool{key: true}, start, end)
	}
	return e.cache[span]
}

// Keep integer byte and coverage products exact until the final percentage.
func alertWeighted(b Bytes, dir string, seconds int64) *big.Int {
	n := new(big.Int)
	if dir != "up" {
		n.SetUint64(b.Down)
	}
	if dir != "down" {
		n.Add(n, new(big.Int).SetUint64(b.Up))
	}
	return n.Mul(n, big.NewInt(seconds))
}

// Each deviation condition uses the two bins already aggregated for its
// target. A missing rate differs from a measured idle hour.
type alertBaseline struct {
	Direction       string   `json:"direction"`
	CurrentSeconds  int64    `json:"currentSeconds"`
	PreviousSeconds int64    `json:"previousSeconds"`
	CurrentRate     *float64 `json:"currentRate,omitempty"`
	PreviousRate    *float64 `json:"previousRate,omitempty"`
	ChangePct       *float64 `json:"changePct,omitempty"`
	Reason          string   `json:"reason,omitempty"`
}

func (b alertBaseline) value() (float64, bool) {
	if b.ChangePct == nil {
		return 0, false
	}
	return *b.ChangePct, true
}

func (e *alertEval) deviation(key, dir string) alertBaseline {
	t := e.t.Unix()
	v, p := e.bin(key, t-3600, t), e.bin(key, t-7200, t-3600)
	b := alertBaseline{Direction: dir, CurrentSeconds: v.seconds, PreviousSeconds: p.seconds}
	if v.seconds > 0 {
		rate := alertAmount(v.b, dir) / float64(v.seconds)
		b.CurrentRate = &rate
	}
	if p.seconds > 0 {
		rate := alertAmount(p.b, dir) / float64(p.seconds)
		b.PreviousRate = &rate
	}
	base := alertWeighted(p.b, dir, v.seconds)
	switch {
	case v.seconds < 3240 || p.seconds < 3240:
		b.Reason = "coverage"
	case base.Sign() == 0:
		b.Reason = "zero_base"
	default:
		delta := alertWeighted(v.b, dir, p.seconds)
		delta.Sub(delta, base).Mul(delta, big.NewInt(100))
		pct, _ := new(big.Rat).SetFrac(delta, base).Float64()
		b.ChangePct = &pct
	}
	return b
}

func (e *alertEval) value(key string, c alertCondition) (float64, bool) {
	m, ok := e.meters[key]
	if !ok {
		m = alertMembers(key, e.devices)
		e.meters[key] = m
	}
	t := e.t.Unix()
	switch c.Metric {
	case "offline":
		return float64(m.offline), m.offline >= 0
	case "rate":
		s := e.sample
		if !s.Valid || s.Seconds <= 0 || s.End > t || t-s.End > 30 {
			return 0, false
		}
		b, n := m.sum(s.Frame, s.Start, s.End)
		return alertAmount(b, c.Direction) / s.Seconds, n > 0
	case "bytes":
		v := e.bin(key, alertStart(e.t, c.Window), t)
		return alertAmount(v.b, c.Direction), v.seconds > 0
	case "deviation":
		return e.deviation(key, c.Direction).value()
	default:
		v, ok := e.signals[c.Metric]
		return v, ok && !math.IsNaN(v) && !math.IsInf(v, 0)
	}
}
func (e *alertEval) match(q alertRule) (bool, bool) {
	yes, known, _, _ := e.matchEvidence(q)
	return yes, known
}
func (e *alertEval) matchEvidence(q alertRule) (bool, bool, string, []alertBaseline) {
	var baselines []alertBaseline
	missing := false
	if q.Target != "wan" {
		m, ok := e.meters[q.Target]
		if !ok {
			m = alertMembers(q.Target, e.devices)
			e.meters[q.Target] = m
		}
		missing = len(m.keys) == 0
	}
	// Collect every condition even when an earlier AND clause fails.
	for _, c := range q.Conditions {
		if c.Metric != "deviation" {
			continue
		}
		b := alertBaseline{Direction: c.Direction, Reason: "target"}
		if !missing {
			b = e.deviation(q.Target, c.Direction)
		}
		baselines = append(baselines, b)
	}
	if missing {
		return false, false, "", baselines
	}
	index := 0
	known, yes := true, false
	var local, global, mixed bool
	for _, c := range q.Conditions {
		isGlobal := c.global()
		mixed = mixed || isGlobal
		var v float64
		var ok bool
		if c.Metric == "deviation" {
			v, ok = baselines[index].value()
			index++
		} else {
			v, ok = e.value(q.Target, c)
		}
		if !ok {
			known = false
			continue
		}
		if v < c.Threshold {
			if !q.Any {
				return false, true, "", baselines
			}
			continue
		}
		yes = true
		global = global || isGlobal
		local = local || !isGlobal
	}
	if !known && (!q.Any || !yes) {
		return false, false, "", baselines
	}
	evidence := ""
	if q.Target != "wan" && mixed && yes {
		scope := "设备"
		if strings.HasPrefix(q.Target, "g:") {
			scope = "组"
		}
		switch {
		case global && local:
			evidence = "全局和" + scope + "条件满足"
		case global:
			evidence = "仅全局条件满足"
		default:
			evidence = "仅" + scope + "条件满足"
		}
	}
	return yes, true, evidence, baselines
}
func (a *alertEngine) step(r *Runtime, q alertRule, t int64, yes, known bool) {
	s := a.States[q.ID]
	gap := int64(30)
	if q.slow {
		gap = 150
	}
	// Calendar quotas start a new streak at their local boundary. Existing
	// incidents still need a known negative observation to recover.
	reset := t < s.Seen || t-s.Seen > gap
	if !s.Active && s.Hits > 0 && q.slow && !reset {
		for _, c := range q.Conditions {
			if c.Metric == "bytes" && (c.Window == "day" || c.Window == "week" || c.Window == "month") && s.Seen < alertStart(time.Unix(t, 0).In(a.cfg.loc), c.Window) {
				reset = true
				break
			}
		}
	}
	if !s.Active && reset {
		s.Hits = 0
		s.Since = 0
	}
	s.Seen = t
	if !known || !yes {
		if known && s.Active {
			a.record(r, q, q.Target, t, &s, true)
			s.Active = false
			s.IncidentRef = ""
			s.Ack = false
		}
		if !s.Active {
			s.Hits = 0
			s.Since = 0
		}
	} else if !s.Active {
		if s.Hits == 0 {
			s.Since = t
		}
		s.Hits = min(720, s.Hits+1)
		if s.Hits >= q.Count && t-s.Since >= q.Duration {
			s.Active = true
			s.IncidentRef = configNonce()
			a.record(r, q, q.Target, t, &s, false)
		}
	}
	a.States[q.ID] = s
}

// Check both before expensive aggregation and at commit, since a parallel
// evaluation may have consumed this observation while we were unlocked.
func (s alertState) duplicate(slow bool, t int64, sample Sample) bool {
	if t < s.Seen {
		return false
	}
	if slow {
		return s.Seen > 0 && t-s.Seen < 60
	}
	// Older snapshots can retain a pre-rollback sample beyond Seen.
	return s.SampleEnd <= s.Seen && sample.Valid && sample.End > 0 && sample.End <= t && s.SampleEnd >= sample.End
}

// Runtime publishes immutable samples and device lists. Signals returns
// a private copy. Keep only the most recent pending observation.
type alertObservation struct {
	at      int64
	sample  Sample
	devices []DeviceInfo
	signals map[string]float64
}

func (a *alertEngine) evaluate(ctx context.Context, r *Runtime, s Sample, slow bool) {
	a.evaluateObservation(ctx, r, s, slow, false)
}
func (a *alertEngine) evaluateObservation(ctx context.Context, r *Runtime, s Sample, slow, queued bool) {
	a.Lock()
	cfg, gen := a.cfg, a.generation
	t := r.now().Unix()
	var obs *alertObservation
	if slow {
		obs = a.scheduled
		if obs != nil {
			t, s = obs.at, obs.sample
		} else if queued {
			// Rules changed while the worker was waking up.
			a.Unlock()
			return
		}
	}
	var rules []alertRule
	for _, q := range cfg.Rules {
		if !q.Enabled || q.pulse {
			continue
		}
		if q.slow == slow {
			if a.States[q.ID].duplicate(slow, t, s) {
				continue
			}
			rules = append(rules, q)
		} else if !slow && (t >= a.next || t+60 < a.next) {
			a.next = t + 60
			obs = &alertObservation{t, s, r.Devices(), r.Signals()}
			a.scheduled = obs
			select {
			case a.work <- struct{}{}:
			default:
			}
		}
	}
	a.Unlock()
	if len(rules) == 0 {
		return
	}
	if obs == nil {
		obs = &alertObservation{t, s, r.Devices(), r.Signals()}
	}
	e := alertEval{ctx: ctx, t: time.Unix(t, 0).In(cfg.loc), signals: obs.signals, devices: obs.devices, sample: s, meters: map[string]alertMeter{}, cache: map[alertSpan]alertBin{}}
	if slow {
		h, _, err := r.View(ctx)
		if err != nil {
			return
		}
		e.h = h
		e.aggregate(rules)
	}
	for _, q := range rules {
		yes, known, evidence, baselines := e.matchEvidence(q)
		q.evidence = evidence
		a.Lock()
		if gen != a.generation || ctx.Err() != nil {
			a.Unlock()
			return
		}
		state := a.States[q.ID]
		if state.duplicate(slow, t, s) {
			a.Unlock()
			continue
		}
		if slow {
			state.Baselines = baselines
			a.States[q.ID] = state
		} else if s.Valid && s.End > 0 && s.End <= t {
			state.SampleEnd = s.End
			a.States[q.ID] = state
		} else if t < state.Seen || state.SampleEnd > state.Seen {
			// step advances Seen even when this observation has no usable frame.
			state.SampleEnd = 0
			a.States[q.ID] = state
		}
		wasActive := state.Active
		a.step(r, q, t, yes, known)
		if wasActive != a.States[q.ID].Active {
			a.publish(r)
		}
		a.Unlock()
	}
}
func (a *alertEngine) sample(r *Runtime, s Sample) { a.evaluate(context.Background(), r, s, false) }
func (a *alertEngine) run(ctx context.Context, r *Runtime) {
	done := make(chan struct{})
	go func() { defer close(done); a.deliver(ctx, r, alertSenders) }()
	defer func() { <-done }()
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.work:
			a.evaluateObservation(ctx, r, Sample{}, true, true)
		}
	}
}
