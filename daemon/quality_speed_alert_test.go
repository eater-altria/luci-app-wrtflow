package main

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

func TestSpeedAlertCompletion(t *testing.T) {
	l := newQualityAlertLink(t)
	rule := alertTestRule()
	rule.Name = strings.Repeat("测", 32)
	rule.Conditions[0].Metric = "speed.complete"
	rule.Cooldown = 3600
	channel := alertChannel{Kind: "webhook", Enabled: true, URL: "https://example.invalid"}
	l.apply(t, "alerts", alertConfig{Rules: []alertRule{rule}, Channels: []alertChannel{channel}})
	finish := func(at int64, scheduled bool, err error) {
		l.clock.Store(at)
		l.q.Lock()
		l.q.lastSpeed = at
		l.q.speed = speedStatus{Job: "run", Scheduled: scheduled, WAN: "privatewan"}
		l.q.Unlock()
		result := qualitySpeed{Down: qualityFloat(812.34), Up: qualityFloat(91.23), Idle: qualityFloat(3.5), Loss: qualityFloat(0), Jitter: qualityFloat(1.2), Server: "private server", ServerID: 123}
		l.q.finishSpeed(context.Background(), l.r, nil, result, err)
	}
	finish(linkStart, true, nil)
	finish(linkStart+300, false, errors.New("private error"))
	a := l.snapshot(t)
	if len(a.Alerts) != 2 || a.Active != 0 || a.Alerts[0].Suppressed || !a.Alerts[1].Suppressed {
		t.Fatal(a.Alerts)
	}
	for _, want := range []string{"定时测速", "下载 812.34 Mbps", "上传 91.23 Mbps", "空载延迟 3.5 ms", "抖动 1.2 ms", "丢包 0%"} {
		if !strings.Contains(a.Alerts[0].Message, want) {
			t.Fatal(a.Alerts[0])
		}
	}
	if !strings.Contains(a.Alerts[1].Message, "手动测速未完成") {
		t.Fatal(a.Alerts[1])
	}
	b, _ := json.Marshal(a.Alerts)
	if strings.Contains(string(b), "private") {
		t.Fatal("sensitive result in notification")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	l.q.speed.Job = "run"
	l.q.finishSpeed(ctx, l.r, nil, qualitySpeed{}, ctx.Err())
	l.r.Emit("speed.skipped", "speed", "skipped", "warning")
	if len(l.snapshot(t).Alerts) != 2 {
		t.Fatal("cancel or skip generated a speed report")
	}
}

func TestSpeedReportDispatch(t *testing.T) {
	r := newRuntime(nil, nil)
	rule := alertTestRule()
	rule.Name = strings.Repeat("n", 96)
	rule.Conditions[0].Metric = "speed.complete"
	channel := alertChannel{Kind: "webhook", Enabled: true, URL: "https://example.invalid"}
	a := &alertEngine{queue: make(chan alertJob, 3)}
	a.apply(r, alertRoundConfig(t, []alertRule{rule}, channel))
	v := qualityFloat(math.MaxFloat64)
	s := qualitySpeed{OK: true, Down: v, Up: v, Idle: v, Jitter: v, Loss: qualityFloat(100)}
	r.emit(s.completion())
	e := <-r.notices
	if r.Events()[0].Message != "complete" || r.Events()[0].evidence != "" {
		t.Fatal("public event contract")
	}
	a.event(r, e)
	a.event(r, e)
	if len(a.queue) != 1 || len(a.Alerts) != 1 || !alertText(a.Alerts[0].Message, 256) {
		t.Fatal(a.Alerts)
	}
	job := <-a.queue
	if !strings.Contains(job.msg, "手动测速") || !strings.Contains(job.msg, "丢包 100%") {
		t.Fatal(job.msg)
	}
	a.cfg.Quiet = "00:00-23:59"
	e.ID++
	e.At = 12 * 3600
	a.event(r, e)
	if len(a.queue) != 0 || !a.Alerts[1].Suppressed {
		t.Fatal("quiet hours ignored")
	}
	rule.Count = 2
	b, _ := json.Marshal(alertConfig{Rules: []alertRule{rule}})
	if _, err := validateAlerts(b); err == nil {
		t.Fatal("accepted multi-sample pulse")
	}
}
