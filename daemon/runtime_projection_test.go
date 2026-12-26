package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func deviceStateFixture(t *testing.T) (*stateStore, *Runtime, *deviceBook) {
	t.Helper()
	r, b, _ := deviceFixture()
	r.order = []string{"devices"}
	r.modules["devices"] = Module{Snapshot: b.snapshot, Restore: b.restore}
	b.sample(r, deviceTick(100, Value{deviceA, Bytes{4, 5}}))
	rec := b.records[deviceA]
	rec.Profile.Name = "kept"
	rec.Addresses = []deviceAddress{{Key: deviceA, IP: "2001:db8::1", At: 100, Shared: true, SharedChanges: []int64{100}}}
	ss := &stateStore{dir: t.TempDir()}
	if err := ss.save(r, "devices"); err != nil {
		t.Fatal(err)
	}
	return ss, r, b
}
func TestStateProjectionRoundtrip(t *testing.T) {
	ss, r, _ := deviceStateFixture(t)
	raw, err := ss.read("devices")
	if err != nil || !bytes.Contains(raw, []byte("kept")) || bytes.Contains(raw, []byte("lastOnline")) || bytes.Contains(raw, []byte("shared")) {
		t.Fatal("r1 snapshot contains unsupported metadata", err)
	}
	files := []string{"devices", "devices-extra"}
	for _, key := range files {
		path := filepath.Join(ss.dir, key+".state.gz")
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := ss.save(r, "devices"); err != nil {
			t.Fatal(err)
		}
		after, err := os.Stat(path)
		if err != nil || !os.SameFile(st, after) {
			t.Errorf("%s rewritten without changes", key)
		}
	}
	fresh, _, _ := deviceFixture()
	(&stateStore{dir: ss.dir}).load(fresh)
	got := fresh.modules["devices"].Snapshot().(map[string]deviceRecord)[deviceA]
	if got.Profile.Name != "kept" || got.LastOnline != 100 || len(got.Addresses) != 1 || !got.Addresses[0].Shared {
		t.Fatalf("incomplete evidence: %+v", got)
	}
}
func TestStateProjectionFallback(t *testing.T) {
	for _, failure := range []string{"absent", "damaged", "stale", "invalid", "digest", "retired"} {
		t.Run(failure, func(t *testing.T) {
			ss, r, b := deviceStateFixture(t)
			main := filepath.Join(ss.dir, "devices.state.gz")
			extra := filepath.Join(ss.dir, "devices-extra.state.gz")
			want := "kept"
			switch failure {
			case "absent":
				if err := os.Remove(extra); err != nil {
					t.Fatal(err)
				}
			case "damaged":
				if err := os.WriteFile(extra, []byte("broken"), 0600); err != nil {
					t.Fatal(err)
				}
			case "stale":
				raw, err := ss.read("devices")
				if err != nil {
					t.Fatal(err)
				}
				want = "edited-by-r1"
				if err := ss.write("devices", json.RawMessage(bytes.ReplaceAll(raw, []byte("kept"), []byte(want)))); err != nil {
					t.Fatal(err)
				}
			case "invalid", "digest":
				raw, err := ss.read("devices-extra")
				if err != nil {
					t.Fatal(err)
				}
				var msg map[string]any
				if json.Unmarshal(raw, &msg) != nil {
					t.Fatal("could not read extension")
				}
				if failure == "digest" {
					msg["base"] = strings.Repeat("z", 64)
				} else {
					msg["evidence"] = map[string]any{"invalid": -1}
				}
				if err := ss.write("devices-extra", msg); err != nil {
					t.Fatal(err)
				}
			case "retired":
				item := b.records[deviceA]
				item.LastOnline = 0
				item.Addresses[0].Shared = false
				item.Addresses[0].SharedChanges = nil
				if err := ss.save(r, "devices"); err != nil {
					t.Fatal(err)
				}
			}
			fresh, _, _ := deviceFixture()
			(&stateStore{dir: ss.dir}).load(fresh)
			got := fresh.modules["devices"].Snapshot().(map[string]deviceRecord)[deviceA]
			if got.Profile.Name != want || got.LastOnline != 0 || len(got.Addresses) != 1 || got.Addresses[0].Shared {
				t.Fatalf("stale or lost: %+v", got)
			}
			if _, err := os.Stat(main); err != nil {
				t.Fatal("failed to protect r1 base", err)
			}
			if failure == "damaged" || failure == "invalid" || failure == "digest" {
				if _, err := os.Stat(extra + ".damaged"); err != nil {
					t.Fatal("bad extension not isolated", err)
				}
				if len(fresh.Events()) == 0 {
					t.Fatal("missing warning")
				}
			}
		})
	}
}

