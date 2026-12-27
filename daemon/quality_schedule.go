package main

import (
	"encoding/json"
	"errors"
	"time"
)

// An absent plan means disabled. No legacy schedule or manual consent is reused.
type speedSchedule struct {
	Accept     bool   `json:"accept"`
	At         int64  `json:"at,omitempty"`
	Time       string `json:"time,omitempty"`
	EveryHours int    `json:"everyHours,omitempty"`
	Zone       string `json:"zone"`
	WAN        string `json:"wan"`
	ServerID   int    `json:"serverId"`
}

func (p speedSchedule) validate() (*time.Location, error) {
	if !p.Accept {
		return nil, errors.New("speed_consent")
	}
	if p.WAN != "" && !validNetwork.MatchString(p.WAN) || p.ServerID < 0 || p.ServerID > 2147483647 || p.Zone == "" || p.Zone == "Local" || len(p.Zone) > 80 {
		return nil, errInvalid
	}
	if p.At != 0 {
		if p.At < 1 || p.At > 253402300799 || p.Time != "" || p.EveryHours != 0 {
			return nil, errInvalid
		}
	} else {
		if _, err := time.Parse("15:04", p.Time); err != nil || len(p.Time) != 5 || p.EveryHours <= 0 || 24%p.EveryHours != 0 {
			return nil, errInvalid
		}
	}
	loc, err := time.LoadLocation(p.Zone)
	if err != nil {
		return nil, errInvalid
	}
	return loc, nil
}

func sameSchedule(a, b *speedSchedule) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// Expired one-off plans must remain readable after reboot and when editing probes.
func checkSpeedSchedule(previous json.RawMessage, next any) error {
	p := next.(qualityConfig).Schedule
	if p == nil || p.At == 0 || p.At > time.Now().Unix() {
		return nil
	}
	var old qualityConfig
	if json.Unmarshal(previous, &old) != nil || !sameSchedule(old.Schedule, p) {
		return errInvalid
	}
	return nil
}

// Choose local wall-clock slots instead of adding seconds across a DST change.
// Missing local times are skipped. A repeated wall time maps to just one slot.
func (c qualityConfig) nextSpeedRun(after int64) int64 {
	p := c.Schedule
	if p == nil {
		return 0
	}
	if p.At != 0 {
		if p.At > after {
			return p.At
		}
		return 0
	}
	loc := c.scheduleZone
	start, _ := time.Parse("15:04", p.Time)
	y, m, d := time.Unix(after, 0).In(loc).Date()
	for offset := 0; offset < 3; offset++ {
		for h := start.Hour() % p.EveryHours; h < 24; h += p.EveryHours {
			slot := time.Date(y, m, d+offset, h, start.Minute(), 0, 0, loc)
			if slot.Hour() == h && slot.Minute() == start.Minute() && slot.Unix() > after {
				return slot.Unix()
			}
		}
	}
	return 0
}

// Called by the quality ticker even when active probes are disabled. Consume a
// slot before dispatch so a skipped, cancelled or failed job is never retried.
func (q *qualityState) runScheduled(r *Runtime, now int64) {
	due := q.nextRun
	if due == 0 || now < due {
		return
	}
	p := q.cfg.Schedule
	q.nextRun = q.cfg.nextSpeedRun(now)
	q.scheduleError = ""
	if now-due >= 60 {
		q.scheduleError = "已错过计划时间，本次未测速"
	} else {
		a := speedRequest{Accept: p.Accept, WAN: p.WAN, ServerID: p.ServerID}
		// CLI validation can read flash. Let samples and config updates proceed.
		q.Unlock()
		device, err := a.prepare(r, "run", now)
		q.Lock()
		if q.cfg.Schedule != p {
			return
		}
		if err == nil {
			err = q.startSpeed(r, "run", a, device, true)
		}
		if err == nil {
			return
		}
		switch err.Error() {
		case "speed_wan":
			q.scheduleError = "计划 WAN 不可用，本次已跳过，请检查出口"
		case "speed_unavailable":
			q.scheduleError = "官方 CLI 不可用，本次已跳过，请检查安装状态"
		case "speed_cooldown":
			q.scheduleError = "距上次测速不足 5 分钟，本次已跳过"
		default:
			q.scheduleError = "已有任务在运行，本次已跳过"
		}
	}
	r.Emit("speed.skipped", "speed", q.scheduleError, "warning")
}
