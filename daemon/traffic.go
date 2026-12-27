package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
)

type serviceSpec struct {
	Name     string `json:"name"`
	IP       string `json:"ip"`
	Proto    string `json:"proto"`
	Port     int    `json:"port"`
	External int    `json:"external"`
}

func (s serviceSpec) key() string {
	return fmt.Sprintf("%s:%d:%d:%s", s.Proto, s.External, s.Port, s.IP)
}
func (s serviceSpec) valid() bool {
	ip, err := netip.ParseAddr(s.IP)
	return err == nil && ip.String() == s.IP && ip.Zone() == "" && ip.IsGlobalUnicast() && !ip.Is4In6() &&
		(s.Proto == "tcp" || s.Proto == "udp") && s.Port > 0 && s.Port <= 65535 && s.External > 0 && s.External <= 65535 &&
		s.Name != "" && cleanName(s.Name) == s.Name && len([]rune(s.Name)) <= 64
}

type trafficConfig struct {
	Revision uint64                  `json:"revision,omitempty"`
	Counters map[string]counterLimit `json:"counterLimits,omitempty"`
	Carriers map[string]string       `json:"pppoeCarriers,omitempty"`
	WANs     []string                `json:"wans,omitempty"`
	LANs     []string                `json:"lans,omitempty"`
	Exclude  []string                `json:"excludeInterfaces,omitempty"`
	Local    map[string][]string     `json:"localCIDRs,omitempty"`
	CIDRs    []string                `json:"excludeCIDRs,omitempty"`
	LAN      bool                    `json:"lanTotal"`
	Auto     bool                    `json:"autoServices"`
	Services []serviceSpec           `json:"services,omitempty"`
}

func validateTraffic(raw json.RawMessage) (any, error) { return validateTrafficLAN(raw, "lan") }
func validateTrafficLAN(raw json.RawMessage, defaultLAN string) (any, error) {
	var c trafficConfig
	if decodeArgs(raw, &c) != nil || len(c.WANs) > 8 || len(c.LANs) > 8 || len(c.Exclude) > 16 || len(c.CIDRs) > 32 || len(c.Services) > 32 {
		return nil, errInvalid
	}
	if len(c.Counters) > 32 || c.Revision > 9007199254740991 {
		return nil, errInvalid
	}
	for n, l := range c.Counters {
		if !validInterface.MatchString(n) || !l.valid() {
			return nil, errInvalid
		}
	}
	seen := map[string]bool{}
	for _, names := range [][]string{c.WANs, c.LANs} {
		for _, n := range names {
			if !validNetwork.MatchString(n) || seen[n] {
				return nil, errInvalid
			}
			seen[n] = true
		}
	}
	// The user selects a specific logical network and a dedicated device.
	// Topology is checked at sampling time, including after a reconnect.
	if len(c.Carriers) > len(c.WANs) {
		return nil, errInvalid
	}
	carriers := map[string]bool{}
	for name, dev := range c.Carriers {
		if !slices.Contains(c.WANs, name) || !validInterface.MatchString(dev) || dev == "lo" || carriers[dev] {
			return nil, errInvalid
		}
		carriers[dev] = true
	}
	for _, n := range c.Exclude {
		if !validInterface.MatchString(n) {
			return nil, errInvalid
		}
	}
	total := 0
	if len(c.Local) > 8 {
		return nil, errInvalid
	}
	activeLANs := c.LANs
	if len(activeLANs) == 0 && defaultLAN != "" {
		activeLANs = []string{defaultLAN}
	}
	for n, ps := range c.Local {
		if !validNetwork.MatchString(n) || len(ps) == 0 || len(activeLANs) > 0 && !slices.Contains(activeLANs, n) {
			return nil, errInvalid
		}
		total += len(ps)
		if total > 32 {
			return nil, errInvalid
		}
		for _, p := range ps {
			v, err := netip.ParsePrefix(p)
			if err != nil || v.Masked().String() != p || v.Bits() == 0 || !v.Addr().IsGlobalUnicast() || v.Addr().Is4In6() {
				return nil, errInvalid
			}
		}
	}
	for _, p := range c.CIDRs {
		v, err := netip.ParsePrefix(p)
		if err != nil || v.Masked().String() != p || v.Addr().Is4In6() {
			return nil, errInvalid
		}
	}
	for _, s := range c.Services {
		if !s.valid() || seen[s.key()] {
			return nil, errInvalid
		}
		seen[s.key()] = true
	}
	return c, nil
}

type trafficSettings struct {
	current    atomic.Pointer[trafficConfig]
	defaultLAN atomic.Pointer[string]
}

// The platform serialises validation, persistence and Apply. Loading the
// initial on-disk revision is unconditional. Revalidation is idempotent.
func (cfg *trafficSettings) validate(raw json.RawMessage) (any, error) {
	defaultName := cfg.lanName()
	// The platform may restore disk settings before the startup LAN is bound.
	// Only defer membership on this initial read. Runtime writes remain strict.
	if cfg.current.Load() == nil && cfg.defaultLAN.Load() == nil {
		defaultName = ""
	}
	v, err := validateTrafficLAN(raw, defaultName)
	if err != nil {
		return nil, err
	}
	next := v.(trafficConfig)
	if prev := cfg.current.Load(); prev != nil && next.Revision != prev.Revision+1 {
		a, _ := json.Marshal(prev)
		b, _ := json.Marshal(next)
		if !bytes.Equal(a, b) {
			return nil, errors.New("config_conflict")
		}
	}
	return next, nil
}

