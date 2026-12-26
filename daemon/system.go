package main

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	_ "time/tzdata" // Minimal router images do not ship the IANA database.
)

type profileBudget struct {
	HeapMiB  int64 `json:"heapMiB"`
	Readings int   `json:"readings"`
	Frames   int   `json:"frames"`
	Readers  int   `json:"readers"`
}

func budgetFor(heapMiB int64, frames, readers int) profileBudget {
	// Match the effective per-reading allowance in History.setBudget.
	return profileBudget{heapMiB, int(heapMiB * MiB / 256), frames, readers}
}

var profiles = map[string]profileBudget{
	"lite":     budgetFor(24, 4800, 2),
	"standard": budgetFor(52, 14000, 4),
	"advanced": budgetFor(160, 36000, 8),
}

type systemConfig struct {
	Profile     string  `json:"profile"`
	Interval    int     `json:"interval"`
	SaveMinutes int     `json:"saveMinutes"`
	DownMbps    float64 `json:"downMbps"`
	UpMbps      float64 `json:"upMbps"`
}

func validateSystem(raw json.RawMessage) (any, error) {
	c := systemConfig{Profile: "standard", Interval: 5, SaveMinutes: 15}
	if decodeArgs(raw, &c) != nil || c.Interval < 1 || c.Interval > 15 || c.SaveMinutes < 1 || c.SaveMinutes > 1440 ||
		c.DownMbps < 0 || c.DownMbps > 1e6 || c.UpMbps < 0 || c.UpMbps > 1e6 {
		return nil, errInvalid
	}
	if _, ok := profiles[c.Profile]; !ok {
		return nil, errInvalid
	}
	return c, nil
}

type systemService struct {
	options atomic.Pointer[systemConfig]
	clock   atomic.Bool
	started int64
}

func (sys *systemService) module() Module {
	return Module{Validate: validateSystem, Apply: func(r *Runtime, v any) {
		c := v.(systemConfig)
		sys.options.Store(&c)
		r.mu.Lock()
		r.interval = int64(c.Interval)
		r.bandwidth = [2]float64{c.DownMbps, c.UpMbps}
		r.mu.Unlock()
	}, Read: sys.read}
}

type periodBytes struct {
	Bytes
	Covered int64 `json:"covered"`
}

func (b *periodBytes) clip(x Bytes, f Frame, lo, end int64) {
	a, z := max(lo, f.Start), min(end, f.End)
	if a < z {
		b.add(x.part(a-f.Start, z-f.Start, f.End-f.Start))
		b.Covered += z - a
	}
}

// Date may normalize a missing midnight into the previous civil day. Locate
// the first valid second of the requested date, including historical DST.
func civilStart(y int, m time.Month, d int, zone *time.Location) int64 {
	guess := time.Date(y, m, d, 0, 0, 0, 0, zone)
	a, b := guess.Unix()-36*3600, guess.Unix()+36*3600
	for a < b {
		mid := a + (b-a)/2
		yy, mm, dd := time.Unix(mid, 0).In(zone).Date()
		if yy < y || (yy == y && (mm < m || (mm == m && dd < d))) {
			a = mid + 1
		} else {
			b = mid
		}
	}
	return a
}

func systemPeriods(ctx context.Context, h *History, now time.Time) (*periodBytes, *periodBytes, error) {
	y, m, d := now.Date()
	today, month := civilStart(y, m, d, now.Location()), civilStart(y, m, 1, now.Location())
	var daily, monthly periodBytes
	h.visit(month, now.Unix(), func(f Frame) {
		if ctx.Err() != nil {
			return
		}
		// WAN is at the end in common deployments. No scan of all device values.
		n := len(f.Values)
		if n == 0 {
			return
		}
		i := n - 1
		if f.Values[i].Key != "wan" {
			i = sort.Search(n, func(i int) bool { return f.Values[i].Key >= "wan" })
		}
		if i == n || f.Values[i].Key != "wan" {
			return
		}
		daily.clip(f.Values[i].Bytes, f, today, now.Unix())
		monthly.clip(f.Values[i].Bytes, f, month, now.Unix())
	})
	var a, b *periodBytes
	if daily.Covered != 0 {
		a = &daily
	}
	if monthly.Covered != 0 {
		b = &monthly
	}
	return a, b, ctx.Err()
}

