package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestF09Expiry(t *testing.T) {
	for _, mode := range []string{"maintenance", "routine", "quota", "quotaAfterExpiry", "append"} {
		t.Run(mode, func(t *testing.T) {
			_, c := isolatedService(t)
			c.days = 3
			f08Rows(t, c.history, day, 1, [3]int64{295, 305, 30})
			f08Rows(t, c.history, shardWidth, 2, [3]int64{295, 300, 10})
			f08Rows(t, c.history, shardWidth, 2, [3]int64{300, 305, 20})
			a := r4boot(t, c)
			if !a.disk.loaded {
				t.Fatal(a.disk.info())
			}
			s := a.disk.store
			h := a.r.History()
			now := t0 + 3*day + 300
			if mode == "quota" || mode == "quotaAfterExpiry" {
				s.limit = 8192
			}
			if mode == "quota" {
				now -= 300
			}
			if mode == "append" {
				raw03(h, now-5, 7)
			}
			err := s.save(h.checkpoint(), now, mode == "maintenance")
			if err != nil {
				t.Error(err)
			}
			fs, e := s.files()
			checkedF01(t, e)
			if e = validateSources(fs, nil); e != nil {
				t.Error(e)
			}
			if s.usage > s.limit {
				t.Error(s.usage, s.limit)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			b, e := newService(ctx, c, func() time.Time { return time.Unix(now, 0) })
			checkedF01(t, e)
			b.startHistory()
			if !b.disk.loaded {
				t.Fatal(b.disk.prepare())
			}
			q := mustQuery(t, b.r.History(), Query{t0, t0 + 600, "wan"}, now)
			if mode == "quota" {
				if q.Total.Down != 30 || q.Covered != 10 {
					t.Fatal(q.Total, q.Covered)
				}
			} else if mode == "quotaAfterExpiry" {
				if q.Total.Down != 20 || q.Covered != 5 {
					t.Fatal(q.Total, q.Covered)
				}
			} else if q.Covered != 5 || q.Total.Down != 15 {
				t.Fatal(q.Total, q.Covered)
			}
			if mode == "append" && b.r.History().last() != now {
				t.Fatal("missing new data")
			}
			checkedF01(t, b.disk.store.prune(b.r.History(), now+5*day, false))
			if b.disk.store.usage != 0 {
				t.Fatal("expired files retained")
			}
		})
	}
}

func TestF09ColdDamage(t *testing.T) {
	for _, mode := range []string{"v2", "committed", "initial", "emptyFile"} {
		t.Run(mode, func(t *testing.T) {
			_, c := isolatedService(t)
			ver := 1
			if mode == "v2" {
				ver = 2
			}
			healthy := f08Rows(t, c.history, hour, ver, [3]int64{3600, 3605, 20})
			bad := f08Rows(t, c.history, hour, 2, [3]int64{0, 5, 10})
			original, e := os.ReadFile(healthy)
			checkedF01(t, e)
			if mode == "committed" || mode == "v2" {
				a := r4boot(t, c)
				if !a.disk.loaded {
					t.Fatal(a.disk.info())
				}
				bad = filepath.Join(a.disk.store.dir, filepath.Base(bad))
			}
			payload := []byte("bad")
			if mode == "emptyFile" {
				payload = nil
			}
			checkedF01(t, os.WriteFile(bad, payload, 0600))
			b := r4boot(t, c)
			d := b.disk
			if !d.loaded {
				t.Fatal(d.prepare())
			}
			if !d.store.damaged {
				t.Fatal("missing damage indicator")
			}
			if (mode == "v2") != (d.store.dir == c.history) {
				t.Fatal(d.store.dir)
			}
			files, e := filepath.Glob(filepath.Join(d.store.dir, ".damaged-*", filepath.Base(bad)))
			checkedF01(t, e)
			if len(files) != 1 {
				t.Fatal(files)
			}
			got, e := os.ReadFile(files[0])
			if e != nil || !bytes.Equal(got, payload) {
				t.Fatal(e, got)
			}
			if mode == "initial" || mode == "emptyFile" {
				got, e = os.ReadFile(bad)
				if e != nil || !bytes.Equal(got, payload) {
					t.Fatal("rollback source changed", e)
				}
			}
			got, e = os.ReadFile(healthy)
			if e != nil || !bytes.Equal(got, original) {
				t.Fatal("startup changed healthy file", e)
			}
			b.server.publish(b.r, serviceFrame(t0+3*day-5), 5, true)
			d.perform(diskJob{op: "save", config: d.options.Load()})
			if d.info().LastResult != "ok" {
				t.Fatal(d.info())
			}
			for _, app := range []*service{b, r4boot(t, c)} {
				q := mustQuery(t, app.r.History(), Query{t0 + hour, t0 + hour + 5, "wan"}, t0+3*day)
				if !app.disk.loaded || q.Total.Down != 20 || q.Covered != 5 || app.r.History().last() != t0+3*day {
					t.Fatal(app.disk.info(), q.Total, q.Covered)
				}
			}
			// Routine v2 maintenance may roll the healthy hour into a day.
			if mode != "v2" {
				got, e = os.ReadFile(healthy)
				if e != nil || !bytes.Equal(got, original) {
					t.Fatal("healthy rollback file changed", e)
				}
			}
		})
	}
}

func TestF09RejectUnknown(t *testing.T) {
	_, c := isolatedService(t)
	r4file(t, c.history, t0, 1, 10)
	p := r4file(t, c.history, t0+hour, 3, 20)
	a := r4boot(t, c)
	if a.disk.loaded || !errors.Is(a.disk.prepare(), errUnknownVersion) {
		t.Fatal(a.disk.info())
	}
	if _, e := os.Stat(p); e != nil {
		t.Fatal(e)
	}
}

func TestF09QuotaSyncFailure(t *testing.T) {
	s := tmpStore(t)
	f08Rows(t, s.dir, day, 1, [3]int64{295, 305, 30})
	f08Rows(t, s.dir, shardWidth, 2, [3]int64{295, 300, 10})
	f08Rows(t, s.dir, shardWidth, 2, [3]int64{300, 305, 20})
	h := newHistory(3)
	now := t0 + 3*day + 300
	checkedF01(t, s.load(h, now))
	s.limit = 4096
	s.syncDir = func(string) error { return os.ErrInvalid }
	if err := s.save(h, now, false); !errors.Is(err, os.ErrInvalid) {
		t.Fatal(err)
	}
	fs, err := s.files()
	checkedF01(t, err)
	if len(fs) != 2 || fs[0].width != shardWidth {
		t.Fatal(fs)
	}
	checkedF01(t, validateSources(fs, nil))
	if err := s.save(h, now, false); !errors.Is(err, os.ErrInvalid) {
		t.Fatal("retry removed inputs before sync", err)
	}
	fs, err = s.files()
	checkedF01(t, err)
	if len(fs) != 2 {
		t.Fatal(fs)
	}
	s.syncDir = nil
	checkedF01(t, s.save(h, now, false))
	if s.usage != 4096 {
		t.Fatal(s.usage)
	}
	b := newHistory(3)
	checkedF01(t, s.load(b, now))
	q := mustQuery(t, b, Query{t0, t0 + 600, "wan"}, now)
	if q.Total.Down != 20 || q.Covered != 5 {
		t.Fatal(q.Total, q.Covered)
	}
}

func TestF09ActiveConflict(t *testing.T) {
	_, c := isolatedService(t)
	f08Rows(t, c.history, hour, 1, [3]int64{0, 5, 10})
	a := r4boot(t, c)
	dir := a.disk.store.dir
	f08Rows(t, dir, shardWidth, 2, [3]int64{0, 5, 11})
	b := r4boot(t, c)
	if b.disk.loaded || !errors.Is(b.disk.prepare(), errDailyConflict) {
		t.Fatal(b.disk.info())
	}
}

func TestF09LegacyHeaderDamage(t *testing.T) {
	_, c := isolatedService(t)
	p := f08Rows(t, c.history, hour, 1, [3]int64{0, 5, 10})
	f08Rows(t, c.history, hour, 2, [3]int64{3600, 3605, 20})
	data, err := os.ReadFile(p)
	checkedF01(t, err)
	data[len(data)-8] ^= 1
	checkedF01(t, os.WriteFile(p, data, 0600))
	a := r4boot(t, c)
	if !a.disk.loaded || a.disk.store.dir == c.history || !a.disk.store.damaged {
		t.Fatal(a.disk.info())
	}
	raw, err := os.ReadFile(p)
	if err != nil || !bytes.Equal(data, raw) {
		t.Fatal("lost v1 rollback source", err)
	}
}
