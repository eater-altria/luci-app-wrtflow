package main

// The current mapping labels historical interface columns. It cannot prove
// that the topology or PPP session was unchanged throughout the query.
type trafficPPPoE struct {
	Name                     string       `json:"name"`
	Logical                  string       `json:"logical"`
	Carrier                  string       `json:"carrier"`
	Source                   string       `json:"source"`
	Session                  trafficMeter `json:"session"`
	Underlay                 trafficMeter `json:"underlay"`
	logicalSlot, carrierSlot int
}

// Traffic selection admits eight WANs. Share a slot when multiple logical
// networks refer to the same underlying counter; never add it to the WAN.
const trafficCompareLimit = 8

type trafficComparison struct {
	pairs        []trafficPPPoE
	slots        map[string]int
	values       [2 * trafficCompareLimit]Bytes
	present      uint16
	lanDirection bool
}

func (c *trafficComparison) slot(device string) int {
	key := "i:" + device
	if i, ok := c.slots[key]; ok {
		return i
	}
	if c.slots == nil {
		c.slots = make(map[string]int)
	}
	i := len(c.slots)
	c.slots[key] = i
	return i
}

func (c *trafficComparison) selectWANs(wans []WANState, entities map[string]Entity) {
	wans = wans[:min(len(wans), trafficCompareLimit)]
selected:
	for _, w := range wans {
		if w.Protocol != "pppoe" || !validNetwork.MatchString(w.Name) || w.Device == w.Carrier ||
			w.Device == "lo" || w.Carrier == "lo" || !validInterface.MatchString(w.Device) || !validInterface.MatchString(w.Carrier) {
			continue
		}
		for _, p := range c.pairs {
			if p.Name == w.Name {
				continue selected
			}
		}
		if c.pairs == nil {
			c.pairs = make([]trafficPPPoE, 0, len(wans))
		}
		source := "unavailable"
		switch w.CounterDevice {
		case w.Device:
			source = "logical"
		case w.Carrier:
			source = "carrier"
		}
		c.pairs = append(c.pairs, trafficPPPoE{
			Name: w.Name, Logical: w.Device, Carrier: w.Carrier, Source: source,
			logicalSlot: c.slot(w.Device), carrierSlot: c.slot(w.Carrier),
		})
	}
	// measuredLink reverses RX/TX for LAN interfaces. The role is not
	// recorded per frame, so swapping historical bytes back is unsafe.
	// Keep the mapping and source, but never match a LAN slot.
	for key := range c.slots {
		if entities[key].Role == "lan" {
			delete(c.slots, key)
			c.lanDirection = true
		}
	}
}

func (c *trafficComparison) observe(v Value) {
	if i, ok := c.slots[v.Key]; ok {
		c.values[i] = v.Bytes
		c.present |= 1 << i
	}
}

// Presence is local to the frame. A measured zero is valid, while a
// missing peer cannot borrow coverage from another interval.
func (c *trafficComparison) finish(from, to, duration int64) {
	mask := c.present
	c.present = 0
	for i := range c.pairs {
		p := &c.pairs[i]
		if mask&(1<<p.logicalSlot) == 0 || mask&(1<<p.carrierSlot) == 0 {
			continue
		}
		p.Session.add(c.values[p.logicalSlot].part(from, to, duration))
		p.Underlay.add(c.values[p.carrierSlot].part(from, to, duration))
		p.Session.Seconds += to - from
		p.Underlay.Seconds += to - from
	}
}

func trafficLayerGap(x, y uint64) bool {
	hi, lo := max(x, y), min(x, y)
	// ceil(hi * 3 / 20) without floating-point rounding or uint64 overflow.
	return hi-lo >= 128<<10 && hi-lo >= hi/20*3+(hi%20*3+19)/20
}

func (c *trafficComparison) gap() bool {
	for _, p := range c.pairs {
		if p.Session.Seconds > 0 && (trafficLayerGap(p.Session.Down, p.Underlay.Down) || trafficLayerGap(p.Session.Up, p.Underlay.Up)) {
			return true
		}
	}
	return false
}
