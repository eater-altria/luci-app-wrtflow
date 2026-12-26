package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// r1 strictly checks each module schema. Its primary file remains complete
// without the optional evidence. A failed write, a downgrade or restoration
// of just one file must never bind extra observations to an unrelated base.
type stateEvidence struct {
	Base     string          `json:"base"`
	Evidence json.RawMessage `json:"evidence"`
}

func stateDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (ss *stateStore) saveModule(key string, state any) error {
	var base, extra any
	switch v := state.(type) {
	case map[string]deviceRecord:
		if key != "devices" {
			return errInvalid
		}
		base, extra = splitDeviceState(v)
	case qualityHistory:
		if key != "quality" {
			return errInvalid
		}
		base, extra = splitQualityState(v)
	default:
		return ss.write(key, state)
	}
	data, err := json.Marshal(base)
	if err != nil || len(data) > maxModuleState {
		return errors.New("state_too_large")
	}
	name := key + "-extra"
	var evidence []byte
	if extra != nil {
		raw, e := json.Marshal(extra)
		if e != nil {
			return e
		}
		evidence, e = json.Marshal(stateEvidence{Base: stateDigest(data), Evidence: raw})
		if e != nil || len(evidence) > maxModuleState {
			return errors.New("state_too_large")
		}
	}
	// The base is authoritative. A short write never replaces it with an
	// invalid file. A new base without its supplement can always be opened.
	if err = ss.writeBytes(key, data); err != nil {
		return err
	}
	if extra != nil {
		return ss.writeBytes(name, evidence)
	}
	// If all extra evidence was cleared while the base stayed identical,
	// do not let an older supplement reappear on the next restart.
	path := filepath.Join(ss.dir, name+".state.gz")
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		delete(ss.saved, name)
		return nil
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errInvalid
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	delete(ss.saved, name)
	return syncDirectory(ss.dir)
}

func (rec stateEvidence) valid() bool {
	if len(rec.Base) != sha256.Size*2 || len(rec.Evidence) == 0 {
		return false
	}
	_, err := hex.DecodeString(rec.Base)
	return err == nil
}

func (ss *stateStore) isolate(key string) {
	source := filepath.Join(ss.dir, key+".state.gz")
	// Retain one bounded quarantine per key. Do not follow a symlink.
	if st, e := os.Lstat(source); e == nil && st.Mode().IsRegular() {
		_ = os.Rename(source, source+".damaged")
	}
	delete(ss.saved, key)
}

// loadModule returns an independent flag for rejected supplemental evidence.
// Restore functions validate a private candidate before installing it.
func (ss *stateStore) loadModule(key string, base json.RawMessage, restore func(json.RawMessage) error) (bool, error) {
	var join func(json.RawMessage, json.RawMessage) (json.RawMessage, error)
	switch key {
	case "devices":
		join = joinDeviceState
	case "quality":
		join = joinQualityState
	default:
		return false, restore(base)
	}
	raw, err := ss.read(key + "-extra")
	if os.IsNotExist(err) {
		return false, restore(base)
	}
	var rec stateEvidence
	if err == nil && decodeArgs(raw, &rec) == nil && rec.valid() {
		if rec.Base != stateDigest(base) {
			// An earlier revision may have saved fresher core observations.
			// Leave the old supplement untouched until a successful save.
			return false, restore(base)
		}
		if merged, e := join(base, rec.Evidence); e == nil && len(merged) <= maxModuleState && restore(merged) == nil {
			return false, nil
		}
	}
	// Even a malformed supplement must not quarantine a readable base.
	return true, restore(base)
}
