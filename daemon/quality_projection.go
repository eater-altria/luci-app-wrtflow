package main

import (
	"bytes"
	"encoding/json"
	"slices"
)

// The state store binds these deltas to the exact base JSON. Indexes refer
// to the original order, including endpoint replacements in the same second.
type qualityExtraPoint struct {
	Index int `json:"index"`
	qualityPoint
}

// Even a sub-MiB array of empty objects could allocate hundreds of
// thousands of full probe records before a post-decode length check.
type qualityExtraPoints []qualityExtraPoint

func (out *qualityExtraPoints) UnmarshalJSON(raw []byte) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
		return errInvalid
	}
	for d.More() {
		var p qualityExtraPoint
		if len(*out) >= qualityPointLimit || d.Decode(&p) != nil {
			return errInvalid
		}
		*out = append(*out, p)
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim(']') {
		return errInvalid
	}
	return nil
}

type qualityExtra struct {
	Ookla       []qualitySpeed     `json:"ookla,omitempty"`
	Series      map[string]uint32  `json:"series,omitempty"`
	Omitted     qualityExtraPoints `json:"omitted,omitempty"`
	RedialTypes []string           `json:"redialTypes,omitempty"`
	PPPoE       []int              `json:"pppoe,omitempty"`
}

// The last observation wins, not the largest sequence number (which can
// wrap). A latest publicip endpoint leaves no fallback under that ID in r1.
func qualityLatest(points []qualityPoint) map[string]qualitySeries {
	latest := make(map[string]qualitySeries)
	for _, p := range points {
		latest[p.ID] = p.qualitySeries
	}
	return latest
}

func qualityVisible(p qualityPoint, latest map[string]qualitySeries) bool {
	return p.Kind != "publicip" && latest[p.ID] == p.qualitySeries
}

func splitQualityState(in qualityHistory) (base qualityHistory, evidence any) {
	base = in
	var extra qualityExtra
	// Existing results always precede new CLI measurements. Keep the base
	// readable by versions with a strict schema and smaller byte counters.
	base.Speeds = slices.Clone(in.Speeds)
	for i, s := range base.Speeds {
		if s.Source == "ookla" {
			extra.Ookla = base.Speeds[i:]
			base.Speeds = base.Speeds[:i:i]
			break
		}
		base.Speeds[i].Source = ""
	}
	latest := qualityLatest(in.Points)
	base.Points = nil
	for i, p := range in.Points {
		if !qualityVisible(p, latest) {
			extra.Omitted = append(extra.Omitted, qualityExtraPoint{i, p})
			continue
		}
		if p.Series != 0 {
			if extra.Series == nil {
				extra.Series = make(map[string]uint32)
			}
			extra.Series[p.ID] = p.Series
			p.Series = 0
		}
		base.Points = append(base.Points, p)
	}
	for i, c := range in.Changes {
		if c.RedialType == "" {
			continue
		}
		if extra.RedialTypes == nil {
			base.Changes = slices.Clone(in.Changes)
			extra.RedialTypes = make([]string, len(in.Changes))
		}
		extra.RedialTypes[i] = c.RedialType
		base.Changes[i].RedialType = ""
	}
	for i, b := range in.Redials {
		if b.PPPoE == 0 {
			continue
		}
		if extra.PPPoE == nil {
			base.Redials = slices.Clone(in.Redials)
			extra.PPPoE = make([]int, len(in.Redials))
		}
		extra.PPPoE[i] = b.PPPoE
		base.Redials[i].PPPoE = 0
	}
	if extra.Series == nil && extra.Omitted == nil && extra.RedialTypes == nil && extra.PPPoE == nil && extra.Ookla == nil {
		return base, nil
	}
	return base, extra
}

