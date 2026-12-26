package main

import (
	"fmt"
	"os"
	"testing"
)

func TestShardSyncAtEveryBoundary(t *testing.T) {
	for fail := 1; fail <= 3; fail++ {
		for _, known := range []bool{false, true} {
			t.Run(fmt.Sprintf("piece%d/known%t", fail, known), func(t *testing.T) {
				h, s := newHistory(90), tmpStore(t)
				checkedF01(t, s.check())
				raw03(h, t0, 10)
				checkedF01(t, s.saveShards(h, t0, h.last()))
				if !known {
					h.shardEnd.Store(0)
				} // simulate first conversion of an already coarse frame
				h.setBudget(1, 1)
				var want uint64 = 10
				for i := int64(5); i < 845; i += 5 {
					v := uint64(i%17 + 1)
					raw03(h, t0+i, v)
					want += v
				}
				syncs := 0
				s.syncDir = func(string) error {
					syncs++
					if syncs == fail {
						raw03(h, t0+845, 77)
						return os.ErrInvalid
					}
					return nil
				}
				if err := s.save(h.checkpoint(), h.last(), false); err == nil || s.retry == nil {
					t.Fatal("failure not injected", err)
				}
				raw03(h, t0+850, 1001)
				s.syncDir = nil
				checkedF01(t, s.save(h.checkpoint(), h.last(), false))
				loaded := coldF(t, s, h.last())
				r := mustQuery(t, loaded, Query{t0, t0 + 855, "wan"}, h.last())
				if r.Total != (Bytes{want + 1078, 171}) || r.Covered != 855 || s.replay != nil || h.replayEnd.Load() != 0 {
					t.Fatal(r.Total, r.Covered, want+1078)
				}
			})
		}
	}
}

func TestDailySyncProtectsShards(t *testing.T) {
	for _, age := range []int64{3, 91, 366} {
		h, s := newHistory(3000), tmpStore(t)
		checkedF01(t, s.check())
		raw03(h, t0, 10)
		raw03(h, t0+shardWidth, 40)
		checkedF01(t, s.saveShards(h, t0, h.last()))
		s.syncDir = func(string) error { return os.ErrInvalid }
		for attempt := 0; attempt < 2; attempt++ {
			if err := s.maintain(h.checkpoint(), t0+age*day); err == nil {
				t.Fatalf("age %d attempt %d succeeded", age, attempt)
			}
			files, err := s.files()
			checkedF01(t, err)
			if len(files) != 3 {
				t.Fatal(files)
			}
		}
		s.syncDir = nil
		checkedF01(t, s.maintain(h.checkpoint(), t0+age*day))
		files, err := s.files()
		checkedF01(t, err)
		if len(files) != 1 || files[0].width != day {
			t.Fatal(files)
		}
		b := coldF(t, s, t0+age*day)
		if r := mustQuery(t, b, Query{t0, t0 + hour, "wan"}, t0+age*day); r.Total.Down != 50 || r.Covered != 10 {
			t.Fatal(r)
		}
	}
}

func TestRewindBetweenPrefixFrames(t *testing.T) {
	s, h := tmpStore(t), newHistory(90)
	raw03(h, t0+605, 30)
	raw03(h, t0+625, 35)
	checkedF01(t, s.save(h, h.last(), false))
	raw03(h, t0+910, 80)
	checkedF01(t, s.saveShards(h, t0, h.last()))
	s = &Store{dir: s.dir, limit: s.limit}
	b := newHistory(90)
	checkedF01(t, s.load(b, t0+10))
	raw03(b, t0+15, 10)
	raw03(b, t0+615, 20)
	checkedF01(t, s.save(b.checkpoint(), b.last(), false))
	check := func(now int64) {
		loaded := coldF(t, s, now)
		r := mustQuery(t, loaded, Query{t0, t0 + hour, "wan"}, now)
		if r.Total.Down != 175 || r.Covered != 25 || loaded.first() != t0+15 || loaded.last() != t0+915 {
			t.Fatal(r.Total, r.Covered, loaded.first(), loaded.last())
		}
	}
	check(t0 + hour)
	raw03(b, t0+624, 500)
	if err := s.save(b.checkpoint(), b.last(), false); err == nil || s.saved != t0+620 {
		t.Fatal("conflict", err, s.saved)
	}
	check(t0 + hour)
	restored := newHistory(90)
	checkedF01(t, s.load(restored, t0+hour))
	checkedF01(t, s.maintain(restored.checkpoint(), t0+3*day))
	check(t0 + 3*day)
}
