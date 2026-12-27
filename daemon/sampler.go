package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type Link struct {
	Index  string
	IfLink string
	Lower  []string
	RX, TX uint64
	Role   string
	Up     bool
}

func contents(path string) string {
	data, _ := os.ReadFile(path)
	return strings.TrimSpace(string(data))
}

func parseLinks(buf string) map[string]Link {
	links := map[string]Link{}
	for _, line := range strings.Split(buf, "\n") {
		pos := strings.LastIndexByte(line, ':')
		if pos < 0 {
			continue
		}
		name := strings.TrimSpace(line[:pos])
		n := strings.Fields(line[pos+1:])
		if name == "lo" || !validInterface.MatchString(name) || len(n) < 16 {
			continue
		}
		rx, e1 := strconv.ParseUint(n[0], 10, 64)
		tx, e2 := strconv.ParseUint(n[8], 10, 64)
		if e1 == nil && e2 == nil {
			links[name] = Link{RX: rx, TX: tx}
		}
	}
	return links
}

func readLinks(lans, wans []Network) (map[string]Link, error) {
	data, err := os.ReadFile("/proc/net/dev")
	if err != nil {
		return nil, err
	}
	links := parseLinks(string(data))
	if len(links) == 0 {
		return nil, errors.New("no network devices")
	}
	for name, b := range links {
		dir := "/sys/class/net/" + name
		b.Index = contents(dir + "/ifindex")
		b.IfLink = contents(dir + "/iflink")
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			if name, ok := strings.CutPrefix(entry.Name(), "lower_"); ok && validInterface.MatchString(name) {
				b.Lower = append(b.Lower, name)
			}
		}
		ports, _ := os.ReadDir(dir + "/brif")
		for _, entry := range ports {
			if validInterface.MatchString(entry.Name()) {
				b.Lower = append(b.Lower, entry.Name())
			}
		}
		state := contents(dir + "/operstate")
		b.Up = (state == "up" || state == "unknown") && contents(dir+"/carrier") != "0"
		b.Role = "other"
		for _, wan := range wans {
			if name == wan.L3 || name == wan.Device {
				b.Role = "wan"
			}
		}
		for _, lan := range lans {
			if name == lan.L3 || name == lan.Device {
				b.Role = "lan"
			}
			if validInterface.MatchString(lan.L3) {
				if _, err := os.Stat(filepath.Join("/sys/class/net", lan.L3, "brif", name)); err == nil {
					b.Role = "lan"
				}
			}
		}
		links[name] = b
	}
	return links, nil
}

func linkDelta(old, cur Link) (Bytes, bool) {
	if old.Index == "" || old.Index != cur.Index || old.Role != cur.Role || old.Up != cur.Up {
		return Bytes{}, false
	}
	rx, tx := counterDiff(cur.RX, old.RX), counterDiff(cur.TX, old.TX)
	ok := cur.RX >= old.RX && cur.TX >= old.TX
	if cur.Role == "lan" {
		return Bytes{tx, rx}, ok
	}
	return Bytes{rx, tx}, ok
}

func cleanName(s string) string {
	if s == "*" {
		return ""
	}
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, "")))
	if len([]rune(s)) > 80 {
		s = string([]rune(s)[:80])
	}
	return s
}

type Host struct{ Name, IP string }

func deviceHints(ctx context.Context) map[string]Host {
	m := map[string]Host{}
	for _, line := range strings.Split(contents("/tmp/dhcp.leases"), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		key := strings.ToLower(fields[1])
		m[key] = Host{cleanName(fields[3]), fields[2]}
	}
	// Static leases take precedence over client-provided labels.
	data, err := trafficCommand(ctx, "", "ubus", "call", "uci", "get", `{"config":"dhcp","type":"host"}`)
	var doc struct {
		Values map[string]struct {
			Name, IP string
			MAC      any
		}
	}
	if err == nil && json.Unmarshal(data, &doc) == nil {
		for _, v := range doc.Values {
			var macs []string
			switch names := v.MAC.(type) {
			case string:
				macs = strings.Fields(names)
			case []any:
				for _, a := range names {
					if mac, ok := a.(string); ok {
						macs = append(macs, mac)
					}
				}
			}
			for _, mac := range macs {
				key := strings.ToLower(mac)
				h := m[key]
				if name := cleanName(v.Name); name != "" {
					h.Name = name
				}
				if p, e := netip.ParseAddr(v.IP); e == nil && p.Is4() {
					h.IP = v.IP
				}
				m[key] = h
			}
		}
	}
	return m
}

