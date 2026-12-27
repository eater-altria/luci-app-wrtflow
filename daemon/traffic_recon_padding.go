package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Ethernet's smallest payload is 46 bytes. Some drivers pass the pad up
// to netdev, others strip it. Count by the IP header's declared length,
// alongside the unchanged packet bytes seen by the terminal meter.
const (
	minEthernetPayload = 46
	lanPaddingCounters = 2 * (minEthernetPayload - 20)
)

func paddingRules(lans []Network, devices map[string]string, up, down string) string {
	var b strings.Builder
	for _, dir := range []string{"up", "down"} {
		hook, priority, limit, selectors := "ingress", -501, minEthernetPayload, up
		if dir == "down" {
			hook, priority, limit, selectors = "egress", 501, minEthernetPayload+int(ethernetHeader), down
		}
		for n := 20; n < minEthernetPayload; n++ {
			fmt.Fprintf(&b, "counter lp%c%d { packets 0 bytes 0 }\n", dir[0], n)
		}
		fmt.Fprintf(&b, "chain size_%s {\n", dir)
		for n := 20; n < minEthernetPayload; n++ {
			fmt.Fprintf(&b, "ip length %d counter name lp%c%d\n", n, dir[0], n)
			if n >= 40 {
				fmt.Fprintf(&b, "ip6 length %d counter name lp%c%d\n", n-40, dir[0], n)
			}
		}
		fmt.Fprintf(&b, "}\nchain pad_%s {\n%s}\n", dir, selectors)
		for i, lan := range lans {
			name := fmt.Sprintf("pad%c%d", dir[0], i)
			devices[name] = lan.L3
			// Avoid traversing any endpoint or length rules for normal packets.
			fmt.Fprintf(&b, "chain %s { type filter hook %s device %q priority %d; policy accept;\nmeta length <= %d goto pad_%s\n}\n", name, hook, lan.L3, priority, limit, dir)
		}
	}
	return b.String()
}

// Only remove observed padding, never the whole short packet. The netdev
// lists are sequential reads and can straddle a packet. Discard a sample
// if the short frames alone exceed the measured bytes in either direction.
func (cur edgePacketSample) clientPayload(prev edgePacketSample, raw Bytes, elapsed time.Duration) (Bytes, bool) {
	for _, dir := range []string{"u", "d"} {
		amount, header := &raw.Up, uint64(0)
		if dir == "d" {
			amount, header = &raw.Down, ethernetHeader
		}
		remaining := *amount
		for size := uint64(20); size < minEthernetPayload; size++ {
			name := "lp" + dir + strconv.Itoa(int(size))
			b, n, ok := cur.delta(prev, name, elapsed)
			if !ok || n > b/(header+size) || b > n*(minEthernetPayload+header) {
				return Bytes{}, false
			}
			// Egress Ethernet headers have already been removed from raw.
			observed := b - n*header
			if observed > remaining {
				return Bytes{}, false
			}
			remaining -= observed
			*amount -= observed - n*size
		}
	}
	return raw, true
}
