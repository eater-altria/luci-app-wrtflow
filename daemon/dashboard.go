package main

import (
	"context"
	"maps"
	"slices"
	"strings"
)

// Keep the physical keys of archived counters immutable. A view projects
// their current ownership at query time, including a primary MAC which has
// never carried any traffic. A bookmarked member still resolves to the group.
type dashboardIndex struct {
	owner    map[string]string
	first    map[string]int64
	physical map[string]Entity
}

// Historical identities can outlive the device directory. Resolve only
// missing lifetimes from the snapshot. Only legacy rows without a first
// timestamp need a local counter search. Each query owns its index.
func (idx *dashboardIndex) fallback(ctx context.Context, h *History, q Query) error {
	if idx.first == nil {
		// A pure ownership projection carries no lifecycle information.
		return ctx.Err()
	}
	var missing map[string]struct{}
	for k, e := range h.entities {
		if !strings.HasPrefix(k, "d:") || idx.first[k] > 0 {
			continue
		}
		if e.First > 0 {
			idx.first[k] = e.First
			continue
		}
		if missing == nil {
			missing = make(map[string]struct{})
		}
		missing[k] = struct{}{}
		idx.first[k] = e.Seen
		if e.Seen <= 0 {
			idx.first[k] = q.To
		}
	}
	if len(missing) == 0 {
		return ctx.Err()
	}
	h.visit(q.From, q.To, func(f Frame) {
		if !f.Clients || len(missing) == 0 || ctx.Err() != nil {
			return
		}
		for _, v := range f.Values {
			key := v.Key
			if owner := idx.owner[key]; owner != "" {
				key = owner
			}
			if _, ok := missing[key]; ok {
				idx.first[key] = earlierEvidence(idx.first[key], f.Start)
				delete(missing, key)
			}
		}
	})
	return ctx.Err()
}

func (r *Runtime) dashboard(ctx context.Context, q Query) (Result, error) {
	history, st, err := r.View(ctx)
	if err != nil {
		return Result{}, err
	}
	h := *history
	now := r.now().Unix()
	clients, future, _ := r.deviceStatus(now)
	idx := dashboardIndex{owner: map[string]string{}, first: map[string]int64{}, physical: history.entities}
	h.entities = maps.Clone(h.entities)
	var icons map[string]string
	for _, d := range clients {
		key := d.Key
		if slices.Contains(d.Members, q.Target) {
			key = q.Target
		}
		if d.Icon != "" {
			if icons == nil {
				icons = make(map[string]string)
			}
			icons[key] = d.Icon
		}
		e := h.entities[key]
		e.Key, e.Role, e.MAC = key, "device", strings.TrimPrefix(key, "d:")
		if d.Name != "" {
			e.Name = d.Name
		}
		e.Present = !future && d.State == "online"
		e.Seen = max(e.Seen, d.Last)
		idx.first[key] = d.First
		for _, member := range d.Members {
			if member != key {
				memberInfo := h.entities[member]
				e.First = earlierEvidence(e.discovery(), memberInfo.discovery())
				if memberInfo.Seen > e.Seen {
					e.Seen = memberInfo.Seen
				}
				idx.owner[member] = key
				delete(h.entities, member)
			}
		}
		h.entities[key] = e
	}
	result, err := h.queryContext(ctx, q, st, now, &idx)
	if err != nil {
		return result, err
	}
	// Use the resolved range. Negative starts and open ends refer to the
	// latest frame, and can differ from the router's current wall time.
	if err := acquireUntil(ctx, r.mu.TryRLock); err != nil {
		return Result{}, err
	}
	events := make([]Event, 0)
	for _, e := range r.events {
		if e.At >= result.From && e.At < result.To && e.At <= now {
			events = append(events, e)
		}
	}
	r.mu.RUnlock()
	result.Events = &events
	// Filter only the output. Physical timestamps remain evidence for
	// historical slices, even when the local clock has moved backwards.
	for i := range result.Rows {
		row := &result.Rows[i]
		if row.Role != "device" {
			continue
		}
		row.Icon = icons[row.Key]
		if row.Seen > now {
			row.Seen = 0
			row.Present = false
		}
		if row.First > now {
			row.First = 0
		}
		if future {
			row.Present = false
		}
	}
	return result, err
}

// Only a physical First strictly inside the frame narrows its byte domain.
// Legacy observations, including discovery at frame end, keep the full frame.
func counterStart(f Frame, first int64) int64 {
	if first > f.Start && first < f.End {
		return first
	}
	return f.Start
}
