package main

import (
	"context"
	"encoding/json"
	"math"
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
	Seconds     int64    `json:"seconds"`
	RateSeconds float64  `json:"rateSeconds,omitempty"`
	Peak        float64  `json:"peak,omitempty"`
	PeakAt      int64    `json:"peakAt,omitempty"`
	Share       *float64 `json:"sharePct,omitempty"`
	Rank        int      `json:"rank,omitempty"`
}

func (b *deviceBook) read(ctx context.Context, r *Runtime, op string, raw json.RawMessage) (any, error) {
	now := r.now().Unix()
	if op == "list" {
		var a struct{ Limit, Offset json.RawMessage }
		if decodeArgs(raw, &a) != nil {
			return nil, errInvalid
		}
		limit, offset := 0, 0
		if a.Limit != nil || a.Offset != nil {
			limit = 128
			if a.Limit != nil && (json.Unmarshal(a.Limit, &limit) != nil || string(a.Limit) == "null" || limit < 1 || limit > 128) ||
				a.Offset != nil && (json.Unmarshal(a.Offset, &offset) != nil || string(a.Offset) == "null" || offset < 0 || offset > deviceCapacity) {
				return nil, errInvalid
			}
		}
		if err := queryLock(ctx, b); err != nil {
			return nil, err
		}
		defer b.Unlock()
		rows, total, catalog := b.page(now, true, true, offset, limit)
		result := map[string]any{"devices": rows, "full": len(b.records) >= deviceCapacity}
		if limit > 0 {
			result["total"] = total
			result["catalog"] = catalog
		}
		return result, nil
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
	if err := queryLock(ctx, b); err != nil {
		return nil, err
	}
	var v deviceView
	owners := map[string]string{}
	ipOwners := map[string]string{}
	var connections []string
	count, associated := 0, 0
	incomplete := b.hints.incomplete
	if b.hints.connections && b.hints.at > 0 && b.hints.at <= now && now-b.hints.at <= 45 {
		connections = []string{}
	}
	for _, x := range b.views(now, true) {
		for _, k := range x.Members {
			owners[k] = x.Key
		}
		for _, addr := range x.Addresses {
			if addr.At < a.From || (addr.Since == 0 && addr.At > a.To) || addr.Since > a.To {
				continue
			}
			if owner, ok := ipOwners[addr.IP]; ok && owner != x.Key {
				ipOwners[addr.IP] = ""
			} else {
				ipOwners[addr.IP] = x.Key
			}
		}
		if slices.Contains(x.Members, a.Key) {
			v = x
			for _, k := range x.Members {
				if connections == nil {
					break
				}
				h := b.hints.hosts[k]
				if h == nil {
					incomplete = true
					continue
				}
				if h.partial {
					incomplete = true
				}
				associated++
				count += h.count
				connections = append(connections, h.connections[:min(len(h.connections), deviceConnectionLimit-len(connections))]...)
			}
		}
	}
	b.Unlock()
	if v.Key == "" {
		return nil, errInvalid
	}
	t := time.Unix(now, 0).In(zone)
	y, m, d := t.Date()
	weekStart := d - (int(t.Weekday())+6)%7
	starts := map[string]int64{"today": deviceCivilStart(y, m, d, zone), "week": deviceCivilStart(y, m, weekStart, zone), "month": deviceCivilStart(y, m, 1, zone), "history": 0}
	addresses := map[string][]int64{}
	for _, addr := range v.Addresses {
		if ipOwners[addr.IP] != v.Key {
			continue
		}
		add := func(at int64) {
			if at >= a.From && at <= a.To {
				addresses[addr.IP] = append(addresses[addr.IP], at)
			}
		}
		add(addr.Since)
		for _, at := range addr.Samples {
			add(at)
		}
		add(addr.At)
	}
	evidence := map[string]int64{}
	latest := r.Latest()
	h, _, viewErr := r.View(ctx)
	if viewErr != nil {
		return nil, viewErr
	}
	periods := map[string]*devicePeriod{"current": {}, "selected": {}}
	for k := range starts {
		periods[k] = &devicePeriod{}
	}
	totals := map[string]float64{}
	step := (a.To - a.From + 95) / 96
	bins := make([]devicePeriod, (a.To-a.From+step-1)/step)
	sel := periods["selected"]
	h.visit(0, max(now, a.To), func(f Frame) {
		if ctx.Err() != nil {
			return
		}
		// WAN and hairpin service meters can have coverage without client counters.
		if len(addresses) > 0 && f.Start < a.To && f.End > a.From {
			for _, val := range f.Values {
				prefix, k, ok := strings.Cut(val.Key, ":")
				if !ok || (prefix != "s" && prefix != "hairpin") {
					continue
				}
				// proto:external:port:ip, preserving colons in an IPv6 address.
				_, rest, _ := strings.Cut(k, ":")
				_, rest, _ = strings.Cut(rest, ":")
				_, ip, _ := strings.Cut(rest, ":")
				for _, at := range addresses[ip] {
					if at > f.Start && at <= f.End && (at < a.To || at == f.End) {
						key := "s:" + k
						evidence[key] = max(evidence[key], at)
					}
				}
			}
		}
		if !f.Clients {
			return
		}
		lo, hi := max(a.From, f.Start), min(a.To, f.End)
		n := f.End - f.Start
		var sum, part, peakBytes Bytes
		peakStart := f.End
		coveredStart := f.End
		if v.First > 0 {
			coveredStart = max(f.Start, min(v.First, f.End))
		}
		for _, val := range f.Values {
			if !strings.HasPrefix(val.Key, "d:") {
				continue
			}
			key := owners[val.Key]
			if key == "" {
				key = val.Key
			}
			start := counterStart(f, h.entities[val.Key].First)
			x := max(lo, start)
			if key == v.Key {
				coveredStart = min(coveredStart, start)
				sum.add(val.Bytes)
			}
			if hi > x {
				p := val.part(x-start, hi-start, f.End-start)
				totals[key] += float64(p.Down) + float64(p.Up)
				if key == v.Key {
					part.add(p)
					peakBytes.add(val.Bytes)
					peakStart = min(peakStart, start)
					for x < hi {
						i := (x - a.From) / step
						z := min(hi, a.From+(i+1)*step)
						bins[i].add(val.part(x-start, z-start, f.End-start))
						x = z
					}
				}
			}
		}
		// A member counter is direct evidence, even in the frame ending
		// at discovery. Only infer idle time during the known lifetime.
		if coveredStart >= f.End {
			return
		}
		lo = max(lo, coveredStart)
		if f.End == h.last() && now >= f.End && now-f.End <= 15 && validSampleSpan(n, latest.Seconds) &&
			latest.Valid && latest.Clients && latest.Start == f.Start && latest.End == f.End &&
			latest.Seconds > 0 && !math.IsInf(latest.Seconds, 0) {
			periods["current"] = &devicePeriod{Bytes: sum, Seconds: f.End - coveredStart, RateSeconds: latest.Seconds}
		}
		for k, start := range starts {
			x, z := max(coveredStart, start), min(now, f.End)
			if x < z {
				periods[k].Seconds += z - x
				if x == f.Start && z == f.End {
					periods[k].add(sum)
					continue
				}
				for _, val := range f.Values {
					if owners[val.Key] == v.Key {
						at := counterStart(f, h.entities[val.Key].First)
						if at < z {
							periods[k].add(val.part(max(x, at)-at, z-at, f.End-at))
						}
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
		if peakStart < f.End {
			n = f.End - peakStart
		}
		down, up := float64(peakBytes.Down)/float64(n), float64(peakBytes.Up)/float64(n)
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
		if sel.Seconds > 0 && n > totals[v.Key] {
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
	result := map[string]any{"serviceEvidence": evidence, "device": v, "periods": periods, "series": series, "connections": []string(nil)}
	if associated > 0 {
		result["connections"] = connections
		result["connectionCount"] = count
		result["connectionsTruncated"] = count > len(connections)
		result["connectionsIncomplete"] = incomplete
	}
	return result, nil
}

// Walk offset intervals in UTC order. time.Date in the local zone can choose
// yesterday for a skipped midnight or the later of two repeated midnights.
func deviceCivilStart(y int, m time.Month, d int, zone *time.Location) int64 {
	midnight := time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix()
	cursor := midnight - 36*hour
	for {
		t := time.Unix(cursor, 0).In(zone)
		_, offset := t.Zone()
		_, end := t.ZoneBounds()
		candidate := max(cursor, midnight-int64(offset))
		if end.IsZero() || candidate < end.Unix() || end.Unix() <= cursor {
			return candidate
		}
		cursor = end.Unix()
	}
}