type Sampler struct {
	runtime                            *Runtime
	readDevices                        func([]Network, []Network) (map[string]Link, error)
	lanName, wanName                   string
	links                              map[string]Link
	meter                              Meter
	relays                             relayConfig
	hints                              map[string]Host
	prev                               int64
	settings                           *trafficSettings
	config                             *trafficConfig
	nextNetwork, nextHints             time.Time
	networks                           map[string]Network
	auto                               []serviceSpec
	autoCounts                         serviceCounts
	autoFailed                         bool
	offload, software, unknownDefaults bool
	lastWAN                            string
	lastCounter                        []carrierBinding
	selectedCarriers                   map[string]string
	carrierAliases                     []carrierAlias
	linksAt                            time.Time
	linkLimits                         map[string]counterLimit
}

type Observation struct {
	Telemetry Telemetry
	Frame
	Entities              map[string]Entity
	LAN, WAN, DeviceError string
	Relays                []string
	IgnoredRelays         int
	Offload               bool
}

func (o *Observation) issue(code, msg, advice string) {
	for _, v := range o.Telemetry.Issues {
		if v.Code == code {
			return
		}
	}
	o.Telemetry.Partial = true
	o.Telemetry.Issues = append(o.Telemetry.Issues, Issue{"warning", code, msg, advice})
}

// Retry only when a new netifd snapshot can help. Partial also reports
// unrelated conditions such as offload warnings and service coverage.
func needsTopologyRefresh(issues []Issue) bool {
	for _, issue := range issues {
		switch issue.Code {
		case "wan_unknown", "wan_down", "lan_down", "no_prefix", "no_wan", "no_lan",
			"link_down", "wan_overlap", "wan_conflict", "pppoe_conflict", "lan_link", "counter_reset":
			return true
		}
	}
	return false
}

func (s *Sampler) refresh(ctx context.Context, c trafficConfig, now time.Time) {
	s.nextNetwork = now.Add(30 * time.Second)
	var doc struct {
		Interfaces []Network `json:"interface"`
	}
	data, err := trafficCommand(ctx, "", "ubus", "call", "network.interface", "dump")
	if err != nil || json.Unmarshal(data, &doc) != nil {
		doc.Interfaces = nil
	}
	s.indexNetworks(doc.Interfaces, c.Carriers)
	s.auto = nil
	s.autoCounts = serviceCounts{}
	s.autoFailed = false
	if c.Auto {
		data, err = trafficCommand(ctx, "", "ubus", "call", "uci", "get", `{"config":"firewall","type":"redirect"}`)
		if err == nil {
			s.auto, err = s.autoCounts.discover(data)
		}
		if err != nil {
			s.autoFailed = true
		}
	}
	if !now.Before(s.nextHints) {
		s.hints = deviceHints(ctx)
		s.nextHints = now.Add(time.Minute)
		flags, e := trafficCommand(ctx, "", "uci", "-q", "show", "firewall.@defaults[0]")
		s.software, s.offload, s.unknownDefaults = offloadFlags(string(flags))
		s.unknownDefaults = s.unknownDefaults || e != nil
	}
}

func trafficUCIFlag(value string) (enabled, valid bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "on", "yes":
		return true, true
	case "0", "false", "off", "no":
		return false, true
	default:
		return false, false
	}
}

