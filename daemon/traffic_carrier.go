package main

import "slices"

// Keep the original netifd lookup semantics, but do not lose evidence of
// shared devices when duplicate or non-selectable network names are skipped.
type carrierAlias struct{ name, logical, device string }

func (s *Sampler) indexNetworks(rows []Network, carriers map[string]string) {
	s.networks = map[string]Network{}
	s.carrierAliases = nil
	for _, n := range rows {
		if validNetwork.MatchString(n.Name) {
			prev, found := s.networks[n.Name]
			s.networks[n.Name] = n
			if !found {
				continue
			}
			n = prev
		}
		if len(carriers) > 0 && (n.Up || n.upUnknown || carriers[n.Name] != "") {
			s.carrierAliases = append(s.carrierAliases, carrierAlias{n.Name, n.L3, n.Device})
		}
	}
}

func (o *Observation) carrierConflict() {
	o.issue("pppoe_conflict", "PPPoE 承载绑定冲突或接口已重建，本段外网汇总留空", "核对拨号网络、独占承载和 VLAN 层级，等待新基线。")
}

// Follow both directions separately. Walking back up from a common VLAN
// parent would incorrectly make independent sibling VLANs conflict.
type carrierGraph struct {
	parents, children map[string][]string
	ambiguous         map[string]bool
}

func newCarrierGraph(links map[string]Link, networks map[string]Network, aliases []carrierAlias) carrierGraph {
	g := carrierGraph{map[string][]string{}, map[string][]string{}, map[string]bool{}}
	byIndex := map[string]string{}
	for name, l := range links {
		if l.Index == "" {
			continue
		}
		if other := byIndex[l.Index]; other != "" {
			g.ambiguous[other], g.ambiguous[name] = true, true
		}
		byIndex[l.Index] = name
	}
	add := func(name string) {
		if name == "" {
			return
		}
		if _, ok := g.parents[name]; ok {
			return
		}
		g.parents[name] = nil
		walkLower(name, links[name], byIndex, func(parent string) {
			if parent != "" {
				g.parents[name] = append(g.parents[name], parent)
				g.children[parent] = append(g.children[parent], name)
			}
		})
	}
	for name := range links {
		add(name)
	}
	for _, n := range networks {
		add(n.Device)
		add(n.L3)
	}
	for _, a := range aliases {
		add(a.logical)
		add(a.device)
	}
	return g
}

func carrierReach(edges map[string][]string, queue ...string) map[string]bool {
	seen := make(map[string]bool)
	for _, name := range queue {
		seen[name] = true
	}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		for _, next := range edges[name] {
			if !seen[next] {
				seen[next] = true
				queue = append(queue, next)
			}
		}
	}
	return seen
}

func (g carrierGraph) dedicated(w WANState, links map[string]Link, networks map[string]Network, aliases []carrierAlias) bool {
	dev := w.Carrier
	l := links[dev]
	if !l.Up || l.Index == "" || l.Role == "lan" || g.ambiguous[w.Device] || g.ambiguous[dev] {
		return false
	}
	// A cached netifd mapping must agree with every explicit lower link
	// on every sample. A dotted PPP name alone is not topology evidence.
	session := links[w.Device]
	// A stale iflink still contradicts the binding after its device disappears
	// from the name graph. Only zero, self and absent indices give no evidence.
	if idx := session.IfLink; idx != "" && idx != "0" && idx != session.Index && idx != l.Index {
		return false
	}
	if len(session.Lower) != 0 || session.IfLink != "" {
		for _, lower := range g.parents[w.Device] {
			if lower != dev {
				return false
			}
		}
	}
	parents := carrierReach(g.parents, dev)
	// Some PPP drivers omit the lower link. Check upper devices on both
	// sides of the netifd binding even when sysfs does not join them.
	children := carrierReach(g.children, dev, w.Device)
	for name := range parents {
		if g.ambiguous[name] || links[name].Role == "lan" {
			return false
		}
	}
	if parents[w.Device] {
		return false
	}
	for name := range children {
		if name != dev && name != w.Device && links[name].Up {
			return false
		}
	}
	occupied := func(other string) bool { return parents[other] || children[other] }
	for _, a := range aliases {
		if occupied(a.logical) || occupied(a.device) {
			return false
		}
	}
	for name, n := range networks {
		if name == w.Name || (!n.Up && !n.upUnknown) {
			continue
		}
		if occupied(n.L3) || occupied(n.Device) {
			return false
		}
	}
	return true
}

// An unresolved request has an empty logical name and must not share a
// baseline with a subsequent valid mapping or the default logical source.
type carrierBinding struct{ network, logical, carrier, index string }

// Resolve counters independently of the logical devices used for nft hooks.
// lastWAN still tracks the session interfaces and their indices.
func (s *Sampler) wanCounters(o *Observation, wan []string, links map[string]Link) ([]string, []carrierBinding, bool) {
	counters := wan
	var signature []carrierBinding
	ok := true
	var graph carrierGraph
	for i := range o.Telemetry.WANs {
		w := &o.Telemetry.WANs[i]
		pos := slices.Index(wan, w.Device)
		requested := s.selectedCarriers[w.Name]
		if requested == "" {
			if w.Known && w.Up && pos >= 0 {
				w.CounterDevice = w.Device
			}
			continue
		}
		duplicate := slices.ContainsFunc(s.carrierAliases, func(a carrierAlias) bool { return a.name == w.Name })
		if !duplicate && w.Known && !s.networks[w.Name].Up {
			continue
		}
		if graph.parents == nil {
			graph = newCarrierGraph(links, s.networks, s.carrierAliases)
			counters = slices.Clone(wan)
		}
		if !w.Known || !w.Up || pos < 0 || duplicate || requested != w.Carrier || !graph.dedicated(*w, links, s.networks, s.carrierAliases) {
			o.carrierConflict()
			signature = append(signature, carrierBinding{network: w.Name, carrier: requested})
			ok = false
			continue
		}
		rebuilt := false
		counters[pos] = requested
		signature = append(signature, carrierBinding{w.Name, w.Device, requested, links[requested].Index})
		for _, prev := range s.lastCounter {
			if prev.network == w.Name && prev.logical != "" && prev.logical != w.Device {
				rebuilt = true
			}
		}
		for _, name := range []string{w.Device, requested} {
			old, cur := s.links[name], links[name]
			if old.Index != "" && (old.Index != cur.Index || old.IfLink != cur.IfLink || !slices.Equal(old.Lower, cur.Lower)) {
				rebuilt = true
			}
		}
		// Keep the new signature as the next baseline, but publish only
		// sources that passed the generation checks for this path.
		if rebuilt {
			o.carrierConflict()
			ok = false
			continue
		}
		w.CounterDevice = requested
	}
	return counters, signature, ok
}