func (sys *systemService) health(r *Runtime, st Status) []Issue {
	s := r.Latest()
	issues := slices.Clone(s.Telemetry.Issues)
	age := r.now().Unix() - s.End
	if !s.Valid || age < 0 || age > int64(sys.options.Load().Interval*2+2) {
		issues = append(issues, Issue{"warning", "stale", "当前采样未就绪或已中断", "检查服务与接口，待连续两次采样后再核对速率。"})
	}
	if !sys.clock.Load() {
		issues = append(issues, Issue{"warning", "clock", "系统时间不稳定，已暂停写入历史", "检查 NTP 和时区，校时后自动恢复采样。"})
	}
	if st.StoreError != "" {
		switch st.StoreError {
		case "pruned":
			issues = append(issues, Issue{"info", "quota", "容量达到上限，历史保留时间已缩短", "调整保存策略或使用外接目录。"})
		case "damaged":
			issues = append(issues, Issue{"warning", "damaged", "部分归档损坏，相关时间段缺失", "检查介质，并从经过校验的备份恢复。"})
		default:
			issues = append(issues, Issue{"critical", "store", "历史无法保存，未写入的数据可能丢失", "检查挂载、目录权限和剩余空间。"})
		}
	}
	if st.MemoryLimit {
		issues = append(issues, Issue{"info", "budget", "数据量触及内存预算，旧数据可能降精度", "关注有效覆盖时长，如有充足内存可调整运行配置。"})
	}
	signals := r.Signals()
	if signals["migration.recoveryRequired"] > 0 {
		issues = append(issues, Issue{"critical", "migration.recoveryRequired", "无法确认旧迁移目录为空的原因，历史写入已暂停", "保留原目录和私有状态。按升级指南核对回执，离线恢复已验证的备份。"})
	} else if signals["migration.failed"] > 0 {
		issues = append(issues, Issue{"critical", "migration.failed", "历史迁移尚未完成，当前采样可能仅保留在内存中", "检查原始目录、挂载、迁移凭证和可用空间。不要清空原始历史。"})
	}
	if signals["migration.legacyBytes"] > 0 {
		issues = append(issues, Issue{"info", "legacy", "升级前的历史归档已独立保留", "原归档不参与新配额清理。回滚前请保留原目录。"})
	}
	for _, v := range []struct{ key, label, advice string }{
		{"quality.wanDown", "已观测到 WAN 离线", "检查接口载波、拨号及运营商链路。"},
		{"quality.dnsDown", "DNS 探测异常", "检查网络质量页面中各 DNS 目标。"},
		{"quality.ipv6Down", "IPv6 探测异常", "检查前缀分配和 IPv6 路由。"},
		{"nikki.down", "Nikki 控制器不可用", "核对服务与控制器地址及授权。"},
		{"state.failed", "设备、事件或模块状态未写入", "检查配置分区可用空间、写权限和状态大小。"},
		{"backup.failed", "备份任务或备份清单异常", "检查备份目录、挂载状态、剩余空间和最近任务。"},
		{"migration.diverged", "旧版归档有新增或变更，两个版本的历史已分开保留", "核对旧版运行时段，切勿将两个版本的重叠流量相加。"},
		{"runtime.eventDrops", "事件积压超过处理上限，部分通知可能缺失", "检查系统负载和外部服务。参考状态中的丢弃计数。"},
	} {
		if signals[v.key] > 0 {
			issues = append(issues, Issue{"warning", v.key, v.label, v.advice})
		}
	}
	if issues == nil {
		return []Issue{}
	}
	return issues
}

