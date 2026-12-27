package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
)

const (
	privateOptions = "/etc/wrtflow.d"
	mask           = "********"
	maxConfig      = 64 << 10
	maxModuleState = MiB
)

var errSync = errors.New("config_sync_uncertain")

type settings struct {
	write     func(string, []byte) error
	writer    sync.Mutex
	mu        sync.RWMutex
	dir       string
	runtime   *Runtime
	values    map[string]json.RawMessage
	revisions map[string]string
}

type privateRecord struct {
	Version int             `json:"version"`
	Data    json.RawMessage `json:"data"`
}

// Paths are selected by the service, never by an API method name or a client filename.
func ensurePrivate(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return errInvalid
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0022 != 0 {
		return errors.New("unsafe_directory")
	}
	return nil
}

func writePrivate(path string, buf []byte) error {
	dir := filepath.Dir(path)
	if err := ensurePrivate(dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".wrtflow-write-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(buf); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return errSync
	}
	defer parent.Close()
	if parent.Sync() != nil {
		return errSync
	}
	return nil
}

func readPrivate(path string, limit int64) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit || st.Mode().Perm()&0077 != 0 {
		return nil, errors.New("invalid_private_record")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(st, info) {
		return nil, errors.New("invalid_private_record")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, errors.New("invalid_private_record")
	}
	return b, nil
}

func secretKey(k string) bool {
	switch strings.ToLower(k) {
	case "url", "token", "secret", "username", "password", "apikey", "authorization", "credential", "passphrase", "proxyurl", "webhookurl", "accesskey":
		return true
	}
	return false
}

// Match credentials to stable IDs. Never copy a secret from the previous
// occupant of an array position after reordering or deleting a channel.
func previousEntry(items []any, item any) any {
	obj, ok := item.(map[string]any)
	if !ok {
		return nil
	}
	id, _ := obj["id"].(string)
	kind, _ := obj["kind"].(string)
	if id == "" && kind == "" {
		return nil
	}
	for _, entry := range items {
		prev, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		prevID, _ := prev["id"].(string)
		prevKind, _ := prev["kind"].(string)
		if id == prevID && kind == prevKind {
			return prev
		}
	}
	return nil
}

// encoding/json normally accepts case aliases when decoding a struct. Reject
// aliases before matching a masked credential to a receiver or channel.
func canonicalPrivateKey(name string) bool {
	for _, k := range []string{"url", "id", "kind", "token", "secret", "username", "password", "apiKey", "authorization", "credential", "passphrase", "proxyUrl", "webhookUrl", "accessKey"} {
		if strings.EqualFold(k, name) {
			return k == name
		}
	}
	return true
}

// Only the direct keys of these three typed dictionaries are interface or
// network identifiers. Nested values remain subject to normal field checks.
type configScope uint8

const (
	configFields configScope = iota
	trafficRoot
	trafficIdentifiers
)

func (s configScope) child(k string) configScope {
	if s == trafficRoot && (k == "pppoeCarriers" || k == "counterLimits" || k == "localCIDRs") {
		return trafficIdentifiers
	}
	return configFields
}

func filterSecrets(value, previous any, hide bool, depth int, scope configScope) error {
	if depth > 16 {
		return errInvalid
	}
	switch v := value.(type) {
	case map[string]any:
		old, _ := previous.(map[string]any)
		// An editor can replace a receiver but must supply a new credential
		// for it. A retained, unreadable token belongs to the old receiver.
		retargeted := false
		if !hide && scope != trafficIdentifiers {
			for _, name := range []string{"url", "proxyUrl", "webhookUrl"} {
				dest, _ := v[name].(string)
				prior, _ := old[name].(string)
				if dest != mask && dest != prior {
					retargeted = true
				}
			}
		}
		for k, x := range v {
			if scope != trafficIdentifiers && !canonicalPrivateKey(k) {
				return errInvalid
			}
			secret := scope != trafficIdentifiers && secretKey(k)
			// Go silently ignores null when decoding into a scalar with
			// defaults. Only round-trip a null already emitted by this
			// module for an absent collection. Never clear secrets this way.
			if x == nil && !hide {
				if prior, ok := old[k]; !ok || prior != nil || secret {
					return errInvalid
				}
			}
			if secret {
				if x == nil || x == "" {
					continue
				}
				s, ok := x.(string)
				if !ok {
					return errInvalid
				}
				if hide {
					v[k] = mask
				} else if s == mask {
					if retargeted && !strings.HasSuffix(strings.ToLower(k), "url") {
						return errors.New("missing_secret")
					}
					prior, ok := old[k].(string)
					if !ok || prior == "" {
						return errors.New("missing_secret")
					}
					v[k] = prior
				}
			} else if err := filterSecrets(x, old[k], hide, depth+1, scope.child(k)); err != nil {
				return err
			}
		}
	case []any:
		old, _ := previous.([]any)
		for _, x := range v {
			if x == nil && !hide {
				return errInvalid
			}
			if err := filterSecrets(x, previousEntry(old, x), hide, depth+1, configFields); err != nil {
				return err
			}
		}
	}
	return nil
}

