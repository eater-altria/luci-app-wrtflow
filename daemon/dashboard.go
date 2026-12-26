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
	owner map[string]string
	first map[string]int64
}

func (r *Runtime) dashboard(ctx context.Context, q Query) (Result, error) {
	history, st, err := r.View(ctx)
	if err != nil {
		return Result{}, err
	}
	h := *history
	clients := r.Devices()
	idx := dashboardIndex{owner: map[string]string{}, first: map[string]int64{}}
	h.entities = maps.Clone(h.entities)
	for _, d := range clients {
		key := d.Key
		if slices.Contains(d.Members, q.Target) {
			key = q.Target
		}
		e := h.entities[key]
		e.Key, e.Role, e.MAC = key, "device", strings.TrimPrefix(key, "d:")
		if d.Name != "" {
			e.Name = d.Name
		}
		e.Present = d.State == "online"
		e.Seen = max(e.Seen, d.Last)
		idx.first[key] = d.First
		for _, member := range d.Members {
			if member != key {
				memberInfo := h.entities[member]
				if memberInfo.Seen > e.Seen {
					e.Seen = memberInfo.Seen
				}
				idx.owner[member] = key
				delete(h.entities, member)
			}
		}
		h.entities[key] = e
	}
	return h.queryContext(ctx, q, st, r.now().Unix(), &idx)
}