func (e qualityExtra) points(base []qualityPoint) ([]qualityPoint, error) {
	n := len(base) + len(e.Omitted)
	if n > qualityPointLimit || len(e.Series) > len(base) {
		return nil, errInvalid
	}
	used := make(map[string]bool)
	points := make([]qualityPoint, n)
	j := 0
	for i := range points {
		if j < len(e.Omitted) && e.Omitted[j].Index == i {
			points[i] = e.Omitted[j].qualityPoint
			j++
			continue
		}
		if i-j >= len(base) {
			return nil, errInvalid
		}
		p := base[i-j]
		if p.Series != 0 || p.Public != "" || p.Kind == "publicip" {
			return nil, errInvalid
		}
		if s := e.Series[p.ID]; s != 0 {
			p.Series = s
			used[p.ID] = true
		}
		points[i] = p
	}
	if j != len(e.Omitted) || len(used) != len(e.Series) || !validQualityPoints(points) {
		return nil, errInvalid
	}
	// Every inserted row must be ineligible for r1 and every retained row
	// must still be visible. A newer injected endpoint cannot displace a
	// base row, even if their r1 counters happen to be identical.
	latest := qualityLatest(points)
	j = 0
	for i, p := range points {
		hidden := j < len(e.Omitted) && e.Omitted[j].Index == i
		if hidden == qualityVisible(p, latest) {
			return nil, errInvalid
		}
		if hidden {
			j++
		}
	}
	return points, nil
}

func joinQualityState(base, evidence json.RawMessage) (json.RawMessage, error) {
	var h qualityHistory
	var extra qualityExtra
	if len(base) > maxModuleState || len(evidence) > maxModuleState || decodeArgs(base, &h) != nil || decodeArgs(evidence, &extra) != nil {
		return nil, errInvalid
	}
	if len(extra.Series)+len(extra.Omitted)+len(extra.RedialTypes)+len(extra.PPPoE)+len(extra.Ookla) == 0 {
		return nil, errInvalid
	}
	if len(h.Changes) > 512 || len(h.Redials) > 3600 || len(h.Spans) > 4096 || len(h.Speeds)+len(extra.Ookla) > 64 ||
		extra.RedialTypes != nil && len(extra.RedialTypes) != len(h.Changes) ||
		extra.PPPoE != nil && len(extra.PPPoE) != len(h.Redials) {
		return nil, errInvalid
	}
	for _, s := range extra.Ookla {
		if s.Source != "ookla" {
			return nil, errInvalid
		}
	}
	h.Speeds = append(h.Speeds, extra.Ookla...)
	// The last 512 changes and the rolling hour of redials expire
	// independently. A rollback may also shorten either history. Match
	// only by the original recovery second, including delayed confirmation.
	type detailCounts struct{ retained, confirmed int }
	details := make(map[int64]detailCounts)
	for i, c := range h.Changes {
		if c.RedialType != "" {
			return nil, errInvalid
		}
		if extra.RedialTypes != nil {
			kind := extra.RedialTypes[i]
			if kind != "" && (c.Kind != "wan.redial" || kind != "pppoe" && kind != "other") {
				return nil, errInvalid
			}
			h.Changes[i].RedialType = kind
		}
		if c.Kind == "wan.redial" {
			d := details[c.At]
			d.retained++
			if h.Changes[i].RedialType == "pppoe" {
				d.confirmed++
			}
			details[c.At] = d
		}
	}
	for i, b := range h.Redials {
		if b.PPPoE != 0 || b.Count < 1 || b.Count > 64 {
			return nil, errInvalid
		}
		count := 0
		if extra.PPPoE != nil {
			count = extra.PPPoE[i]
		}
		// Only missing rows could hide additional confirmations. An
		// observed redial with unknown protocol was never counted as PPPoE.
		d := details[b.At]
		missing := b.Count - d.retained
		if count < d.confirmed || count > d.confirmed+missing {
			return nil, errInvalid
		}
		h.Redials[i].PPPoE = count
	}
	var err error
	h.Points, err = extra.points(h.Points)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(h)
	if err != nil || len(raw) > maxModuleState {
		return nil, errInvalid
	}
	return raw, nil
}
