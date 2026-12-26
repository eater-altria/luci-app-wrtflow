package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestF17Interrupted(t *testing.T) {
	for _, v := range []int{1, 2} {
		for _, stop := range []int{0, 1, 2, 3} {
			t.Run(fmt.Sprint(v, "-", stop), func(t *testing.T) {
				_, c := isolatedService(t)
				f14Sources(t, c.history, v)
				f08Rows(t, c.history, hour, 2, [3]int64{day, day + 5, 99})
				f08Rows(t, c.history, hour, 2, [3]int64{2 * day, 2*day + 5, 101})
				a := r4boot(t, c)
				s := a.disk.store
				if !a.disk.loaded {
					t.Fatal(a.disk.prepare())
				}
				bak, err := s.backup("", t0+3*day)
				checkedF01(t, err)
				info, err := os.Stat(bak)
				checkedF01(t, err)
				for _, n := range []string{fileName(t0, shardWidth), fileName(t0+day, hour)} {
					checkedF01(t, os.WriteFile(filepath.Join(s.dir, n), []byte("bad"), 0600))
				}
				if stop > 0 {
					count := 0
					s.syncDir = func(string) error {
						count++
						if count == stop {
							return os.ErrInvalid
						}
						return nil
					}
					if e := s.maintain(a.r.History().checkpoint(), t0+3*day); !errors.Is(e, os.ErrInvalid) {
						t.Fatal(e)
					}
					_, err := os.Stat(filepath.Join(s.dir, conflictIntent))
					checkedF01(t, err)
				}
				for i := 0; i < 2; i++ {
					b := r4boot(t, c)
					if !b.disk.loaded {
						b.server.publish(b.r, serviceFrame(t0+3*day-5), 5, true)
						job := diskJob{op: "restore", name: "manual/" + filepath.Base(bak), ref: backupRef(s.dir, info), config: b.disk.options.Load()}
						_, err := b.disk.confirm(job)
						checkedF01(t, err)
						t.Error(i, b.disk.prepare(), "save", f11run(b.disk, "save").LastResult, "restore", b.disk.execute(job))
						continue
					}
					q := mustQuery(t, b.r.History(), Query{t0 + 2*day, t0 + 2*day + 5, "wan"}, t0+3*day)
					if b.disk.info().Problem != "damaged" {
						t.Fatal("damage indication lost", b.disk.info())
					}
					if q.Total.Down != 101 || q.Covered != 5 {
						t.Error(q.Total)
					}
					if i == 0 {
						b.server.publish(b.r, serviceFrame(t0+3*day-5), 5, true)
						if st := f11run(b.disk, "save"); st.LastResult != "ok" || st.Problem != "damaged" {
							t.Error(st.LastResult)
						}
					} else if b.r.History().last() != t0+3*day {
						t.Error("tail")
					}
				}
			})
		}
	}
}

func TestF17Recovery(t *testing.T) {
	for _, off := range []int64{0, 300} {
		t.Run(fmt.Sprint(off), func(t *testing.T) {
			_, c := isolatedService(t)
			f14Sources(t, c.history, 1)
			a := r4boot(t, c)
			s := a.disk.store
			now := t0 + 3*day
			bak, e := s.backup("", now)
			checkedF01(t, e)
			st, e := os.Stat(bak)
			checkedF01(t, e)
			checkedF01(t, os.WriteFile(filepath.Join(s.dir, fileName(t0+off, shardWidth)), []byte("bad"), 0600))
			a.server.publish(a.r, serviceFrame(now-10), 5, true)
			if f11run(a.disk, "save").LastResult != "ok" {
				t.Fatal("save")
			}
			p := filepath.Join(s.dir, s.conflict, conflictRecord)
			data, e := os.ReadFile(p)
			checkedF01(t, e)
			checkedF01(t, a.disk.enqueue(diskJob{id: "test", op: "restore", at: now, name: "manual/" + filepath.Base(bak), ref: backupRef(s.dir, st)}))
			a.server.publish(a.r, serviceFrame(now-5), 5, true)
			a.disk.perform(<-a.disk.jobs)
			if a.disk.info().LastResult != "ok" {
				t.Fatal(a.disk.info())
			}
			for i := 0; i < 2; i++ {
				b := r4boot(t, c)
				f14Check(t, b, 30, 10)
				q := mustQuery(t, b.r.History(), Query{now - 10, now, "wan"}, now)
				if q.Total.Down != 550 || q.Total.Up != 120 || q.Covered != 5 {
					t.Fatal(q.Total, q.Covered)
				}
				got, e := os.ReadFile(p)
				if e != nil || !bytes.Equal(got, data) {
					t.Fatal("lost evidence")
				}
			}
		})
	}
}

