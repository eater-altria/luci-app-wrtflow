package main

import (
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
)

type boundaryFixture struct {
	s     Sampler
	o     Observation
	links map[string]Link
	lans  []Network
	files fstest.MapFS
}

func (f *boundaryFixture) put(path, value string) {
	f.files[path] = &fstest.MapFile{Data: []byte(value + "\n")}
}
func (f *boundaryFixture) link(name, index, role string) {
	f.links[name] = Link{Index: index, IfLink: index, Role: role, Up: true}
	dir := "sys/class/net/" + name + "/"
	f.put(dir+"ifindex", index)
	f.put(dir+"iflink", index)
	f.put(dir+"type", "1")
	f.put(dir+"addr_len", "6")
	f.put(dir+"address", "02:04:00:00:02:01")
	f.put(dir+"device/uevent", "DRIVER=virtio_net")
	f.put(dir+"uevent", "INTERFACE="+name+"\nIFINDEX="+index)
}

const boundaryHeader = "Id       Address              Device\n"

func boundaryRow(id uint16, dev string) string {
	var wire [2]byte
	binary.BigEndian.PutUint16(wire[:], id)
	return fmt.Sprintf("%08X 02:04:00:00:02:02 %8s", binary.NativeEndian.Uint16(wire[:]), dev)
}
func (f *boundaryFixture) ppp(name, logical, dev string, index int) {
	f.link(dev, fmt.Sprint(index), "wan")
	f.link(logical, fmt.Sprint(index+1), "wan")
	f.put("sys/class/net/"+logical+"/type", "512")
	f.s.networks[name] = Network{Name: name, Protocol: "pppoe", Up: true, L3: logical, Device: dev}
	f.o.Telemetry.WANs = append(f.o.Telemetry.WANs, WANState{Name: name, Device: logical, Carrier: dev, Protocol: "pppoe", Index: fmt.Sprint(index + 1), Known: true, Up: true, CounterDevice: logical})
}
func newBoundaryFixture() *boundaryFixture {
	f := &boundaryFixture{files: fstest.MapFS{}, links: map[string]Link{}}
	f.s.networks = map[string]Network{}
	f.link("eth0", "1", "lan")
	lan := relayLAN()
	lan.L3 = "eth0"
	lan.Name = "lan"
	lan.Device = "eth0"
	f.lans = []Network{lan}
	f.s.networks["lan"] = lan
	f.ppp("wan", "pppoe-wan", "eth1", 2)
	f.put("proc/net/pppoe", boundaryHeader+boundaryRow(46, "eth1"))
	return f
}
func (f *boundaryFixture) boundary() (pppBoundary, bool) {
	return f.s.pppoeBoundaryFS(&f.o, f.links, f.lans, f.files)
}
func TestBoundaryJ46(t *testing.T) {
	f := newBoundaryFixture()
	f.s.software = true
	f.o.Telemetry.SoftwareOffload = true
	b, ok := f.boundary()
	if !ok || len(b.devices) != 2 || b.epoch == "" {
		t.Fatal(b)
	}
	if binary.NativeEndian.Uint16([]byte{1, 0}) == 1 && !strings.Contains(boundaryRow(46, "eth1"), "00002E00") {
		t.Fatal("J46 endian")
	}
	for _, v := range []string{"counter pwdown {", "counter pwup {", "hook ingress", "hook egress"} {
		if strings.Count(b.rules, v) != 1 {
			t.Fatal(b.rules)
		}
	}
	ipRules := boundaryIPRules(b.rules)
	for _, v := range []string{"counter name pwdown", "counter name pwup", "@ll,160,16 0x0021", "@ll,160,16 0x0057", "ether saddr 02:04:00:00:02:02", "ether daddr 02:04:00:00:02:02"} {
		if strings.Count(ipRules, v) != 2 {
			t.Fatal(b.rules)
		}
	}
	for _, v := range []string{"ether type 0x8864", "@ll,112,16 0x1100", "@ll,128,16 0x002e", "counter name "} {
		if strings.Count(ipRules, v) != 4 {
			t.Fatal(b.rules)
		}
	}
	for name, dev := range b.devices {
		if dev != "eth1" || !strings.Contains(b.rules, "chain "+name+" {") {
			t.Fatal(b)
		}
	}
	if strings.Contains(b.rules, "table ") || strings.Contains(b.rules, "10.11.") {
		t.Fatal(b.rules)
	}
	t.Log(b.rules)
	f.put("proc/net/pppoe", boundaryHeader+boundaryRow(0xb12a, "eth1"))
	next, ok := f.boundary()
	if !ok || b.epoch == next.epoch || !strings.Contains(next.rules, "@ll,128,16 0xb12a") {
		t.Fatal(next)
	}
}