func (cfg *trafficSettings) lanName() string {
	if n := cfg.defaultLAN.Load(); n != nil {
		return *n
	}
	return "lan"
}

func init() {
	register("traffic", func() Module {
		cfg := new(trafficSettings)
		return Module{Validate: cfg.validate, Apply: func(r *Runtime, v any) {
			switch x := v.(type) {
			case trafficConfig:
				cfg.current.Store(&x)
			case *Sampler:
				if validNetwork.MatchString(x.lanName) {
					name := x.lanName
					cfg.defaultLAN.Store(&name)
				}
				x.settings = cfg
				x.runtime = r
			}
		}, Read: cfg.readTraffic}
	})
}
func (s *Sampler) bindTraffic(r *Runtime) { r.modules["traffic"].Apply(r, s) }

type trafficMeter struct {
	Bytes
	Seconds int64 `json:"seconds"`
}
type trafficServiceRow struct {
	serviceSpec
	Key string `json:"key"`
	trafficMeter
	HairpinDown    uint64 `json:"hairpinDown"`
	HairpinUp      uint64 `json:"hairpinUp"`
	HairpinSeconds int64  `json:"hairpinSeconds"`
}
type trafficBucket struct {
	From    int64 `json:"from"`
	To      int64 `json:"to"`
	Seconds int64 `json:"seconds"`
	Down    int64 `json:"down"`
	Up      int64 `json:"up"`
}

func serviceFromKey(k, name string) (serviceSpec, bool) {
	var s serviceSpec
	n, err := fmt.Sscanf(strings.Replace(k, ":", " ", 3), "%s %d %d %s", &s.Proto, &s.External, &s.Port, &s.IP)
	s.Name = name
	return s, err == nil && n == 4 && s.valid() && s.key() == k
}

// Both paths identify the same service, but can stop reporting independently.
// Prefer the latest valid label; on a tie use the public path.
func latestServiceSpec(h *History, key string) (serviceSpec, bool) {
	first, second := h.entities["s:"+key], h.entities["hairpin:"+key]
	if second.Seen > first.Seen {
		first, second = second, first
	}
	if spec, ok := serviceFromKey(key, first.Name); ok {
		return spec, true
	}
	return serviceFromKey(key, second.Name)
}