// Missing options use fw4 defaults. Unrecognised values are not evidence
// that either acceleration path is disabled.
func offloadFlags(flags string) (software, hardware, unknown bool) {
	unknown = strings.TrimSpace(flags) == ""
	for flags != "" {
		var line string
		line, flags, _ = strings.Cut(flags, "\n")
		key, raw, _ := strings.Cut(line, "=")
		section, option, ok := strings.Cut(strings.TrimPrefix(key, "firewall."), ".")
		if !strings.HasPrefix(key, "firewall.") || section == "" || !ok {
			continue
		}
		var dest *bool
		switch option {
		case "flow_offloading":
			dest = &software
		case "flow_offloading_hw":
			dest = &hardware
		default:
			continue
		}
		val := strings.TrimSpace(raw)
		if len(val) >= 2 && (val[0] == '\'' || val[0] == '"') && val[0] == val[len(val)-1] {
			val = val[1 : len(val)-1]
		}
		if enabled, valid := trafficUCIFlag(val); valid {
			*dest = enabled
		} else {
			unknown = true
		}
	}
	return
}

func (s *Sampler) selectNetworks(o *Observation, c trafficConfig) (lans, wans []Network) {
	s.selectedCarriers = c.Carriers
	if len(c.LANs) == 0 {
		c.LANs = []string{s.lanName}
	}
	if len(c.WANs) == 0 {
		c.WANs = []string{s.wanName}
	}
	for name := range c.Local {
		if !slices.Contains(c.LANs, name) {
			o.issue("unselected_lan", "附加网段所属的内网未被选中", "请核对启动参数，或显式填写内网逻辑名称。")
		}
	}
	first := func(addrs []Address) string {
		for _, a := range addrs {
			if ip, err := netip.ParseAddr(a.Address); err == nil && ip.IsGlobalUnicast() {
				return ip.String()
			}
		}
		return ""
	}
	for _, name := range c.WANs {
		n, known := s.networks[name]
		known = known && !n.upUnknown

		state := WANState{Name: name, Known: known, Up: n.Up, IPv4: first(n.IPv4), IPv6: first(n.IPv6), Uptime: n.Uptime}
		if validNetwork.MatchString(n.Protocol) {
			state.Protocol = n.Protocol
		}
		if validInterface.MatchString(n.L3) {
			state.Device = n.L3
			if n.Protocol == "pppoe" && n.L3 != "lo" && n.Device != "lo" && n.Device != n.L3 && validInterface.MatchString(n.Device) {
				state.Carrier = n.Device
			}
		}
		o.Telemetry.WANs = append(o.Telemetry.WANs, state)
		if !known || n.Up && state.Device == "" {
			o.issue("wan_unknown", "外网状态未知，汇总和对账暂停", "检查 netifd 返回的逻辑网络和三层接口。")
			continue
		}
		if !n.Up {
			o.issue("wan_down", "部分外网接口不可用", "检查逻辑网络名称、拨号及 netifd 状态。")
			continue
		}
		if state.IPv6 != "" {
			o.Telemetry.IPv6 = true
		}
		wans = append(wans, n)
	}
	for _, name := range c.LANs {
		n := s.networks[name]

		if !n.Up || !validInterface.MatchString(n.L3) {
			if slices.Contains(c.Exclude, n.L3) || slices.Contains(c.Exclude, n.Device) {
				continue
			}
			o.issue("lan_down", "部分内网接口不可用", "检查 VLAN、访客网络和网桥状态。")
			continue
		}
		n.Prefixes = slices.Clone(n.Prefixes)
		for _, p := range c.Local[name] {
			cidr, err := netip.ParsePrefix(p)
			if err == nil {
				n.Prefixes = append(n.Prefixes, Address{cidr.Addr().String(), cidr.Bits()})
			}
		}
		if len(n.prefixes()) == 0 && !slices.Contains(c.Exclude, n.L3) && !slices.Contains(c.Exclude, n.Device) {
			o.issue("no_prefix", "内网缺少单播前缀", "核对地址分配或添加自定义本地网段。")
		}
		lans = append(lans, n)
		o.Telemetry.LANs = append(o.Telemetry.LANs, name)
	}
	if len(wans) == 0 {
		o.issue("no_wan", "外网无有效计量接口", "检查网络选择和排除项。")
	}
	if len(lans) == 0 {
		o.issue("no_lan", "内网无有效计量接口", "检查网络选择和排除项。")
	}
	return
}

