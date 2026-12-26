package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const upgradeDir = ".wrtflow-v2"

type archiveOrigin struct {
	Version int    `json:"version"`
	Source  string `json:"source"`
	Bytes   int64  `json:"bytes"`
}

func legacyStamp(files []segment) (archiveOrigin, error) {
	h := sha256.New()
	var total int64
	for _, f := range files {
		st, err := os.Lstat(f.path)
		if err != nil {
			return archiveOrigin{}, err
		}
		if !st.Mode().IsRegular() {
			return archiveOrigin{}, errInvalid
		}
		fmt.Fprintln(h, filepath.Base(f.path), st.Size(), st.ModTime().UnixNano())
		total += f.bytes
	}
	return archiveOrigin{1, hex.EncodeToString(h.Sum(nil)), total}, nil
}

func (d *diskWorker) prepare() error {
	if d.prepared {
		return nil
	}
	source := d.store
	files, err := source.files()
	if err != nil {
		return err
	}
	dst := filepath.Join(source.dir, upgradeDir)
	active := filepath.Join(dst, "wrtflow")
	existing, err := os.Lstat(dst)
	switch {
	case os.IsNotExist(err):
		// A directory created by a fresh installation uses the configured path
		// directly. Only an actual v1 installation requires an upgrade transaction.
		legacy := false
		for i := len(files) - 1; i >= 0; i-- {
			a, e := readArchive(files[i])
			if e == nil {
				legacy = a.Version == 1
				break
			}
		}
		if !legacy {
			d.prepared = true
			return nil
		}
		if err = source.seedUpgrade(dst, files); err != nil {
			return err
		}
	case err != nil:
		return err
	case !existing.IsDir():
		return errors.New("invalid_migration_path")
	}
	st, err := os.Lstat(active)
	if err != nil || !st.IsDir() {
		return errors.New("invalid_migration_directory")
	}
	var origin archiveOrigin
	data, err := readPrivate(filepath.Join(dst, "origin.json"), 1024)
	if err != nil || decodeArgs(data, &origin) != nil || origin.Version != 1 || len(origin.Source) != 64 {
		return errors.New("invalid_migration_receipt")
	}
	stamp, err := legacyStamp(files)
	if err != nil {
		return err
	}
	next := &Store{dir: active, identity: st, mountPoint: source.expectedMount(), mountID: source.mountID, limit: source.limit}
	if err = next.check(); err != nil {
		return err
	}
	d.store = next
	d.prepared = true
	d.mu.Lock()
	d.status.Path = active
	d.status.LegacyBytes = stamp.Bytes
	d.status.LegacyChanged = origin.Source != stamp.Source
	d.mu.Unlock()
	if origin.Source != stamp.Source {
		d.r.Emit("system.migration", "", "旧版历史在升级后有变化，已分开保留，请核对回滚时段", "warning")
		d.r.SetSignals("migration", map[string]float64{"diverged": 1})
	} else {
		d.r.SetSignals("migration", map[string]float64{"legacyBytes": float64(stamp.Bytes)})
	}
	return nil
}

// Both versions always replace entire segments with rename. Hard links keep
// old bytes intact when a new segment is installed, at low flash write cost.
func (s *Store) seedUpgrade(dst string, files []segment) error {
	original, err := legacyStamp(files)
	if err != nil {
		return err
	}
	staging, err := os.MkdirTemp(s.dir, ".upgrade-")
	if err != nil {
		return err
	}
	defer func() {
		if s.check() == nil {
			_ = os.RemoveAll(staging)
		}
	}()
	active := filepath.Join(staging, "wrtflow")
	if err = os.Mkdir(active, 0700); err != nil {
		return err
	}
	copyMode := false
	for _, f := range files {
		to := filepath.Join(active, filepath.Base(f.path))
		if !copyMode && os.Link(f.path, to) == nil {
			continue
		}
		if !copyMode {
			if err = freeSpace(s.dir, s.usage); err != nil {
				return err
			}
			copyMode = true
		}
		out, e := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		if e = copyDurable(f.path, out, 17*MiB); e != nil {
			return e
		}
	}
	if err = syncDirectory(active); err != nil {
		return err
	}
	receipt, err := json.Marshal(original)
	if err != nil {
		return err
	}
	if err = writePrivate(filepath.Join(staging, "origin.json"), receipt); err != nil {
		return err
	}
	if err = s.check(); err != nil {
		return err
	}
	current, err := s.files()
	if err != nil {
		return err
	}
	check, err := legacyStamp(current)
	if err != nil || check != original {
		return errors.New("legacy_history_changed")
	}
	if err = os.Rename(staging, dst); err != nil {
		return err
	}
	return syncDirectory(s.dir)
}
