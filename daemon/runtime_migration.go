package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"syscall"
)

const upgradeDir = ".wrtflow-v2"

var (
	migrationScratch    = regexp.MustCompile(`^\.wrtflow-write-[0-9]+$`)
	errLegacyEmpty      = errors.New("legacy_empty_recovery_required")
	errMigrationPath    = errors.New("invalid_migration_path")
	errMigrationReceipt = errors.New("invalid_migration_receipt")
	errMigrationSource  = errors.New("legacy_history_changed")
)

type migrationManifest struct {
	Digest     string `json:"digest"`
	Count      int    `json:"count"`
	Bytes      int64  `json:"bytes"`
	EmptyFiles int    `json:"emptyFiles,omitempty"`
}

type archiveOrigin struct {
	Version int               `json:"version"`
	ID      string            `json:"id"`
	Source  migrationManifest `json:"source"`
	Journal string            `json:"journal,omitempty"`
	Seed    migrationManifest `json:"seed"`
}

// A receipt on a removable volume alone cannot authorize a switch. This
// record lives with the daemon's private state, keyed by configured path.
type migrationProof struct {
	ID         string `json:"id"`
	Receipt    string `json:"receipt,omitempty"`
	Committed  bool   `json:"committed"`
	Generation uint64 `json:"generation,omitempty"`
	Empty      bool   `json:"empty,omitempty"`
	Isolation  string `json:"isolation,omitempty"`
	Segment    string `json:"segment,omitempty"`
	Evidence   string `json:"evidence,omitempty"`
}

func migrationHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func validMigrationHash(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size && hex.EncodeToString(b) == s
}
func (m migrationManifest) valid() bool {
	if m.EmptyFiles < 0 || m.EmptyFiles > m.Count {
		return false
	}
	if m.Count == 0 {
		return m.Bytes == 0 && m.Digest == migrationHash(nil)
	}
	// Fixed-width ten-digit names have fewer than 10^8 aligned slots.
	return m.Count > 0 && m.Count < 100000000 && validMigrationHash(m.Digest) && m.Bytes%4096 == 0 &&
		m.Bytes >= 4096*int64(m.Count-m.EmptyFiles) && m.Bytes <= 17*MiB*int64(m.Count-m.EmptyFiles)
}

func migrationDigest(path string, limit int64) (string, error) {
	f, err := regular(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() < 0 || info.Size() > limit {
		return "", errMigrationPath
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, limit+1))
	if err != nil {
		return "", err
	}
	now, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, now) || n != info.Size() || now.Size() != n || !now.ModTime().Equal(info.ModTime()) {
		return "", errMigrationSource
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func legacyStamp(files []segment) (migrationManifest, error) {
	h := sha256.New()
	var total int64
	var empty int
	for _, f := range files {
		digest, err := migrationDigest(f.path, 17*MiB)
		if err != nil {
			return migrationManifest{}, err
		}
		fmt.Fprintln(h, filepath.Base(f.path), digest)
		total += f.bytes
		if f.bytes == 0 {
			empty++
		}
	}
	return migrationManifest{hex.EncodeToString(h.Sum(nil)), len(files), total, empty}, nil
}

func migrationJournal(dir string, limit int64) (string, error) {
	path := filepath.Join(dir, journal)
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return migrationDigest(path, limit+limit/4096*20+40)
}

func migrationOwned(st os.FileInfo) bool {
	stat, ok := st.Sys().(*syscall.Stat_t)
	return ok && uint64(stat.Uid) == uint64(os.Geteuid()) && st.Mode().Perm()&0022 == 0
}

func migrationDir(path string) (os.FileInfo, error) {
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() || !migrationOwned(st) {
		return nil, errMigrationPath
	}
	return st, nil
}

// On OpenWrt anchor creation, removal and publication to an open directory.
// Other platforms still check the directory identity at transaction boundaries.
func migrationRoot(s *Store) (*os.File, string, error) {
	if err := s.check(); err != nil {
		return nil, "", err
	}
	dir, err := os.OpenFile(s.dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, "", err
	}
	info, err := dir.Stat()
	if err != nil || !os.SameFile(info, s.identity) || !migrationOwned(info) {
		dir.Close()
		return nil, "", errMigrationPath
	}
	root := s.dir
	if runtime.GOOS == "linux" {
		root = fmt.Sprintf("/proc/self/fd/%d", dir.Fd())
		if st, e := os.Stat(root); e != nil || !os.SameFile(info, st) {
			dir.Close()
			return nil, "", errMigrationPath
		}
	}
	return dir, root, nil
}

func readMigrationProof(path string) (migrationProof, error) {
	var p migrationProof
	b, err := readPrivate(path, 1024)
	if os.IsNotExist(err) {
		return p, nil
	}
	if err != nil || decodeArgs(b, &p) != nil || !validMigrationHash(p.ID) || (p.Committed || p.Receipt != "") && !validMigrationHash(p.Receipt) {
		return p, errMigrationReceipt
	}
	if p.Isolation != "" || p.Segment != "" || p.Evidence != "" {
		if !p.Committed || p.Empty || p.Generation == 0 || !isolationName.MatchString(p.Isolation) || !segmentName.MatchString(p.Segment) || !validMigrationHash(p.Evidence) {
			return p, errMigrationReceipt
		}
	}
	return p, nil
}
func (p migrationProof) save(path string) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return writePrivate(path, b)
}

