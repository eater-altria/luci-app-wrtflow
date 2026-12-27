package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"
)

type speedStatus struct {
	NextRun       int64           `json:"nextRun"`
	Scheduled     bool            `json:"scheduled"`
	ScheduleError string          `json:"scheduleError"`
	State         string          `json:"state"`
	Arch          string          `json:"arch"`
	WANs          []string        `json:"wans"`
	ID            uint64          `json:"id"`
	Job           string          `json:"job"`
	Error         string          `json:"error"`
	WAN           string          `json:"wan"`
	ServerID      int             `json:"serverId"`
	Servers       []ooklaServer   `json:"servers"`
	ServersWAN    string          `json:"serversWan"`
	Samples       []ooklaProgress `json:"samples"`
	Result        *qualitySpeed   `json:"result"`
	Cooldown      int64           `json:"cooldown"`
}

// Preserve historical measurements without applying their payload limits to CLI results.
func (s *qualitySpeed) normalize() bool {
	if s.At <= 0 || s.At > 253402300799 || s.DownBytes < 0 || s.UpBytes < 0 {
		return false
	}
	for _, v := range []*float64{s.Down, s.Up, s.Idle, s.Loaded, s.DownLoaded, s.UpLoaded, s.Jitter, s.Loss} {
		if v != nil && *v < 0 {
			return false
		}
	}
	switch s.Source {
	case "", "legacy":
		if s.Scheduled {
			return false
		}
		s.Source = "legacy"
		if s.DownBytes > 4<<20 || s.UpBytes > 4<<20 {
			return false
		}
		if s.DownBytes < 64<<10 || s.Down != nil && *s.Down == 0 {
			s.Down = nil
		}
		if s.UpBytes != 4<<20 || s.Up != nil && *s.Up == 0 {
			s.Up = nil
		}
	case "ookla":
		if s.WAN != "" && !validNetwork.MatchString(s.WAN) || len(s.Server) > 512 || s.ServerID < 0 || s.ServerID > 2147483647 || s.Loss != nil && *s.Loss > 100 {
			return false
		}
	default:
		return false
	}
	s.OK = s.OK && s.Down != nil && s.Up != nil
	return true
}

func (q *qualityState) cooldown(now int64) int64 {
	if q.lastSpeed == 0 {
		return 0
	}
	return max(0, 300-max(0, now-q.lastSpeed))
}

// Device names are resolved only from the sampler's netifd observations.
func speedInterfaces(r *Runtime, now int64) ([]string, map[string]string) {
	names := []string{}
	devices := make(map[string]string)
	s := r.Latest()
	if s.Valid && now >= s.End && now-s.End <= 300 {
		for _, w := range s.Telemetry.WANs {
			if w.Known && w.Up && validNetwork.MatchString(w.Name) && validInterface.MatchString(w.Device) && w.Device != "lo" {
				names = append(names, w.Name)
				devices[w.Name] = w.Device
			}
		}
	}
	return names, devices
}

func (q *qualityState) speedSnapshot(r *Runtime, now int64) speedStatus {
	s := q.speed
	s.NextRun, s.ScheduleError = q.nextRun, q.scheduleError
	s.WANs, _ = speedInterfaces(r, now)
	s.Cooldown = q.cooldown(now)
	s.Samples = append([]ooklaProgress{}, s.Samples...)
	if s.Servers == nil {
		s.Servers = []ooklaServer{}
	}
	return s
}

type speedRequest struct {
	Accept   bool   `json:"accept"`
	WAN      string `json:"wan"`
	ServerID int    `json:"serverId"`
}

func (q *qualityState) write(ctx context.Context, r *Runtime, op string, raw json.RawMessage) (any, error) {
	var a speedRequest
	var job string
	switch op {
	case "speedCancel":
		var cancel struct {
			ID uint64 `json:"id"`
		}
		if decodeArgs(raw, &cancel) != nil || cancel.ID == 0 {
			return nil, errInvalid
		}
		q.Lock()
		defer q.Unlock()
		if q.stopSpeed == nil || q.speed.ID != cancel.ID {
			return nil, errors.New("speed_busy")
		}
		q.stopSpeed()
		return cancel, nil
	case "speedRun":
		job = "run"
	case "speedServers":
		job = "servers"
	case "speedInstall":
		job = "install"
	default:
		return nil, errMethod
	}
	if decodeArgs(raw, &a) != nil || a.ServerID < 0 || a.ServerID > 2147483647 || job != "run" && a.ServerID != 0 || job == "install" && a.WAN != "" {
		return nil, errInvalid
	}
	if !a.Accept {
		return nil, errors.New("speed_consent")
	}
	device, err := a.prepare(r, job, r.now().Unix())
	if err != nil {
		return nil, err
	}
	if err := queryLock(ctx, q); err != nil {
		return nil, err
	}
	defer q.Unlock()
	if err := q.startSpeed(r, job, a, device, false); err != nil {
		return nil, err
	}
	return map[string]uint64{"id": q.speed.ID}, nil
}