func (f *boundaryFixture) reject(t *testing.T) {
	t.Helper()
	if b, ok := f.boundary(); ok || b.rules != "" || b.devices != nil || b.epoch != "" {
		t.Fatalf("unexpected boundary %+v", b)
	}
}

func TestBoundarySessions(t *testing.T) {
	row := boundaryRow(46, "eth1")
	for name, body := range map[string]string{
		"missing": "", "header": boundaryHeader, "badHeader": "Id Device\n" + row,
		"ambiguous":   boundaryHeader + row + "\n" + boundaryRow(47, "eth1"),
		"wrongDevice": boundaryHeader + boundaryRow(46, "eth2"),
		"zero":        boundaryHeader + boundaryRow(0, "eth1"),
		"reserved":    boundaryHeader + boundaryRow(65535, "eth1"),
		"overflow":    boundaryHeader + "10000000" + row[8:],
		"multicast":   boundaryHeader + strings.Replace(row, "02:", "03:", 1),
		"local":       boundaryHeader + strings.Replace(row, "02:02 ", "02:01 ", 1),
		"extra":       boundaryHeader + row + " extra",
		"oversize":    boundaryHeader + row + strings.Repeat(" ", 16384),
	} {
		t.Run(name, func(t *testing.T) { f := newBoundaryFixture(); f.put("proc/net/pppoe", body); f.reject(t) })
	}
}

func TestBoundaryTopology(t *testing.T) {
	for name, change := range map[string]func(*boundaryFixture){
		"hardware":   func(f *boundaryFixture) { f.s.offload = true },
		"unknown":    func(f *boundaryFixture) { f.s.unknownDefaults = true },
		"partial":    func(f *boundaryFixture) { f.o.Telemetry.Issues = []Issue{{Code: "lan_partial"}} },
		"mixed":      func(f *boundaryFixture) { f.o.Telemetry.WANs[0].Protocol = "dhcp" },
		"rebuilding": func(f *boundaryFixture) { f.o.Telemetry.WANs[0].CounterDevice = "" },
		"stale":      func(f *boundaryFixture) { f.put("sys/class/net/eth1/ifindex", "9") },
		"stalePPP":   func(f *boundaryFixture) { f.put("sys/class/net/pppoe-wan/iflink", "8") },
		"nonPPP":     func(f *boundaryFixture) { f.put("sys/class/net/pppoe-wan/type", "1") },
		"missing":    func(f *boundaryFixture) { delete(f.files, "sys/class/net/eth0/addr_len") },
		"wifi":       func(f *boundaryFixture) { f.put("sys/class/net/eth0/wireless/status", "0") },
		"tunnel":     func(f *boundaryFixture) { delete(f.files, "sys/class/net/eth1/device/uevent") },
		"slave":      func(f *boundaryFixture) { f.put("sys/class/net/eth1/master/ifindex", "6") },
		"vlan": func(f *boundaryFixture) {
			l := f.links["eth1"]
			l.IfLink = "6"
			f.links["eth1"] = l
			f.put("sys/class/net/eth1/iflink", "6")
		},
		"lanVLAN": func(f *boundaryFixture) {
			f.put("sys/class/net/eth0/uevent", "INTERFACE=eth0\nIFINDEX=1\nDEVTYPE=vlan")
		},
		"wrongPath": func(f *boundaryFixture) {
			l := f.links["pppoe-wan"]
			l.IfLink = "17"
			f.links["pppoe-wan"] = l
			f.put("sys/class/net/pppoe-wan/iflink", "17")
		},
		"shared":    func(f *boundaryFixture) { f.s.networks["guest"] = Network{Up: true, Device: "eth1"} },
		"alias":     func(f *boundaryFixture) { f.s.carrierAliases = []carrierAlias{{name: "wan"}} },
		"upper":     func(f *boundaryFixture) { f.links["eth1.10"] = Link{Up: true, Index: "9", IfLink: "2"} },
		"ambiguous": func(f *boundaryFixture) { f.links["eth2"] = Link{Index: "2"} },
		"emptyLAN":  func(f *boundaryFixture) { f.lans = nil },
	} {
		t.Run(name, func(t *testing.T) { f := newBoundaryFixture(); change(f); f.reject(t) })
	}
}