// The private proof is bound to the migration ID and signed-off seed.
// Empty permission is revoked by the first replacement segment.
type migrationState struct {
	path  string
	proof migrationProof
}

func (s *Store) setMigrationEmpty(empty bool) error {
	state := s.migration
	if state == nil {
		return nil
	}
	if state.proof.Isolation != "" {
		return errMigrationReceipt
	}
	if state.proof.Generation != 0 && state.proof.Empty == empty {
		return nil
	}
	next := state.proof
	next.Empty = empty
	return s.advanceProof(next)
}

func (s *Store) advanceProof(next migrationProof) error {
	state := s.migration
	if err := s.check(); err != nil {
		return err
	}
	current, err := readMigrationProof(state.path)
	if err != nil || !current.Committed || state.proof.Generation == ^uint64(0) {
		return errMigrationReceipt
	}
	next.Generation++
	switch current {
	case next:
		// A previous private rename succeeded before parent sync failed.
		err = syncDirectory(filepath.Dir(state.path))
	case state.proof:
		err = next.save(state.path)
	default:
		return errMigrationReceipt
	}
	if err != nil {
		return err
	}
	state.proof = next
	return nil
}

func (d *diskWorker) prepare() error {
	if d.prepared {
		return d.store.check()
	}
	err := d.prepareMigration()
	if err != nil {
		if errors.Is(err, errLegacyEmpty) {
			if d.r.Signals()["migration.recoveryRequired"] == 0 {
				d.r.Emit("system.migration", "recovery_required", "旧迁移凭证无法确认历史为何为空。已保留回滚目录，请核对并恢复已验证的备份。", "warning")
			}
			d.r.SetSignals("migration", map[string]float64{"failed": 1, "recoveryRequired": 1})
			return err
		}
		if d.r.Signals()["migration.failed"] == 0 {
			d.r.Emit("system.migration", "failed", "历史迁移未完成，请检查目录权限、恢复日志和迁移回执", "warning")
		}
		d.r.SetSignals("migration", map[string]float64{"failed": 1})
	}
	return err
}

// Inspect all readable rows before deciding whether the directory can
// be used in place. Corrupt rollback files travel in the sealed copy too.
// They may only be isolated after publication and private proof commit.
func (s *Store) inspectMigration(files []segment) (legacy, damaged bool, err error) {
	for len(files) > 0 {
		group := dayGroup(files)
		files = files[len(group):]

		err = validateInventory(group, func(f segment) (storedArchive, error) {
			a, st, e := inspectArchive(f)
			legacy = legacy || a.Version == 1
			if st != nil {
				damaged = true
				return storedArchive{}, errQuarantined
			}
			return a, e
		})
		if errors.Is(err, errDailyConflict) && group[0].width == day {
			// Read every file, including inputs following the first mismatch.
			// Migration only copies this set. Active isolation happens later.
			var bad, good []segment
			for _, f := range group {
				a, st, e := inspectArchive(f)
				legacy = legacy || a.Version == 1
				if st != nil {
					bad = append(bad, f)
				} else if e != nil {
					return legacy, damaged, e
				} else {
					good = append(good, f)
				}
			}
			if len(bad) == 0 && !legacy {
				if _, e := s.findDamaged(group); e == nil {
					damaged = true
					err = nil
				}
			}
			if len(bad) == 1 && damagedOverlap(good, bad[0]) == nil {
				damaged = true
				err = nil
			}
		}
		if err != nil {
			return
		}
	}
	return
}

