package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testCredential struct {
	Kind  string `json:"kind"`
	URL   string `json:"url"`
	Token string `json:"token"`
}
type testOptions struct {
	Channels []testCredential `json:"channels"`
}

func isolatedRuntime() *Runtime {
	r := newRuntime(func() *History { return newHistory(90) }, func() Status { return Status{} })
	r.order = []string{"test"}
	r.modules = map[string]Module{"test": {}}
	r.now = func() time.Time { return time.Unix(t0, 0) }
	return r
}
func TestProtectedConfig(t *testing.T) {
	r := isolatedRuntime()
	var v testOptions
	r.modules["test"] = Module{
		Validate: func(raw json.RawMessage) (any, error) {
			var opts testOptions
			err := decodeArgs(raw, &opts)
			return opts, err
		},
		Apply: func(r *Runtime, value any) { v = value.(testOptions) },
	}
	dir := t.TempDir()
	opts := openSettings(dir, r)
	store := func(raw string) (string, error) {
		result, err := opts.handle(true, []byte(`{"module":"test","config":`+raw+"}"))
		b, _ := json.Marshal(result)
		return string(b), err
	}
	redacted, err := store(`{"channels":[{"kind":"a","url":"https://secret.example/test","token":"token1"},{"kind":"b","url":"","token":"token2"}]}`)
	if err != nil || strings.Contains(redacted, "secret.example") || strings.Contains(redacted, "token1") || strings.Count(redacted, mask) != 3 {
		t.Fatal(err, redacted)
	}
	if _, err = store(`{"channels":[{"kind":"b","url":"","token":"********"},{"kind":"a","url":"********","token":"********"}]}`); err != nil || v.Channels[0].Token != "token2" || v.Channels[1].Token != "token1" {
		t.Fatal("lost association after reorder", err)
	}
	if _, err = store(`{"channels":[{"kind":"other","token":"********"}]}`); err == nil {
		t.Fatal("credential reassigned")
	}
	if _, err = store(`{"channels":[{"kind":"a","url":"https://changed.invalid","token":"********"}]}`); err == nil {
		t.Fatal("existing credential attached to changed destination")
	}
	if _, err = store(`{"channels":[{"kind":"b","token":""}]}`); err != nil || v.Channels[0].Token != "" {
		t.Fatal("could not clear secret")
	}
	if _, err = store(`{"nonexistent":0}`); err == nil {
		t.Fatal("unknown setting accepted")
	}
	if _, err = opts.handle(false, []byte(`{"module":"test","config":{}}`)); err == nil {
		t.Fatal("write through read method")
	}
	name := filepath.Join(dir, "test.json")
	st, err := os.Stat(name)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal("config permissions")
	}
	v = testOptions{}
	openSettings(dir, r)
	if len(v.Channels) != 1 || v.Channels[0].Kind != "b" {
		t.Fatal("reload failed")
	}
	bad := []byte(`{"version":999,"data":{}}`)
	if err = os.WriteFile(name, bad, 0600); err != nil {
		t.Fatal(err)
	}
	openSettings(dir, r)
	b, _ := os.ReadFile(name)
	if len(v.Channels) != 0 || !bytes.Equal(b, bad) || len(r.Events()) != 1 {
		t.Fatal("unsafe fallback")
	}
}
func TestBoundedStateAndQuarantine(t *testing.T) {
	r := isolatedRuntime()
	got := ""
	r.modules["test"] = Module{Snapshot: func() any { return "observed" }, Restore: func(b json.RawMessage) error { return json.Unmarshal(b, &got) }}
	for i := 0; i < 400; i++ {
		r.Emit("system.test", fmt.Sprint(i), "ok", "info")
	}
	ss := stateStore{dir: t.TempDir()}
	if err := ss.save(r, ""); err != nil {
		t.Fatal(err)
	}
	r.events = nil
	ss.load(r)
	if got != "observed" || len(r.Events()) != 256 || r.Events()[0].ID != 145 {
		t.Fatal("restore lost bounded events", got, len(r.Events()))
	}
	path := filepath.Join(ss.dir, "test.state.gz")
	buf, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	buf[len(buf)-1] ^= 1
	if err = os.WriteFile(path, buf, 0600); err != nil {
		t.Fatal(err)
	}
	got = ""
	ss.load(r)
	if _, err = os.Stat(path + ".damaged"); err != nil || got != "" {
		t.Fatal("failed to quarantine", err)
	}
	if err = ss.write("test", strings.Repeat("x", maxModuleState)); err == nil {
		t.Fatal("unbounded state accepted")
	}
	if err = os.Symlink(path+".damaged", path); err != nil {
		t.Fatal(err)
	}
	if _, err = readPrivate(path, MiB); err == nil {
		t.Fatal("followed a link")
	}
}
func TestDecodeRequiresSingleObject(t *testing.T) {
	for _, input := range []string{"null", "[]", "{}{}", "{}junk", "{\"unknown\":1}"} {
		if decodeArgs([]byte(input), &struct{}{}) == nil {
			t.Errorf("accepted %s", input)
		}
	}
}

