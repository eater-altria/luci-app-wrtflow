package main

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestStorageDurablePrefix(t *testing.T) {
	h, s := sampleHistory(), tmpStore(t)
	for i := t0; i < t0+120; i += 5 {
		f := testFrame(i)
		if i == t0+15 {
			f.Values[2].Up = 1000
		}
		h.add(f)
	}
	if err := s.save(h, h.last(), false); err != nil {
		t.Fatal(err)
	}
	h.setBudget(5, 1)
	h.add(testFrame(t0 + 120))
	if err := s.maintain(h, t0+4*day); err != nil {
		t.Fatal(err)
	}
	h = newHistory(90)
	if err := s.load(h, t0+4*day); err != nil {
		t.Fatal(err)
	}
	if _, u, _, a := h.peak(t0, t0+125, "wan"); a != t0+15 || u != 200 {
		t.Fatal(a, u)
	}
	if r := mustQuery(t, h, Query{t0, t0 + 125, "wan"}, t0+4*day); r.Covered != 125 {
		t.Fatal(r)
	}
}
func TestStorageLegacyPeak(t *testing.T) {
	h, s := sampleHistory(), tmpStore(t)
	h.add(testFrame(t0))
	file, err := os.Create(filepath.Join(s.dir, fileName(t0, hour)))
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	if err = json.NewEncoder(gz).Encode(archive{Version: 1, Frames: h.tiers[2], Entities: h.entities}); err != nil {
		t.Fatal(err)
	}
	if gz.Close() != nil || file.Close() != nil {
		t.Fatal("close")
	}
	h = newHistory(3000)
	if err = s.load(h, t0+10); err != nil {
		t.Fatal(err)
	}
	if _, _, a, _ := h.peak(t0, t0+10, "wan"); a != 0 {
		t.Fatal(a)
	}
	h.add(testFrame(t0 + 10))
	if err = s.maintain(h, t0+400*day); err != nil {
		t.Fatal(err)
	}
	h = newHistory(3000)
	if err = s.load(h, t0+400*day); err != nil {
		t.Fatal(err)
	}
	if _, _, a, _ := h.peak(t0, t0+20, "wan"); a != t0+10 {
		t.Fatal(a)
	}
	if r := mustQuery(t, h, Query{t0, t0 + 20, "wan"}, t0+400*day); r.Total.Down != 210 || r.Covered != 10 {
		t.Fatal(r)
	}
}
func TestStorageDirectory(t *testing.T) {
	s := tmpStore(t)
	if err := s.check(); err != nil {
		t.Fatal(err)
	}
	old := s.dir
	s.dir = t.TempDir()
	if s.check() == nil {
		t.Fatal("replaced directory accepted")
	}
	s.dir = filepath.Join(old, "link")
	if err := os.Symlink(t.TempDir(), s.dir); err != nil {
		t.Fatal(err)
	}
	s.identity = nil
	if s.check() == nil {
		t.Fatal("symlink accepted")
	}
}