func (s *Sampler) interfaces(o *Observation, lans, wans []Network, links map[string]Link) (wan, lan []string, epoch string) {
	complete := true
	for i, state := range o.Telemetry.WANs {
		if !state.Known || state.Up && state.Device == "" {
			complete = false
		}
		l := links[state.Device]
		state.Index = l.Index
		if state.Up && (!l.Up || l.Index == "") {
			state.carrierDown = l.Index != ""
			state.Up = false
			complete = false
			if l.Index == "" {
				state.Known = false
			}
			o.issue("link_down", "外网链路状态不完整", "核对实际设备和载波状态。")
		}
		// A cached netifd uptime belongs to the previous carrier session.
		// Only a fresh dump may establish the next baseline.
		if !state.Known || !state.Up {
			state.Uptime = 0
			if n, ok := s.networks[state.Name]; ok && n.Uptime != 0 {
				n.Uptime = 0
				s.networks[state.Name] = n
			}
		}
		o.Telemetry.WANs[i] = state
	}
	lower := wanAncestors(wans, links)
	now := time.Now()
	elapsed := now.Sub(s.linksAt)
	s.linksAt = now
	for _, n := range wans {
		if lower[n.L3] {
			o.issue("wan_overlap", "外网同时包含上层与底层设备，已排除底层", "请核对 VLAN、网桥和拨号层级，缺少拓扑时按 VLAN 名推断。")
			continue
		}
		if slices.Contains(wan, n.L3) {
			continue
		}
		l := links[n.L3]
		if l.Role != "wan" || !l.Up || l.Index == "" {
			complete = false
			o.issue("wan_conflict", "外网接口缺失或与内网冲突", "检查三层设备及网桥成员关系。")
			continue
		}
		wan = append(wan, n.L3)
	}
	for _, n := range lans {
		if slices.Contains(lan, n.L3) {
			continue
		}
		l := links[n.L3]
		if !l.Up || l.Index == "" {
			o.issue("lan_link", "内网链路不可用", "检查实际设备及 ifindex。")
			continue
		}
		lan = append(lan, n.L3)
		epoch += n.L3 + "#" + l.Index + ";"
	}
	if len(wan) > 0 {
		o.WAN = wan[0]
	}
	if len(lan) > 0 {
		o.LAN = lan[0]
	}
	var total Bytes
	counters, basis, bound := s.wanCounters(o, wan, links)
	valid := complete && bound && len(wan) > 0
	signature := ""
	for _, n := range wan {
		signature += n + "#" + links[n].Index + ";"
	}
	// Applied configurations are immutable. Keep the width associated
	// with each previous reading, independently of the latest config.
	previous := s.linkLimits
	s.linkLimits = nil
	if s.config != nil {
		s.linkLimits = s.config.Counters
	}
	for name, l := range links {
		old := s.links[name]
		limit := s.linkLimits[name]
		var delta Bytes
		ok := previous[name].Bits == limit.Bits
		if ok {
			delta, ok = measuredLink(old, l, limit, elapsed)
		}
		if old.Index != "" && !ok {
			o.issue("counter_reset", "接口重建、计数器重置或增量超限", "受影响接口本段留空，下一轮重新计算。")
			ok = false
		}
		if slices.Contains(counters, name) {
			valid = valid && ok
			total.add(delta)
		}
		if !ok {
			continue
		}
		key := "i:" + name
		o.Entities[key] = Entity{Key: key, Role: l.Role, Name: name, Seen: o.End, Present: l.Up}
		o.Values = append(o.Values, Value{key, delta})
	}
	if valid && signature == s.lastWAN && slices.Equal(basis, s.lastCounter) {
		o.Values = append(o.Values, Value{"wan", total})
	}
	s.lastCounter = basis
	if complete {
		s.lastWAN = signature
	} else {
		s.lastWAN = ""
	}
	s.links = links
	return
}

// Sample outside the database lock. Reading nft or netifd must not block the UI.
func (s *Sampler) observe(now int64) (Observation, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	return s.observeContext(ctx, now)
}

