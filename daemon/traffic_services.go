package main

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type serviceCounts struct{ duplicate, invalid, overflow, outside int }

func (n serviceCounts) report(o *Observation) {
	if n.duplicate > 0 {
		o.Telemetry.Issues = append(o.Telemetry.Issues, Issue{"info", "service_duplicate", fmt.Sprintf("已合并 %d 条重复转发规则", n.duplicate), "相同的协议、地址和两端端口只计一次。"})
	}
	if n.invalid > 0 {
		o.issue("service_invalid", fmt.Sprintf("%d 条服务规则无效", n.invalid), "检查单播地址、协议及单端口设置。")
	}
	if n.overflow > 0 {
		o.issue("service_limit", fmt.Sprintf("%d 条服务规则超限", n.overflow), "自动发现最多保留 64 个候选，合并手动配置后最多计量 32 项。")
	}
	if n.outside > 0 {
		o.issue("service_outside", fmt.Sprintf("%d 条服务规则不在计量范围内", n.outside), "检查已选内网、网关地址与排除项。")
	}
}

// UCI option names are case-sensitive. Struct decoding would also match
// "Enabled", potentially overriding an explicit "enabled": "no".
type redirectOptions map[string]json.RawMessage

func (o redirectOptions) text(key, fallback string) (string, bool) {
	raw, ok := o[key]
	if !ok {
		return fallback, true
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || strings.TrimSpace(value) == "" {
		return "", false
	}
	return value, true
}

// Keep only two protocols. Commit the diagnostics only after the entire
// option passes type validation, even if the last element is malformed.
func (counts *serviceCounts) redirectProtocols(raw json.RawMessage) ([]string, bool) {
	if raw == nil {
		return []string{"tcp", "udp"}, true
	}
	protocols := make([]string, 0, 2)
	var invalid, duplicate int
	add := func(proto string) {
		switch {
		case proto != "tcp" && proto != "udp":
			invalid++
		case slices.Contains(protocols, proto):
			duplicate++
		default:
			// Keep a small token without retaining the full option.
			protocols = append(protocols, strings.Clone(proto))
		}
	}
	scan := func(p string) bool {
		if strings.TrimSpace(p) == "" {
			return false
		}
		start := -1
		for i, r := range p {
			if unicode.IsSpace(r) {
				if start >= 0 {
					add(p[start:i])
					start = -1
				}
			} else if start < 0 {
				start = i
			}
		}
		if start >= 0 {
			add(p[start:])
		}
		return true
	}
	// RawMessage already passed JSON validation. Walk only string boundaries
	// so plain list items share one buffer. Leave JSON escapes to encoding/json.
	if raw[0] == '[' {
		items := strings.TrimSpace(string(raw[1 : len(raw)-1]))
		if items == "" {
			return nil, false
		}
		// Replace entries in insertion order so a full cache admits new spellings.
		var keys [8]string
		next := 0
		escapes := map[string]string{}
		for items != "" {
			if items[0] != '"' {
				return nil, false
			}
			end := 1
			escaped := false
			for end < len(items) && items[end] != '"' {
				if items[end] == '\\' {
					escaped = true
					end++
				}
				end++
			}
			if end >= len(items) {
				return nil, false
			}
			token := items[1:end]
			if escaped {
				decoded, ok := escapes[token]
				if !ok {
					var value string
					if json.Unmarshal([]byte(items[:end+1]), &value) != nil {
						return nil, false
					}
					delete(escapes, keys[next])
					keys[next] = token
					next = (next + 1) % len(keys)
					escapes[token] = value
					decoded = value
				}
				token = decoded
			}
			if !scan(token) {
				return nil, false
			}
			items = strings.TrimLeft(items[end+1:], ", \t\r\n")
		}
	} else {
		var value string
		if json.Unmarshal(raw, &value) != nil || !scan(value) {
			return nil, false
		}
	}
	counts.duplicate += duplicate
	counts.invalid += invalid
	return protocols, true
}

// Redirects are hints only. A forward hook still has to see actual DNAT.
func discoverServices(data []byte) ([]serviceSpec, int, error) {
	var counts serviceCounts
	list, err := counts.discover(data)
	return list, counts.invalid + counts.overflow, err
}
func (counts *serviceCounts) discover(data []byte) ([]serviceSpec, error) {
	var doc map[string]json.RawMessage
	var values map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil || json.Unmarshal(doc["values"], &values) != nil || values == nil {
		return nil, errInvalid
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []serviceSpec
	seen := map[string]bool{}

	for _, k := range keys {
		// Decode status first. Disabled sections may contain unsupported
		// option types and must not affect other candidates or diagnostics.
		raw := values[k]
		var opts redirectOptions
		if json.Unmarshal(raw, &opts) != nil || opts == nil {
			counts.invalid++
			continue
		}
		if flag := opts["enabled"]; len(flag) > 0 {
			var value string
			if flag[0] == '"' {
				if json.Unmarshal(flag, &value) != nil {
					counts.invalid++
					continue
				}
			} else {
				value = string(flag)
			}
			enabled, valid := trafficUCIFlag(value)
			if !valid {
				counts.invalid++
			}
			if !enabled {
				continue
			}
		}
		target, ok := opts.text("target", "DNAT")
		if !ok {
			counts.invalid++
			continue
		}
		if !strings.EqualFold(target, "DNAT") {
			continue
		}
		name, nameOK := opts.text("name", "")
		label := cleanName(name)
		// Validate shared fields before redirectProtocols updates diagnostics.
		// Trimming whitespace or format characters can expose a reserved "*".
		if !nameOK || name != "" && (label == "" || label == "*" || len([]rune(label)) > 64) {
			counts.invalid++
			continue
		}
		address, addrOK := opts.text("dest_ip", "")
		src, srcOK := opts.text("src_dport", "")
		dst, dstOK := opts.text("dest_port", src)
		port, portErr := strconv.ParseUint(dst, 10, 16)
		external, externalErr := strconv.ParseUint(src, 10, 16)
		ip, ipErr := netip.ParseAddr(address)
		if !addrOK || !srcOK || !dstOK || portErr != nil || externalErr != nil || ipErr != nil ||
			port == 0 || external == 0 || ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.Is4In6() {
			counts.invalid++
			continue
		}
		protocols, ok := counts.redirectProtocols(opts["proto"])
		if !ok {
			counts.invalid++
			continue
		}
		for _, proto := range protocols {
			name := label
			if name == "" {
				name = fmt.Sprintf("%s %d", strings.ToUpper(proto), external)
			}
			s := serviceSpec{name, ip.String(), proto, int(port), int(external)}
			key := s.key()
			if seen[key] {
				counts.duplicate++
				continue
			}
			// The ubus response is bounded at 2 MiB. Count each distinct endpoint
			// once, including endpoints beyond the 64 retained candidates.
			seen[key] = true
			if len(out) >= 64 {
				counts.overflow++
				continue
			}
			out = append(out, s)
		}
	}
	return out, nil
}
func selectedServices(c trafficConfig, auto []serviceSpec, lans []Network) ([]serviceSpec, int) {
	var counts serviceCounts
	list := counts.selectActive(c, auto, lans)
	return list, counts.outside + counts.invalid + counts.overflow
}
func (counts *serviceCounts) selectActive(c trafficConfig, auto []serviceSpec, lans []Network) []serviceSpec {
	list := append([]serviceSpec{}, c.Services...)
	if c.Auto {
		list = append(list, auto...)
	}
	seen := map[string]bool{}
	var out []serviceSpec

	for _, s := range list {
		if seen[s.key()] {
			counts.duplicate++
			continue
		}
		seen[s.key()] = true
		ip, err := netip.ParseAddr(s.IP)
		local, own := false, false
		for _, lan := range lans {
			for _, p := range lan.prefixes() {
				if p.Contains(ip) && (ip.Is6() || p.Bits() >= 31 || ip != p.Addr() && p.Contains(ip.Next())) {
					local = true
				}
			}
			for _, a := range append(append([]Address{}, lan.IPv4...), lan.IPv6...) {
				if addr, _ := netip.ParseAddr(a.Address); addr == ip {
					own = true
				}
			}
		}
		for _, str := range c.CIDRs {
			p, _ := netip.ParsePrefix(str)
			if p.Contains(ip) {
				local = false
			}
		}
		if err != nil || !s.valid() {
			counts.invalid++
			continue
		}
		if !local || own {
			counts.outside++
			continue
		}
		if len(out) >= 32 {
			counts.overflow++
			continue
		}
		out = append(out, s)
	}
	return out
}

type counterTarget struct{ key, name, role, ip string }

func inetRules(wans, lans []string, services []serviceSpec, local []Network, exclude []string, serviceWAN ...[]string) (string, []counterTarget) {
	names := func(devs []string) string {
		var q []string
		for _, n := range devs {
			if !validInterface.MatchString(n) {
				return ""
			}
			q = append(q, strconv.Quote(n))
		}
		if len(q) == 0 {
			return ""
		}
		return "{ " + strings.Join(q, ", ") + " }"
	}
	wan, lan := names(wans), names(lans)
	var targets []counterTarget
	var defs, rules strings.Builder
	add := func(t counterTarget) int {
		i := len(targets)
		targets = append(targets, t)
		fmt.Fprintf(&defs, "counter d%d { packets 0 bytes 0 }\ncounter u%d { packets 0 bytes 0 }\n", i, i)
		return i
	}
	if wan != "" {
		add(counterTarget{"router", "路由器自身", "router", ""})
		fmt.Fprintf(&rules, "chain local_in { type filter hook input priority 10; policy accept; iifname %s counter name d0; }\nchain local_out { type filter hook output priority 10; policy accept; oifname %s counter name u0; }\n", wan, wan)
	}
	if len(serviceWAN) > 0 {
		wan = names(serviceWAN[0])
	}
	if lan != "" && len(services) > 0 {
		rules.WriteString("chain forwarded { type filter hook forward priority 10; policy accept;\n")
		for _, x := range exclude {
			p, err := netip.ParsePrefix(x)
			if err != nil {
				continue
			}
			family := "ip"
			if p.Addr().Is6() {
				family = "ip6"
			}
			fmt.Fprintf(&rules, "%s saddr %s return\n%s daddr %s return\n", family, p, family, p)
		}
		for _, s := range services {
			if !s.valid() {
				continue
			}
			family := "ip"
			if strings.Contains(s.IP, ":") {
				family = "ip6"
			}
			for _, path := range []struct{ prefix, dev string }{{"s:", wan}, {"hairpin:", lan}} {
				if path.dev == "" {
					continue
				}
				i := add(counterTarget{path.prefix + s.key(), s.Name, "service", s.IP})
				fmt.Fprintf(&rules, "iifname %s oifname %s ct status dnat ct direction original %s daddr %s %s dport %d ct original proto-dst %d counter name d%d\n", path.dev, lan, family, s.IP, s.Proto, s.Port, s.External, i)
				fmt.Fprintf(&rules, "iifname %s oifname %s ct status dnat ct direction reply %s saddr %s %s sport %d ct original proto-dst %d counter name u%d\n", lan, path.dev, family, s.IP, s.Proto, s.Port, s.External, i)
			}
		}
		rules.WriteString("}\n")
	}
	if lanSpec := lanRules(local, exclude, lan, len(targets)); lanSpec != "" {
		add(counterTarget{"lan", "局域网互传", "local", ""})
		fmt.Fprintf(&rules, "chain lan_transfer { type filter hook forward priority 11; policy accept;\nct status dnat return\nct state { invalid, untracked } return\n%s}\n", lanSpec)
	}
	if len(targets) == 0 {
		return "", nil
	}
	return fmt.Sprintf("table inet wrtflow {\ncomment %q\n%s%s}\n", tableOwner, defs.String(), rules.String()), targets
}
func (o *Observation) dimension(key, name, role, ip string, b Bytes) {
	e := Entity{Key: key, Name: name, Role: role, Seen: o.End, Present: true}
	if strings.Contains(ip, ":") {
		e.IPv6 = ip
	} else {
		e.IP = ip
	}
	o.Entities[key] = e
	o.Values = append(o.Values, Value{key, b})
}
func (m *Meter) forward(o *Observation, wans, lans []string, epoch string, services []serviceSpec, local []Network, exclude []string, serviceWAN ...[]string) {
	spec, targets := inetRules(wans, lans, services, local, exclude, serviceWAN...)
	snap, status, extended := m.inet.syncOptional("inet", spec, epoch, m.ip.localRules, "", func(s tableSnapshot, extra bool) bool {
		counters := 2 * len(targets)
		rules := strings.Count(spec, "counter name ") + strings.Count(spec, " return\n")
		if extra {
			counters += 2
			rules += m.ip.localCount
			for _, name := range []string{"lcdown", "lcup"} {
				if _, ok := s.Counters[name]; !ok {
					return false
				}
			}
		}
		if len(s.Counters) != counters || s.Rules != rules {
			return false
		}
		for i := range targets {
			for _, p := range []string{"d", "u"} {
				if _, ok := s.Counters[p+strconv.Itoa(i)]; !ok {
					return false
				}
			}
		}
		return true
	})
	now := time.Now()
	elapsed := now.Sub(m.inetAt)
	m.inetAt = now
	prev := m.counters
	m.counters = snap.Counters
	if len(targets) == 0 {
		if status == "cleanup" {
			o.issue("inet_cleanup", "旧转发计量表暂未清理", "检查 nft 权限，采集器将有限重试。")
		}
		return
	}
	if status != "" || prev == nil {
		o.issue("inet_"+status, "本机或转发计量尚无覆盖", "检查 nft inet、连接跟踪和自有表状态，等待下一轮采样。")
		return
	}
	for i, t := range targets {
		d, u := "d"+strconv.Itoa(i), "u"+strconv.Itoa(i)
		down, okDown := nftDelta(prev[d], m.counters[d], elapsed)
		up, okUp := nftDelta(prev[u], m.counters[u], elapsed)
		if !okUp || !okDown {
			o.issue("counter_reset", "计数器重置，本段已留空", "检查规则重建或防火墙重载。")
			continue
		}
		o.dimension(t.key, t.name, t.role, t.ip, Bytes{down, up})
	}
	if extended {
		m.ip.record(o, prev, m.counters, elapsed)
	}
}

func prefixBudget(lans []Network) bool {
	count := 0
	for _, n := range lans {
		count += len(n.prefixes())
		if count > 64 {
			return false
		}
	}
	return true
}

// Count a routed LAN packet once at forward, regardless of the number of LAN edges.
func lanRules(lans []Network, exclude []string, dev string, id int) string {
	var rules strings.Builder
	if dev == "" || !prefixBudget(lans) {
		return ""
	}
	for _, v6 := range []bool{false, true} {
		family := "ip"
		if v6 {
			family = "ip6"
		}
		var nets []netip.Prefix
		for _, l := range lans {
			for _, p := range l.prefixes() {
				if p.Addr().Is6() != v6 {
					continue
				}
				covered := false
				for _, n := range nets {
					if n.Bits() <= p.Bits() && n.Contains(p.Addr()) {
						covered = true
						break
					}
				}
				if covered {
					continue
				}
				kept := nets[:0]
				for _, n := range nets {
					if !p.Contains(n.Addr()) {
						kept = append(kept, n)
					}
				}
				nets = append(kept, p)
			}
		}
		if len(nets) == 0 || len(nets) > 64 {
			continue
		}
		var list []string
		for _, n := range nets {
			list = append(list, n.String())
		}
		for _, x := range exclude {
			p, err := netip.ParsePrefix(x)
			if err == nil && p.Addr().Is6() == v6 {
				fmt.Fprintf(&rules, "%s saddr %s return\n%s daddr %s return\n", family, p, family, p)
			}
		}
		set := "{ " + strings.Join(list, ", ") + " }"
		for _, direction := range []struct{ ct, prefix string }{{"original", "d"}, {"reply", "u"}} {
			fmt.Fprintf(&rules, "iifname %s oifname %s ct direction %s %s saddr %s %s daddr %s counter name %s%d\n", dev, dev, direction.ct, family, set, family, set, direction.prefix, id)
		}
	}
	return rules.String()
}
