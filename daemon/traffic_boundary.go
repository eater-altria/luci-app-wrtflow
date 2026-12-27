package main

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"strconv"
	"strings"
)

type pppBoundary struct {
	rules   string
	devices map[string]string
	epoch   string
}

func (s *Sampler) pppoeBoundary(o *Observation, links map[string]Link, lans []Network) (pppBoundary, bool) {
	return s.pppoeBoundaryFS(o, links, lans, os.DirFS("/"))
}

func boundaryRead(root fs.FS, path string, limit int64) string {
	f, err := root.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) > limit {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func boundaryMAC(raw string) string {
	m, err := net.ParseMAC(raw)
	if err != nil || len(m) != 6 || m[0]&1 != 0 || m.String() == "00:00:00:00:00:00" || !strings.EqualFold(m.String(), raw) {
		return ""
	}
	return m.String()
}

type boundarySession struct {
	id   uint16
	peer string
}

// Linux prints the __be16 session field as a native integer, padded to
// eight hex digits. Match the corresponding network-order value on wire.
func boundarySessions(root fs.FS) map[string]boundarySession {
	lines := strings.Split(boundaryRead(root, "proc/net/pppoe", 16384), "\n")
	if len(lines) < 2 || strings.Join(strings.Fields(lines[0]), " ") != "Id Address Device" {
		return nil
	}
	out := map[string]boundarySession{}
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) != 3 || len(fields[0]) != 8 || !validInterface.MatchString(fields[2]) {
			return nil
		}
		raw, err := strconv.ParseUint(fields[0], 16, 16)
		peer := boundaryMAC(fields[1])
		if err != nil || raw == 0 || raw == 65535 || peer == "" {
			return nil
		}
		var wire [2]byte
		binary.NativeEndian.PutUint16(wire[:], uint16(raw))
		dev := fields[2]
		if _, duplicate := out[dev]; duplicate {
			out[dev] = boundarySession{}
			continue
		}
		out[dev] = boundarySession{binary.BigEndian.Uint16(wire[:]), peer}
	}
	return out
}

