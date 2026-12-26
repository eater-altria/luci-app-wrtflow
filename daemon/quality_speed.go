package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptrace"
	"sync/atomic"
	"time"
)

const qualityMinDownload = 64 << 10
const qualityLimit = 4 << 20

type qualityUpload struct {
	sent  atomic.Int64
	begin chan struct{}
	start time.Time
}

func (u *qualityUpload) Read(b []byte) (int, error) {
	n := min(len(b), qualityLimit-int(u.sent.Load()))
	if n == 0 {
		return 0, io.EOF
	}
	clear(b[:n])
	if u.sent.Add(int64(n)) == int64(n) {
		u.start = time.Now()
		close(u.begin)
	}
	return n, nil
}
func qualityHead(ctx context.Context, url string) *float64 {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	start := time.Now()
	req, e := http.NewRequestWithContext(ctx, "HEAD", url, nil)
	if e != nil {
		return nil
	}
	resp, e := qualityClient(ctx, "").Do(req)
	if e != nil {
		return nil
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil
	}
	return qualityFloat(qualityMS(start))
}
func qualityTransfer(ctx context.Context, c qualityConfig, s *qualitySpeed, up bool) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	method, url := "GET", c.Speed.Download.URL
	u := &qualityUpload{begin: make(chan struct{})}
	var body io.Reader
	if up {
		method, url, body = "POST", c.Speed.Upload.URL, u
	}
	req, e := http.NewRequestWithContext(ctx, method, url, body)
	if e != nil {
		return
	}
	loadCtx, stopLoad := context.WithCancel(ctx)
	defer stopLoad()
	written := make(chan time.Time, 1)
	if up {
		req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				written <- time.Now()
				stopLoad()
			}
		}}))
		req.ContentLength = qualityLimit
		req.Header.Set("Content-Type", "application/octet-stream")
	} else {
		req.Header.Set("Range", "bytes=0-4194303")
	}
	type measurement struct {
		value *float64
		end   time.Time
	}
	loaded := make(chan measurement, 1)
	go func() {
		select {
		case <-loadCtx.Done():
			loaded <- measurement{}
		case <-u.begin:
			v := qualityHead(loadCtx, c.Speed.Download.URL)
			loaded <- measurement{v, time.Now()}
		}
	}()
	var start time.Time
	resp, e := qualityClient(req.Context(), "").Do(req)
	if e == nil {
		defer resp.Body.Close()
		if !up {
			start = time.Now()
			close(u.begin)
			s.DownBytes, e = io.Copy(io.Discard, io.LimitReader(resp.Body, qualityLimit))
		}
	}
	end := time.Now()
	cancel()
	result := <-loaded
	if up {
		s.UpBytes = u.sent.Load()
		select {
		case end = <-written:
			start = u.start
		default:
			return // Early response or aborted body.
		}
	}
	elapsed := end.Sub(start).Seconds()
	if e != nil || resp.StatusCode/100 != 2 || elapsed <= 0 {
		return
	}
	if !up && s.DownBytes < qualityMinDownload {
		return
	}
	if v := result.value; v != nil && !result.end.After(end) && (s.Loaded == nil || *v > *s.Loaded) {
		s.Loaded = v
	}
	if up && s.UpBytes == qualityLimit {
		s.Up = qualityFloat(float64(s.UpBytes) * 8 / elapsed / 1e6)
	}
	if !up && s.DownBytes > 0 {
		s.Down = qualityFloat(float64(s.DownBytes) * 8 / elapsed / 1e6)
	}
}
func (q *qualityState) startSpeed(parent context.Context, r *Runtime, now int64) bool {
	if now < q.lastSpeed {
		q.lastSpeed = now
	}
	if parent == nil || parent.Err() != nil || q.running || now-q.lastSpeed < 300 {
		return false
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	q.running = true
	q.lastSpeed = now
	q.stopSpeed = cancel
	c := q.cfg
	gen := q.speedGeneration
	go func() {
		defer cancel()
		s := qualitySpeed{At: now, Idle: qualityHead(ctx, c.Speed.Download.URL)}
		qualityTransfer(ctx, c, &s, false)
		qualityTransfer(ctx, c, &s, true)
		s.OK = s.Up != nil && s.Down != nil
		q.Lock()
		defer q.Unlock()
		q.running = false
		q.stopSpeed = nil
		if gen != q.speedGeneration || parent.Err() != nil {
			return
		}
		q.Speeds = qualityTail(q.Speeds, s, 64)
		if s.OK {
			r.Emit("speed.complete", "speed", "complete", "info")
		} else {
			r.Emit("speed.complete", "speed", "incomplete", "warning")
		}
	}()
	return true
}