func (sys *systemService) read(ctx context.Context, r *Runtime, op string, raw json.RawMessage) (any, error) {
	c := sys.options.Load()
	if c == nil {
		return nil, errors.New("unavailable")
	}
	now := r.now()
	switch op {
	case "status":
		if decodeArgs(raw, &struct{}{}) != nil {
			return nil, errInvalid
		}
		h, st, err := r.View(ctx)
		if err != nil {
			return nil, err
		}
		frames := 0
		for _, tier := range h.tiers {
			frames += len(tier)
		}
		// A successful asynchronous checkpoint advances the shared watermark
		// before the next sample prunes the in-memory reserve.
		waiting, saved := 0, h.durable.Load()
		for _, f := range h.reserve {
			if f.End > saved {
				waiting++
			}
		}
		return map[string]any{
			"version": 1, "started": sys.started, "now": now.Unix(), "clockStable": sys.clock.Load(),
			"status": st, "last": r.Latest().End, "profile": c.Profile, "budgets": profiles, "timeSync": kernelSyncStatus(),
			"historyUsage": map[string]int{"readings": h.readings, "frames": frames, "reservedFrames": waiting, "readingLimit": h.readingLimit, "frameLimit": h.frameLimit},
			"interval":     c.Interval, "saveMinutes": c.SaveMinutes,
			"issues": sys.health(r, st), "signals": r.Signals(), "modules": slices.Clone(r.order),
		}, nil
	case "summary":
		var q struct {
			Zone string `json:"zone"`
		}
		if decodeArgs(raw, &q) != nil || len(q.Zone) > 80 || strings.Contains(q.Zone, "..") {
			return nil, errInvalid
		}
		zone, err := time.LoadLocation(q.Zone)
		if err != nil {
			return nil, errInvalid
		}
		h, st, err := r.View(ctx)
		if err != nil {
			return nil, err
		}
		today, month, err := systemPeriods(ctx, h, now.In(zone))
		if err != nil {
			return nil, err
		}
		devices, future, valid := r.deviceStatus(now.Unix())
		var online *int
		if valid && !future && len(devices) > 0 {
			n := 0
			for _, d := range devices {
				if d.State == "online" && !d.Archived {
					n++
				}
			}
			online = &n
		}
		signals := r.Signals()
		var alerts *int
		if v, ok := signals["alerts.active"]; ok {
			n := int(v)
			alerts = &n
		}
		events := r.Events()
		events = events[max(0, len(events)-32):]
		return map[string]any{"today": today, "month": month, "online": online, "downMbps": c.DownMbps, "upMbps": c.UpMbps,
			"interval": c.Interval, "saveMinutes": c.SaveMinutes,
			"signals": signals, "events": events, "issues": sys.health(r, st), "activeAlerts": alerts}, nil
	default:
		return nil, errMethod
	}
}

func publishSystem(r *Runtime, s Sample, st Status) {
	signals := map[string]float64{"collectorFailed": 0, "storeFailed": 0}
	if !s.Valid || s.DeviceError == "unavailable" {
		signals["collectorFailed"] = 1
	}
	last := r.Signals()
	if (st.StoreError != "" && st.StoreError != "pruned") || last["state.failed"] > 0 || last["backup.failed"] > 0 {
		signals["storeFailed"] = 1
	}
	if st.DiskLimit > 0 {
		signals["storagePct"] = math.Round(10000*float64(st.DiskBytes)/float64(st.DiskLimit)) / 100
	}
	r.SetSignals("system", signals)
}

// Kernel counters are sampled against a monotonic clock. A change in civil
// time never increases the duration of a measurement or fabricates traffic.
type clockGuard struct {
	prev      time.Time
	scheduled int
	settling  int
}

func (c *clockGuard) check(now time.Time, next int) (seconds float64, valid, stable, rebase bool) {
	// Validate the elapsed wait against the schedule that created it, even
	// if a configuration update arrived while the timer was running.
	prev, expected := c.prev, c.scheduled
	c.prev, c.scheduled = now, next
	if now.Year() < 2020 || now.Year() > 2200 {
		c.settling = 2
		return
	}
	if prev.IsZero() {
		stable = true
		return
	}
	return c.elapsed(now.Unix()-prev.Unix(), now.Sub(prev).Seconds(), expected)
}

func (c *clockGuard) elapsed(wall int64, mono float64, interval int) (seconds float64, valid, stable, rebase bool) {
	if math.Abs(float64(wall)-mono) > 1.5 || wall < 0 {
		c.settling = 2
		return
	}
	if c.settling > 0 {
		c.settling--
		return 0, false, c.settling == 0, c.settling == 0
	}
	valid = wall > 0 && validSampleSpan(wall, mono) && (wall <= 3*sampleSeconds || interval == 15) && mono > 0 && mono < float64(2*interval+1)
	return mono, valid, true, false
}
