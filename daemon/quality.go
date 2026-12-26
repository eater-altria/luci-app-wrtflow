package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"slices"
	"sync"
	"time"
)

func init() { register("quality", newQuality) }

var qualityID = regexp.MustCompile("^[a-zA-Z0-9_-]{1,24}$")

type qualityEndpoint struct {
	URL string `json:"url"`
}
type qualityTarget struct {
	ID     string          `json:"id"`
	Kind   string          `json:"kind"`
	URL    string          `json:"url"`
	Domain string          `json:"domain"`
	Secret string          `json:"secret,omitempty"`
	Proxy  qualityEndpoint `json:"proxy"`
}
type qualityConfig struct {
	Enabled  bool            `json:"enabled"`
	Interval int             `json:"interval"`
	Timeout  int             `json:"timeout"`
	Fail     int             `json:"fail"`
	Recover  int             `json:"recover"`
	Targets  []qualityTarget `json:"targets"`
	Speed    struct {
		Enabled  bool            `json:"enabled"`
		Minutes  int             `json:"minutes"`
		Download qualityEndpoint `json:"download"`
		Upload   qualityEndpoint `json:"upload"`
	} `json:"speed"`
}

func qualityValidate(raw json.RawMessage) (any, error) { return qualityValidateTargets(raw, nil) }
func qualityValidateTargets(raw json.RawMessage, prior []qualityTarget) (any, error) {
	c := qualityConfig{Interval: 60, Timeout: 4, Fail: 3, Recover: 2}
	if decodeArgs(raw, &c) != nil || c.Interval < 10 || c.Interval > 3600 || c.Timeout < 1 || c.Timeout > 8 || c.Fail < 1 || c.Fail > 10 || c.Recover < 1 || c.Recover > 10 || len(c.Targets) > 8 || c.Enabled && len(c.Targets) == 0 {
		return nil, errInvalid
	}
	seen := map[string]bool{}
	for i, t := range c.Targets {
		// The gateway has already resolved masks. A one-shot confirmation is
		// therefore needed when keeping the same URL across a change of route.
		if t.Secret != "" && (t.Kind != "http" || t.Secret != t.URL) {
			return nil, errInvalid
		}
		for _, old := range prior {
			if old.ID == t.ID && t.Kind == "http" && old.Kind == "http" && old.Proxy != t.Proxy && t.URL == old.URL && t.Secret == "" {
				return nil, errors.New("missing_secret")
			}
		}
		c.Targets[i].Secret = ""
		if !qualityID.MatchString(t.ID) || seen[t.ID] || !t.valid() {
			return nil, errInvalid
		}
		seen[t.ID] = true
	}
	s := c.Speed
	if s.Minutes != 0 && (s.Minutes < 60 || s.Minutes > 10080) {
		return nil, errInvalid
	}
	for _, u := range []string{s.Download.URL, s.Upload.URL} {
		if (s.Enabled || u != "") && !qualityURL(u, false) {
			return nil, errInvalid
		}
	}
	return c, nil
}

