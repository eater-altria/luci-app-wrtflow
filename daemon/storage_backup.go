package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
)

var backupName = regexp.MustCompile(`^wrtflow-[0-9]+-[0-9]+\.wfb$`)
var invalidBackup = errors.New("invalid backup")

const journal = ".restore.wfb"
const maxBackupFiles = 16384

var errStorageReserve = errors.New("storage reserve reached")

func freeSpace(dir string, n int64) error {
	var fs syscall.Statfs_t
	if err := syscall.Statfs(dir, &fs); err != nil {
		return err
	}
	if uint64(fs.Bavail)*uint64(fs.Bsize) < uint64(n+reserve) {
		return errStorageReserve
	}
	return nil
}
func regular(path string) (*os.File, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, invalidBackup
	}
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}
func sealed(f *os.File) error {
	err := f.Sync()
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// WFB1, segment count, then fixed 16-byte filenames, compressed lengths
// and gzip streams. SHA-256 covers header, names, sizes and contents.
func (s *Store) backup(dest string, now int64) (string, error) {
	return s.writeBackup(dest, now, false)
}

func (s *Store) writeBackup(dest string, now int64, rollback bool) (string, error) {
	if dest == "" {
		dest = s.dir
	}
	if dest != s.dir && !validStorage(dest) {
		return "", invalidBackup
	}
	target := s
	if dest != s.dir {
		if s.external == nil || s.external.dir != dest || s.external.mountPoint != s.backupMountPoint {
			s.external = &Store{dir: dest, mountPoint: s.backupMountPoint}
		}
		target = s.external
	}
	files, err := s.files()
	if err != nil {
		return "", err
	}
	if err = target.check(); err != nil {
		return "", err
	}
	if target != s {
		if err = target.cleanPending(true); err != nil {
			return "", err
		}
	}
	slots := 1
	if target == s && !rollback {
		// Leave room for the next atomic archive replacement. A restore
		// already accounted for this in its journal and staging slots.
		slots++
	}
	if err = target.reserveBackupEntries(slots, true); err != nil {
		return "", err
	}
	if err = freeSpace(dest, s.usage+int64(len(files))*20+4096); err != nil {
		return "", err
	}
	out, err := os.CreateTemp(dest, fmt.Sprintf("wrtflow-%d-*.pending", now))
	if err != nil {
		return "", err
	}
	defer os.Remove(out.Name())
	defer out.Close()
	hash := sha256.New()
	w := io.MultiWriter(out, hash)
	if _, err = io.WriteString(w, "WFB1"); err != nil {
		return "", err
	}
	if err = binary.Write(w, binary.BigEndian, uint32(len(files))); err != nil {
		return "", err
	}
	for _, f := range files {
		if _, err = readArchive(f); err != nil {
			return "", err
		}
		if err = packSegment(w, f); err != nil {
			return "", err
		}
	}
	if _, err = out.Write(hash.Sum(nil)); err != nil {
		return "", err
	}
	if err = sealed(out); err != nil {
		return "", err
	}
	if err = target.check(); err != nil {
		return "", err
	}
	path := out.Name()[:len(out.Name())-len(".pending")] + ".wfb"
	if err = verifyDigest(out.Name()); err != nil {
		return "", err
	}
	if _, err = os.Lstat(path); !os.IsNotExist(err) {
		return "", invalidBackup
	}
	if err = target.check(); err != nil {
		return "", err
	}
	if err = os.Rename(out.Name(), path); err != nil {
		return "", err
	}
	return path, syncDirectory(dest)
}

// Every transient name must fit the inventory on the next cold start.
// Unlike a segment, a backup does not use a slot in maxSegmentFiles.
func (s *Store) reserveBackupEntries(slots int, publishing bool) error {
	budget := maxStorageEntries - slots
	backups := 0
	return scanStorage(s.dir, &budget, func(e os.DirEntry) error {
		if publishing && e.Type().IsRegular() && backupName.MatchString(e.Name()) {
			backups++
			if backups >= maxBackupFiles {
				return errors.New("backup_directory_limit")
			}
		}
		return nil
	})
}
func packSegment(w io.Writer, f segment) error {
	in, err := regular(f.path)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if st.Size() > 17*MiB {
		return invalidBackup
	}
	if _, err = io.WriteString(w, filepath.Base(f.path)); err != nil {
		return err
	}
	if err = binary.Write(w, binary.BigEndian, uint32(st.Size())); err != nil {
		return err
	}
	_, err = io.CopyN(w, in, st.Size())
	return err
}
func verifyDigest(path string) error {
	in, err := regular(path)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if st.Size() < 40 {
		return invalidBackup
	}
	hash := sha256.New()
	if _, err = io.CopyN(hash, in, st.Size()-sha256.Size); err != nil {
		return err
	}
	var digest [sha256.Size]byte
	if _, err = io.ReadFull(in, digest[:]); err != nil || !bytes.Equal(hash.Sum(nil), digest[:]) {
		return invalidBackup
	}
	return nil
}
func copyDurable(path string, out *os.File, limit int64) error {
	defer out.Close()
	in, err := regular(path)
	if err != nil {
		return err
	}
	defer in.Close()
	n, err := io.Copy(out, io.LimitReader(in, limit+1))
	if err != nil {
		return err
	}
	if n > limit {
		return invalidBackup
	}
	return sealed(out)
}

func (s *Store) unpack(path, dir string, now int64) error {
	if err := verifyDigest(path); err != nil {
		return err
	}
	in, err := regular(path)
	if err != nil {
		return err
	}
	defer in.Close()
	var magic [4]byte
	var count uint32
	if _, err = io.ReadFull(in, magic[:]); err != nil || string(magic[:]) != "WFB1" || binary.Read(in, binary.BigEndian, &count) != nil || count > maxSegmentFiles || int64(count) > s.limit/4096 {
		return invalidBackup
	}
	var usage int64
	for i := uint32(0); i < count; i++ {
		var name [16]byte
		var size uint32
		if _, err = io.ReadFull(in, name[:]); err != nil || !segmentName.Match(name[:]) || binary.Read(in, binary.BigEndian, &size) != nil || size == 0 || size > 17*MiB {
			return invalidBackup
		}
		usage += (int64(size) + 4095) / 4096 * 4096
		if usage > s.limit {
			return invalidBackup
		}
		if err = freeSpace(dir, int64(size)); err != nil {
			return err
		}
		file, err := os.OpenFile(filepath.Join(dir, string(name[:])), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = io.CopyN(file, in, int64(size))
		closeErr := sealed(file)
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	if tail, err := io.ReadAll(io.LimitReader(in, 33)); err != nil || len(tail) != 32 {
		return invalidBackup
	}
	tmp := s.stageStore(dir)
	files, err := tmp.files()
	if err != nil {
		return err
	}
	if len(files) != int(count) {
		return invalidBackup
	}
	if err = validateSources(files, func(a storedArchive) error {
		if a.Frames[len(a.Frames)-1].End > now {
			return invalidBackup
		}
		return nil
	}); err != nil {
		return err
	}
	// Exercise the real loader before publishing the journal or replacing
	// any active file. Validation above also covers expired observations.
	days := int(s.retention / day)
	if days == 0 {
		days = 90
	}
	trial := newHistory(days)
	trial.setBudget(s.readings, s.frames)
	if err = tmp.load(trial, now); err != nil {
		return err
	}
	if tmp.damaged {
		return invalidBackup
	}
	return nil
}

func (s *Store) restore(path string, now int64) (*History, error) {
	return s.restoreReference(path, now, "")
}

func (s *Store) restoreReference(path string, now int64, ref string) (*History, error) {
	dir := filepath.Dir(path)
	if filepath.Clean(path) != path || !backupName.MatchString(filepath.Base(path)) || dir != s.dir && !validStorage(dir) {
		return nil, invalidBackup
	}
	if err := s.check(); err != nil {
		return nil, err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	source := &Store{dir: dir, identity: st, mountPoint: s.backupMountPoint}
	if dir == s.dir {
		source = s
	} else if s.external != nil && s.external.dir == dir && s.external.mountPoint == s.backupMountPoint {
		source = s.external
	}
	if err = source.check(); err != nil {
		return nil, err
	}
	pending := filepath.Join(s.dir, journal)
	if _, err = os.Lstat(pending); !os.IsNotExist(err) {
		return nil, errors.New("restore pending")
	}
	src, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	// Private copy (later journal), staging directory and rollback backup.
	if err = s.reserveBackupEntries(3, false); err != nil {
		return nil, err
	}
	if err = freeSpace(s.dir, src.Size()); err != nil {
		return nil, err
	}
	out, err := os.CreateTemp(s.dir, ".pending-")
	if err != nil {
		return nil, err
	}
	defer os.Remove(out.Name())
	if err = copyDurable(path, out, s.limit+s.limit/4096*20+40); err != nil {
		return nil, err
	}
	// Check the private copy, closing the gap between confirmation and
	// opening a source on removable or shared storage.
	if ref != "" && ref != sourceRef(dir, src, out.Name(), false) {
		return nil, errors.New("backup_changed")
	}
	stage, err := os.MkdirTemp(s.dir, ".stage-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(stage)
	if err = s.unpack(out.Name(), stage, now); err != nil {
		return nil, err
	}
	// Reserve expansion before committing the rollback copy or journal.
	// install removes obsolete names before introducing the replacement.
	next, err := s.stageStore(stage).files()
	if err != nil {
		return nil, err
	}
	current, err := s.files()
	if err != nil {
		return nil, err
	}
	if s.entryCount+1+max(0, len(next)-len(current)) > maxStorageEntries {
		return nil, errDirectoryLimit
	}
	if _, err = s.writeBackup("", now, true); err != nil {
		return nil, err
	}
	if err = os.Rename(out.Name(), pending); err != nil {
		return nil, err
	}
	if err = syncDirectory(s.dir); err != nil {
		return nil, err
	}
	if err = s.install(stage); err != nil {
		return nil, err
	}
	days := int(s.retention / day)
	if days == 0 {
		days = 90
	}
	h := newHistory(days)
	h.setBudget(s.readings, s.frames)
	s.damaged, s.pruned = false, false
	if err = s.load(h, now); err != nil {
		return nil, err
	}
	return h, nil
}

// Keep the complete checked journal until every rename and unlink is durable.
// Replaying after any prefix of this loop produces the same directory.
func (s *Store) install(stage string) error {
	current, err := s.files()
	if err != nil {
		return err
	}
	tmp := s.stageStore(stage)
	next, err := tmp.files()
	if err != nil {
		return err
	}
	if err = validateOverlaps(next); err != nil {
		return err
	}
	// The verified journal remains authoritative throughout installation.
	// Release obsolete names first so every crash prefix fits a cold scan.
	if len(next) > maxSegmentFiles || s.entryCount-len(current)+len(next) > maxStorageEntries {
		return errDirectoryLimit
	}
	keep := map[string]bool{}
	for _, f := range next {
		keep[filepath.Join(s.dir, filepath.Base(f.path))] = true
	}
	removed := false
	for _, f := range current {
		if !keep[f.path] {
			removed = true
			if err = os.Remove(f.path); err != nil {
				return err
			}
		}
	}
	if removed {
		if err = syncDirectory(s.dir); err != nil {
			return err
		}
	}
	for _, f := range next {
		path := filepath.Join(s.dir, filepath.Base(f.path))
		if err = os.Rename(f.path, path); err != nil {
			return err
		}
	}
	if err = syncDirectory(s.dir); err != nil {
		return err
	}
	if err = s.setMigrationEmpty(len(next) == 0); err != nil {
		return err
	}
	if err = os.Remove(filepath.Join(s.dir, journal)); err != nil {
		return err
	}
	return syncDirectory(s.dir)
}
func (s *Store) recoverRestore(now int64) error {
	path := filepath.Join(s.dir, journal)
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	if err := s.reserveBackupEntries(1, false); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(s.dir, ".stage-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err = s.unpack(path, stage, now); err != nil {
		return err
	}
	return s.install(stage)
}
