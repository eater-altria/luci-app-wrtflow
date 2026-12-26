package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestArchiveUpgradeLeavesOriginalReadable(t *testing.T) {
	_, c := isolatedService(t)
	path := filepath.Join(c.history, fileName(t0, hour))
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	old := serviceFrame(t0)
	if err := json.NewEncoder(gz).Encode(archive{Version: 1, Frames: []Frame{old.Frame}, Entities: old.Entities}); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	boot := func() *service {
		t.Helper()
		s, err := newService(context.Background(), c, func() time.Time { return time.Unix(t0+20, 0) })
		if err != nil {
			t.Fatal(err)
		}
		s.startHistory()
		if st := s.disk.info(); st.LastResult != "ok" || st.LegacyBytes < 1 || st.Path != filepath.Join(c.history, upgradeDir, "wrtflow") {
			t.Fatal(st)
		}
		return s
	}
	app := boot()
	if q, err := app.r.dashboard(context.Background(), Query{t0, t0 + 5, "wan"}); err != nil || q.Covered != 5 || q.Total.Down != 550 {
		t.Fatal(q, err)
	}
	app.server.publish(app.r, serviceFrame(t0+5), 5, true)
	app.disk.perform(diskJob{op: "save", config: app.disk.options.Load()})
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, buf.Bytes()) {
		t.Fatal("legacy archive was modified")
	}
	app = boot()
	if app.disk.info().LegacyChanged || app.r.History().last() != t0+10 {
		t.Fatal("second boot failed")
	}
	// A v1 binary after rollback can add segments. Reinstalling v2 must
	// never double-count overlaid intervals or conceal a divergent history.
	if err := os.WriteFile(filepath.Join(c.history, fileName(t0+hour, hour)), buf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	app = boot()
	if !app.disk.info().LegacyChanged || app.r.History().last() != t0+10 {
		t.Fatal("legacy change not reported")
	}
}

func TestMigrationDoesNotFollowUnexpectedPaths(t *testing.T) {
	_, c := isolatedService(t)
	dir := t.TempDir()
	if err := os.Symlink(dir, filepath.Join(c.history, upgradeDir)); err != nil {
		t.Fatal(err)
	}
	app, err := newService(context.Background(), c, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	app.startHistory()
	if app.disk.info().LastResult != "failed" {
		t.Fatal("accepted redirect")
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("unsafe path modified")
	}
}
