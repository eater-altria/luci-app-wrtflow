package main

import (
	"context"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// Series numbers are local to the retained history. Neither an endpoint nor
// a digest of a potentially guessable URL or address is a persistent key.
type qualitySession struct {
	target    qualityTarget
	series    uint32
	addresses [2]netip.Addr
}

func (q *qualityState) prepareSessions(targets []qualityTarget) {
	next := make(map[string]*qualitySession, len(targets))
	for _, t := range targets {
		if old := q.sessions[t.ID]; old != nil && old.target == t {
			next[t.ID] = old
			continue
		}
		// A restored counter may be at uint32's limit. Reserve zero for
		// legacy rows and never reuse a retained identity after wrap.
		q.sequence++
		for q.sequence == 0 || slices.ContainsFunc(q.Points, func(p qualityPoint) bool {
			return p.ID == t.ID && p.Series == q.sequence
		}) {
			q.sequence++
		}
		next[t.ID] = &qualitySession{target: t, series: q.sequence}
	}
	q.sessions = next
}

// No public address is retained across a restart. Each address family has
// its own first observation, so dual-stack endpoint rotation is not a change.
func (s *qualitySession) observePublic(r *Runtime, addr netip.Addr) string {
	if !addr.IsValid() {
		return ""
	}
	i, suffix := 0, "4"
	if addr.Is6() {
		i, suffix = 1, "6"
	}
	old := s.addresses[i]
	s.addresses[i] = addr
	if !old.IsValid() {
		return "baseline" + suffix
	}
	if old == addr {
		return ""
	}
	r.Emit("quality.publicIPChanged", s.target.ID, "quality.publicIPChanged", "info")
	return "changed" + suffix
}

var qualitySpecial = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func qualityPublicAddress(text string) netip.Addr {
	a, err := netip.ParseAddr(strings.Trim(text, " \r\n\t"))
	if err != nil || a.Zone() != "" || a.Is4In6() || !a.IsGlobalUnicast() || a.IsPrivate() || a.Is6() && a.As16()[0]&0xe0 != 0x20 {
		return netip.Addr{}
	}
	for _, block := range qualitySpecial {
		if block.Contains(a) {
			return netip.Addr{}
		}
	}
	return a
}

func qualityPublicRequest(ctx context.Context, client *http.Client, target string) netip.Addr {
	var unknown netip.Addr
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil || req.URL.Scheme != "https" || !qualityURL(target, false) {
		return unknown
	}
	req.Header.Set("User-Agent", "")
	req.Header.Set("Accept", "text/plain")
	resp, err := client.Do(req)
	if err != nil {
		return unknown
	}
	defer resp.Body.Close()
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || media != "text/plain" || resp.StatusCode != http.StatusOK || resp.ContentLength > 64 || resp.Header.Get("Content-Encoding") != "" {
		return unknown
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 65))
	if err != nil || len(data) > 64 {
		return unknown
	}
	return qualityPublicAddress(string(data))
}

type qualityPublicMark struct {
	At     int64  `json:"at"`
	ID     string `json:"id"`
	Series uint32 `json:"series"`
	Kind   string `json:"kind"`
}

func qualityPublicHistory(points []qualityPoint, from, to int64) []qualityPublicMark {
	marks := []qualityPublicMark{}
	for _, p := range points {
		if p.Public != "" && p.At >= from && p.At < to {
			marks = qualityTail(marks, qualityPublicMark{p.At, p.ID, p.Series, p.Public}, 128)
		}
	}
	return marks
}