func (cfg *trafficSettings) readTraffic(ctx context.Context, r *Runtime, op string, raw json.RawMessage) (any, error) {
	if op != "services" && op != "diagnostics" {
		return nil, errMethod
	}
	var q struct{ From, To int64 }
	if decodeArgs(raw, &q) != nil || q.From < 1 || q.To <= q.From || q.To-q.From > 93*day || q.To > r.now().Unix()+day {
		return nil, errInvalid
	}
	h, _, viewErr := r.View(ctx)
	if viewErr != nil {
		return nil, viewErr
	}
	rows := map[string]*trafficServiceRow{}
	meters := map[string]trafficMeter{}
	var commonWAN trafficMeter
	var sample Sample
	var comparison trafficComparison
	var reconciliation trafficReconciliation
	if op == "diagnostics" {
		sample = r.Latest()
		comparison.selectWANs(sample.Telemetry.WANs, h.entities)
	}
	step := max(sampleSeconds, (q.To-q.From+95)/96)
	bins := []trafficBucket{}
	for a := q.From; a < q.To; a += step {
		bins = append(bins, trafficBucket{From: a, To: min(q.To, a+step)})
	}
	h.visit(q.From, q.To, func(f Frame) {
		if ctx.Err() != nil {
			return
		}
		a, z := max(q.From, f.Start), min(q.To, f.End)
		if a >= z {
			return
		}
		part := func(b Bytes, l, u int64) Bytes { return b.part(l-f.Start, u-f.Start, f.End-f.Start) }
		// Match the dashboard's integer prefix differences per physical MAC.
		// First limits bytes, never the frame's client-meter coverage.
		devicePart := func(v Value, l, u int64) Bytes {
			if l == f.Start && u == f.End {
				return v.Bytes
			}
			start := counterStart(f, h.entities[v.Key].First)
			if u <= start {
				return Bytes{}
			}
			return v.part(max(l, start)-start, u-start, f.End-start)
		}
		var wan, router Bytes
		var wOK, rOK bool
		var ip reconciliationFrame
		for _, v := range f.Values {
			if op == "services" {
				prefix, k, _ := strings.Cut(v.Key, ":")
				if prefix != "s" && prefix != "hairpin" {
					continue
				}
				row := rows[k]
				if row == nil {
					spec, ok := latestServiceSpec(h, k)
					if !ok {
						continue
					}
					row = &trafficServiceRow{serviceSpec: spec, Key: "s:" + k}
					rows[k] = row
				}
				b := part(v.Bytes, a, z)
				if prefix == "s" {
					row.add(b)
					row.Seconds += z - a
				} else {
					row.HairpinDown += b.Down
					row.HairpinUp += b.Up
					row.HairpinSeconds += z - a
				}
				continue
			}
			key := v.Key
			switch key {
			case "wan":
				wan, wOK = v.Bytes, true
			case "router":
				router, rOK = v.Bytes, true
			case referenceKey:
				ip.reference, ip.haveReference = v.Bytes, true
				continue
			case clientIPKey:
				ip.clients, ip.haveClients = v.Bytes, true
				continue
			case localLegKey:
				ip.local, ip.haveLocal = v.Bytes, true
				continue
			case "lan", "ipv4", "ipv6", "unattributed":
			default:
				if comparison.slots != nil && strings.HasPrefix(key, "i:") {
					comparison.observe(v)
					continue
				}
				if !strings.HasPrefix(key, "d:") || !f.Clients {
					continue
				}
				key = "devices"
			}
			m := meters[key]
			if key == "devices" {
				m.add(devicePart(v, a, z))
			} else {
				m.add(part(v.Bytes, a, z))
				m.Seconds += z - a
			}
			meters[key] = m
		}
		if comparison.present != 0 {
			comparison.finish(a-f.Start, z-f.Start, f.End-f.Start)
		}
		if op != "diagnostics" || !f.Clients {
			return
		}
		m := meters["devices"]
		m.Seconds += z - a
		meters["devices"] = m
		if !wOK || !rOK {
			return
		}
		for l := a; l < z; {
			index := int((l - q.From) / step)
			bin := &bins[index]
			u := min(z, bin.To)
			w, localWAN := part(wan, l, u), part(router, l, u)
			var devices Bytes
			for _, v := range f.Values {
				if strings.HasPrefix(v.Key, "d:") {
					devices.add(devicePart(v, l, u))
				}
			}
			commonWAN.add(w)
			commonWAN.Seconds += u - l
			bin.Down += int64(w.Down) - int64(devices.Down) - int64(localWAN.Down)
			bin.Up += int64(w.Up) - int64(devices.Up) - int64(localWAN.Up)
			bin.Seconds += u - l
			if ip.haveReference && ip.haveClients && ip.haveLocal {
				reconciliation.observe(bins, index, u-l, w, devices, localWAN,
					part(ip.reference, l, u), part(ip.clients, l, u), part(ip.local, l, u))
			}
			l = u
		}
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if op == "services" {
		list := make([]*trafficServiceRow, 0, len(rows))
		for _, v := range rows {
			list = append(list, v)
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Key < list[j].Key })
		return map[string]any{"services": list}, nil
	}
	t := sample.Telemetry
	issues := append([]Issue{}, t.Issues...)
	age := r.now().Unix() - sample.End
	if !sample.Valid || age < 0 || age > 2*r.SampleInterval()+2 {
		issues = append(issues, Issue{"warning", "stale", "当前采样缺失、过期或时钟异常", "检查采集进程和系统校时，历史仍可查询。"})
	}
	if h.limited {
		issues = append(issues, Issue{"warning", "history_limit", "历史达到内存或对象上限", "检查设备规模与保留时长，部分历史可能已被淘汰。"})
	}
	if meters["wan"].Seconds < q.To-q.From || meters["devices"].Seconds < q.To-q.From || meters["router"].Seconds < q.To-q.From {
		issues = append(issues, Issue{"warning", "coverage", "部分时段无法完整对账", "检查采集起点、接口重建及计量规则状态。"})
	}
	for _, b := range bins {
		if b.Down < 0 || b.Up < 0 {
			issues = append(issues, Issue{"info", "negative", "部分时段终端与本机合计超过外网", "检查代理、跨网段转发和封装差异，负值保留原符号。"})
			break
		}
	}
	diff := trafficBucket{From: q.From, To: q.To}
	for _, b := range bins {
		diff.Down += b.Down
		diff.Up += b.Up
		diff.Seconds += b.Seconds
	}
	if comparison.lanDirection {
		issues = append(issues, Issue{"info", "pppoe_direction", "部分 PPPoE 接口按内网方向计量，双层对照不可用", "请检查网桥成员和接口角色。受影响线路的历史读数方向无法确认。"})
	}
	if comparison.gap() && !slices.ContainsFunc(issues, func(i Issue) bool { return i.Code == "pppoe_gap" }) {
		issues = append(issues, Issue{"info", "pppoe_gap", "PPPoE 会话与承载接口在共同采样时段内流量差异较大", "请核对当前接口映射、封装、共享承载和流量卸载设置。仅凭差值无法确定原因。"})
	}
	result := map[string]any{"defaultLAN": cfg.lanName(), "difference": diff, "commonWAN": commonWAN, "hardwareOffload": sample.Offload, "meters": meters, "telemetry": t, "issues": issues, "history": bins}
	if len(comparison.pairs) > 0 {
		result["pppoe"] = comparison.pairs
	}
	if reconciliation.Seconds > 0 {
		result["reconciliation"] = reconciliation
	}
	return result, nil
}