func TestBoundaryBridgeAndGeneration(t *testing.T) {
	f := newBoundaryFixture()
	f.link("br-lan", "8", "lan")
	f.lans[0].L3 = "br-lan"
	f.lans[0].Device = "br-lan"
	f.s.networks["lan"] = f.lans[0]
	l := f.links["br-lan"]
	l.Lower = []string{"eth0"}
	f.links["br-lan"] = l
	delete(f.files, "sys/class/net/br-lan/device/uevent")
	f.put("sys/class/net/br-lan/bridge/vlan_filtering", "0")
	f.o.Telemetry.WANs[0].CounterDevice = "eth1"
	prev, ok := f.boundary()
	if !ok {
		t.Fatal("plain bridge")
	}
	again, ok := f.boundary()
	if !ok || prev.epoch != again.epoch {
		t.Fatal("unstable generation")
	}
	f.link("eth1", "13", "wan")
	next, ok := f.boundary()
	if !ok || next.epoch == prev.epoch || next.rules != prev.rules {
		t.Fatal("carrier rebuilt")
	}
	f.put("proc/net/pppoe", boundaryHeader+strings.Replace(boundaryRow(46, "eth1"), "02:02 ", "02:03 ", 1))
	peer, ok := f.boundary()
	if !ok || peer.epoch == next.epoch || peer.rules == next.rules {
		t.Fatal("peer changed")
	}
	f.put("sys/class/net/br-lan/bridge/vlan_filtering", "1")
	f.reject(t)
}

func TestBoundaryDual(t *testing.T) {
	f := newBoundaryFixture()
	f.ppp("wan2", "pppoe-wan2", "eth2", 4)
	f.reject(t)
	f.put("proc/net/pppoe", boundaryHeader+boundaryRow(47, "eth2")+"\n"+boundaryRow(46, "eth1"))
	b, ok := f.boundary()
	if !ok || len(b.devices) != 4 || strings.Count(b.rules, "counter pw") != 2 || strings.Count(boundaryIPRules(b.rules), "counter name ") != 8 || strings.Count(boundaryIPRules(b.rules), "@ll,128,16 0x002f") != 4 {
		t.Fatal(b)
	}
	if strings.Count(b.rules, " { packets 0 bytes 0 }") != 56 || strings.Count(b.rules, "counter name ") != 92+32 || strings.Count(b.rules, "counter name pfc") != 8 {
		t.Fatal(b.rules)
	}
	for _, line := range strings.Split(b.rules, "\n") {
		if line == "" || line == "}" || strings.HasPrefix(line, "chain ") || strings.HasPrefix(line, "counter ") {
			continue
		}
		if line == "@ll,144,16 >= 48 @ll,192,16 >= 46 return" || line == "@ll,144,16 >= 48 @ll,208,16 >= 6 return" {
			continue
		}
		if strings.Count(line, "counter name ") != 1 {
			t.Fatal(line)
		}
		if strings.HasPrefix(line, "@ll,144,16 ") || strings.HasSuffix(line, "counter name pmismatch") || strings.HasSuffix(line, "counter name pfc") {
			continue
		}
		if strings.Count(line, "counter name ") != 1 || !(strings.Contains(line, "@ll,144,16 >= 22 @ll,160,16 0x0021 @ll,176,8 & 0xf0 == 0x40") || strings.Contains(line, "@ll,144,16 >= 42 @ll,160,16 0x0057 @ll,176,8 & 0xf0 == 0x60")) {
			t.Fatal(line)
		}
	}
	f.o.Telemetry.WANs[1].Up = false
	f.reject(t)
}

// Keep the original full-width PPP protocol assertions separate from
// the short-frame breakdown and the unsupported PFC signal.
func boundaryIPRules(rules string) string {
	var ip strings.Builder
	for _, line := range strings.Split(rules, "\n") {
		if strings.Contains(line, "counter name pw") {
			ip.WriteString(line + "\n")
		}
	}
	return ip.String()
}

