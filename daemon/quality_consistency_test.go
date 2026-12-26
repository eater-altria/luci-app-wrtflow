package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestQualityJitterBucketBoundary(t *testing.T) {
	k := qualitySeries{"test", "http", "direct", 0}
	points := []qualityPoint{
		{qualitySeries: k, At: 1009, Micros: 1000, State: "down", Evidence: 2},
		{qualitySeries: k, At: 1010, Micros: 101000, State: "down", Prior: "down", Evidence: 2},
		{qualitySeries: k, At: 1020, Micros: 30000, State: "up", Prior: "down"},
		{qualitySeries: k, At: 1025, Micros: 50000, State: "up", Prior: "up"},
	}
	for _, from := range []int64{1000, 1010} {
		bins, events, _ := qualityArchive(points, from, from+960)
		single, pair := bins[len(bins)-2], bins[len(bins)-1]
		if single.From != 1010 || single.To != 1020 || single.Samples != 1 || single.Jitter != nil {
			t.Errorf("from=%d single=%+v", from, single)
		}
		if pair.Jitter == nil || *pair.Jitter != 20 {
			t.Errorf("from=%d jitter should use only 30 and 50 ms", from)
		}
		if len(events) != 2 || events[1].Event != "recovered" {
			t.Errorf("bucket split changed evidence: %+v", events)
		}
	}
}

func TestQualitySummaryCancelWhileLocked(t *testing.T) {
	r := newRuntime(nil, nil)
	q := new(qualityState)
	q.Lock()
	defer q.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := q.read(ctx, r, "summary", []byte("{}")); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(250 * time.Millisecond):
		t.Fatal("summary still waiting for state lock after deadline")
	}
}

func TestQualitySpeedRestoreConsistency(t *testing.T) {
	good := qualitySpeed{At: 1234, DownBytes: qualityMinDownload, UpBytes: qualityLimit, Down: qualityFloat(5), Up: qualityFloat(4), OK: true}
	for _, tc := range []struct {
		name         string
		change       func(*qualitySpeed)
		ok, up, down bool
	}{
		{"complete", func(*qualitySpeed) {}, true, true, true},
		{"short upload", func(s *qualitySpeed) { s.UpBytes = 1 }, false, false, true},
		{"short download", func(s *qualitySpeed) { s.DownBytes-- }, false, true, false},
		{"no upload rate", func(s *qualitySpeed) { s.Up = nil }, false, false, true},
		{"no download rate", func(s *qualitySpeed) { s.Down = nil }, false, true, false},
		{"not completed", func(s *qualitySpeed) { s.OK = false }, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := good
			tc.change(&s)
			raw, err := json.Marshal(qualityHistory{Speeds: []qualitySpeed{s}})
			if err != nil {
				t.Fatal(err)
			}
			m := newQuality()
			if err = m.Restore(raw); err != nil {
				t.Fatal(err)
			}
			got := m.Snapshot().(qualityHistory).Speeds[0]
			if got.OK != tc.ok || (got.Up != nil) != tc.up || (got.Down != nil) != tc.down || got.UpBytes != s.UpBytes || got.DownBytes != s.DownBytes {
				t.Fatal(got)
			}
		})
	}
}
