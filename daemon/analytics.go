package main

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
)

func init() { register("analytics", func() Module { return Module{Read: analyticsRead} }) }

var analyticsLimit = errors.New("analytics_limit")
var analyticsMAC = regexp.MustCompile(`^d:(?:[0-9a-f]{2}:){5}[0-9a-f]{2}$`)
var analyticsZone = regexp.MustCompile("^[A-Za-z0-9_+/-]{1,80}$")

type analyticsRange struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

func (q analyticsRange) valid() bool {
	return q.From > 0 && q.To <= 4133980800 && q.To > q.From && q.To-q.From <= 366*day+2*hour
}

type analyticsArgs struct {
	analyticsRange
	Compare *analyticsRange
	Zone    string
	Keys    []string
	Step    int64
	BillDay int
}
type analyticsTriple struct {
	Down  float64 `json:"down"`
	Up    float64 `json:"up"`
	Total float64 `json:"total"`
}

func analyticsRate(b Bytes, d float64) *analyticsTriple {
	if d <= 0 {
		return nil
	}
	x, y := float64(b.Down)/d, float64(b.Up)/d
	return &analyticsTriple{x, y, x + y}
}

type analyticsCell struct {
	Bytes
	Covered int64 `json:"covered"`
}

func (c *analyticsCell) add(b Bytes, d int64) { c.Bytes.add(b); c.Covered += d }

type analyticsMeasured struct {
	Down   *float64 `json:"down,omitempty"`
	Up     *float64 `json:"up,omitempty"`
	DownAt int64    `json:"downAt,omitempty"`
	UpAt   int64    `json:"upAt,omitempty"`
}

// Older histories have no peak index. Never present a frame mean as a sample.
type analyticsPeakIndex interface {
	peak(int64, int64, string) (float64, float64, int64, int64)
}

func analyticsMeasuredPeak(h *History, q analyticsRange, key string) *analyticsMeasured {
	index, ok := any(h).(analyticsPeakIndex)
	if !ok {
		return nil
	}
	down, up, a, b := index.peak(q.From, q.To, key)
	if a == 0 && b == 0 {
		return nil
	}
	m := &analyticsMeasured{DownAt: a, UpAt: b}
	if a != 0 {
		m.Down = &down
	}
	if b != 0 {
		m.Up = &up
	}
	return m
}

type analyticsSummary struct {
	Measured *analyticsMeasured `json:"measured"`
	analyticsRange
	Covered    int64              `json:"covered"`
	Resolution int64              `json:"resolution"`
	Amount     *analyticsTriple   `json:"bytes"`
	Average    *analyticsTriple   `json:"average"`
	Peak       *analyticsTriple   `json:"peak"`
	P95        *analyticsTriple   `json:"p95"`
	Windows    int                `json:"windows"`
	Util       map[string]float64 `json:"utilPct"`
}
type analyticsRow struct {
	// Group rows refer to the final device order in this same report.
	DeviceIndexes                     []int            `json:"deviceIndexes,omitempty"`
	Key                               string           `json:"key"`
	Name                              string           `json:"name"`
	Amount                            *analyticsTriple `json:"bytes"`
	Covered                           int64            `json:"covered"`
	Live                              *analyticsTriple `json:"live"`
	Share                             *float64         `json:"sharePct"`
	sum, recent                       Bytes
	group                             *analyticsRow
	first, evidenceEnd, evidenceStart int64
}

// Before discovery only explicit counters establish coverage. Several
// members of a logical device or group can occur in the same frame.
func (row *analyticsRow) direct(a, z int64) {
	if row.evidenceEnd != z {
		row.evidenceEnd = z
		row.evidenceStart = min(row.first, z)
	}
	if a < row.evidenceStart {
		row.Covered += row.evidenceStart - a
		row.evidenceStart = a
	}
}

