package main

import (
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The extra wall second caused by Unix timestamp rounding does not
// extend the monotonic deadline or the byte allowance.
const maxCounterElapsed = time.Duration(3*sampleSeconds)*time.Second + 1500*time.Millisecond

// A 15 s timer can cross 16 Unix second boundaries. Require actual
// monotonic evidence before extending the usual frame admission limit.
func validSampleSpan(wall int64, mono float64) bool {
	const limit = 3 * sampleSeconds
	return wall <= limit || wall == limit+1 && mono >= float64(limit) && mono <= maxCounterElapsed.Seconds()
}

const maxCounterMbps = 1_000_000

// MaxMbps is a physical per-direction ceiling, never an observed average.
type counterLimit struct {
	Bits    int    `json:"bits"`
	MaxMbps uint64 `json:"maxMbps"`
}

func (l counterLimit) valid() bool {
	return (l.Bits == 32 || l.Bits == 64) && l.MaxMbps >= 1 && l.MaxMbps <= maxCounterMbps
}
func (l counterLimit) delta(old, cur uint64, elapsed time.Duration) (uint64, bool) {
	if l.Bits == 0 {
		if cur < old {
			return 0, false
		}
		// Without a known width, only forward differences are admissible.
		// Use the full integer range after ruling out a wrap above.
		l.Bits = 64
		if l.MaxMbps == 0 {
			l.MaxMbps = maxCounterMbps
		}
	}
	if !l.valid() || elapsed <= 0 || elapsed > maxCounterElapsed {
		return 0, false
	}
	// At 1 Mbps each byte takes 8000 ns. Round up only the
	// final fractional byte. Scheduling tolerance adds no rate allowance.
	cap := (uint64(elapsed)*l.MaxMbps + 7999) / 8000
	d := cur - old
	if l.Bits == 32 {
		if old > math.MaxUint32 || cur > math.MaxUint32 || cap > math.MaxUint32 {
			return 0, false
		}
		d = uint64(uint32(d))
	}
	if d > cap {
		return 0, false
	}
	return d, true
}

func nftDelta(old, cur uint64, elapsed time.Duration) (uint64, bool) {
	return (counterLimit{64, maxCounterMbps}).delta(old, cur, elapsed)
}

func measuredLink(old, cur Link, limit counterLimit, elapsed time.Duration) (Bytes, bool) {
	if old.Index == "" || old.Index != cur.Index || old.Role != cur.Role || old.Up != cur.Up || old.IfLink != cur.IfLink || !slices.Equal(old.Lower, cur.Lower) {
		return Bytes{}, false
	}
	rx, okRX := limit.delta(old.RX, cur.RX, elapsed)
	tx, okTX := limit.delta(old.TX, cur.TX, elapsed)
	if !okRX || !okTX {
		return Bytes{}, false
	}
	if cur.Role == "lan" {
		return Bytes{tx, rx}, true
	}
	return Bytes{rx, tx}, true
}

// Walk the actual lower graph, including intermediate devices which are not
// selected WANs. VLAN siblings sharing a parent remain independent.
func wanAncestors(wans []Network, links map[string]Link) map[string]bool {
	byIndex := map[string]string{}
	for name, l := range links {
		if l.Index != "" {
			byIndex[l.Index] = name
		}
	}
	lower := map[string]bool{}
	var visit func(string)
	visit = func(name string) {
		if name == "" || lower[name] {
			return
		}
		lower[name] = true
		walkLower(name, links[name], byIndex, visit)
	}
	for _, n := range wans {
		if n.Device != n.L3 {
			visit(n.Device)
		}
		walkLower(n.L3, links[n.L3], byIndex, visit)
	}
	return lower
}

func walkLower(name string, l Link, byIndex map[string]string, visit func(string)) {
	for _, parent := range l.Lower {
		if parent != name {
			visit(parent)
		}
	}
	if l.IfLink != "" && l.IfLink != l.Index {
		visit(byIndex[l.IfLink])
	}
	if len(l.Lower) == 0 && l.IfLink == "" {
		if pos := strings.LastIndexByte(name, '.'); pos > 0 {
			if id, err := strconv.ParseUint(name[pos+1:], 10, 12); err == nil && id < 4095 {
				visit(name[:pos])
			}
		}
	}
}