func (s *Sampler) observeContext(ctx context.Context, now int64) (out Observation, failure error) {
	s.meter.edge.ctx = ctx
	s.meter.inet.ctx = ctx
	defer func() {
		s.meter.edge.ctx = nil
		s.meter.inet.ctx = nil
		if ctx.Err() != nil {
			failure = ctx.Err()
			out.issue("sample_timeout", "本轮采样超过时间预算", "检查 ubus 和 nft 响应时间。")
		}
		if failure != nil {
			out.issue("sample_failed", "本轮采样失败，历史保留缺口", "检查接口、采集服务和系统负载。")
			out.Frame = Frame{Start: out.Start, End: now}
			out.Entities = map[string]Entity{}
			out.DeviceError = "unavailable"
			s.prev = now
			s.links = nil
			s.lastWAN = ""
			s.meter.prev = nil
			s.meter.counters = nil
			s.meter.ip = reconcileMeter{}
			s.nextNetwork = time.Time{}
		}
		if s.runtime != nil {
			signals := map[string]float64{"partial": 0, "failed": 0}
			if out.Telemetry.Partial {
				signals["partial"] = 1
			}
			if failure != nil {
				signals["failed"] = 1
			}
			s.runtime.SetSignals("traffic", signals)
		}
	}()
	if err := ctx.Err(); err != nil {
		return Observation{Frame: Frame{Start: s.prev, End: now}}, err
	}

	var cfg *trafficConfig
	if s.settings != nil {
		cfg = s.settings.current.Load()
	}
	c := trafficConfig{}
	if cfg != nil {
		c = *cfg
	}
	clock := time.Now()
	if cfg != s.config || !clock.Before(s.nextNetwork) {
		s.refresh(ctx, c, clock)
		s.config = cfg
	}
	o := Observation{Frame: Frame{Start: s.prev, End: now}, Entities: map[string]Entity{}, Offload: s.offload}
	o.Telemetry.SoftwareOffload = s.software
	if s.unknownDefaults {
		o.issue("offload_unknown", "无法确认卸载配置", "检查防火墙默认配置的布尔值和读取权限。")
	}
	if s.software || s.offload {
		o.issue("offload", "流量卸载可能使转发计量偏低", "检查软硬件卸载及厂商加速路径，比较独立接口计数。")
	}
	lans, wans := s.selectNetworks(&o, c)
	if err := ctx.Err(); err != nil {
		return o, err
	}
	read := s.readDevices
	if read == nil {
		read = readLinks
	}
	links, err := read(lans, wans)
	if err != nil {
		return o, err
	}

	wan, lan, epoch := s.interfaces(&o, lans, wans, links)
	if len(wan) == 0 || len(lan) == 0 || needsTopologyRefresh(o.Telemetry.Issues) {
		// A one-second sampling cadence must not keep pushing the retry out.
		if retry := clock.Add(5 * time.Second); retry.Before(s.nextNetwork) {
			s.nextNetwork = retry
		}
	}
	s.prev = now
	excluded := func(n Network) bool { return slices.Contains(c.Exclude, n.L3) || slices.Contains(c.Exclude, n.Device) }
	peers := s.edgePeers(c)
	var selected []Network
	var selectedLAN []string
	for _, n := range lans {
		if !excluded(n) {
			selected = append(selected, n)
			if slices.Contains(lan, n.L3) && !slices.Contains(selectedLAN, n.L3) {
				selectedLAN = append(selectedLAN, n.L3)
			}
		}
	}
	lan = selectedLAN
	active := []Network{}
	for _, n := range selected {
		if slices.Contains(lan, n.L3) {
			active = append(active, n)
		}
	}
	lans = active
	complete := len(lans) == len(selected)
	for _, issue := range o.Telemetry.Issues {
		if issue.Code == "lan_down" || issue.Code == "no_prefix" {
			complete = false
		}
	}
	if !complete {
		o.issue("lan_partial", "所选内网未全部就绪，本段终端覆盖留空", "检查缺失网络的接口、载波和地址分配。")
	}
	var relays []relayMatch
	o.IgnoredRelays = s.relays.ignored
	for _, r := range s.relays.entries {
		ip := r.addr.Addr()
		gw, _ := relayRoute(lans, ip, netip.Addr{})
		if !gw.IsValid() {
			o.IgnoredRelays++
			continue
		}
		// Excluding the selected endpoint must not redirect the rule to a less specific LAN.
		if excludedEndpoint(c.CIDRs, gw, ip) {
			o.issue("relay_excluded", "旧代理网关或后端命中排除网段", "检查网段排除设置，已跳过对应代理。")
			o.IgnoredRelays++
			continue
		}
		relays = append(relays, relayMatch{r, gw})
	}
	s.prepareReconciliation(&o, links, lans, c.CIDRs, relays, peers)
	deltas, fresh, status := s.meter.sample(lans, epoch, c.CIDRs, relays, peers...)
	o.DeviceError = status
	if !complete && status == "" {
		o.DeviceError = "lan"
	}
	o.Telemetry.Rules = status == "" || status == "starting" || status == "capacity"
	if o.Telemetry.Rules {
		for _, m := range relays {
			o.Relays = append(o.Relays, strings.ToUpper(m.proto)+" "+m.addr.String())
		}
	}
	if len(relays) > 0 {
		o.issue("relay", "旧代理计量可能包含路由器主动访问", "代理重连无法还原公网来源，请与 DNAT 统计分开查看。")
	}
	if o.IgnoredRelays > 0 {
		o.issue("relay_skipped", "部分旧代理规则未生效", "检查后端地址和网关前缀。")
	}
	if status == "cleanup" {
		o.issue("edge_cleanup", "旧终端计量表暂未清理", "检查 nft 权限，采集器将有限重试。")
	} else if status == "reset" {
		o.issue("edge_reset", "终端计数器回退或增量超限，本段已留空", "检查集合重建与规则刷新。")
	} else if status == "capacity" {
		o.issue("capacity", "终端集合已满，当前覆盖中断", "检查临时地址数量，缩小计量范围或等待空闲地址过期。")
	} else if status != "" {
		o.issue("edge_"+status, "终端计量尚无覆盖", "检查内网前缀、nft netdev 支持及表归属，等待基线建立。")
	}
	if deltas != nil && complete {
		o.Clients = true
		o.clients(deltas, fresh, s.hints)
		totals := map[string]Bytes{}
		for _, l := range lans {
			for _, p := range l.prefixes() {
				key := "ipv4"
				if p.Addr().Is6() {
					key = "ipv6"
				}
				totals[key] = Bytes{}
			}
		}
		for k, b := range deltas {
			key := "ipv4"
			if strings.Contains(k.IP, ":") {
				key = "ipv6"
			}
			v := totals[key]
			v.add(b)
			totals[key] = v
		}
		for k, b := range totals {
			o.dimension(k, strings.ToUpper(k), "family", "", b)
		}
	}
	counts := s.autoCounts
	services := counts.selectActive(c, s.auto, lans)
	counts.report(&o)
	if s.autoFailed {
		o.issue("uci", "自动转发发现失败", "检查 UCI firewall 读取权限，手动配置仍然有效。")
	}
	var local []Network
	if !prefixBudget(lans) || len(peers) > maxEdgePeers {
		o.issue("prefix_limit", "本地前缀或对端地址超限，相关汇总已暂停", "请合并本地前缀或减少选择的网络。")
	}
	if c.LAN && complete {
		local = lans
	}
	var serviceWAN []string
	for _, dev := range wan {
		for _, n := range wans {
			if n.L3 == dev && !excluded(n) {
				serviceWAN = append(serviceWAN, dev)
				break
			}
		}
	}
	s.meter.forward(&o, wan, lan, epoch+s.lastWAN, services, local, c.CIDRs, serviceWAN)
	s.meter.observeReconciliation(ctx, &o)
	if s.meter.ip.rules != "" && o.Entities[referenceKey].Key == "" {
		o.Telemetry.Issues = append(o.Telemetry.Issues, Issue{"info", "reconciliation_gap", "IP 层对账暂缺共同样本", "等待计数器建立基线。若持续缺测，请检查规则、接口重建及内核计数支持。"})
	}
	return o, nil
}

