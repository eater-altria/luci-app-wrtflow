package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// Implemented by histories with the F01 peak index. Legacy histories still
// provide frame means, but cannot reconstruct missing sample peaks.
type devicePeakIndex interface {
	peak(from, to int64, key string) (float64, float64, int64, int64)
}

type devicePeak struct {
	Rate    float64 `json:"rate"`
	At      int64   `json:"at"`
	Seconds int64   `json:"seconds,omitempty"`
}

func deviceFrameMax(best *devicePeak, rate float64, at, seconds int64) *devicePeak {
	if best == nil || rate > best.Rate {
		return &devicePeak{rate, at, seconds}
	}
	return best
}

type devicePeriod struct {
	FrameDown    *devicePeak `json:"frameDown,omitempty"`
	FrameUp      *devicePeak `json:"frameUp,omitempty"`
	MeasuredDown *devicePeak `json:"measuredDown,omitempty"`
	MeasuredUp   *devicePeak `json:"measuredUp,omitempty"`
	Bytes
	Seconds int64    `json:"seconds"`
	Peak    float64  `json:"peak,omitempty"`
	PeakAt  int64    `json:"peakAt,omitempty"`
	Share   *float64 `json:"sharePct,omitempty"`
	Rank    int      `json:"rank,omitempty"`
}

func (b *deviceBook) read(ctx context.Context, r *Runtime, op string, raw json.RawMessage) (any, error) {
	now := r.now().Unix()
	if op == "list" {
		if decodeArgs(raw, &struct{}{}) != nil {
			return nil, errInvalid
		}
		b.Lock()
		defer b.Unlock()
		return map[string]any{"devices": b.inventory(now, true, true), "full": len(b.records) >= deviceCapacity}, nil
	}
	if op != "detail" {
		return nil, errMethod
	}
	var a struct {
		Key, Zone string
		From, To  int64
	}
	if decodeArgs(raw, &a) != nil || !deviceKey(a.Key) || a.From <= 0 || a.To > 253402300799 || a.To <= a.From || a.To-a.From > 93*day || a.Zone == "" || len(a.Zone) > 64 {
		return nil, errInvalid
	}
	zone, e := time.LoadLocation(a.Zone)
	if e != nil {
		return nil, errInvalid
	}
	b.Lock()
	var v deviceView
	owners := map[string]string{}
	var connections []string
	if b.hints.connections && now-b.hints.at <= 45 {
		connections = []string{}
	}
	for _, x := range b.views(now, true) {
		for _, k := range x.Members {
			owners[k] = x.Key
		}
		if slices.Contains(x.Members, a.Key) {
			v = x
			for _, k := range x.Members {
				if h := b.hints.hosts[k]; connections != nil && h != nil {
					connections = append(connections, h.connections...)
				}
			}
		}
	}
	b.Unlock()
	if v.Key == "" {
		return nil, errInvalid
	}
	t := time.Unix(now, 0).In(zone)
	today := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, zone)
	h := r.History()
	starts := map[string]int64{"today": today.Unix(), "week": today.AddDate(0, 0, -(int(today.Weekday())+6)%7).Unix(), "month": today.AddDate(0, 0, 1-today.Day()).Unix(), "history": 0}
	periods := map[string]*devicePeriod{"current": {}, "selected": {}}
	for k := range starts {
		periods[k] = &devicePeriod{}
	}
	totals := map[string]float64{}
	step := (a.To - a.From + 95) / 96
	bins := make([]devicePeriod, (a.To-a.From+step-1)/step)
	sel := periods["selected"]
	h.visit(0, max(now, a.To), func(f Frame) {
		if !f.Clients || ctx.Err() != nil {
			return
		}
		lo, hi := max(a.From, f.Start), min(a.To, f.End)
		n := f.End - f.Start
		var sum, part Bytes
		for _, val := range f.Values {
			if !strings.HasPrefix(val.Key, "d:") {
				continue
			}
			key := owners[val.Key]
			if key == "" {
				key = val.Key
			}
			if key == v.Key {
				sum.add(val.Bytes)
			}
			if hi > lo {
				p := val.part(lo-f.Start, hi-f.Start, n)
				totals[key] += float64(p.Down) + float64(p.Up)
				if key == v.Key {
					part.add(p)
					for x := lo; x < hi; {
						i := (x - a.From) / step
						z := min(hi, a.From+(i+1)*step)
						bins[i].add(val.part(x-f.Start, z-f.Start, n))
						x = z
					}
				}
			}
		}
		if f.End == h.last() && now >= f.End && now-f.End <= 15 && n <= 15 {
			periods["current"] = &devicePeriod{Bytes: sum, Seconds: n}
		}
		for k, start := range starts {
			x, z := max(f.Start, start), min(now, f.End)
			if x < z {
				periods[k].Seconds += z - x
				if x == f.Start && z == f.End {
					periods[k].add(sum)
					continue
				}
				for _, val := range f.Values {
					if owners[val.Key] == v.Key {
						periods[k].add(val.part(x-f.Start, z-f.Start, n))
					}
				}
			}
		}
		if hi <= lo {
			return
		}
		sel.add(part)
		sel.Seconds += hi - lo
		// Use the original duration, avoiding integer rounding at query edges.
		down, up := float64(sum.Down)/float64(n), float64(sum.Up)/float64(n)
		sel.FrameDown = deviceFrameMax(sel.FrameDown, down, lo, n)
		sel.FrameUp = deviceFrameMax(sel.FrameUp, up, lo, n)
		rate := down + up
		if rate > sel.Peak || sel.PeakAt == 0 {
			sel.Peak = rate
			sel.PeakAt = lo
		}
		for x := lo; x < hi; {
			i := (x - a.From) / step
			z := min(hi, a.From+(i+1)*step)
			bins[i].Seconds += z - x
			x = z
		}
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if index, ok := any(h).(devicePeakIndex); ok && len(v.Members) == 1 && sel.Seconds > 0 {
		down, up, dt, ut := index.peak(a.From, a.To, v.Key)
		if dt > 0 {
			sel.MeasuredDown = &devicePeak{Rate: down, At: dt}
		}
		if ut > 0 {
			sel.MeasuredUp = &devicePeak{Rate: up, At: ut}
		}
	}
	var total float64
	for _, n := range totals {
		total += n
		if n > totals[v.Key] {
			sel.Rank++
		}
	}
	if total > 0 && sel.Seconds > 0 {
		pct := 100 * totals[v.Key] / total
		sel.Share = &pct
		sel.Rank++
	}
	series := make([]*float64, len(bins))
	for i, p := range bins {
		if p.Seconds > 0 {
			rate := (float64(p.Down) + float64(p.Up)) / float64(p.Seconds)
			series[i] = &rate
		}
	}
	return map[string]any{"device": v, "periods": periods, "series": series, "connections": connections}, nil
}