type qualitySpan struct {
	Start    int64 `json:"start"`
	End      int64 `json:"end"`
	Down     bool  `json:"down"`
	Incident bool  `json:"incident"`
}
type qualityChange struct {
	At         int64  `json:"at"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Address    string `json:"address"`
	RedialType string `json:"redialType,omitempty"`
}
type qualitySpeed struct {
	At        int64    `json:"at"`
	DownBytes int64    `json:"downBytes"`
	UpBytes   int64    `json:"upBytes"`
	Down      *float64 `json:"down"`
	Up        *float64 `json:"up"`
	Idle      *float64 `json:"idle"`
	Loaded    *float64 `json:"loaded"`
	OK        bool     `json:"ok"`
}

// A bucket counts all interfaces that redialed in one sample second.
type qualityRedial struct {
	At    int64 `json:"at"`
	Count int   `json:"count"`
	PPPoE int   `json:"pppoe,omitempty"`
}
type qualityHistory struct {
	Points    []qualityPoint  `json:"points,omitempty"`
	Redials   []qualityRedial `json:"redials"`
	LastSpeed int64           `json:"lastSpeed,omitempty"`
	Spans     []qualitySpan   `json:"spans"`
	Changes   []qualityChange `json:"changes"`
	Speeds    []qualitySpeed  `json:"speeds"`
}

// Allow a netifd refresh plus scheduling slack after a VLAN disappears.
// Unknown observations never renew the original timestamp.
const qualityTransitionTTL = 60

// A carrier transition alone does not establish a new PPPoE session.
// Retain at most one pending recovery per WAN, never across a restart.
type qualityCarrier struct {
	pending          bool
	uptime, recovery int64
}

type qualityWANBaseline struct {
	carrier qualityCarrier
	WANState
	// Separate from the current telemetry: an outage may omit the protocol.
	sessionProtocol string
	at              int64
	onlineAt        int64 // Up evidence pending aggregate confirmation.
}

type qualityState struct {
	sync.Mutex
	qualityHistory
	sessions                    map[string]*qualitySession
	sequence                    uint32
	prev                        map[string]qualityWANBaseline
	incident                    bool // The observation at q.at began a confirmed outage.
	at                          int64
	wan                         string
	cfg                         qualityConfig
	probes                      []qualityProbe
	running                     bool
	generation, speedGeneration int
	cancel                      context.CancelFunc
	lifecycle                   context.Context
	stopSpeed                   context.CancelFunc
	lastSpeed, lastProbe        int64
}

func newQuality() Module { return new(qualityState).module() }

func (q *qualityState) module() Module {
	return Module{Validate: func(raw json.RawMessage) (any, error) {
		q.Lock()
		prior := slices.Clone(q.cfg.Targets)
		q.Unlock()
		return qualityValidateTargets(raw, prior)
	}, Apply: func(r *Runtime, v any) {
		q.Lock()
		defer q.Unlock()
		next := v.(qualityConfig)
		old := q.cfg
		if old.Speed != next.Speed {
			q.speedGeneration++
			if q.stopSpeed != nil {
				q.stopSpeed()
			}
		}
		timing := old.Interval != next.Interval || old.Timeout != next.Timeout || old.Fail != next.Fail || old.Recover != next.Recover
		if timing || old.Enabled != next.Enabled || !slices.Equal(old.Targets, next.Targets) {
			if q.cancel != nil {
				q.cancel()
			}
			q.generation++
			q.lastProbe = 0
			var kept []qualityProbe
			if old.Enabled && next.Enabled && !timing {
				for _, p := range q.probes {
					for _, target := range next.Targets {
						if p.ID == target.ID && slices.Contains(old.Targets, target) {
							kept = append(kept, p)
							break
						}
					}
				}
			}
			q.probes = kept
		}
		q.prepareSessions(next.Targets)
		q.cfg = next
		q.publish(r, r.now().Unix())
	}, Read: q.read, Write: q.write, Run: q.run, Sample: q.sample, Snapshot: func() any {
		q.Lock()
		defer q.Unlock()
		return qualityHistory{Points: slices.Clone(q.Points), Redials: append([]qualityRedial{}, q.Redials...), LastSpeed: q.lastSpeed, Spans: slices.Clone(q.Spans), Changes: slices.Clone(q.Changes), Speeds: slices.Clone(q.Speeds)}
	}, Restore: q.restore}
}
func (q *qualityState) restore(raw json.RawMessage) error {
	var h qualityHistory
	if len(raw) > 1<<20 || decodeArgs(raw, &h) != nil || !validQualityPoints(h.Points) || len(h.Redials) > 3600 || len(h.Spans) > 4096 || len(h.Changes) > 512 || len(h.Speeds) > 64 {
		return errInvalid
	}
	var end int64
	for _, s := range h.Spans {
		if s.Start <= 0 || s.Start < end || s.End <= s.Start || s.End > 253402300799 || s.Incident && !s.Down {
			return errInvalid
		}
		end = s.End
	}
	legacy := h.Redials == nil
	for _, e := range h.Changes {
		if e.At <= 0 || !validNetwork.MatchString(e.Name) {
			return errInvalid
		}
		if e.RedialType != "" && (e.Kind != "wan.redial" || e.RedialType != "pppoe" && e.RedialType != "other") {
			return errInvalid
		}
		switch e.Kind {
		case "wan.ip":
			if a, err := netip.ParseAddr(e.Address); err != nil || a.Zone() != "" {
				return errInvalid
			}
		case "wan.down", "wan.up", "wan.redial":
			if legacy && e.Kind == "wan.redial" {
				h.addRedial(e.At)
			}
			if e.Address != "" {
				return errInvalid
			}
		default:
			return errInvalid
		}
	}
	var previous int64
	for _, bucket := range h.Redials {
		if bucket.At <= previous || bucket.At > 253402300799 || bucket.Count < 1 || bucket.Count > 64 || bucket.PPPoE < 0 || bucket.PPPoE > bucket.Count {
			return errInvalid
		}
		previous = bucket.At
	}
	if h.LastSpeed < 0 || h.LastSpeed > 253402300799 {
		return errInvalid
	}
	last := h.LastSpeed
	for i, s := range h.Speeds {
		if s.At <= 0 || s.DownBytes < 0 || s.UpBytes < 0 || s.DownBytes > qualityLimit || s.UpBytes > qualityLimit {
			return errInvalid
		}
		for _, v := range []*float64{s.Down, s.Up, s.Idle, s.Loaded} {
			if v != nil && *v < 0 {
				return errInvalid
			}
		}
		if s.DownBytes < qualityMinDownload || s.Down != nil && *s.Down == 0 {
			s.Down = nil
		}
		if s.UpBytes != qualityLimit || s.Up != nil && *s.Up == 0 {
			s.Up = nil
		}
		s.OK = s.OK && s.Down != nil && s.Up != nil
		h.Speeds[i] = s
		last = max(last, s.At)
	}
	q.Lock()
	defer q.Unlock()
	q.generation++
	if q.cancel != nil {
		q.cancel()
	}
	q.probes = nil
	q.lastProbe = 0
	q.sessions = nil
	q.sequence = 0
	for _, p := range h.Points {
		q.sequence = max(q.sequence, p.Series)
	}
	q.qualityHistory = h
	q.lastSpeed = last
	q.prev = nil
	q.wan = ""
	q.incident = false
	q.at = 0
	return nil
}
func qualityTail[T any](a []T, v T, n int) []T {
	if len(a) >= n {
		a = a[1:]
	}
	return append(a, v)
}
func (h *qualityHistory) addRedial(at int64) {
	if n := len(h.Redials); n > 0 && h.Redials[n-1].At == at {
		h.Redials[n-1].Count++
		return
	}
	h.Redials = qualityTail(h.Redials, qualityRedial{At: at, Count: 1}, 3600)
}

// Attribute a delayed confirmation to the original interface recovery.
// The hourly buckets outlive the shorter display history.
func (h *qualityHistory) classifyRecovery(name string, at int64, kind string) {
	if kind == "pppoe" {
		for i := len(h.Redials) - 1; i >= 0 && h.Redials[i].At >= at; i-- {
			if h.Redials[i].At == at {
				h.Redials[i].PPPoE++
				break
			}
		}
	}
	for i := len(h.Changes) - 1; i >= 0 && h.Changes[i].At >= at; i-- {
		e := &h.Changes[i]
		if e.At == at && e.Name == name && e.Kind == "wan.redial" {
			e.RedialType = kind
			break
		}
	}
}

func (q *qualityState) sample(r *Runtime, s Sample) {
	q.Lock()
	defer q.Unlock()
	live := r.now().Unix()
	now := s.End
	if now <= 0 {
		now = live
	}
	if q.at == 0 || now < q.at {
		q.Changes = slices.DeleteFunc(q.Changes, func(v qualityChange) bool { return v.At > now })
	}
	q.trimPoints(live)
	if now < q.at || q.at == 0 && len(q.Spans) > 0 && q.Spans[len(q.Spans)-1].End > now {
		// Keep only coverage preceding the new baseline. Never bridge the clock jump.
		for len(q.Spans) > 0 && q.Spans[len(q.Spans)-1].Start >= now {
			q.Spans = q.Spans[:len(q.Spans)-1]
		}
		if n := len(q.Spans); n > 0 {
			q.Spans[n-1].End = min(q.Spans[n-1].End, now)
		}
		q.prev = nil
		q.at = 0
		q.wan = ""
		if q.lastProbe > live {
			q.resetProbes()
		}
	}
	for len(q.Redials) > 0 && q.Redials[0].At <= now-3600 {
		q.Redials = q.Redials[1:]
	}
	for len(q.Redials) > 0 && q.Redials[len(q.Redials)-1].At > now {
		q.Redials = q.Redials[:len(q.Redials)-1]
	}
	continuous := s.Valid && q.at > 0 && now > q.at && now-q.at <= 300
	if now <= q.at {
		q.publish(r, live)
		return
	}
	if continuous && q.wan != "" {
		n := len(q.Spans)
		down := q.wan == "down"
		if n > 0 && q.Spans[n-1].End == q.at && q.Spans[n-1].Down == down {
			q.Spans[n-1].End = now
		} else if n == 0 || q.Spans[n-1].End <= q.at {
			q.Spans = qualityTail(q.Spans, qualitySpan{q.at, now, down, q.incident}, 4096)
		}
	}
	next := map[string]qualityWANBaseline{}
	unknown := len(s.Telemetry.WANs) == 0
	up, outageEvidence := false, false
	for i, w := range s.Telemetry.WANs {
		if !s.Valid || i >= 64 {
			unknown = true
			break
		}
		if !validNetwork.MatchString(w.Name) {
			unknown = true
			continue
		}
		old, ok := q.prev[w.Name]
		ok = ok && continuous && (old.at == q.at || now-old.at <= qualityTransitionTTL)
		if !w.Known {
			unknown = true
			if ok && now-old.at <= qualityTransitionTTL {
				// Preserve only the transition evidence. An old uptime must
				// not turn an unknown -> up observation into another redial.
				old.WANState = WANState{Up: old.Up}
				next[w.Name] = old
			}
			continue
		}
		up = up || w.Up
		emit := func(k, a string) {
			q.Changes = qualityTail(q.Changes, qualityChange{At: now, Name: w.Name, Kind: k, Address: a}, 512)
			level := "info"
			if k == "wan.down" {
				level = "warning"
			}
			r.Emit(k, w.Name, k, level)
		}
		if ok && old.Up != w.Up {
			if w.Up {
				emit("wan.up", "")
			} else {
				emit("wan.down", "")
			}
		}
		var carrier qualityCarrier
		if ok && (old.carrier.recovery == 0 || now-old.carrier.recovery <= qualityTransitionTTL) {
			carrier = old.carrier
		}
		if !w.Up {
			switch {
			case !w.carrierDown:
				// A logical disconnect is independent evidence from netifd.
				carrier = qualityCarrier{}
			case !ok || old.Up:
				if !carrier.pending {
					carrier = qualityCarrier{pending: true}
					if ok {
						carrier.uptime = old.Uptime
					}
				}
				carrier.recovery = 0
			}
		}
		if ok && w.Up && (!old.Up || w.Uptime > 0 && w.Uptime < old.Uptime) {
			q.addRedial(now)
			emit("wan.redial", "")
			switch {
			case w.Protocol == "pppoe" && old.sessionProtocol == "pppoe":
				if carrier.pending {
					// Only the interface recovery is known so far.
					q.classifyRecovery(w.Name, now, "other")
					carrier.recovery = now
				} else {
					q.classifyRecovery(w.Name, now, "pppoe")
				}
			case w.Protocol == "pppoe" && old.sessionProtocol == "":
				// No earlier protocol evidence.
			case validNetwork.MatchString(w.Protocol):
				q.classifyRecovery(w.Name, now, "other")
			}
		}
		// interfaces clears cached uptime on link loss. A positive reading
		// after that comes from a new dump, even if recovery happened earlier.
		if w.Up && carrier.pending && (w.Protocol != "pppoe" || w.Uptime > 0) {
			if carrier.recovery != 0 && w.Protocol == "pppoe" && w.Uptime < carrier.uptime {
				q.classifyRecovery(w.Name, carrier.recovery, "pppoe")
			}
			carrier = qualityCarrier{}
		}
		for j, p := range []*string{&w.IPv4, &w.IPv6} {
			a, err := netip.ParseAddr(*p)
			if err != nil {
				if prefix, e := netip.ParsePrefix(*p); e == nil {
					a = prefix.Addr()
				}
			}
			prior := []string{old.IPv4, old.IPv6}[j]
			if prior == "" && w.Up && a.IsGlobalUnicast() {
				for k := len(q.Changes) - 1; k >= 0; k-- {
					change := q.Changes[k]
					if change.Name == w.Name && change.Kind == "wan.ip" {
						last, e := netip.ParseAddr(change.Address)
						if e == nil && last.Is4() == (j == 0) {
							prior = change.Address
							break
						}
					}
				}
			}
			if !w.Up || !a.IsGlobalUnicast() || a.Zone() != "" || a.Is4() != (j == 0) {
				*p = prior
				continue
			}
			*p = a.String()
			if prior == "" {
				q.Changes = qualityTail(q.Changes, qualityChange{At: now, Name: w.Name, Kind: "wan.ip", Address: *p}, 512)
			} else if *p != prior {
				emit("wan.ip", *p)
			}
		}
		// A second WAN may remain unknown after this one goes down.
		// Keep evidence only for the same selected interface, without
		// extending the deadline or creating coverage during the gap.
		var onlineAt int64
		if w.Up {
			onlineAt = now
		} else if ok && old.onlineAt > 0 && (old.onlineAt == q.at || now-old.onlineAt <= qualityTransitionTTL) {
			// Adjacent known samples use the normal continuity limit. Only
			// evidence carried over unknown samples has the shorter TTL.
			onlineAt = old.onlineAt
			outageEvidence = true
		}
		// Only an online sample establishes a replacement session. A first
		// known down sample can still identify the disconnected protocol.
		// While down, missing data cannot erase evidence and a configured
		// switch to PPPoE cannot turn the first dial into a redial.
		protocol := w.Protocol
		if ok && !w.Up && old.sessionProtocol != "" && (protocol == "" || protocol == "pppoe") {
			protocol = old.sessionProtocol
		}
		next[w.Name] = qualityWANBaseline{carrier: carrier, WANState: w, at: now, onlineAt: onlineAt, sessionProtocol: protocol}
	}
	// The previous aggregate may have been up only through a removed WAN.
	q.incident = !up && !unknown && outageEvidence
	if up || !unknown {
		// A confirmed failure while another outlet is up cannot become
		// a new outage later just because the other outlet is deselected.
		for name, baseline := range next {
			if !baseline.Up && baseline.onlineAt != 0 {
				baseline.onlineAt = 0
				next[name] = baseline
			}
		}
	}
	q.prev = next
	q.at = now
	q.wan = ""
	if up {
		q.wan = "up"
	} else if !unknown {
		q.wan = "down"
	}
	q.publish(r, live)
}

type qualityDay struct {
	Date      string   `json:"date"`
	Covered   int64    `json:"covered"`
	Offline   int64    `json:"offline"`
	Longest   int64    `json:"longest"`
	Count     int64    `json:"count"`
	OnlinePct *float64 `json:"onlinePct"`
}

func qualityFloat(v float64) *float64 { return &v }
func (q *qualityState) read(ctx context.Context, r *Runtime, op string, raw json.RawMessage) (any, error) {
	if op != "summary" {
		return nil, errMethod
	}
	a := struct {
		From int64  `json:"from"`
		To   int64  `json:"to"`
		Zone string `json:"zone"`
	}{To: r.now().Unix(), Zone: "UTC"}
	if decodeArgs(raw, &a) != nil {
		return nil, errInvalid
	}
	if a.From == 0 {
		a.From = a.To - 86400
	}
	if a.From <= 0 || a.From >= a.To || a.To > 253402300799 || a.To-a.From > 93*86400 || len(a.Zone) > 80 {
		return nil, errInvalid
	}
	loc, err := time.LoadLocation(a.Zone)
	if err != nil {
		return nil, errInvalid
	}
	if err := queryLock(ctx, q); err != nil {
		return nil, err
	}
	days := []qualityDay{}
	changes := []qualityChange{}
	speeds := []qualitySpeed{}
	for _, e := range q.Changes {
		if e.At >= a.From && e.At < a.To {
			changes = append(changes, e)
		}
	}
	for _, s := range q.Speeds {
		if s.At >= a.From && s.At < a.To {
			speeds = append(speeds, s)
		}
	}
	now := r.now().Unix()
	_, issues := q.analysis(now)
	wan := q.wan
	if now < q.at || now-q.at > 300 {
		wan = ""
	}
	probes := []qualityProbe{}
	for _, p := range q.probes {
		if now >= p.At && now-p.At <= 2*int64(q.cfg.Interval) {
			probes = append(probes, p)
		}
	}
	spans := slices.Clone(q.Spans)
	points := slices.Clone(q.Points)
	lastSpeed, running := q.lastSpeed, q.running
	q.Unlock()

	for start := a.From; start < a.To; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		t := time.Unix(start, 0).In(loc)
		y, m, d := t.Date()
		// Missing local midnight may normalize backwards. Search for the
		// first second outside this civil date, including skipped days.
		lo, end := start+1, min(a.To, start+48*3600)
		for lo < end {
			mid := lo + (end-lo)/2
			yy, mm, dd := time.Unix(mid, 0).In(loc).Date()
			if yy == y && mm == m && dd == d {
				lo = mid + 1
			} else {
				end = mid
			}
		}
		if end <= start {
			return nil, errInvalid
		}
		day := qualityDay{Date: t.Format("2006-01-02")}
		for _, s := range spans {
			if s.Start >= end {
				break
			}
			duration := min(end, s.End) - max(start, s.Start)
			if duration <= 0 {
				continue
			}
			day.Covered += duration
			if s.Down {
				day.Offline += duration
				day.Longest = max(day.Longest, duration)
				if s.Incident && s.Start >= start {
					day.Count++
				}
			}
		}
		if day.Covered > 0 {
			day.OnlinePct = qualityFloat(100 * float64(day.Covered-day.Offline) / float64(day.Covered))
		}
		days = append(days, day)
		start = end
	}
	bins, events, oldest := qualityArchive(points, a.From, a.To)
	return map[string]any{"publicChanges": qualityPublicHistory(points, a.From, a.To), "probeHistory": bins, "probeEvents": events, "probeOldest": oldest, "lastSpeed": lastSpeed, "days": days, "changes": changes, "speeds": speeds, "running": running, "wan": wan, "probes": probes, "issues": issues}, nil
}
func (q *qualityState) write(ctx context.Context, r *Runtime, op string, raw json.RawMessage) (any, error) {
	if op != "speed" {
		return nil, errMethod
	}
	if decodeArgs(raw, &struct{}{}) != nil {
		return nil, errInvalid
	}
	q.Lock()
	defer q.Unlock()
	if !q.cfg.Speed.Enabled {
		return nil, errors.New("speed_disabled")
	}
	if !q.startSpeed(q.lifecycle, r, r.now().Unix()) {
		return nil, errors.New("speed_busy")
	}
	return map[string]bool{"running": true}, nil
}