// Recheck the sampled identity at the same boundary as the encapsulation.
// A bridge hook sees its own Ethernet header, not the slave's framing.
func boundaryLink(root fs.FS, name string, l Link, kind string) (string, bool) {
	idx, err := strconv.ParseUint(l.Index, 10, 31)
	if !validInterface.MatchString(name) || name == "lo" || !l.Up || err != nil || idx == 0 || l.IfLink == "" {
		return "", false
	}
	dir := "sys/class/net/" + name + "/"
	read := func(k string) string { return boundaryRead(root, dir+k, 4096) }
	if read("ifindex") != l.Index || read("iflink") != l.IfLink {
		return "", false
	}
	if kind == "ppp" {
		return "", read("type") == "512" && l.Role == "wan"
	}
	if l.Role != kind || l.IfLink != l.Index || read("type") != "1" || read("addr_len") != "6" {
		return "", false
	}
	mac := boundaryMAC(read("address"))
	if mac == "" {
		return "", false
	}
	for _, key := range []string{"master", "wireless", "phy80211"} {
		if _, err := fs.Stat(root, dir+key); !errors.Is(err, fs.ErrNotExist) {
			return "", false
		}
	}
	event := "\n" + read("uevent") + "\n"
	if !strings.Contains(event, "\nINTERFACE="+name+"\n") || !strings.Contains(event, "\nIFINDEX="+l.Index+"\n") {
		return "", false
	}
	if _, err := fs.Stat(root, dir+"bridge"); err == nil {
		return mac, kind == "lan" && read("bridge/vlan_filtering") == "0"
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	info, err := fs.Stat(root, dir+"device")
	return mac, err == nil && info.IsDir() && len(l.Lower) == 0 && !strings.Contains(event, "\nDEVTYPE=")
}

func (s *Sampler) pppoeBoundaryFS(o *Observation, links map[string]Link, lans []Network, root fs.FS) (pppBoundary, bool) {
	var none pppBoundary
	if o == nil || o.Offload || s.offload || s.unknownDefaults || len(lans) == 0 || len(lans) > 8 || len(o.Telemetry.WANs) == 0 || len(o.Telemetry.WANs) > 8 {
		return none, false
	}
	for _, issue := range o.Telemetry.Issues {
		switch issue.Code {
		case "wan_overlap", "wan_conflict", "wan_unknown", "pppoe_conflict", "lan_down", "lan_partial", "lan_link", "no_prefix", "offload_unknown", "link_down", "no_lan", "no_wan":
			return none, false
		}
	}
	sessions := boundarySessions(root)
	if len(sessions) == 0 {
		return none, false
	}
	graph := newCarrierGraph(links, s.networks, s.carrierAliases)
	epoch := sha256.New()
	seen := map[string]bool{}
	for _, lan := range lans {
		dev := lan.L3
		l := links[dev]
		mac, ok := boundaryLink(root, dev, l, "lan")
		if !ok || !lan.Up || lan.upUnknown || graph.ambiguous[dev] || seen[dev] {
			return none, false
		}
		seen[dev] = true
		fmt.Fprintf(epoch, "lan %s %s %s\n", dev, l.Index, mac)
	}
	var rules strings.Builder
	rules.WriteString("counter pwdown { packets 0 bytes 0 }\ncounter pwup { packets 0 bytes 0 }\n")
	devices := map[string]string{}
	for i, w := range o.Telemetry.WANs {
		n := s.networks[w.Name]
		dev := w.Carrier
		session := sessions[dev]
		if !w.Known || !w.Up || !n.Up || n.upUnknown || w.Protocol != "pppoe" || n.Protocol != "pppoe" || n.L3 != w.Device || n.Device != dev || w.Index != links[w.Device].Index || session.id == 0 || seen[dev] || seen[w.Device] || (w.CounterDevice != w.Device && w.CounterDevice != dev) {
			return none, false
		}
		for _, a := range s.carrierAliases {
			if a.name == w.Name {
				return none, false
			}
		}
		if !graph.dedicated(w, links, s.networks, s.carrierAliases) {
			return none, false
		}
		if _, ok := boundaryLink(root, w.Device, links[w.Device], "ppp"); !ok {
			return none, false
		}
		local, ok := boundaryLink(root, dev, links[dev], "wan")
		if !ok || local == session.peer {
			return none, false
		}
		seen[dev], seen[w.Device] = true, true
		fmt.Fprintf(epoch, "wan %s %s %s %s %s %s\n", w.Name, w.Device, w.Index, links[w.Device].IfLink, links[dev].Index, w.CounterDevice)
		// Untagged Ethernet: VT/code, session, length, two-byte PPP protocol,
		// then IP. Reject control packets, compressed protocols and wrong peers.
		chain := func(prefix, hook, counter, src, dst string, priority int) {
			name := fmt.Sprintf("%s%d", prefix, i)
			devices[name] = dev
			fmt.Fprintf(&rules, "chain %s { type filter hook %s device %q priority %d; policy accept;\n", name, hook, dev, priority)
			for _, ip := range []struct{ protocol, size, version int }{{0x21, 22, 0x40}, {0x57, 42, 0x60}} {
				fmt.Fprintf(&rules, "ether saddr %s ether daddr %s ether type 0x8864 @ll,112,16 0x1100 @ll,128,16 0x%04x @ll,144,16 >= %d @ll,160,16 0x%04x @ll,176,8 & 0xf0 == 0x%02x counter name %s\n", src, dst, session.id, ip.size, ip.protocol, ip.version, counter)
			}
			rules.WriteString("}\n")
		}
		chain("pwd", "ingress", "pwdown", session.peer, local, -501)
		chain("pwu", "egress", "pwup", local, session.peer, 501)
	}
	io.WriteString(epoch, rules.String())
	return pppBoundary{rules.String(), devices, fmt.Sprintf("%x", epoch.Sum(nil))}, true
}