func TestStorageQuotaRollup(t *testing.T) {
	h, s := sampleHistory(), tmpStore(t)
	s.limit = 4096
	for i := t0; i < t0+hour; i += 5 {
		f := testFrame(i)
		f.Values[2].Down = uint64(i - t0)
		h.add(f)
	}
	if err := s.save(h, h.last(), false); err != nil {
		t.Fatal(err)
	}
	if s.usage != 4096 {
		t.Fatal(s.usage)
	}
	stale := filepath.Join(s.dir, ".pending-123456")
	if err := os.WriteFile(stale, nil, 0600); err != nil {
		t.Fatal(err)
	}
	loaded := newHistory(90)
	if err := s.load(loaded, h.last()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	q := Query{t0, t0 + hour, "wan"}
	a, b := mustQuery(t, h, q, h.last()), mustQuery(t, loaded, q, h.last())
	if a.Total != b.Total || b.Covered != hour || b.Resolution <= 5 {
		t.Fatal(a.Total, b.Total, b.Resolution)
	}
	if d, _, at, _ := loaded.peak(t0, t0+hour, "wan"); d != 719 || at != t0+hour-5 {
		t.Fatal(d, at)
	}
}

func TestStorageConcurrentSnapshot(t *testing.T) {
	h, s := sampleHistory(), tmpStore(t)
	for i := t0; i < t0+hour; i += 5 {
		h.add(testFrame(i))
	}
	frozen := h.snapshot()
	done := make(chan error, 1)
	go func() { done <- s.save(frozen, frozen.last(), false) }()
	for i := t0 + hour; i < t0+2*hour; i += 5 {
		h.add(testFrame(i))
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if s.saved != t0+hour || frozen.first() != t0 {
		t.Fatal(s.saved)
	}
}

func TestCheckpointInFlight(t *testing.T) {
	h, s := sampleHistory(), tmpStore(t)
	h.setBudget(10, 2)
	h.add(testFrame(t0))
	frozen := h.checkpoint()
	f := testFrame(t0 + 5)
	f.Values[2].Down = 1005
	h.add(f)
	h.add(testFrame(t0 + 10))
	checkedF01(t, s.save(frozen, frozen.last(), false))
	checkedF01(t, s.save(h.checkpoint(), h.last(), false))
	loaded := newHistory(90)
	checkedF01(t, s.load(loaded, h.last()))
	r := mustQuery(t, loaded, Query{t0, t0 + 15, "wan"}, h.last())
	if r.Total.Down != 1215 || r.Covered != 15 {
		t.Fatal(r)
	}
}
func TestCheckpointClockOverlap(t *testing.T) {
	h, s := sampleHistory(), tmpStore(t)
	h.add(testFrame(t0 + 600))
	checkedF01(t, s.save(h, h.last(), false))
	b := sampleHistory()
	checkedF01(t, s.load(b, t0+10))
	b.add(testFrame(t0 + 599))
	if err := s.save(b, b.last(), false); err == nil || s.saved != 0 {
		t.Fatal("overlap accepted", err, s.saved)
	}
	c := newHistory(90)
	checkedF01(t, s.load(c, t0+700))
	if c.first() != t0+600 {
		t.Fatal(c.first())
	}
}

func TestDenseDayStillPrunes(t *testing.T) {
	h, s := sampleHistory(), tmpStore(t)
	for i := 0; i < 2; i++ {
		for n := int64(0); n < 3600; n += 2 {
			h.add(Frame{t0 + int64(i)*hour + n, t0 + int64(i)*hour + n + 1, false, []Value{{"wan", Bytes{1, 2}}}})
		}
	}
	// A third hour crosses the temporary frame budget without any mergeable runs.
	for n := int64(0); n < 1200; n += 2 {
		h.add(Frame{t0 + 2*hour + n, t0 + 2*hour + n + 1, false, []Value{{"wan", Bytes{1, 2}}}})
	}
	checkedF01(t, s.save(h, h.last(), false))
	files, err := s.files()
	checkedF01(t, err)
	if len(files) != 3 {
		t.Fatal(files)
	}
	s.limit = files[1].bytes + files[2].bytes
	checkedF01(t, s.maintain(h, t0+3*day))
	files, err = s.files()
	checkedF01(t, err)
	if len(files) != 2 || !s.pruned || files[0].start != t0+hour || s.usage > s.limit {
		t.Fatal(files, s.usage)
	}
}

func BenchmarkStorageQuarterHourCheckpoints(b *testing.B) {
	s := Store{dir: b.TempDir(), limit: 16 * MiB}
	h := sampleHistory()
	for i := 0; i < b.N; i++ {
		start := t0 + int64(i)*hour
		for j := int64(0); j < hour; j += 5 {
			h.add(testFrame(start + j))
			if (j+5)%quarter == 0 {
				if err := s.save(h.checkpoint(), h.last(), false); err != nil {
					b.Fatal(err)
				}
			}
		}
	}
	b.ReportMetric(float64(s.writtenBytes)/float64(b.N), "written-B/hour")
}

func TestRetryAfterDirectorySyncFailure(t *testing.T) {
	for _, replace := range []bool{false, true} {
		h, s := sampleHistory(), tmpStore(t)
		h.add(testFrame(t0))
		s.syncDir = func(string) error { return os.ErrInvalid }
		if err := s.save(h.checkpoint(), h.last(), false); err == nil || s.saved != 0 || h.pending.Load() != 0 {
			t.Fatal(err, s.saved)
		}
		s.syncDir = nil
		h.add(testFrame(t0 + 5))
		if replace {
			checkedF01(t, os.WriteFile(filepath.Join(s.dir, fileName(t0, hour)), []byte("replaced"), 0600))
			if err := s.save(h.checkpoint(), h.last(), false); err == nil || s.saved != 0 {
				t.Fatal(err, s.saved)
			}
			continue
		}
		checkedF01(t, s.save(h.checkpoint(), h.last(), false))
		b := coldF(t, s, h.last())
		r := mustQuery(t, b, Query{t0, t0 + 10, "wan"}, h.last())
		if r.Total.Down != 210 || r.Covered != 10 || h.uncertain.Load() != 0 {
			t.Fatal(r)
		}
	}
}

func TestOversizedHourShards(t *testing.T) {
	h, s := newHistory(90), tmpStore(t)
	var values []Value
	for i := 0; i < 240; i++ {
		key := fmt.Sprintf("d:02:00:00:00:00:%02x", i)
		h.entities[key] = Entity{Key: key}
		values = append(values, Value{key, Bytes{1, 2}})
	}
	for i := int64(0); i < hour; i += 5 {
		h.add(Frame{t0 + i, t0 + i + 5, i%10 == 0, values})
		if i+5 == quarter {
			checkedF01(t, s.save(h.checkpoint(), h.last(), false))
		}
	}
	checkedF01(t, s.save(h.checkpoint(), h.last(), false))
	fs, err := s.files()
	checkedF01(t, err)
	if len(fs) < 2 || fs[0].width != hour || fs[1].width != shardWidth {
		t.Fatal(fs)
	}
	loaded := coldF(t, s, h.last())
	r := mustQuery(t, loaded, Query{t0, t0 + hour, values[0].Key}, h.last())
	if r.Total.Down != 720 || r.Covered != hour {
		t.Fatal(r.Total, r.Covered)
	}
	h.add(Frame{t0 + hour, t0 + hour + 5, true, values})
	checkedF01(t, s.save(h.checkpoint(), h.last(), false))
	if s.saved != t0+hour+5 {
		t.Fatal(s.saved)
	}
	path, err := s.backup("", s.saved)
	checkedF01(t, err)
	after, err := s.restore(path, s.saved)
	checkedF01(t, err)
	r = mustQuery(t, after, Query{t0, t0 + hour + 5, values[0].Key}, s.saved)
	if r.Total.Down != 721 || r.Covered != hour+5 {
		t.Fatal(r.Total, r.Covered)
	}
}

func TestCancelledOrFailedInflight(t *testing.T) {
	for _, cancel := range []bool{true, false} {
		h, s := newHistory(3000), tmpStore(t)
		h.setBudget(1, 1)
		add := func(start int64) { h.add(Frame{start, start + 5, false, []Value{{"wan", Bytes{10, 2}}}}) }
		add(t0)
		frozen := h.checkpoint()
		add(t0 + 5)
		if cancel {
			frozen.cancelCheckpoint()
		} else {
			s.limit = 1
			if err := s.save(frozen, frozen.last(), false); err == nil {
				t.Fatal("save succeeded")
			}
			s.limit = 16 * MiB
		}
		if h.pending.Load() != 0 {
			t.Fatal("stale pending boundary")
		}
		add(t0 + 10)
		checkedF01(t, s.save(h.checkpoint(), h.last(), false))
		loaded := coldF(t, s, h.last())
		r := mustQuery(t, loaded, Query{t0, t0 + 15, "wan"}, h.last())
		if r.Total.Down != 30 || r.Covered != 15 {
			t.Fatal(r.Total, r.Covered)
		}
	}
}
