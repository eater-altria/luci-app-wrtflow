package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
)

var isolationName = regexp.MustCompile(`^\.damaged-[0-9]+$`)

// Bind a pending move to both directories and the actual bad file. Rename
// preserves inode, mtime and contents but can change ctime.
func (s *Store) isolationEvidence(dir, path string, before os.FileInfo) (string, error) {
	if err := s.check(); err != nil {
		return "", err
	}
	target, err := migrationDir(dir)
	if err != nil {
		return "", err
	}
	file, err := os.Lstat(path)
	if err != nil || !file.Mode().IsRegular() || before != nil && (!os.SameFile(file, before) || file.Size() != before.Size() || !file.ModTime().Equal(before.ModTime())) {
		return "", errMigrationReceipt
	}
	sum, err := migrationDigest(path, 17*MiB)
	if err != nil {
		return "", err
	}
	id := func(st os.FileInfo) string {
		x := st.Sys().(*syscall.Stat_t)
		return fmt.Sprintf("%d/%d", x.Dev, x.Ino)
	}
	return migrationHash([]byte(fmt.Sprintf("%s:%s:%s:%d:%d:%s", id(s.identity), id(target), id(file), file.Size(), file.ModTime().UnixNano(), sum))), nil
}

// Record intent only for the last segment. Never grant empty permission
// until its exact destination has been verified and both parents synced.
func (s *Store) beginIsolation(f segment, dir string, before os.FileInfo) error {
	if s.migration == nil {
		return nil
	}
	probe := *s
	files, err := probe.files()
	if err != nil {
		return err
	}
	if len(files) > 1 {
		return nil
	}
	if len(files) != 1 || files[0].path != f.path || s.migration.proof.Isolation != "" {
		return errMigrationReceipt
	}
	p := s.migration.proof
	p.Isolation = filepath.Base(dir)
	p.Segment = filepath.Base(f.path)
	p.Empty = false
	p.Evidence, err = s.isolationEvidence(dir, f.path, before)
	if err != nil {
		return err
	}
	if err = syncDirectory(s.dir); err != nil {
		return err
	}
	if err = s.advanceProof(p); err != nil {
		// A private rename can succeed before its parent sync fails.
		// Keep that exact pending intent reachable on a same-process retry.
		p.Generation++
		if actual, e := readMigrationProof(s.migration.path); e == nil && actual == p {
			s.migration.proof = p
		}
	}
	return err
}

func (s *Store) resumeIsolation() error {
	if s.migration == nil || s.migration.proof.Isolation == "" {
		return nil
	}
	p := s.migration.proof
	dir := filepath.Join(s.dir, p.Isolation)
	dst := filepath.Join(dir, p.Segment)
	probe := *s
	files, err := probe.files()
	if err != nil {
		return err
	}
	if _, err = migrationDir(dir); err != nil {
		return err
	}
	switch {
	case len(files) == 0:
		digest, e := s.isolationEvidence(dir, dst, nil)
		if e != nil || digest != p.Evidence {
			return errMigrationReceipt
		}
		if err = syncDirectory(dir); err != nil {
			return err
		}
		if err = s.syncHistory(); err != nil {
			return err
		}
		// A removable directory can change while sync is in progress.
		if digest, e = s.isolationEvidence(dir, dst, nil); e != nil || digest != p.Evidence {
			return errMigrationReceipt
		}
		if fs, e := probe.files(); e != nil || len(fs) != 0 {
			return errMigrationReceipt
		}
		s.damaged = true
		p.Empty = true
	case len(files) == 1 && filepath.Base(files[0].path) == p.Segment:
		// Interrupted before rename. Cancel only with the original still
		// present, then let ordinary validation classify the file again.
		if _, e := os.Lstat(dst); !os.IsNotExist(e) {
			return errMigrationReceipt
		}
		digest, e := s.isolationEvidence(dir, files[0].path, nil)
		if e != nil || digest != p.Evidence {
			return errMigrationReceipt
		}
	default:
		return errMigrationReceipt
	}
	p.Isolation, p.Segment, p.Evidence = "", "", ""
	if err = s.advanceProof(p); err != nil {
		return err
	}
	if !p.Empty {
		_ = os.Remove(dir)
	}
	return nil
}
