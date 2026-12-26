package main

import (
	"math"
	"slices"
	"strings"
)

const qualityPointLimit = 2048

// Stable bit order for on-disk evidence. Keep endpoint details out of history.
var qualityReasons = [...]string{"wan", "dns", "ipv6", "proxy", "target", "latency", "congestion", "loss"}

type qualitySeries struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	Series uint32 `json:"series,omitempty"`
}
type qualityPoint struct {
	qualitySeries
	At       int64  `json:"at"`
	Micros   int64  `json:"micros"` // -1 is a failed attempt
	State    string `json:"state"`
	Prior    string `json:"prior,omitempty"`
	Evidence uint8  `json:"evidence,omitempty"`
	Fresh    bool   `json:"fresh,omitempty"`
	Public   string `json:"public,omitempty"`
}

func validQualityPoints(points []qualityPoint) bool {
	if len(points) > qualityPointLimit {
		return false
	}
	var at int64
	type endpoint struct {
		id     string
		series uint32
	}
	ids := map[endpoint]bool{}
	validState := func(s string) bool { return s == "" || s == "up" || s == "down" }
	for _, p := range points {
		if p.At <= 0 || p.At < at || p.At > 253402300799 || p.Micros < -1 || p.Micros > 86400e6 || !qualityID.MatchString(p.ID) || !validState(p.State) || !validState(p.Prior) {
			return false
		}
		if p.Path != "direct" && (p.Path != "proxy" || p.Kind != "http") {
			return false
		}
		switch p.Kind {
		case "tcp", "icmp", "http", "dns", "publicip":
		default:
			return false
		}
		if p.Public != "" {
			if p.Kind != "publicip" || p.Micros < 0 || p.Series == 0 {
				return false
			}
			switch p.Public {
			case "baseline4", "baseline6", "changed4", "changed6":
			default:
				return false
			}
		}
		if at != p.At {
			clear(ids)
			at = p.At
		}
		key := endpoint{p.ID, p.Series}
		if ids[key] || len(ids) >= 8 {
			return false
		}
		ids[key] = true
	}
	return true
}
func (q *qualityState) trimPoints(now int64) {
	for len(q.Points) > 0 && q.Points[len(q.Points)-1].At > now {
		q.Points = q.Points[:len(q.Points)-1]
	}
}
func (q *qualityState) archiveRound(now int64, previous map[string]qualityProbe, issues []string) {
	q.trimPoints(now)
	// An endpoint replacement or restart can land in the same second as
	// the last round. Preserve distinct series, bounded to eight rows/second.
	start := len(q.Points)
	for start > 0 && q.Points[start-1].At == now {
		start--
	}
	tail := slices.DeleteFunc(q.Points[start:], func(point qualityPoint) bool {
		return slices.ContainsFunc(q.probes, func(p qualityProbe) bool {
			return p.ID == point.ID && p.Series == point.Series && p.At == now && previous[p.ID].At != now
		})
	})
	q.Points = q.Points[:start+len(tail)]
	for _, p := range q.probes {
		if p.At != now || len(p.window) == 0 {
			continue
		}
		prev, ok := previous[p.ID]
		if ok && prev.At == now {
			continue
		}
		v := p.window[len(p.window)-1]
		us := int64(-1)
		if v >= 0 {
			us = int64(math.Round(v * 1000))
		}
		point := qualityPoint{qualitySeries: qualitySeries{p.ID, p.Kind, p.Path, p.Series}, At: now, Micros: us, State: p.State, Prior: prev.State, Fresh: !ok, Public: p.mark}
		for _, issue := range issues {
			if issue == "wan:telemetry" {
				continue
			}
			k, ids, _ := strings.Cut(issue, ":")
			if i := slices.Index(qualityReasons[:], k); i >= 0 && slices.Contains(strings.Split(ids, ","), p.ID) {
				point.Evidence |= 1 << i
			}
		}
		q.Points = append(q.Points, point)
	}
	if extra := len(q.Points) - start - 8; extra > 0 {
		q.Points = slices.Delete(q.Points, start, start+extra)
	}
	for len(q.Points) > qualityPointLimit {
		at := q.Points[0].At
		for len(q.Points) > 0 && q.Points[0].At == at {
			q.Points = q.Points[1:]
		}
	}
}

type qualityBin struct {
	qualitySeries
	From           int64    `json:"from"`
	To             int64    `json:"to"`
	Samples        int      `json:"samples"`
	RTT            *float64 `json:"rtt"`
	Jitter         *float64 `json:"jitter"`
	LossPct        float64  `json:"lossPct"`
	success, pairs int
	sum, diff      int64
}
type qualityEvent struct {
	qualitySeries
	At     int64    `json:"at"`
	State  string   `json:"state"`
	Event  string   `json:"event"`
	Issues []string `json:"issues"`
}

func qualityArchive(points []qualityPoint, from, to int64) ([]qualityBin, []qualityEvent, int64) {
	bins := []qualityBin{}
	events := []qualityEvent{}
	var oldest int64
	if len(points) > 0 {
		oldest = points[0].At
	}
	width := (to - from + 95) / 96
	last := map[qualitySeries]qualityPoint{}
	slots := map[qualitySeries]int{}
	var current int64
	for _, p := range points {
		if p.At < from || p.At >= to {
			continue
		}
		start := from + (p.At-from)/width*width
		if start != current {
			clear(slots)
			current = start
		}
		key := p.qualitySeries
		i, exists := slots[key]
		if !exists {
			i = len(bins)
			slots[key] = i
			bins = append(bins, qualityBin{qualitySeries: key, From: start, To: min(start+width, to)})
		}
		b := &bins[i]
		b.Samples++
		prev, ok := last[key]
		if p.Fresh {
			ok = false
		}
		if p.Micros >= 0 {
			b.success++
			b.sum += p.Micros
			// Keep the prior state for events, but only pair RTTs inside this bucket.
			if ok && prev.At >= start && prev.Micros >= 0 {
				b.pairs++
				b.diff += max(p.Micros, prev.Micros) - min(p.Micros, prev.Micros)
			}
		}
		event := ""
		switch {
		case p.State == "down" && p.Prior != "down":
			event = "down"
		case p.State == "up" && p.Prior == "down":
			event = "recovered"
		case (!ok && (p.State == "down" || p.Evidence != 0)) || (ok && p.Evidence != prev.Evidence):
			event = "observed"
		}
		if event != "" {
			reasons := []string{}
			for j, name := range qualityReasons {
				if p.Evidence&(1<<j) != 0 {
					reasons = append(reasons, name)
				}
			}
			events = append(events, qualityEvent{key, p.At, p.State, event, reasons})
		}
		last[key] = p
	}
	for i := range bins {
		b := &bins[i]
		b.LossPct = 100 * float64(b.Samples-b.success) / float64(b.Samples)
		if b.success > 0 {
			b.RTT = qualityFloat(float64(b.sum) / float64(b.success) / 1000)
		}
		if b.pairs > 0 {
			b.Jitter = qualityFloat(float64(b.diff) / float64(b.pairs) / 1000)
		}
	}
	return bins, events, oldest
}
