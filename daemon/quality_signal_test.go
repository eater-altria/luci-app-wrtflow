package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestQualityLateSample(t *testing.T) {
	r := newRuntime(nil, nil)
	now := int64(10000)
	r.now = func() time.Time { return time.Unix(now, 0) }
	q := qualityState{cfg: qualityConfig{Interval: 10}, lastProbe: now, probes: []qualityProbe{{ID: "a", At: now, LossPct: 100}}}
	s := Sample{Valid: true, Telemetry: Telemetry{WANs: []WANState{{Known: true, Up: true, Name: "wan"}}}}
	s.End = now - 1
	q.sample(r, s)
	if r.Signals()["quality.lossPct"] != 100 || q.at != 9999 {
		t.Fatal(r.Signals(), q.at)
	}
	now += 21
	s.End += 10
	q.sample(r, s)
	if _, ok := r.Signals()["quality.lossPct"]; ok {
		t.Fatal("expired probe")
	}
}
func TestQualityRedialRetention(t *testing.T) {
	r := newRuntime(nil, nil)
	m := newQuality()
	now := int64(10000)
	r.now = func() time.Time { return time.Unix(now, 0) }
	s := Sample{Valid: true, Telemetry: Telemetry{WANs: []WANState{{Name: "a", Known: true}, {Name: "b", Known: true}, {Name: "c", Known: true}, {Name: "d", Known: true}}}}
	for i := 0; i <= 100; i++ {
		now = 10000 + int64(i)*30
		s.End = now
		for j := range s.Telemetry.WANs {
			s.Telemetry.WANs[j].Up = i%2 == 0
		}
		m.Sample(r, s)
	}
	if got := r.Signals()["quality.redials"]; got != 200 {
		t.Errorf("want 200, got %v", got)
	}
	b, e := json.Marshal(m.Snapshot())
	if e != nil || len(b) > 1<<20 {
		t.Fatal(len(b), e)
	}
	m = newQuality()
	if m.Restore(b) != nil {
		t.Fatal("restore")
	}
	for _, tc := range []struct {
		now  int64
		want float64
	}{{13659, 200}, {13660, 196}, {16600, 0}} {
		now = tc.now
		s.End = now
		m.Sample(r, s)
		if got := r.Signals()["quality.redials"]; got != tc.want {
			t.Errorf("at %d want %v got %v", now, tc.want, got)
		}
	}
}

func TestQualityRedialSnapshot(t *testing.T) {
	q := new(qualityState)
	legacy := []byte(`{"changes":[{"at":123,"kind":"wan.redial","name":"wan"},{"at":123,"kind":"wan.redial","name":"wan2"}]}`)
	if q.restore(legacy) != nil || len(q.Redials) != 1 || q.Redials[0].Count != 2 {
		t.Fatal("legacy migration", q.Redials)
	}
	for _, raw := range []string{`{"redials":[{"at":1,"count":65}]}`, `{"redials":[{"at":123,"count":1},{"at":123,"count":2}]}`} {
		if q.restore([]byte(raw)) == nil || len(q.Redials) != 1 || q.Redials[0].Count != 2 {
			t.Fatal("invalid restore")
		}
	}
	for i := int64(124); i < 5000; i++ {
		q.addRedial(i)
	}
	if len(q.Redials) != 3600 || q.Redials[0].At != 1400 {
		t.Fatal("bound")
	}
}