// Interrupt one move per boot. The next boot must finish that day and
// start an independent transaction for the next damaged day.
func TestF17ConsecutiveDays(t *testing.T) {
	for _, stop := range []int{1, 2, 3} {
		t.Run(fmt.Sprint(stop), func(t *testing.T) {
			_, c := isolatedService(t)
			now := t0 + 3*day
			for _, d := range []int64{0, day} {
				f08Rows(t, c.history, day, 2, [3]int64{d + 295, d + 305, 30})
				if d == 0 {
					f08Rows(t, c.history, shardWidth, 2, [3]int64{295, 300, 10})
					f08Rows(t, c.history, shardWidth, 2, [3]int64{300, 305, 20})
				}
			}
			f08Rows(t, c.history, hour, 2, [3]int64{2 * day, 2*day + 5, 99})
			f08Rows(t, c.history, hour, 2, [3]int64{2*day + hour, 2*day + hour + 5, 101})
			a := r4boot(t, c)
			if !a.disk.loaded {
				t.Fatal(a.disk.prepare())
			}
			s := a.disk.store
			bak, e := s.backup("", now)
			checkedF01(t, e)
			st, e := os.Stat(bak)
			checkedF01(t, e)
			// The trusted backup contains the complete second day. Add
			// its redundant shards after backup, so even the small overlay
			// can fit the rollback, journal and post-submission sample.
			f08Rows(t, c.history, shardWidth, 2, [3]int64{day + 295, day + 300, 10})
			f08Rows(t, c.history, shardWidth, 2, [3]int64{day + 300, day + 305, 20})
			checkFiles, e := s.files()
			checkedF01(t, e)
			checkedF01(t, validateSources(checkFiles, nil))
			bad := []string{fileName(t0, shardWidth), fileName(t0+day+300, shardWidth), fileName(t0+2*day, hour)}
			for i, name := range bad {
				checkedF01(t, os.WriteFile(filepath.Join(c.history, name), []byte(fmt.Sprintf("broken-%d", i)), 0600))
			}
			files, e := s.files()
			checkedF01(t, e)
			original := map[string][]byte{}
			for _, f := range files {
				data, e := os.ReadFile(f.path)
				checkedF01(t, e)
				original[filepath.Base(f.path)] = data
			}
			for _, d := range []int64{t0, t0 + day} {
				ctx, cancel := context.WithCancel(context.Background())
				t.Cleanup(cancel)
				boot, e := newService(ctx, c, func() time.Time { return time.Unix(now, 0) })
				checkedF01(t, e)
				calls := 0
				boot.disk.store.syncDir = func(string) error {
					data, _ := os.ReadFile(filepath.Join(c.history, conflictIntent))
					var pending conflictMove
					if json.Unmarshal(data, &pending) == nil && pending.Day == d {
						calls++
						if calls == stop {
							return os.ErrInvalid
						}
					}
					return nil
				}
				boot.startHistory()
				if calls != stop || boot.disk.loaded {
					t.Fatal("missing injected failure", d, calls)
				}
				data, e := os.ReadFile(filepath.Join(c.history, conflictIntent))
				checkedF01(t, e)
				var pending conflictMove
				checkedF01(t, json.Unmarshal(data, &pending))
				if pending.Day != d {
					t.Fatal(pending.Day)
				}
			}
			b := r4boot(t, c)
			if !b.disk.loaded || b.disk.info().Problem != "damaged" {
				t.Fatal(b.disk.prepare(), b.disk.info())
			}
			if _, e := os.Stat(filepath.Join(c.history, conflictIntent)); !os.IsNotExist(e) {
				t.Fatal("unfinished conflict", e)
			}
			evidence := map[string][]byte{}
			for _, pattern := range []string{"*.wfg", conflictRecord} {
				paths, e := filepath.Glob(filepath.Join(c.history, ".damaged-*", pattern))
				checkedF01(t, e)
				expected := 2
				if pattern == "*.wfg" {
					expected = 7
				}
				if len(paths) != expected {
					t.Fatal("incomplete evidence", paths)
				}
				for _, p := range paths {
					data, e := os.ReadFile(p)
					checkedF01(t, e)
					if pattern == "*.wfg" && !bytes.Equal(data, original[filepath.Base(p)]) {
						t.Fatal("changed source", p)
					}
					evidence[p] = data
				}
			}
			check := func(app *service, n uint64, seconds int64) {
				t.Helper()
				if !app.disk.loaded || app.disk.info().Problem != "damaged" {
					t.Fatal(app.disk.info())
				}
				q := mustQuery(t, app.r.History(), Query{t0, now - 10, "wan"}, now)
				if q.Total.Down != n || q.Covered != seconds {
					t.Fatal(q.Total, q.Covered)
				}
				for p, raw := range evidence {
					data, e := os.ReadFile(p)
					if e != nil || !bytes.Equal(data, raw) {
						t.Fatal("lost evidence", p, e)
					}
				}
			}
			check(b, 101, 5)
			b.server.publish(b.r, serviceFrame(now-10), 5, true)
			for i := 0; i < 2; i++ {
				if st := f11run(b.disk, "save"); st.LastResult != "ok" || st.Problem != "damaged" {
					t.Fatal(st)
				}
			}
			b = r4boot(t, c)
			check(b, 101, 5)
			if b.r.History().last() != now-5 {
				t.Fatal("missing new sample")
			}
			if maxStorageEntries <= 32 {
				// Leave enough room to unpack but not to publish a rollback
				// plus the expanded inventory. Verify refusal before retry.
				entries, e := os.ReadDir(c.history)
				checkedF01(t, e)
				var padding []string
				for i := len(entries); i < maxStorageEntries-4; i++ {
					p := filepath.Join(c.history, fmt.Sprintf("pad-%d", i))
					checkedF01(t, os.WriteFile(p, nil, 0600))
					padding = append(padding, p)
				}
				if _, e := b.disk.store.restoreReference(bak, now, backupRef(c.history, st)); !errors.Is(e, errDirectoryLimit) {
					t.Fatal(e)
				}
				if _, e := os.Lstat(filepath.Join(c.history, journal)); !os.IsNotExist(e) {
					t.Fatal("unexpected restore journal", e)
				}
				check(r4boot(t, c), 101, 5)
				for _, p := range padding {
					checkedF01(t, os.Remove(p))
				}
			}
			checkedF01(t, b.disk.enqueue(diskJob{id: "restore-multi", op: "restore", at: now, name: "manual/" + filepath.Base(bak), ref: backupRef(c.history, st)}))
			b.server.publish(b.r, serviceFrame(now-5), 5, true)
			b.disk.perform(<-b.disk.jobs)
			if b.disk.info().LastResult != "ok" {
				t.Fatal(b.disk.info())
			}
			for i := 0; i < 2; i++ {
				x := r4boot(t, c)
				check(x, 260, 30)
				q := mustQuery(t, x.r.History(), Query{now - 10, now, "wan"}, now)
				if q.Total.Down != 550 || q.Total.Up != 120 || q.Covered != 5 {
					t.Fatal(q.Total, q.Covered)
				}
			}
		})
	}
}