func (o *Observation) clients(deltas map[Pair]Bytes, fresh map[Pair]int64, hints map[string]Host) {
	// Combine address churn and all observed IP families by layer-2 client.
	totals := map[string]Bytes{}
	names := map[string]Pair{}
	for k, b := range deltas {
		total := totals[k.MAC]
		total.add(b)
		totals[k.MAC] = total
		slot := k.MAC
		if strings.Contains(k.IP, ":") {
			slot += "/6"
		}
		previous := names[slot]
		if previous.IP == "" || fresh[k] > fresh[previous] || (fresh[k] == fresh[previous] && k.IP < previous.IP) {
			names[slot] = k
		}
	}
	keys := make([]string, 0, len(totals))
	for mac := range totals {
		keys = append(keys, mac)
	}
	sort.Strings(keys)
	for _, mac := range keys {
		key := "d:" + mac
		h := hints[mac]
		ip := names[mac].IP
		if ip == "" {
			ip = h.IP
		}
		o.Entities[key] = Entity{Key: key, Role: "device", MAC: mac, Name: h.Name, IP: ip, IPv6: names[mac+"/6"].IP, Seen: o.End, Present: true}
		o.Values = append(o.Values, Value{key, totals[mac]})
	}
}

func (h *History) record(o Observation) bool { _, ok := h.recordTraffic(o); return ok }