type analyticsLine struct {
	Measured   *analyticsMeasured `json:"measured"`
	Peak       *analyticsTriple   `json:"peak"`
	Merged     bool               `json:"merged,omitempty"`
	frame      Bytes
	frameStart int64
	Key        string      `json:"key"`
	Name       string      `json:"name"`
	Points     [][5]uint64 `json:"points"`
}
type analyticsReport struct {
	Current    analyticsSummary          `json:"current"`
	Previous   *analyticsSummary         `json:"previous,omitempty"`
	Devices    []*analyticsRow           `json:"devices"`
	Groups     []*analyticsRow           `json:"groups"`
	Interfaces []*analyticsRow           `json:"interfaces"`
	Fallback   bool                      `json:"fallback"`
	Step       int64                     `json:"step"`
	Lines      []*analyticsLine          `json:"lines"`
	Events     []Event                   `json:"events"`
	Calendar   map[string]*analyticsCell `json:"calendar"`
	Heat       [168]analyticsCell        `json:"heat"`
	Billing    struct {
		analyticsRange
		Covered  int64            `json:"covered"`
		Amount   *analyticsTriple `json:"bytes"`
		Estimate *analyticsTriple `json:"estimate"`
	} `json:"billing"`
	Now  int64  `json:"now"`
	Zone string `json:"zone"`
}

func analyticsBill(t time.Time, n int) analyticsRange {
	y, m, _ := t.Date()
	edge := func(m time.Month) time.Time {
		last := time.Date(y, m+1, 0, 12, 0, 0, 0, t.Location()).Day()
		// Walk constant-offset intervals in chronological order. A local
		// midnight can occur twice or be skipped by an offset change.
		midnight := time.Date(y, m, min(n, last), 0, 0, 0, 0, time.UTC).Unix()
		cursor := midnight - 36*hour
		for {
			at := time.Unix(cursor, 0).In(t.Location())
			_, offset := at.Zone()
			_, end := at.ZoneBounds()
			candidate := max(cursor, midnight-int64(offset))
			if end.IsZero() || candidate < end.Unix() || end.Unix() <= cursor {
				return time.Unix(candidate, 0).In(t.Location())
			}
			cursor = end.Unix()
		}
	}
	if t.Before(edge(m)) {
		m--
	}
	return analyticsRange{edge(m).Unix(), edge(m + 1).Unix()}
}

// Split at local hour boundaries and at offset changes, including half-hour DST.
func (p *analyticsReport) calendar(f Frame, b Bytes, a, z int64, l *time.Location) {
	for a < z {
		t := time.Unix(a, 0).In(l)
		end := min(z, a+hour-int64(t.Minute()*60+t.Second()))
		if _, change := t.ZoneBounds(); !change.IsZero() && change.Unix() > a {
			end = min(end, change.Unix())
		}
		v := b.part(a-f.Start, end-f.Start, f.End-f.Start)
		key := t.Format("2006-01-02")
		if p.Calendar[key] == nil {
			p.Calendar[key] = new(analyticsCell)
		}
		p.Calendar[key].add(v, end-a)
		p.Heat[(int(t.Weekday())+6)%7*24+t.Hour()].add(v, end-a)
		a = end
	}
}

type analyticsStats struct {
	sum, window analyticsCell
	start       int64
	samples     [3][]float64
	peak        analyticsTriple
}

func (peak *analyticsTriple) include(b Bytes, d int64) {
	rate := analyticsRate(b, float64(d))
	peak.Down = max(peak.Down, rate.Down)
	peak.Up = max(peak.Up, rate.Up)
	peak.Total = max(peak.Total, rate.Total)
}
func (s *analyticsStats) observe(f Frame, b Bytes, a, z int64) {
	d := f.End - f.Start
	s.sum.add(b.part(a-f.Start, z-f.Start, d), z-a)
	s.peak.include(b, d)
	// A coarse mean cannot reconstruct the individual 15-minute rates.
	if d > quarter {
		return
	}
	for a < z {
		start := a / quarter * quarter
		if s.start != start {
			s.start = start
			s.window = analyticsCell{}
		}
		end := min(z, start+quarter)
		s.window.add(b.part(a-f.Start, end-f.Start, d), end-a)
		if s.window.Covered == quarter {
			r := analyticsRate(s.window.Bytes, float64(quarter))
			for i, v := range []float64{r.Down, r.Up, r.Total} {
				s.samples[i] = append(s.samples[i], v)
			}
		}
		a = end
	}
}
func (s *analyticsStats) finish(out *analyticsSummary, down, up float64) {
	out.Covered = s.sum.Covered
	if out.Covered == 0 {
		return
	}
	out.Amount = analyticsRate(s.sum.Bytes, 1)
	out.Average = analyticsRate(s.sum.Bytes, float64(out.Covered))
	out.Peak = &s.peak
	out.Util = map[string]float64{}
	if down > 0 {
		out.Util["down"] = min(100, out.Average.Down*8/10000/down)
	}
	if up > 0 {
		out.Util["up"] = min(100, out.Average.Up*8/10000/up)
	}
	out.Windows = len(s.samples[0])
	if out.Windows >= 20 {
		nth := func(v []float64) float64 { sort.Float64s(v); return v[len(v)-1-len(v)/20] }
		out.P95 = &analyticsTriple{nth(s.samples[0]), nth(s.samples[1]), nth(s.samples[2])}
	}
}