func TestF17PendingGuards(t *testing.T) {
	for _, mode := range []string{"legacy", "legacy-damaged", "future", "symlink", "moved-legacy", "moved-replaced", "member-damaged", "other-damaged-v2"} {
		t.Run(mode, func(t *testing.T) {
			_, c := isolatedService(t)
			f14Sources(t, c.history, 2)
			other := f08Rows(t, c.history, hour, 2, [3]int64{day, day + 5, 99})
			a := r4boot(t, c)
			s := a.disk.store
			checkedF01(t, os.WriteFile(filepath.Join(s.dir, fileName(t0, shardWidth)), []byte("bad"), 0600))
			s.syncDir = func(string) error { return os.ErrInvalid }
			if e := s.maintain(a.r.History().checkpoint(), t0+3*day); !errors.Is(e, os.ErrInvalid) {
				t.Fatal(e)
			}
			pending := filepath.Join(s.dir, conflictIntent)
			data, e := os.ReadFile(pending)
			checkedF01(t, e)
			var m conflictMove
			checkedF01(t, json.Unmarshal(data, &m))
			dir := filepath.Join(s.dir, m.Dir)
			member := filepath.Join(s.dir, fileName(t0+300, shardWidth))
			moved := filepath.Join(dir, fileName(t0, day))
			switch mode {
			case "legacy", "legacy-damaged", "other-damaged-v2":
				v := 1
				if mode == "other-damaged-v2" {
					v = 2
				}
				f08Rows(t, c.history, hour, v, [3]int64{day, day + 5, 99})
				if mode != "legacy" {
					raw, e := os.ReadFile(other)
					checkedF01(t, e)
					raw[len(raw)-8] ^= 1
					checkedF01(t, os.WriteFile(other, raw, 0600))
				}
			case "future":
				r4file(t, c.history, t0+day, 3, 99)
			case "symlink":
				checkedF01(t, os.Rename(other, other+".original"))
				checkedF01(t, os.Symlink(other+".original", other))
			case "member-damaged":
				checkedF01(t, os.WriteFile(member, []byte("second corruption"), 0600))
			case "moved-replaced":
				checkedF01(t, os.Rename(moved, moved+".original"))
				f08Rows(t, dir, day, 2, [3]int64{295, 305, 30})
			case "moved-legacy":
				// Simulate a forged on-volume manifest with matching file evidence.
				f08Rows(t, dir, day, 1, [3]int64{295, 305, 30})
				m.Evidence[filepath.Base(moved)], e = s.isolationEvidence(dir, moved, nil)
				checkedF01(t, e)
				data, e = json.Marshal(m)
				checkedF01(t, e)
				checkedF01(t, writePrivate(pending, data))
			}
			if mode == "other-damaged-v2" {
				b := r4boot(t, c)
				if !b.disk.loaded || b.disk.info().Problem != "damaged" {
					t.Fatal(b.disk.info())
				}
				return
			}
			raw, e := os.ReadFile(other)
			checkedF01(t, e)
			for i := 0; i < 2; i++ {
				b := r4boot(t, c)
				if b.disk.loaded {
					t.Fatal("unsafe replay")
				}
				got, e := os.ReadFile(pending)
				if e != nil || !bytes.Equal(data, got) {
					t.Fatal("intent changed", e)
				}
				got, e = os.ReadFile(other)
				if e != nil || !bytes.Equal(raw, got) {
					t.Fatal("unrelated source changed", e)
				}
				_, e = os.Lstat(member)
				checkedF01(t, e)
				_, e = os.Lstat(moved)
				checkedF01(t, e)
			}
		})
	}
}
