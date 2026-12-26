package main

import (
	"sort"
	"strings"
)

// One slot per sorted value plus the simultaneous device sum.
type peakRate struct {
	Down, Up     float64
	DownAt, UpAt int64
}

func (p *peakRate) take(q peakRate) {
	if q.DownAt != 0 && (p.DownAt == 0 || q.Down > p.Down) {
		p.Down, p.DownAt = q.Down, q.DownAt
	}
	if q.UpAt != 0 && (p.UpAt == 0 || q.Up > p.Up) {
		p.Up, p.UpAt = q.Up, q.UpAt
	}
}
func sampleRates(f Frame) []peakRate {
	out := make([]peakRate, len(f.Values)+1)
	duration := float64(f.End - f.Start)
	rate := func(b Bytes) peakRate {
		return peakRate{float64(b.Down) / duration, float64(b.Up) / duration, f.Start, f.Start}
	}
	var total Bytes
	for i, v := range f.Values {
		out[i] = rate(v.Bytes)
		if strings.HasPrefix(v.Key, "d:") {
			total.add(v.Bytes)
		}
	}
	if f.Clients {
		out[len(f.Values)] = rate(total)
	}
	return out
}
func within(p []peakRate, f Frame) []peakRate {
	var out []peakRate
	for i, v := range p {
		if v.DownAt < f.Start || v.DownAt >= f.End {
			v.Down, v.DownAt = 0, 0
		}
		if v.UpAt < f.Start || v.UpAt >= f.End {
			v.Up, v.UpAt = 0, 0
		}
		if v != p[i] {
			if out == nil {
				out = append([]peakRate(nil), p...)
			}
			out[i] = v
		}
	}
	if out != nil {
		return out
	}
	return p
}
func mergeRates(a Frame, x []peakRate, b Frame, y []peakRate) []peakRate {
	if len(x)+len(y) == 0 {
		return nil
	}
	out := make([]peakRate, 0, max(len(a.Values), len(b.Values))+1)
	i, j := 0, 0
	for i < len(a.Values) || j < len(b.Values) {
		var p peakRate
		left := j == len(b.Values) || i < len(a.Values) && a.Values[i].Key <= b.Values[j].Key
		right := i == len(a.Values) || j < len(b.Values) && b.Values[j].Key <= a.Values[i].Key
		if left {
			if len(x) > 0 {
				p = x[i]
			}
			i++
		}
		if right {
			if len(y) > 0 {
				p.take(y[j])
			}
			j++
		}
		out = append(out, p)
	}
	var sum peakRate
	if len(x) > 0 {
		sum = x[i]
	}
	if len(y) > 0 {
		sum.take(y[j])
	}
	return append(out, sum)
}
func (h *History) peak(from, to int64, key string) (down, up float64, downAt, upAt int64) {
	var best peakRate
	h.visit(from, to, func(f Frame) {
		p := h.peaks[f.Start]
		if len(p) == 0 {
			return
		}
		i := len(f.Values)
		if key != "devices" {
			i = sort.Search(len(f.Values), func(i int) bool { return f.Values[i].Key >= key })
			if i == len(f.Values) || f.Values[i].Key != key {
				return
			}
		}
		v := p[i]
		if v.DownAt < from || v.DownAt >= to {
			v.DownAt = 0
		}
		if v.UpAt < from || v.UpAt >= to {
			v.UpAt = 0
		}
		best.take(v)
	})
	return best.Down, best.Up, best.DownAt, best.UpAt
}
