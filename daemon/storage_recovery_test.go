package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func recoveryRecord(t *testing.T, dir string, start int64, version int, down uint64) string {
	t.Helper()
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.NoCompression)
	f := serviceFrame(start)
	f.Values[1].Down = down
	checkedF01(t, json.NewEncoder(gz).Encode(archive{Version: version, Frames: []Frame{f.Frame}, Entities: f.Entities}))
	checkedF01(t, gz.Close())
	p := filepath.Join(dir, fileName(start, hour))
	checkedF01(t, os.WriteFile(p+".new", buf.Bytes(), 0600))
	checkedF01(t, os.Rename(p+".new", p))
	return p
}
func TestBackupOverwrittenInPlace(t *testing.T) {
	for _, op := range []string{"restore", "delete"} {
		t.Run(op, func(t *testing.T) {
			a, c := isolatedService(t)
			d := a.disk
			makeBackup := func(n uint64) []byte {
				s := tmpStore(t)
				recoveryRecord(t, s.dir, t0, 2, n)
				p, e := s.backup("", t0+30)
				checkedF01(t, e)
				b, e := os.ReadFile(p)
				checkedF01(t, e)
				return b
			}
			orig, repl := makeBackup(111), makeBackup(999)
			if len(orig) != len(repl) {
				t.Fatal("fixture")
			}
			path := filepath.Join(c.history, "wrtflow-1735732800-123.wfb")
			checkedF01(t, os.WriteFile(path, orig, 0600))
			st, e := os.Stat(path)
			checkedF01(t, e)
			d.refresh(d.options.Load(), a.r.now().Unix())
			ref := firstBackupRef(t, d)
			_, e = d.write(context.Background(), a.r, op, []byte(fmt.Sprintf(`{"name":"manual/%s","ref":%q,"confirm":%q}`, st.Name(), ref, op)))
			checkedF01(t, e)
			checkedF01(t, os.WriteFile(path, repl, 0600))
			checkedF01(t, os.Chtimes(path, st.ModTime(), st.ModTime()))
			d.perform(<-d.jobs)
			q := mustQuery(t, a.r.History(), Query{t0, t0 + 5, "wan"}, t0+1200)
			_, e = os.Stat(path)
			if d.info().LastResult != "failed" {
				t.Error("changed source accepted", op, q.Total, e)
			}
		})
	}
}