func secretJSON(input, previous json.RawMessage, hide bool) (json.RawMessage, error) {
	return configJSON("", input, previous, hide)
}

func configJSON(module string, input, previous json.RawMessage, hide bool) (json.RawMessage, error) {
	decode := func(b []byte) (any, error) {
		var v map[string]any
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		if d.Decode(&v) != nil || v == nil || d.Decode(new(any)) != io.EOF {
			return nil, errInvalid
		}
		return v, nil
	}
	v, err := decode(input)
	if err != nil {
		return nil, err
	}
	var old any
	if len(previous) > 0 {
		old, err = decode(previous)
		if err != nil {
			return nil, err
		}
	}
	scope := configFields
	if module == "traffic" {
		scope = trafficRoot
	}
	if err = filterSecrets(v, old, hide, 0, scope); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

// Corrupt settings fail closed per module. Never overwrite the unreadable
// record on startup or let a bad optional module take down traffic collection.
func openSettings(dir string, r *Runtime) *settings {
	c := &settings{write: writePrivate, dir: dir, runtime: r, values: map[string]json.RawMessage{}, revisions: map[string]string{}}
	for _, key := range r.order {
		m := r.modules[key]
		if m.Validate == nil {
			continue
		}
		data, err := readPrivate(filepath.Join(dir, key+".json"), maxConfig+128)
		var rec privateRecord
		if os.IsNotExist(err) {
			err = nil
			rec.Data = json.RawMessage("{}")
		} else if err == nil {
			if !uniqueJSON(data) || decodeArgs(data, &rec) != nil || rec.Version != 1 {
				err = errInvalid
			}
		}
		// Strip retired fields only from saved records. API writes still
		// pass the strict validator and cannot reactivate old schedules.
		migrated := false
		if key == "quality" && err == nil {
			var fields map[string]json.RawMessage
			if json.Unmarshal(rec.Data, &fields) == nil && fields["speed"] != nil {
				delete(fields, "speed")
				rec.Data, err = json.Marshal(fields)
				migrated = true
			}
		}
		var value any
		if err == nil {
			value, err = m.Validate(rec.Data)
		}
		if err != nil {
			migrated = false
			r.Emit("system.config", key, "无法载入模块设置，已使用安全默认值", "warning")
			value, err = m.Validate(json.RawMessage("{}"))
			if err != nil {
				continue
			}
		}
		canonical, err := json.Marshal(value)
		if err != nil || len(canonical) > maxConfig {
			continue
		}
		if migrated {
			disk, encodeErr := json.Marshal(privateRecord{1, canonical})
			if encodeErr != nil || c.write(filepath.Join(dir, key+".json"), disk) != nil {
				r.Emit("system.storage", key, "已停用旧测速设置，清理配置文件失败，请检查存储空间和权限", "warning")
			}
		}
		c.values[key] = canonical
		c.revisions[key] = configNonce()
		if m.Apply != nil {
			m.Apply(r, value)
		}
	}
	return c
}

type configVersion string

func (v *configVersion) UnmarshalJSON(raw []byte) error {
	if len(raw) == 0 || raw[0] != '"' {
		return errInvalid
	}
	return json.Unmarshal(raw, (*string)(v))
}

type configRequest struct {
	Module   string          `json:"module"`
	Config   json.RawMessage `json:"config,omitempty"`
	Revision configVersion   `json:"revision,omitempty"`
}

// Revision IDs are local to one process and convey nothing about secrets.
func configNonce() string {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(nonce[:])
}

// Configuration bytes are immutable once published. A reader can use the
// previous record while flash sync is in progress without waiting on I/O.
func (c *settings) record(ctx context.Context, module string) (json.RawMessage, string, error) {
	if err := acquireUntil(ctx, c.mu.TryRLock); err != nil {
		return nil, "", err
	}
	defer c.mu.RUnlock()
	return c.values[module], c.revisions[module], nil
}

func needsRevision(obj any) bool {
	switch v := obj.(type) {
	case []any:
		for _, x := range v {
			if needsRevision(x) {
				return true
			}
		}
	case map[string]any:
		for k, x := range v {
			if strings.EqualFold(k, "cleanup") && x == true || needsRevision(x) {
				return true
			}
		}
	case string:
		return v == mask
	}
	return false
}

func (c *settings) handle(write bool, args json.RawMessage) (any, error) {
	return c.handleContext(context.Background(), write, args)
}

func (c *settings) handleContext(ctx context.Context, write bool, args json.RawMessage) (any, error) {
	var req configRequest
	if write && !uniqueJSON(args) || decodeArgs(args, &req) != nil || write != (len(req.Config) > 0) {
		return nil, errInvalid
	}
	m, ok := c.runtime.modules[req.Module]
	if !ok || m.Validate == nil {
		return nil, errInvalid
	}
	if write {
		if err := queryLock(ctx, &c.writer); err != nil {
			return nil, err
		}
		defer c.writer.Unlock()
	}
	current, revision, err := c.record(ctx, req.Module)
	if err != nil {
		return nil, err
	}
	if write {
		if req.Revision != "" && string(req.Revision) != revision {
			return nil, errors.New("config_changed")
		}
		if len(req.Config) > maxConfig {
			return nil, errInvalid
		}
		clear, err := configJSON(req.Module, req.Config, current, false)
		if err != nil {
			return nil, err
		}
		if req.Revision == "" && (req.Module == "alerts" || req.Module == "quality" || req.Module == "integrations") {
			var raw any
			if json.Unmarshal(req.Config, &raw) != nil || needsRevision(raw) {
				return nil, errors.New("config_changed")
			}
		}
		value, err := m.Validate(clear)
		if err != nil {
			return nil, err
		}
		// Never let an unversioned probe editor introduce or erase consent
		// for unattended traffic. Older probe-only clients still work.
		if next, ok := value.(qualityConfig); ok && req.Revision == "" {
			var old qualityConfig
			if json.Unmarshal(current, &old) != nil || old.Schedule != nil || next.Schedule != nil {
				return nil, errors.New("config_changed")
			}
		}
		if m.CheckChange != nil {
			if err = m.CheckChange(current, value); err != nil {
				return nil, err
			}
		}
		buf, err := json.Marshal(value)
		if err != nil || len(buf) > maxConfig {
			return nil, errInvalid
		}
		if _, err = configJSON(req.Module, buf, nil, true); err != nil {
			return nil, err
		}
		if !bytes.Equal(current, buf) {
			revision = configNonce()
			if revision == "" {
				return nil, errors.New("unavailable")
			}
			disk, err := json.Marshal(privateRecord{1, buf})
			if err != nil {
				return nil, errInvalid
			}
			persist := c.write(filepath.Join(c.dir, req.Module+".json"), disk)
			if persist != nil && !errors.Is(persist, errSync) {
				return nil, errors.New("config_write_failed")
			}
			current = buf
			c.mu.Lock()
			defer c.mu.Unlock()
			c.values[req.Module] = buf
			c.revisions[req.Module] = revision
			if m.Apply != nil {
				m.Apply(c.runtime, value)
			}
			if persist != nil {
				c.runtime.Emit("system.storage", req.Module, "设置已生效，目录同步失败，重启后请核对", "warning")
				return nil, errSync
			}
		}
	}
	if len(current) == 0 {
		return nil, errors.New("module_unavailable")
	}
	public, err := configJSON(req.Module, current, nil, true)
	if err != nil {
		return nil, err
	}
	return map[string]any{"config": public, "revision": revision}, nil
}

// The state files contain no module preferences or notification credentials.
// Gzip checks the complete stream, including its trailer, on every restore.
type stateStore struct {
	dir            string
	mu             sync.Mutex
	saved          map[string][sha256.Size]byte
	restoredCursor uint64
}

func (ss *stateStore) write(key string, value any) error {
	data, err := json.Marshal(value)
	if err != nil || len(data) > maxModuleState {
		return errors.New("state_too_large")
	}
	return ss.writeBytes(key, data)
}

func (ss *stateStore) writeBytes(key string, data []byte) error {
	var buf bytes.Buffer
	var err error
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err = json.NewEncoder(gz).Encode(privateRecord{1, data}); err != nil {
		return err
	}
	if err = gz.Close(); err != nil {
		return err
	}
	path := filepath.Join(ss.dir, key+".state.gz")
	digest := sha256.Sum256(buf.Bytes())
	if ss.saved == nil {
		ss.saved = make(map[string][sha256.Size]byte)
	}
	if previous, ok := ss.saved[key]; !ok || previous == digest {
		// In-memory identity cannot prove the file still exists. Read only
		// for a possible skipped write, including the first save after boot.
		onDisk, e := readPrivate(path, maxModuleState+4096)
		if e != nil && !os.IsNotExist(e) {
			return e
		}
		if bytes.Equal(buf.Bytes(), onDisk) {
			ss.saved[key] = digest
			return nil
		}
	}
	if err = writePrivate(path, buf.Bytes()); err != nil {
		return err
	}
	ss.saved[key] = digest
	return nil
}

func (ss *stateStore) read(key string) (json.RawMessage, error) {
	data, err := readPrivate(filepath.Join(ss.dir, key+".state.gz"), maxModuleState+4096)
	if err != nil {
		return nil, err
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	buf, err := io.ReadAll(io.LimitReader(gz, maxModuleState+129))
	var rec privateRecord
	if err != nil || len(buf) > maxModuleState+128 || decodeArgs(buf, &rec) != nil || rec.Version != 1 {
		return nil, errors.New("state_damaged")
	}
	return rec.Data, nil
}

func (ss *stateStore) save(r *Runtime, only string) error {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	var failed []string
	for _, key := range r.order {
		if only != "" && key != only {
			continue
		}
		if fn := r.modules[key].Snapshot; fn != nil {
			if err := ss.saveModule(key, fn()); err != nil {
				failed = append(failed, key)
			}
		}
	}
	if only == "" {
		if err := ss.write("events", r.Events()); err != nil {
			failed = append(failed, "events")
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("state save failed for %s", strings.Join(failed, ","))
	}
	return nil
}

func (ss *stateStore) load(r *Runtime) {
	// Called once before the service starts. Skip damaged modules independently.
	ss.restoredCursor = 0
	var failed []string
	keys := append([]string{"events"}, r.order...)
	for _, key := range keys {
		fn := r.modules[key].Restore
		if key != "events" && fn == nil {
			continue
		}
		data, err := ss.read(key)
		if os.IsNotExist(err) {
			continue
		}
		if err == nil && key == "events" {
			var events []Event
			if err = json.Unmarshal(data, &events); err == nil {
				if !validEvents(events) {
					err = errInvalid
				} else if len(events) > 0 {
					r.events = events
					r.seq = events[len(events)-1].ID
					ss.restoredCursor = r.seq
				}
			}
		} else if err == nil {
			var badExtra bool
			badExtra, err = ss.loadModule(key, data, fn)
			if badExtra {
				failed = append(failed, key+"-extra")
				ss.isolate(key + "-extra")
			}
		}
		if err != nil {
			failed = append(failed, key)
			ss.isolate(key)
		}
	}
	for _, key := range failed {
		r.Emit("system.storage", key, "状态文件损坏或版本未知，已跳过", "warning")
	}
}

func validEvents(events []Event) bool {
	var prev uint64
	if len(events) > 256 {
		return false
	}
	for _, e := range events {
		if e.ID <= prev || e.ID > 1<<53-1<<20 || e.At < 0 || len(e.Kind) > 256 || len(e.Key) > 256 || len(e.Message) > 256 {
			return false
		}
		prev = e.ID
	}
	return true
}

// Use the same equivalence classes as encoding/json, including non-ASCII
// spellings of otherwise ASCII keys (for example the long form of s).
func foldJSONKey(name string) string {
	return strings.Map(func(r rune) rune {
		for {
			next := unicode.SimpleFold(r)
			if next <= r {
				return next
			}
			r = next
		}
	}, name)
}

// Inspect keys before Unmarshal or masking can erase repeated object members.
// Decode escapes first and reject case aliases accepted by Go struct matching.
func uniqueJSON(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var take func(int) bool
	take = func(depth int) bool {
		if depth > 24 {
			return false
		}
		t, err := d.Token()
		if err != nil {
			return false
		}
		sep, ok := t.(json.Delim)
		if !ok {
			return true
		}
		if sep != '{' && sep != '[' {
			return false
		}
		keys := make(map[string]bool)
		for d.More() {
			if sep == '{' {
				k, err := d.Token()
				name, ok := k.(string)
				if err != nil || !ok {
					return false
				}
				name = foldJSONKey(name)
				if keys[name] {
					return false
				}
				keys[name] = true
			}
			if !take(depth + 1) {
				return false
			}
		}
		_, err = d.Token()
		return err == nil
	}
	if !take(0) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}