// Build the historical index once on demand, including the checkpoint
// reserve. Subsequent inserts, promotions and removals maintain it incrementally.
func (h *History) ensureDeviceRefs() {
	if h.deviceRefs == nil {
		h.deviceRefs = make(map[string]int)
		for _, tier := range h.orderedTiers() {
			for _, f := range tier {
				h.indexDevices(f, 1)
			}
		}
	}
}

// Protect every incoming measurement regardless of input order.
func (h *History) discoveryVictims(o Observation) []string {
	h.ensureDeviceRefs()
	incoming := make(map[string]bool, len(o.Values))
	for _, v := range o.Values {
		incoming[v.Key] = true
	}
	victims := make([]string, 0)
	seen := func(k string) int64 {
		at := h.entities[k].Seen
		if e := o.Entities[k]; e.Key == k && e.Seen <= o.End {
			at = max(at, e.Seen)
		}
		return at
	}
	for k, e := range h.entities {
		if e.Role == "device" && e.Key == k && e.Seen > 0 && strings.HasPrefix(k, "d:") && !incoming[k] && h.deviceRefs[k] == 0 {
			victims = append(victims, k)
		}
	}
	sort.Slice(victims, func(i, j int) bool {
		a, b := victims[i], victims[j]
		if x, y := seen(a), seen(b); x != y {
			return x < y
		}
		return a < b
	})
	return victims
}