func TestStateProjectionRecreateMissingSupplement(t *testing.T) {
	ss, r, b := deviceStateFixture(t)
	extra := filepath.Join(ss.dir, "devices-extra.state.gz")
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	item := b.records[deviceA]
	item.LastOnline = 0
	item.Addresses[0].Shared, item.Addresses[0].SharedChanges = false, nil
	if err := ss.save(r, "devices"); err != nil {
		t.Fatal(err)
	}
	item.LastOnline = 100
	item.Addresses[0].Shared, item.Addresses[0].SharedChanges = true, []int64{100}
	if err := ss.save(r, "devices"); err != nil {
		t.Fatal(err)
	}
	if _, err := ss.read("devices-extra"); err != nil {
		t.Fatalf("cannot recreate retired supplemental evidence: %v", err)
	}
}

func TestStateProjectionQualityPersistence(t *testing.T) {
	ss := &stateStore{dir: t.TempDir()}
	in := qualityProjectionFixture()
	if err := ss.saveModule("quality", in); err != nil {
		t.Fatal(err)
	}
	base, err := ss.read("quality")
	if err != nil {
		t.Fatal(err)
	}
	projectionR1Decode(t, base)
	var joined json.RawMessage
	restore := func(raw json.RawMessage) error {
		joined = raw
		return newQuality().Restore(raw)
	}
	if reject, err := ss.loadModule("quality", base, restore); reject || err != nil || !bytes.Equal(joined, qualityProjectionJSON(t, in)) {
		t.Fatal("quality evidence not recovered", reject, err)
	}
	if err := os.Remove(filepath.Join(ss.dir, "quality-extra.state.gz")); err != nil {
		t.Fatal(err)
	}
	if reject, err := ss.loadModule("quality", base, restore); reject || err != nil || !bytes.Equal(joined, base) {
		t.Fatal("r1 data not preserved", reject, err)
	}
}

func TestUnchangedCheckpointChecksDiskBeforeSkippingWrite(t *testing.T) {
	for _, key := range []string{"devices", "devices-extra"} {
		for _, change := range []string{"removed", "truncated", "sameLength", "symlink"} {
			t.Run(key+"/"+change, func(t *testing.T) {
				ss, r, _ := deviceStateFixture(t)
				path := filepath.Join(ss.dir, key+".state.gz")
				before, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				switch change {
				case "removed":
					err = os.Remove(path)
				case "truncated":
					err = os.WriteFile(path, before[:len(before)/2], 0600)
				case "sameLength":
					st, e := os.Stat(path)
					if e != nil {
						t.Fatal(e)
					}
					edited := bytes.Clone(before)
					edited[len(edited)-1] ^= 1
					if e = os.WriteFile(path, edited, 0600); e != nil {
						t.Fatal(e)
					}
					err = os.Chtimes(path, st.ModTime(), st.ModTime())
				case "symlink":
					if err = os.Rename(path, path+".untouched"); err == nil {
						err = os.Symlink(path+".untouched", path)
					}
				}
				if err != nil {
					t.Fatal(err)
				}
				err = ss.save(r, "devices")
				if change == "symlink" {
					if err == nil {
						t.Error("cached write hid unsafe destination")
					}
					path += ".untouched"
				} else if err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(got, before) {
					t.Error("incomplete checkpoint after save", err)
				}
				if change != "symlink" {
					restarted, _, _ := deviceFixture()
					(&stateStore{dir: ss.dir}).load(restarted)
					v := restarted.modules["devices"].Snapshot().(map[string]deviceRecord)[deviceA]
					if v.Profile.Name != "kept" || v.LastOnline != 100 {
						t.Error("profile missing after restart")
					}
				}
			})
		}
	}
}