// Reconcile the surviving sources, including expired days. A conflict,
// unsupported format, or device error still blocks startup.
func (s *Store) validateActive(files []segment) error {
	files, err := s.liveOverlaps(files)
	if err != nil {
		return err
	}
	if err := validateInventory(files, s.readLive); err != nil {
		return err
	}
	if !s.damaged {
		return nil
	}
	remaining, err := s.files()
	if err != nil {
		return err
	}
	return validateSources(remaining, nil)
}

func (d *diskWorker) prepareMigration() error {
	s := d.store
	s.limit = int64(d.options.Load().LimitMiB) * MiB
	dir, root, err := migrationRoot(s)
	if err != nil {
		return err
	}
	defer dir.Close()
	if _, err = migrationDir(d.state.dir); err != nil {
		return err
	}
	proofPath := filepath.Join(d.state.dir, "migration-"+migrationHash([]byte(s.dir))+".json")
	proof, err := readMigrationProof(proofPath)
	if err != nil {
		return err
	}
	dst := filepath.Join(root, upgradeDir)
	// A consumed journal may be larger than a subsequently reduced quota.
	// Its identity still needs to be checked even though it will not be replayed.
	pending, err := migrationJournal(root, 4096*MiB)
	if err != nil {
		return err
	}
	files, err := s.files()
	if err != nil {
		return err
	}
	_, err = os.Lstat(dst)
	if os.IsNotExist(err) {
		if proof.Committed {
			return errMigrationReceipt
		}
		if proof.ID != "" {
			if err = cleanupUpgrade(root, proof.ID); err != nil {
				return err
			}
		}
		// A restore supersedes all old segments. Otherwise classify the entire
		// directory before allowing in-place compaction or quota eviction.
		if pending == "" {
			if _, e := os.Lstat(filepath.Join(s.dir, conflictIntent)); e == nil {
				// The intent cannot authorize changes to a rollback source.
				// Defer repeatable format damage to per-day classification.
				// conflictInputs still requires every surviving member of
				// the pending group to decode and match its exact identity.
				for _, f := range files {
					a, bad, e := inspectArchive(f)
					if e != nil && bad == nil {
						return e
					}
					if a.Version != 2 && !(bad != nil && a.Version == 0) {
						return errMigrationReceipt
					}
				}
			}
			if err = s.resumeConflict(); err != nil {
				return err
			}
			files, err = s.files()
			if err != nil {
				return err
			}
			legacy, damaged, e := s.inspectMigration(files)
			if e != nil {
				return fmt.Errorf("migration_archive: %w", e)
			}
			if !legacy {
				if damaged {
					if e = s.validateActive(files); e != nil {
						return fmt.Errorf("migration_archive: %w", e)
					}
				}
				d.r.SetSignals("migration", nil)
				d.prepared = true
				return nil
			}
		}
		proof, err = s.seedUpgrade(root, proofPath, files, pending, d.r.now().Unix())
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if _, err = migrationDir(dst); err != nil {
		return err
	}
	active := filepath.Join(dst, "wrtflow")
	st, err := migrationDir(active)
	if err != nil {
		return err
	}
	var origin archiveOrigin
	data, err := readPrivate(filepath.Join(dst, "origin.json"), 2048)
	if err != nil || migrationHash(data) != proof.Receipt || decodeArgs(data, &origin) != nil || origin.Version != 2 || origin.ID != proof.ID ||
		!origin.Source.valid() || !origin.Seed.valid() || origin.Journal != "" && (origin.Seed.EmptyFiles != 0 || !validMigrationHash(origin.Journal)) ||
		origin.Journal == "" && (origin.Seed != origin.Source || origin.Source.Count == origin.Source.EmptyFiles) {
		return errMigrationReceipt
	}
	if pending != "" && pending != origin.Journal {
		return errors.New("migration_journal_changed")
	}
	marker, err := readPrivate(filepath.Join(active, ".migration-id"), 64)
	if err != nil || string(marker) != proof.ID {
		return errMigrationReceipt
	}
	next := s.stageStore(filepath.Join(s.dir, upgradeDir, "wrtflow"))
	next.identity = st
	next.limit = s.limit
	current, err := next.files()
	if err != nil {
		return err
	}
	// Once committed the active history evolves independently through saves,
	// compaction and restores. Only a pending publication must match exactly.
	validate := proof.Committed
	if !proof.Committed {
		actual, e := legacyStamp(current)
		if e != nil || actual != origin.Seed {
			return errMigrationReceipt
		}
		_, damaged, e := next.inspectMigration(current)
		if e != nil {
			return e
		}
		if err = dir.Sync(); err != nil {
			return err
		}
		proof.Committed = true
		proof.Empty = len(current) == 0
		proof.Generation = 1
		if err = proof.save(proofPath); err != nil {
			return err
		}
		validate = damaged
	}
	next.migration = &migrationState{proofPath, proof}
	if err = next.resumeConflict(); err != nil {
		return err
	}
	current, err = next.files()
	if err != nil {
		return err
	}
	proof = next.migration.proof
	// Revoke any previous empty permission before validation can isolate files.
	if len(current) > 0 {
		if err = next.setMigrationEmpty(false); err != nil {
			return err
		}
	}
	if _, e := os.Lstat(filepath.Join(active, journal)); os.IsNotExist(e) {
		if len(current) == 0 {
			if proof.Generation == 0 {
				return errLegacyEmpty
			}
			if !proof.Empty {
				return errMigrationReceipt
			}
		}
		if validate {
			if e = next.validateActive(current); e != nil {
				return fmt.Errorf("migration_active: %w", e)
			}
		}
	} else if e != nil {
		return e
	}
	stamp, err := legacyStamp(files)
	if err != nil {
		return err
	}
	if err = s.check(); err != nil {
		return err
	}
	if err = next.check(); err != nil {
		return err
	}
	d.store = next
	d.prepared = true
	d.mu.Lock()
	d.status.Path = next.dir
	d.status.LegacyBytes = stamp.Bytes
	d.status.LegacyChanged = origin.Source != stamp
	d.mu.Unlock()
	if stamp.EmptyFiles > 0 {
		d.r.Emit("system.migration", "residual", "回滚目录含空归档，已原样保留，请核对旧版历史", "warning")
	}
	if origin.Source != stamp {
		d.r.Emit("system.migration", "", "旧版历史在升级后有变化，已分开保留，请核对回滚时段", "warning")
		d.r.SetSignals("migration", map[string]float64{"diverged": 1})
	} else {
		d.r.SetSignals("migration", map[string]float64{"legacyBytes": float64(stamp.Bytes)})
	}
	return nil
}

func migrationCopy(from, to string, limit int64) error {
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	return copyDurable(from, out, limit)
}

func (s *Store) seedUpgrade(root, proofPath string, files []segment, pending string, now int64) (migrationProof, error) {
	var p migrationProof
	// The staging directory becomes a permanent child of the rollback root.
	if s.entryCount >= maxStorageEntries {
		return p, errDirectoryLimit
	}
	var source migrationManifest
	var err error
	var token [32]byte
	if _, err = rand.Read(token[:]); err != nil {
		return p, err
	}
	p.ID = hex.EncodeToString(token[:])
	if err = p.save(proofPath); err != nil {
		return p, err
	}
	name := ".upgrade-" + p.ID
	staging := filepath.Join(root, name)
	if err = os.Mkdir(staging, 0700); err != nil {
		return p, err
	}
	published := false
	defer func() {
		if !published && s.check() == nil {
			_ = cleanupUpgrade(root, p.ID)
		}
	}()
	active := filepath.Join(staging, "wrtflow")
	if err = os.Mkdir(active, 0700); err != nil {
		return p, err
	}
	seed := s.stageStore(filepath.Join(s.dir, name, "wrtflow"))
	seed.limit = s.limit
	seed.identity, err = migrationDir(active)
	if err != nil {
		return p, err
	}
	if err = seed.check(); err != nil {
		return p, err
	}
	if pending != "" {
		// Replay into the empty seed. Never install or unlink a transaction
		// against the rollback directory.
		path := filepath.Join(staging, journal)
		maxSize := s.limit + s.limit/4096*20 + 40
		fi, e := os.Lstat(filepath.Join(root, journal))
		if e != nil {
			return p, e
		}
		if fi.Size() > maxSize {
			return p, invalidBackup
		}
		if err = freeSpace(root, fi.Size()); err != nil {
			return p, err
		}
		if err = migrationCopy(filepath.Join(root, journal), path, maxSize); err != nil {
			return p, err
		}
		if sum, e := migrationDigest(path, maxSize); e != nil || sum != pending {
			return p, errMigrationSource
		}
		if err = seed.unpack(path, seed.dir, now); err != nil {
			return p, err
		}
		if err = os.Remove(path); err != nil {
			return p, err
		}
	} else {
		source, err = legacyStamp(files)
		if err != nil {
			return p, err
		}
		if err = freeSpace(root, source.Bytes); err != nil {
			return p, err
		}
		for _, f := range files {
			base := filepath.Base(f.path)
			if err = migrationCopy(filepath.Join(root, base), filepath.Join(active, base), 17*MiB); err != nil {
				return p, err
			}
		}
	}
	if pending != "" {
		// The validated journal determines the seed. Fingerprint rollback
		// artifacts separately, including the digest of an empty regular file.
		source, err = legacyStamp(files)
		if err != nil {
			return p, err
		}
	}
	copied, err := seed.files()
	if err != nil {
		return p, err
	}
	manifest, err := legacyStamp(copied)
	if err != nil {
		return p, err
	}
	if pending == "" && manifest != source {
		return p, errMigrationSource
	}
	// Validate the complete copied inventory before publishing it.
	if pending != "" {
		err = validateSources(copied, nil)
	} else {
		_, _, err = seed.inspectMigration(copied)
	}
	if err != nil {
		return p, err
	}
	if err = writePrivate(filepath.Join(active, ".migration-id"), []byte(p.ID)); err != nil {
		return p, err
	}
	origin := archiveOrigin{2, p.ID, source, pending, manifest}
	receipt, err := json.Marshal(origin)
	if err != nil {
		return p, err
	}
	if err = writePrivate(filepath.Join(staging, "origin.json"), receipt); err != nil {
		return p, err
	}
	p.Receipt = migrationHash(receipt)
	if err = p.save(proofPath); err != nil {
		return p, err
	}
	current, err := s.files()
	if err != nil {
		return p, err
	}
	check, err := legacyStamp(current)
	if err != nil || check != source {
		return p, errMigrationSource
	}
	if hash, e := migrationJournal(root, s.limit); e != nil || hash != pending {
		return p, errMigrationSource
	}
	if err = seed.check(); err != nil {
		return p, err
	}
	dst := filepath.Join(root, upgradeDir)
	if _, e := os.Lstat(dst); !os.IsNotExist(e) {
		return p, errMigrationPath
	}
	if err = os.Rename(staging, dst); err != nil {
		return p, err
	}
	published = true
	return p, nil
}

// Only the private transaction nonce authorizes cleanup. Never recurse into
// unknown entries or infer ownership solely from a filename prefix.
func cleanupUpgrade(root, id string) error {
	if !validMigrationHash(id) {
		return errMigrationReceipt
	}
	staging := filepath.Join(root, ".upgrade-"+id)
	if _, err := os.Lstat(staging); os.IsNotExist(err) {
		return nil
	}
	if _, err := migrationDir(staging); err != nil {
		return err
	}
	active := filepath.Join(staging, "wrtflow")
	var remove []string
	for _, path := range []string{active, staging} {
		if _, err := os.Lstat(path); os.IsNotExist(err) && path == active {
			continue
		}
		if _, err := migrationDir(path); err != nil {
			return err
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, e := range entries {
			n := e.Name()
			if path == staging && n == "wrtflow" {
				continue
			}
			ok := migrationScratch.MatchString(n) || path == active && (segmentName.MatchString(n) || n == ".migration-id") || path == staging && (n == journal || n == "origin.json")
			info, err := e.Info()
			if !ok || err != nil || !info.Mode().IsRegular() || !migrationOwned(info) {
				return errMigrationPath
			}
			remove = append(remove, filepath.Join(path, n))
		}
		remove = append(remove, path)
	}
	for _, path := range remove {
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return syncDirectory(root)
}