func analyticsRows(rows map[string]*analyticsRow, clients bool, live float64, liveEnd int64) []*analyticsRow {
	out := make([]*analyticsRow, 0, len(rows))
	var total float64
	for _, row := range rows {
		if clients && live > 0 && (liveEnd > row.first || row.evidenceEnd == liveEnd) {
			row.Live = analyticsRate(row.recent, live)
		}
		if row.Covered > 0 {
			row.Amount = analyticsRate(row.sum, 1)
			total += row.Amount.Total
		}
		out = append(out, row)
	}
	if clients && total > 0 {
		for _, r := range out {
			if r.Amount == nil {
				continue
			}
			pct := 100 * (r.Amount.Total / total)
			r.Share = &pct
		}
	}
	sort.Slice(out, func(i, j int) bool {
		x, y := out[i], out[j]
		if x.Amount != nil && y.Amount != nil && x.Amount.Total != y.Amount.Total {
			return x.Amount.Total > y.Amount.Total
		}
		if (x.Amount == nil) != (y.Amount == nil) {
			return x.Amount != nil
		}
		return x.Key < y.Key
	})
	return out
}

// analyticsSlices returns chronological views into a single snapshot. A coarse
// frame may intersect even disjoint intervals, so deduplicate by frame index.
func analyticsSlices(ctx context.Context, h *History, ranges ...analyticsRange) ([][]Frame, error) {
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].From < ranges[j].From })
	var result [][]Frame
	var frames, readings int
	for i, tier := range h.orderedTiers() {
		// Check the retention invariant from slice lengths without walking old frames.
		protected := i == 0 && len(h.reserve) != 0
		if !protected {
			frames += len(tier)
		}
		if frames > h.frameLimit || protected && len(tier) > int(hour/shardWidth) {
			return nil, analyticsLimit
		}
		cursor := 0
		for _, span := range ranges {
			if span.To <= span.From {
				continue
			}
			lo := max(cursor, sort.Search(len(tier), func(i int) bool { return tier[i].End > span.From }))
			hi := sort.Search(len(tier), func(i int) bool { return tier[i].Start >= span.To })
			if hi <= lo {
				continue
			}
			for _, frame := range tier[lo:hi] {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				n := len(frame.Values)
				if !protected {
					readings += n
				}
				if readings > h.readingLimit || n > 4096 || protected && n > maxEntities+1 {
					return nil, analyticsLimit
				}
			}
			result = append(result, tier[lo:hi])
			cursor = hi
		}
	}
	return result, nil
}

