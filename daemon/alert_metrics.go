package main

import (
	"context"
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
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location()).Unix()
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
	for _, d := range devices {
		if d.Archived || d.Key != target && "g:"+d.Group != target {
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

func (e *alertEval) bin(key string, start, end int64) alertBin {
	span := alertSpan{key, start, end}
	if v, ok := e.cache[span]; ok {
		return v
	}
	var v alertBin
	if e.h != nil {
		for _, tier := range e.h.tiers {
			for i := len(tier) - 1; i >= 0; i-- {
				f := tier[i]
				if f.End <= start {
					break
				}
				if i%128 == 0 && e.ctx.Err() != nil {
					return alertBin{}
				}
				b, n := e.meters[key].sum(f, start, end)
				v.b.add(b)
				v.seconds += n
			}
		}
	}
	e.cache[span] = v
	return v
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
		if !s.Valid || s.Seconds <= 0 || t-s.End > 30 {
			return 0, false
		}
		b, n := m.sum(s.Frame, s.Start, s.End)
		return alertAmount(b, c.Direction) / s.Seconds, n > 0
	case "bytes":
		v := e.bin(key, alertStart(e.t, c.Window), t)
		return alertAmount(v.b, c.Direction), v.seconds > 0
	case "deviation":
		v, p := e.bin(key, t-3600, t), e.bin(key, t-7200, t-3600)
		base := alertAmount(p.b, c.Direction)
		if v.seconds < 3240 || p.seconds < 3240 || base == 0 {
			return 0, false
		}
		return 100 * (alertAmount(v.b, c.Direction)*float64(p.seconds)/(base*float64(v.seconds)) - 1), true
	default:
		v, ok := e.signals[c.Metric]
		return v, ok
	}
}
func (e *alertEval) match(q alertRule) (bool, bool) {
	known := true
	for _, c := range q.Conditions {
		v, ok := e.value(q.Target, c)
		if !ok {
			known = false
			continue
		}
		if (v >= c.Threshold) == q.Any {
			return q.Any, true
		}
	}
	return !q.Any, known
}
func (a *alertEngine) step(r *Runtime, q alertRule, t int64, yes, known bool) {
	s := a.States[q.ID]
	gap := int64(30)
	if q.slow {
		gap = 150
	}
	if !s.Active && (t < s.Seen || t-s.Seen > gap) {
		s.Hits = 0
		s.Since = 0
	}
	s.Seen = t
	if !known || !yes {
		if known && s.Active {
			a.record(r, q, q.Target, t, &s, true)
			s.Active = false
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
			a.record(r, q, q.Target, t, &s, false)
		}
	}
	a.States[q.ID] = s
}
func (a *alertEngine) evaluate(ctx context.Context, r *Runtime, s Sample, slow bool) {
	a.Lock()
	cfg, gen := a.cfg, a.generation
	t := r.now().Unix()
	var rules []alertRule
	for _, q := range cfg.Rules {
		if !q.Enabled || q.pulse {
			continue
		}
		if q.slow == slow {
			rules = append(rules, q)
		} else if !slow && (t >= a.next || t+60 < a.next) {
			a.next = t + 60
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
	e := alertEval{ctx: ctx, t: time.Unix(t, 0).In(cfg.loc), signals: r.Signals(), devices: r.Devices(), sample: s, meters: map[string]alertMeter{}, cache: map[alertSpan]alertBin{}}
	if slow {
		e.h = r.History()
	}
	for _, q := range rules {
		yes, known := e.match(q)
		a.Lock()
		if gen != a.generation || ctx.Err() != nil {
			a.Unlock()
			return
		}
		wasActive := a.States[q.ID].Active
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
			a.evaluate(ctx, r, r.Latest(), true)
		}
	}
}