func TestSecretOwnersRequireExactFieldNames(t *testing.T) {
	old := json.RawMessage(`{"channels":[{"id":"stable","kind":"a","url":"","token":"old"}]}`)
	for _, item := range []string{
		`{"id":"stable","kind":"a","URL":"https://other.invalid","token":"********"}`,
		`{"id":"stable","kind":"a","url":"","Url":"https://other.invalid","token":"********"}`,
		`{"Kind":"b","token":"********"}`,
		`{"kind":"a","token":"********"}`,
		`{"id":"stable","token":"********"}`,
		`{"token":"********"}`,
	} {
		if _, err := secretJSON([]byte(`{"channels":[`+item+`]}`), old, false); err == nil {
			t.Errorf("unsafe inheritance through %s", item)
		}
	}
}

func TestConfigDirectorySyncFailure(t *testing.T) {
	r := isolatedRuntime()
	var applied testOptions
	r.modules["test"] = Module{
		Validate: func(raw json.RawMessage) (any, error) {
			var opts testOptions
			err := decodeArgs(raw, &opts)
			return opts, err
		},
		Apply: func(r *Runtime, value any) { applied = value.(testOptions) },
	}
	dir := t.TempDir()
	c := openSettings(dir, r)
	c.write = func(path string, b []byte) error {
		if err := writePrivate(path, b); err != nil {
			return err
		}
		return errSync
	}
	_, err := c.handle(true, []byte(`{"module":"test","config":{"channels":[{"kind":"a","token":"new"}]}}`))
	if err != errSync || len(applied.Channels) != 1 || len(r.Events()) != 1 {
		t.Fatal("disk and live options diverged", err)
	}
	if !bytes.Equal(c.values["test"], openSettings(dir, r).values["test"]) {
		t.Fatal("live settings differ from reload")
	}
}

func TestNullConfigDoesNotResetLivePolicy(t *testing.T) {
	for _, tc := range []struct {
		module, good string
		bad          []string
	}{
		{"storage", `{"days":7200,"limitMiB":256,"backupHours":24,"backupCount":8}`, []string{`{"days":null,"limitMiB":null,"backupHours":null,"backupCount":null}`, `{"backupDir":null}`, `{"backupMount":null}`}},
		{"system", `{"profile":"lite","interval":12,"saveMinutes":60,"downMbps":200}`, []string{`{"profile":null,"interval":null}`, `{"saveMinutes":null}`, `{"downMbps":null}`}},
		{"quality", `{"interval":30}`, []string{`{"speed":{"minutes":null}}`, `{"speed":null}`, `{"targets":[null]}`}},
		{"integrations", `{"prometheus":true}`, []string{`{"mqtt":{"password":null}}`, `{"entities":[null]}`, `{"prometheus":null}`}},
		{"alerts", `{"maskDevices":true}`, []string{`{"maskDevices":null}`, `{"rules":[null]}`}},
	} {
		t.Run(tc.module, func(t *testing.T) {
			a, c := isolatedService(t)
			write := func(v, rev string) string {
				raw := fmt.Sprintf(`{"version":1,"method":"config.set","args":{"module":%q,"revision":%s,"config":%s}}`, tc.module, rev, v)
				return string(a.api.response(context.Background(), []byte(raw), true))
			}
			cfg := a.api.config
			if got := write(tc.good, fmt.Sprintf("%q", cfg.revisions[tc.module])); !strings.Contains(got, `"config":`) {
				t.Fatal(got)
			}
			prev, rev := string(cfg.values[tc.module]), cfg.revisions[tc.module]
			path := filepath.Join(c.config, tc.module+".json")
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := write(prev, fmt.Sprintf("%q", rev)); !strings.Contains(got, `"config":`) {
				t.Fatal("canonical roundtrip", got)
			}
			for _, v := range append(tc.bad, "{}") {
				r := fmt.Sprintf("%q", rev)
				if v == "{}" {
					r = "null"
				}
				got := write(v, r)
				if !strings.Contains(got, `"error":"invalid_arguments"`) {
					t.Errorf("accepted %s revision %s", v, r)
				}
				after, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(before, after) || string(cfg.values[tc.module]) != prev || cfg.revisions[tc.module] != rev {
					t.Fatal("invalid input changed live or persisted configuration")
				}
			}
		})
	}
}