// recordTraffic returns the admitted observation for Runtime without modifying
// the sampler's slices or entity map. An incomplete device set has no aggregate coverage.
func (h *History) recordTraffic(o Observation) (Observation, bool) {
	o.Telemetry.Issues = slices.Clone(o.Telemetry.Issues)
	if o.Start < h.last() || o.Start >= o.End || !validSampleSpan(o.End-o.Start, h.sampleDuration) {
		h.sampleDuration = 0
		o.issue("frame_gap", "采样区间异常，本段已留空", "检查系统时间与采样延迟。")
		return o, false
	}
	cut := o.End - h.retention
	expired := false
	for k, e := range h.entities {
		if e.Role == "device" {
			e.Present = o.End-e.Seen <= 300
		} else {
			e.Present = false
		}
		if e.Seen < cut && !e.Present {
			// Seen can precede the end of a sparse rollup. Its First still
			// determines the denominator when trimming the retained tail.
			if strings.HasPrefix(k, "d:") && !expired {
				h.expireFrames(cut)
				h.ensureDeviceRefs()
				expired = true
			}
			if h.deviceRefs[k] == 0 {
				delete(h.entities, k)
				continue
			}
		}
		h.entities[k] = e
	}
	values := make([]Value, 0, len(o.Values))
	refused := false
	var victims []string
	for _, v := range o.Values {
		if v.Key == "wan" {
			values = append(values, v)
			continue
		}
		e := o.Entities[v.Key]
		prev, known := h.entities[v.Key]
		if !known && len(h.entities) >= maxEntities {
			h.limited = true
			client := strings.HasPrefix(v.Key, "d:") || v.Key == "ipv4" || v.Key == "ipv6"
			if client && !o.Clients {
				refused = true
				continue
			}
			if victims == nil {
				victims = h.discoveryVictims(o)
			}
			if len(victims) == 0 {
				refused = true
				if client {
					o.Clients = false
				}
				continue
			}
			delete(h.entities, victims[0])
			victims = victims[1:]
		}
		if e.IP == "" && o.End-prev.Seen <= 300 {
			e.IP = prev.IP
		}
		if e.IPv6 == "" && o.End-prev.Seen <= 300 {
			e.IPv6 = prev.IPv6
		}
		if e.Name == "" {
			e.Name = prev.Name
		}
		if strings.HasPrefix(v.Key, "d:") {
			e = mergeEvidence(prev, e)
		}
		h.entities[v.Key] = e
		values = append(values, v)
	}
	// Discovery metadata may be supplied even if the counter collection
	// failed or yielded no value for this device. Never invent a column.
	for k, e := range o.Entities {
		if !strings.HasPrefix(k, "d:") || e.Key != k || e.Seen <= 0 || e.Seen > o.End {
			continue
		}
		prev, known := h.entities[k]
		if known && prev.Seen >= e.Seen {
			continue
		}
		if !known && len(h.entities) >= maxEntities {
			h.limited = true
			refused = true
			continue
		}
		h.entities[k] = mergeEvidence(prev, e)
	}
	if refused {
		o.issue("entity_limit", "历史实体已达上限，部分统计缺失", "检查终端数量及保留策略。")
	}
	if !o.Clients {
		values = slices.DeleteFunc(values, func(v Value) bool { return strings.HasPrefix(v.Key, "d:") || v.Key == "ipv4" || v.Key == "ipv6" })
	}
	o.Values = values
	ok := h.add(o.Frame)
	if ok && o.Clients && len(o.Entities) > 0 {
		// add also incorporates the measured interval start. Export only First:
		// cached names and addresses are not fresh evidence for the device book.
		o.Entities = maps.Clone(o.Entities)
		for k, e := range o.Entities {
			if admitted, exists := h.entities[k]; exists && e.Key == k && strings.HasPrefix(k, "d:") {
				e.First = admitted.discovery()
				o.Entities[k] = e
			}
		}
	}
	return o, ok
}

// A hairpin request is still addressed to the router at LAN ingress.
// The reply has already been reverse-translated at LAN egress.
func (s *Sampler) edgePeers(c trafficConfig) []netip.Prefix {
	if len(c.LANs) == 0 {
		c.LANs = []string{s.lanName}
	}
	if len(c.WANs) == 0 {
		c.WANs = []string{s.wanName}
	}
	var peers []netip.Prefix
	seen := map[netip.Prefix]bool{}
	add := func(p netip.Prefix) {
		if !seen[p] && len(peers) <= maxEdgePeers {
			seen[p] = true
			peers = append(peers, p)
		}
	}
	for _, name := range c.LANs {
		n := s.networks[name]
		if slices.Contains(c.Exclude, n.L3) || slices.Contains(c.Exclude, n.Device) {
			for _, p := range n.prefixes() {
				add(p)
			}
			for _, raw := range c.Local[name] {
				if p, err := netip.ParsePrefix(raw); err == nil {
					add(p)
				}
			}
		}
	}
	for _, name := range c.WANs {
		n := s.networks[name]
		for _, addrs := range [][]Address{n.IPv4, n.IPv6} {
			for _, a := range addrs {
				ip, err := netip.ParseAddr(a.Address)
				if err == nil && ip.IsGlobalUnicast() && ip.Zone() == "" && !ip.Is4In6() {
					add(netip.PrefixFrom(ip, ip.BitLen()))
				}
			}
		}
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].String() < peers[j].String() })
	return peers
}
func excludedEndpoint(cidrs []string, addresses ...netip.Addr) bool {
	for _, raw := range cidrs {
		p, err := netip.ParsePrefix(raw)
		if err != nil {
			continue
		}
		for _, ip := range addresses {
			if p.Contains(ip) {
				return true
			}
		}
	}
	return false
}
