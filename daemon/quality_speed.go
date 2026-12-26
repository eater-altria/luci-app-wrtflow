package main

import (
	"context"
	"io"
	"net/http"
	"sync/atomic"
	"time"
)

const qualityLimit = 4 << 20

type qualityUpload struct {
	sent  atomic.Int64
	begin chan struct{}
}

func (u *qualityUpload) Read(b []byte) (int, error) {
	n := min(len(b), qualityLimit-int(u.sent.Load()))
	if n == 0 {
		return 0, io.EOF
	}
	clear(b[:n])
	if u.sent.Add(int64(n)) == int64(n) {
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
	resp, e := qualityClient("").Do(req)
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
	if up {
		req.ContentLength = qualityLimit
		req.Header.Set("Content-Type", "application/octet-stream")
	} else {
		req.Header.Set("Range", "bytes=0-4194303")
	}
	loaded := make(chan *float64, 1)
	go func() {
		select {
		case <-ctx.Done():
			loaded <- nil
		case <-u.begin:
			loaded <- qualityHead(ctx, c.Speed.Download.URL)
		}
	}()
	start := time.Now()
	resp, e := qualityClient("").Do(req)
	if e == nil {
		defer resp.Body.Close()
		if !up {
			close(u.begin)
			s.DownBytes, e = io.Copy(io.Discard, io.LimitReader(resp.Body, qualityLimit))
		}
	}
	elapsed := time.Since(start).Seconds()
	cancel()
	if v := <-loaded; v != nil && (s.Loaded == nil || *v > *s.Loaded) {
		s.Loaded = v
	}
	if up {
		s.UpBytes = u.sent.Load()
	}
	if e != nil || resp.StatusCode/100 != 2 || elapsed <= 0 {
		return
	}
	if up && s.UpBytes == qualityLimit {
		s.Up = qualityFloat(float64(s.UpBytes) * 8 / elapsed / 1e6)
	}
	if !up && s.DownBytes > 0 {
		s.Down = qualityFloat(float64(s.DownBytes) * 8 / elapsed / 1e6)
	}
}
func (q *qualityState) startSpeed(parent context.Context, r *Runtime, now int64) bool {
	if parent == nil || parent.Err() != nil || q.running || now-q.lastSpeed < 300 {
		return false
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	q.running = true
	q.lastSpeed = now
	q.stopSpeed = cancel
	c := q.cfg
	go func() {
		defer cancel()
		s := qualitySpeed{At: now, Idle: qualityHead(ctx, c.Speed.Download.URL)}
		qualityTransfer(ctx, c, &s, false)
		qualityTransfer(ctx, c, &s, true)
		s.OK = s.Up != nil && s.Down != nil
		q.Lock()
		defer q.Unlock()
		q.running = false
		q.Speeds = qualityTail(q.Speeds, s, 64)
		if s.OK {
			r.Emit("speed.complete", "speed", "complete", "info")
		} else {
			r.Emit("speed.complete", "speed", "incomplete", "warning")
		}
	}()
	return true
}