func TestBoundaryPaddingAndPFC(t *testing.T) {
	f := newBoundaryFixture()
	b, ok := f.boundary()
	if !ok {
		t.Fatal("missing PPP boundary")
	}
	if got := strings.Count(b.rules, " { packets 0 bytes 0 }"); got != 56 {
		t.Errorf("named counters=%d, want 56", got)
	}
	if got := strings.Count(b.rules, "counter name pfc"); got != 4 {
		t.Errorf("PFC rules=%d, want 4", got)
	}
	for _, dir := range []string{"down", "up"} {
		header, want4, want6 := 8, 27, 7
		if dir == "up" {
			header, want4, want6 = 22, 27+26, 7+6
		}
		six := "short6_" + dir
		start6 := strings.Index(b.rules, "chain "+six+" {\n")
		if start6 < 0 || strings.Index(b.rules, "counter name pw"+dir+" goto "+six+"\n") <= start6 {
			t.Fatal(six)
		}
		body6, _, _ := strings.Cut(b.rules[start6:], "}\n")
		if !strings.HasPrefix(body6, "chain "+six+" {\n@ll,144,16 >= 48 @ll,208,16 >= 6 return\n") || strings.Count(body6, "counter name ") != want6 || !strings.HasSuffix(body6, "counter name pmismatch\n") {
			t.Fatal(body6)
		}
		for size := 40; size < 46; size++ {
			if !strings.Contains(body6, fmt.Sprintf("\n@ll,144,16 %d @ll,208,16 %d meta length %d-%d counter name ps%s%d return\n", size+2, size-40, size+header, 46+header, dir[:1], size)) {
				t.Fatal(body6)
			}
		}
		chain := "short_" + dir
		start := strings.Index(b.rules, "chain "+chain+" {\n")
		jump := strings.Index(b.rules, "counter name pw"+dir+" goto "+chain+"\n")
		if start < 0 || jump <= start {
			t.Errorf("missing or misordered %s", chain)
			continue
		}
		body, _, _ := strings.Cut(b.rules[start:], "}\n")
		if !strings.HasPrefix(body, "chain "+chain+" {\n@ll,144,16 >= 48 @ll,192,16 >= 46 return\n") {
			t.Error("long frames must bypass short-length comparisons")
		}
		if strings.Count(body, "counter name ") != want4 || !strings.HasSuffix(body, "counter name pmismatch\n") {
			t.Fatal(body)
		}
		for size := 20; size <= 45; size++ {
			name := fmt.Sprintf("ps%s%d", dir[:1], size)
			if strings.Count(b.rules, "counter "+name+" { packets 0 bytes 0 }") != 1 || !strings.Contains(body, fmt.Sprintf("\n@ll,144,16 %d @ll,192,16 %d meta length %d-%d counter name %s return\n", size+2, size, size+header, 46+header, name)) {
				t.Fatalf("invalid %s: %s", name, body)
			}
		}
	}
}

func TestBoundaryProtocolOffsets(t *testing.T) {
	b, ok := newBoundaryFixture().boundary()
	if !ok || strings.Count(b.rules, "counter pfc { packets 0 bytes 0 }") != 1 || strings.Count(b.rules, "counter name ") != 80+32 {
		t.Fatal(b)
	}
	local, peer := "02:04:00:00:02:01", "02:04:00:00:02:02"
	for _, dir := range []string{"down", "up"} {
		src, dst := peer, local
		if dir == "up" {
			src, dst = local, peer
		}
		prefix := "ether saddr " + src + " ether daddr " + dst + " ether type 0x8864 @ll,112,16 0x1100 @ll,128,16 0x002e "
		for _, suffix := range []string{
			"@ll,144,16 >= 22 @ll,160,16 0x0021 @ll,176,8 & 0xf0 == 0x40 counter name pw" + dir + " goto short_" + dir,
			"@ll,144,16 >= 42 @ll,160,16 0x0057 @ll,176,8 & 0xf0 == 0x60 counter name pw" + dir + " goto short6_" + dir,
			"@ll,160,16 0x0021 counter name pmismatch",
			"@ll,160,16 0x0057 counter name pmismatch",
			"@ll,144,16 >= 21 @ll,160,8 0x21 @ll,168,8 & 0xf0 == 0x40 counter name pfc",
			"@ll,144,16 >= 41 @ll,160,8 0x57 @ll,168,8 & 0xf0 == 0x60 counter name pfc",
		} {
			if strings.Count(b.rules, "\n"+prefix+suffix+"\n") != 1 {
				t.Error(prefix + suffix)
			}
		}
	}
}

func TestBoundaryUplinkPaddedPayload(t *testing.T) {
	b, ok := newBoundaryFixture().boundary()
	if !ok {
		t.Fatal("missing boundary")
	}
	const outer = "@ll,144,16 48 "
	if got := strings.Count(b.rules, outer); got != 32 {
		t.Errorf("uplink 48-byte declarations: got %d want 32", got)
	}
	for _, s := range []struct {
		chain              string
		offset, min, fixed int
	}{
		{"short_", 192, 20, 0}, {"short6_", 208, 40, 40},
	} {
		for _, dir := range []string{"down", "up"} {
			_, rest, ok := strings.Cut(b.rules, "chain "+s.chain+dir+" {\n")
			body, _, closed := strings.Cut(rest, "}\n")
			if !ok || !closed {
				t.Fatal(s.chain, dir)
			}
			if dir == "down" {
				if strings.Contains(body, outer) {
					t.Fatal("outbound-only exception at ingress")
				}
				continue
			}
			for length := s.min; length < 46; length++ {
				rule := fmt.Sprintf("@ll,144,16 48 @ll,%d,16 %d meta length 68 counter name psu%d return\n", s.offset, length-s.fixed, length)
				if strings.Count(body, rule) != 1 || strings.Index(body, rule) > strings.Index(body, "counter name pmismatch") {
					t.Fatalf("missing exact outbound case %s", rule)
				}
			}
		}
	}
}
