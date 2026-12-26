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
