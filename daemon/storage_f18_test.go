package main

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestF18PendingVersion(t *testing.T) {
	for _, ver := range []int{1, 2, 3} {
		t.Run(fmt.Sprint(ver), func(t *testing.T) {
			_, c := isolatedService(t)
			f14Sources(t, c.history, 2)
			p := f08Rows(t, c.history, hour, 2, [3]int64{day, day + 5, 99})
			f08Rows(t, c.history, hour, 2, [3]int64{2 * day, 2*day + 5, 101})
			a := r4boot(t, c)
			s := a.disk.store
			now := t0 + 3*day
			bak, e := s.backup("", now)
			checkedF01(t, e)
			info, e := os.Stat(bak)
			checkedF01(t, e)
			checkedF01(t, os.WriteFile(filepath.Join(s.dir, fileName(t0, shardWidth)), []byte("bad"), 0600))
			s.syncDir = func(string) error { return os.ErrInvalid }
			if err := s.maintain(a.r.History().checkpoint(), now); !errors.Is(err, os.ErrInvalid) {
				t.Fatal(err)
			}
			pending := filepath.Join(s.dir, conflictIntent)
			before, e := os.ReadFile(pending)
			checkedF01(t, e)
			var buf bytes.Buffer
			w := gzip.NewWriter(&buf)
			fmt.Fprintf(w, `{"frames":null,"version":%d,"entities":{}}`, ver)
			checkedF01(t, w.Close())
			checkedF01(t, os.WriteFile(p, buf.Bytes(), 0600))
			b := r4boot(t, c)
			if ver != 2 {
				want := errMigrationReceipt
				if ver == 3 {
					want = errUnknownVersion
				}
				for i := 0; i < 2; i++ {
					if i > 0 {
						b = r4boot(t, c)
					}
					if b.disk.loaded || !errors.Is(b.disk.prepare(), want) {
						t.Fatal("unexpected startup", b.disk.info())
					}
					data, err := os.ReadFile(p)
					checkedF01(t, err)
					after, err := os.ReadFile(pending)
					checkedF01(t, err)
					if !bytes.Equal(before, after) || !bytes.Equal(data, buf.Bytes()) {
						t.Fatal("changed pending or original")
					}
				}
				return
			}
			if !b.disk.loaded {
				t.Fatal(b.disk.prepare())
			}
			b.server.publish(b.r, serviceFrame(now-10), 5, true)
			if f11run(b.disk, "save").LastResult != "ok" {
				t.Fatal("save")
			}
			d := r4boot(t, c).disk
			checkedF01(t, d.enqueue(diskJob{id: "restore", op: "restore", at: now, name: "manual/" + filepath.Base(bak), ref: backupRef(s.dir, info)}))
			d.server.publish(d.r, serviceFrame(now-5), 5, true)
			d.perform(<-d.jobs)
			if d.info().LastResult != "ok" {
				t.Fatal(d.info())
			}
			for i := 0; i < 2; i++ {
				x := r4boot(t, c)
				q := mustQuery(t, x.r.History(), Query{t0, now, "wan"}, now)
				t.Log(i, q.Total, q.Covered)
				if !x.disk.loaded || q.Total.Down != 780 || q.Total.Up != 120 || q.Covered != 25 {
					t.Fatal(q.Total, q.Covered)
				}
			}
		})
	}
}

func TestF18DamageHints(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		version   int
	}{
		{"early", `{"version":1,"frames":null}`, 1},
		{"nested", `{"layout":[{"version":3}],"frames":null,"version":1}`, 1},
		{"later", `{"entities":[],"version":1,"frames":[]}`, 1},
		{"current", `{"frames":{"version":1},"version":2}`, 2},
		{"absent", `{"frames":{"version":1}}`, 0},
		{"truncated", `{"frames": [`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, c := isolatedService(t)
			p := filepath.Join(c.history, fileName(t0, hour))
			var buf bytes.Buffer
			w := gzip.NewWriter(&buf)
			_, e := w.Write([]byte(tc.raw))
			checkedF01(t, e)
			checkedF01(t, w.Close())
			checkedF01(t, os.WriteFile(p, buf.Bytes(), 0600))
			a, st, err := inspectArchive(segment{path: p, start: t0, width: hour})
			if st == nil || err == nil || a.Version != tc.version || len(a.Frames) != 0 {
				t.Fatal(a.Version, st, err)
			}
			b := r4boot(t, c)
			if !b.disk.loaded || !b.disk.store.damaged || b.r.History().last() != 0 {
				t.Fatal(b.disk.info())
			}
			if tc.version == 1 {
				if b.disk.store.dir == c.history {
					t.Fatal("legacy file quarantined in place")
				}
				original, e := os.ReadFile(p)
				checkedF01(t, e)
				if !bytes.Equal(original, buf.Bytes()) {
					t.Fatal("rollback bytes changed")
				}
			} else if b.disk.store.dir != c.history {
				t.Fatal("false legacy detection")
			}
			found, e := filepath.Glob(filepath.Join(b.disk.store.dir, ".damaged-*", filepath.Base(p)))
			if e != nil || len(found) != 1 {
				t.Fatal(found, e)
			}
			got, e := os.ReadFile(found[0])
			checkedF01(t, e)
			if !bytes.Equal(got, buf.Bytes()) {
				t.Fatal("lost damage evidence")
			}
		})
	}
}