func analyticsRead(ctx context.Context, r *Runtime, op string, raw json.RawMessage) (any, error) {
	if op != "report" {
		return nil, errMethod
	}
	q := analyticsArgs{BillDay: 1}
	if len(raw) > 4096 || decodeArgs(raw, &q) != nil || !q.valid() || q.Compare != nil && !q.Compare.valid() || q.Step < 0 || q.Step > day || q.BillDay < 1 || q.BillDay > 31 || len(q.Keys) > 6 || !analyticsZone.MatchString(q.Zone) || q.Zone == "Local" {
		return nil, errInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(q.Zone)
	if err != nil {
		return nil, errInvalid
	}
	if r.history == nil {
		return nil, errors.New("analytics_unavailable")
	}
	h, _, viewErr := r.View(ctx)
	if viewErr != nil {
		return nil, viewErr
	}
	if h == nil {
		return nil, errors.New("analytics_unavailable")
	}
	now := r.now().In(loc)
	p := &analyticsReport{Now: now.Unix(), Zone: q.Zone, Calendar: map[string]*analyticsCell{}, Events: []Event{}}
	p.Current.analyticsRange = q.analyticsRange
	if q.Compare != nil {
		p.Previous = &analyticsSummary{analyticsRange: *q.Compare}
	}
	p.Billing.analyticsRange = analyticsBill(now, q.BillDay)
	for _, e := range r.Events() {
		if e.At >= q.From && e.At < q.To {
			p.Events = append(p.Events, e)
		}
	}

	observed := map[string]bool{}
	firstCounter := map[string]int64{}
	selected := map[string]bool{}
	for _, k := range q.Keys {
		if selected[k] || k == "wan" {
			return nil, errInvalid
		}
		selected[k] = true
	}
	var coverage []analyticsRange
	var clientSpan int64
	ranges := []analyticsRange{q.analyticsRange, {p.Billing.From, p.Now}}
	if q.Compare != nil {
		ranges = append(ranges, *q.Compare)
	}
	tiers, err := analyticsSlices(ctx, h, ranges...)
	if err != nil {
		return nil, err
	}
	for _, tier := range tiers {
		for _, f := range tier {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if f.End > q.From && f.Start < q.To {
				span := f.End - f.Start
				if f.Clients {
					clientSpan = max(clientSpan, span)
					if n := len(coverage); n > 0 && coverage[n-1].To == f.Start {
						coverage[n-1].To = min(f.End, q.To)
					} else {
						coverage = append(coverage, analyticsRange{max(f.Start, q.From), min(f.End, q.To)})
					}
				}
				for _, v := range f.Values {
					switch {
					case v.Key == "wan":
						p.Current.Resolution = max(p.Current.Resolution, span)
					case strings.HasPrefix(v.Key, "i:"):
						observed[v.Key] = true
						if selected[v.Key] {
							p.Step = max(p.Step, span)
						}
					case f.Clients && strings.HasPrefix(v.Key, "d:"):
						start := counterStart(f, h.entities[v.Key].First)
						if start >= q.To {
							continue
						}
						if !observed[v.Key] {
							firstCounter[v.Key] = start
						}
						observed[v.Key] = true
					}
				}
				if len(observed) > 12288 {
					return nil, analyticsLimit
				}
			}
		}
	}
	// Sparse client frames imply idle traffic only for identities whose
	// known lifetime intersects actual client coverage.
	overlaps := func(first, last int64) bool {
		if first <= 0 || last < first {
			return false
		}
		i := sort.Search(len(coverage), func(i int) bool { return coverage[i].To > first })
		return i < len(coverage) && coverage[i].From <= last
	}
	devices, groups, links, owners := map[string]*analyticsRow{}, map[string]*analyticsRow{}, map[string]*analyticsRow{}, map[string]*analyticsRow{}
	device := func(k, name, g string, first int64) *analyticsRow {
		if name == "" {
			name = k
		}
		if groups[g] == nil {
			label := g
			if label == "" {
				label = "未设置分组"
			}
			groups[g] = &analyticsRow{Key: "g:" + g, Name: label, first: first}
		}
		groups[g].first = min(groups[g].first, first)
		row := &analyticsRow{Key: k, Name: name, group: groups[g], first: first}
		devices[k] = row
		return row
	}
	catalog := r.Devices()
	if len(catalog) > 4096 || len(h.entities) > 4096 {
		return nil, analyticsLimit
	}
	for k, e := range h.entities {
		if !strings.HasPrefix(k, "d:") {
			continue
		}
		last := e.Seen
		if e.First > 0 || e.Role == "device" {
			last = q.To
		}
		if overlaps(e.discovery(), last) {
			observed[k] = true
		}
	}
	// A current sample crossing the left edge is discovery evidence even
	// when it cannot be used to display a live rate for this interval.
	s := r.Latest()
	if s.Valid && s.Clients && s.Start > 0 && s.Start < q.From && s.End > q.From && s.End <= q.To && s.End <= p.Now && len(s.Values) <= 4096 {
		for _, v := range s.Values {
			if observed[v.Key] && firstCounter[v.Key] == 0 {
				firstCounter[v.Key] = s.Start
			}
		}
	}
	members := 0
	for _, d := range catalog {
		members += len(d.Members)
		if members > 4096 {
			return nil, analyticsLimit
		}
		if !strings.HasPrefix(d.Key, "d:") || owners[d.Key] != nil {
			continue
		}
		counter := firstCounter[d.Key]
		seen := h.entities[d.Key].discovery()
		include := observed[d.Key]
		for _, k := range d.Members {
			if observed[k] && owners[k] == nil && strings.HasPrefix(k, "d:") {
				include = true
				if at := h.entities[k].discovery(); at > 0 && (seen == 0 || at < seen) {
					seen = at
				}
				if at := firstCounter[k]; at > 0 && (counter == 0 || at < counter) {
					counter = at
				}
			}
		}
		// A physical fallback must not expose a logical group outside
		// its catalog lifetime. A direct counter remains evidence in its
		// own frame, even if the catalog timestamps discovery at the end.
		if d.First > 0 && counter == 0 {
			last := d.Last
			// A known physical device can be idle after its last sighting.
			if last == 0 || include {
				last = q.To
			}
			include = overlaps(d.First, last)
		}
		if !include {
			delete(observed, d.Key)
			for _, k := range d.Members {
				delete(observed, k)
			}
			continue
		}
		first := d.First
		if first == 0 {
			first = earlierEvidence(counter, seen)
		}
		row := device(d.Key, d.Name, d.Group, first)
		owners[d.Key] = row
		for _, k := range d.Members {
			if strings.HasPrefix(k, "d:") && owners[k] == nil {
				owners[k] = row
			}
		}
	}
	p.Fallback = len(catalog) == 0
	discover := func(k string) {
		if strings.HasPrefix(k, "d:") && owners[k] == nil {
			first := earlierEvidence(firstCounter[k], h.entities[k].discovery())
			owners[k] = device(k, h.entities[k].Name, "", first)
			p.Fallback = true
		}
		if strings.HasPrefix(k, "i:") && links[k] == nil {
			name := h.entities[k].Name
			if name == "" {
				name = k[2:]
			}
			links[k] = &analyticsRow{Key: k, Name: name}
		}
	}
	for k := range observed {
		discover(k)
	}
	if len(owners) > 8192 || len(devices)+len(links) > 4096 {
		return nil, analyticsLimit
	}
	// A previously selected identity may have disappeared in this period
	// or become a member of another device. Do not echo stale identities.
	keys := []string{"wan"}
	for _, k := range q.Keys {
		if devices[k] != nil {
			p.Step = max(p.Step, clientSpan)
		} else if links[k] == nil {
			if analyticsMAC.MatchString(k) || strings.HasPrefix(k, "i:") && validInterface.MatchString(k[2:]) {
				continue
			}
			return nil, errInvalid
		}
		keys = append(keys, k)
	}
	p.Step = max(1, p.Step, q.Step, p.Current.Resolution, (q.To-q.From+239)/240)
	lines := map[string]*analyticsLine{}
	for _, k := range keys {
		name := "WAN"
		if row := devices[k]; row != nil {
			name = row.Name
		} else if row := links[k]; row != nil {
			name = row.Name
		}
		line := &analyticsLine{Key: k, Name: name}
		for a := q.From; a < q.To; a += p.Step {
			line.Points = append(line.Points, [5]uint64{uint64(a), uint64(min(a+p.Step, q.To))})
		}
		lines[k] = line
		p.Lines = append(p.Lines, line)
	}
	for raw, row := range owners {
		if line := lines[row.Key]; line != nil && raw != row.Key {
			line.Merged = true
		}
	}
	var current, previous analyticsStats
	var bill analyticsCell
	// Count the suffix of client coverage after discovery without a
	// devices-by-frames loop. Groups become known at the earliest member.
	suffix := make([]int64, len(coverage)+1)
	for i := len(coverage) - 1; i >= 0; i-- {
		suffix[i] = suffix[i+1] + coverage[i].To - coverage[i].From
	}
	for _, rows := range []map[string]*analyticsRow{devices, groups} {
		for _, row := range rows {
			i := sort.Search(len(coverage), func(i int) bool { return coverage[i].To > row.first })
			if i < len(coverage) {
				row.Covered = suffix[i] - max(int64(0), row.first-coverage[i].From)
			}
		}
	}
	for _, tier := range tiers {
		for _, f := range tier {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			a, z := max(q.From, f.Start), min(q.To, f.End)
			d := f.End - f.Start
			// Outside the main interval only WAN contributes. In stored frames
			// keys are sorted and WAN follows device and interface keys.
			values := f.Values
			if a >= z && len(values) > 0 && values[len(values)-1].Key == "wan" {
				values = values[len(values)-1:]
			}
			for _, v := range values {
				if v.Key == "wan" {
					if x, y := max(f.Start, p.Billing.From), min(f.End, p.Now); x < y {
						bill.add(v.part(x-f.Start, y-f.Start, d), y-x)
					}
					if c := q.Compare; c != nil {
						if x, y := max(f.Start, c.From), min(f.End, c.To); x < y {
							p.Previous.Resolution = max(p.Previous.Resolution, d)
							previous.observe(f, v.Bytes, x, y)
						}
					}
					if a < z {
						current.observe(f, v.Bytes, a, z)
						p.calendar(f, v.Bytes, a, z, loc)
					}
				}
				if a >= z {
					continue
				}
				k := v.Key
				start := f.Start
				if f.Clients && owners[k] != nil {
					start = counterStart(f, h.entities[k].First)
				}
				lo := max(a, start)
				if lo >= z {
					continue
				}
				b := v.part(lo-start, z-start, f.End-start)
				if row := owners[k]; row != nil && f.Clients {
					row.sum.add(b)
					row.group.sum.add(b)
					row.direct(lo, z)
					row.group.direct(lo, z)
					k = row.Key
				} else if row := links[k]; row != nil {
					row.sum.add(b)
					row.Covered += z - a
				} else if k != "wan" {
					continue
				}
				if line := lines[k]; line != nil {
					line.frame.add(v.Bytes)
					line.frameStart = earlierEvidence(line.frameStart, start)
					if line.Peak == nil {
						line.Peak = new(analyticsTriple)
					}
					for x := lo; x < z; {
						pt := &line.Points[(x-q.From)/p.Step]
						y := min(z, int64(pt[1]))
						part := v.part(x-start, y-start, f.End-start)
						pt[2] += part.Down
						pt[3] += part.Up
						if !strings.HasPrefix(k, "d:") {
							pt[4] += uint64(y - x)
						}
						x = y
					}
				}
			}
			if a < z {
				// Combine members before comparing with previous frames.
				for _, line := range p.Lines {
					if line.Peak == nil && f.Clients && strings.HasPrefix(line.Key, "d:") {
						line.Peak = new(analyticsTriple)
					}
					if line.Peak != nil {
						duration := d
						if line.frameStart > f.Start {
							duration = f.End - line.frameStart
						}
						line.Peak.include(line.frame, duration)
					}
					line.frame = Bytes{}
					line.frameStart = 0
				}
			}
			if f.Clients && a < z {
				for k, line := range lines {
					row := devices[k]
					if row == nil {
						continue
					}
					start := max(a, row.first)
					if row.evidenceEnd == z {
						start = max(a, row.evidenceStart)
					}
					for x := start; x < z; {
						pt := &line.Points[(x-q.From)/p.Step]
						y := min(z, int64(pt[1]))
						pt[4] += uint64(y - x)
						x = y
					}
				}
			}
		}
	}
	down, up := r.Bandwidth()
	current.finish(&p.Current, down, up)
	for _, line := range p.Lines {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !line.Merged && line.Peak != nil {
			line.Measured = analyticsMeasuredPeak(h, q.analyticsRange, line.Key)
		}
	}
	p.Current.Measured = lines["wan"].Measured
	if p.Previous != nil {
		previous.finish(p.Previous, down, up)
		if p.Previous.Covered > 0 {
			p.Previous.Measured = analyticsMeasuredPeak(h, *q.Compare, "wan")
		}
	}
	p.Billing.Covered = bill.Covered
	if bill.Covered > 0 {
		p.Billing.Amount = analyticsRate(bill.Bytes, 1)
	}
	if bill.Covered >= day && bill.Covered*5 >= (p.Now-p.Billing.From)*4 {
		p.Billing.Estimate = analyticsRate(bill.Bytes, float64(bill.Covered)/float64(p.Billing.To-p.Billing.From))
	}
	var live float64
	if s.Valid && s.Start >= q.From && s.End > s.Start && s.End <= q.To && s.End <= p.Now && s.End >= p.Now-30 && s.Seconds > 0 && !math.IsInf(s.Seconds, 0) && len(s.Values) <= 4096 {
		if s.Clients {
			live = s.Seconds
		}
		for _, v := range s.Values {
			if row := owners[v.Key]; row != nil && s.Clients {
				row.recent.add(v.Bytes)
				row.group.recent.add(v.Bytes)
			}
			if row := links[v.Key]; row != nil {
				row.Live = analyticsRate(v.Bytes, s.Seconds)
			}
		}
	}
	p.Devices = analyticsRows(devices, true, live, s.End)
	for i, row := range p.Devices {
		row.group.DeviceIndexes = append(row.group.DeviceIndexes, i)
	}
	p.Groups = analyticsRows(groups, true, live, s.End)
	p.Interfaces = analyticsRows(links, false, 0, 0)
	return p, ctx.Err()
}