func (a speedRequest) prepare(r *Runtime, job string, now int64) (string, error) {
	_, devices := speedInterfaces(r, now)
	device := devices[a.WAN]
	if a.WAN != "" && device == "" {
		return "", errors.New("speed_wan")
	}
	state, _ := ooklaStatus()
	if job == "install" && state != "missing" && state != "invalid" || job != "install" && state != "ready" {
		return "", errors.New("speed_unavailable")
	}
	return device, nil
}

// Called under the quality lock for both interactive and scheduled jobs.
func (q *qualityState) startSpeed(r *Runtime, job string, a speedRequest, device string, scheduled bool) error {
	if q.lifecycle == nil || q.lifecycle.Err() != nil || q.speed.Job != "" {
		return errors.New("speed_busy")
	}
	now := r.now()
	var timeout time.Duration
	switch job {
	case "run":
		timeout = 120 * time.Second
		if q.cooldown(now.Unix()) > 0 {
			return errors.New("speed_cooldown")
		}
		q.lastSpeed = now.Unix()
	case "servers":
		timeout = 30 * time.Second
		if now.Sub(q.lastServers) < 10*time.Second {
			return errors.New("speed_busy")
		}
		q.lastServers = now
	case "install":
		timeout = 90 * time.Second
		if now.Sub(q.lastInstall) < 10*time.Second {
			return errors.New("speed_busy")
		}
		q.lastInstall = now
	}
	task, cancel := context.WithTimeout(q.lifecycle, timeout)
	q.stopSpeed = cancel
	q.speed = speedStatus{ID: q.speed.ID + 1, Job: job, WAN: a.WAN, ServerID: a.ServerID, Scheduled: scheduled, Servers: q.speed.Servers, ServersWAN: q.speed.ServersWAN}
	q.speedWorkers.Add(1)
	go func() {
		defer q.speedWorkers.Done()
		defer cancel()
		var servers []ooklaServer
		var result qualitySpeed
		var err error
		switch job {
		case "install":
			err = ooklaInstall(task)
		case "servers":
			servers, err = ooklaServers(task, device)
		case "run":
			result, err = ooklaRun(task, device, a.ServerID, q.recordProgress)
		}
		q.finishSpeed(task, r, servers, result, err)
	}()
	return nil
}

func (q *qualityState) recordProgress(p ooklaProgress) {
	q.Lock()
	defer q.Unlock()
	q.speed.Samples = qualityTail(q.speed.Samples, p, 240)
}

func (q *qualityState) finishSpeed(ctx context.Context, r *Runtime, servers []ooklaServer, result qualitySpeed, err error) {
	q.Lock()
	job := q.speed.Job
	q.stopSpeed = nil
	q.speed.Job = ""
	if ctx.Err() == context.Canceled {
		q.Unlock()
		return
	}
	if ctx.Err() == context.DeadlineExceeded {
		err = errors.New("操作超时，请检查出口连接、DNS 和防火墙后重试")
	}
	if err != nil {
		q.speed.Error = err.Error()
	}
	if job == "servers" && err == nil {
		q.speed.Servers = slices.Clone(servers)
		q.speed.ServersWAN = q.speed.WAN
	}
	if job != "run" {
		q.Unlock()
		return
	}
	result.At, result.Source, result.WAN = q.lastSpeed, "ookla", q.speed.WAN
	if result.ServerID == 0 {
		result.ServerID = q.speed.ServerID
	}
	result.OK = err == nil
	if !result.normalize() || !result.OK {
		if err == nil {
			q.speed.Error = "CLI 返回的测量数据不完整，请切换节点后重试"
		}
		result = qualitySpeed{At: q.lastSpeed, Source: "ookla", WAN: q.speed.WAN, ServerID: q.speed.ServerID}
	}
	result.Scheduled = q.speed.Scheduled
	q.Speeds = qualityTail(q.Speeds, result, 64)
	q.speed.Result = &result
	q.Unlock()
	r.emit(result.completion())
	if r.Checkpoint("quality") != nil {
		r.Emit("system.storage", "quality", "测速记录暂未写入，请检查存储空间", "warning")
	}
}

// Attach the measurements to this event, never to a later lookup of the
// latest result. Keep CLI text, server metadata and addresses out of alerts.
func (s qualitySpeed) completion() Event {
	trigger := "手动测速"
	if s.Scheduled {
		trigger = "定时测速"
	}
	e := Event{Kind: "speed.complete", Key: "speed", Level: "warning", Message: "incomplete", evidence: trigger + "未完成，请查看网络质量"}
	if !s.OK {
		return e
	}
	e.Level, e.Message, e.evidence = "info", "complete", trigger
	add := func(label string, value *float64, unit string) {
		if value != nil {
			e.evidence += " " + label + " " + strconv.FormatFloat(*value, 'g', 5, 64) + unit
		}
	}
	add("下载", s.Down, " Mbps")
	add("上传", s.Up, " Mbps")
	add("空载延迟", s.Idle, " ms")
	add("抖动", s.Jitter, " ms")
	add("丢包", s.Loss, "%")
	return e
}
