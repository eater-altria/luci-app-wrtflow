package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type storageConfig struct {
	Days        int    `json:"days"`
	LimitMiB    int    `json:"limitMiB"`
	BackupDir   string `json:"backupDir"`
	BackupMount string `json:"backupMount"`
	BackupHours int    `json:"backupHours"`
	BackupCount int    `json:"backupCount"`
}

type backupEntry struct {
	Name  string `json:"name"`
	Ref   string `json:"ref"`
	Kind  string `json:"kind"`
	Bytes int64  `json:"bytes"`
	At    int64  `json:"at"`
}

type diskReceipt struct {
	ID     string `json:"jobId"`
	Op     string `json:"op"`
	Result string `json:"result"`
	At     int64  `json:"at"`
}

type diskStatus struct {
	Revision          string        `json:"revision,omitempty"`
	JobID             string        `json:"jobId"`
	Jobs              []diskReceipt `json:"jobs"`
	LegacyBytes       int64         `json:"legacyBytes,omitempty"`
	LegacyChanged     bool          `json:"legacyChanged,omitempty"`
	Path              string        `json:"path"`
	Bytes             int64         `json:"bytes"`
	Limit             int64         `json:"limit"`
	Earliest          int64         `json:"earliest"`
	MemoryEarliest    int64         `json:"memoryEarliest"`
	EstimatedDays     *float64      `json:"estimatedDays"`
	Written           int64         `json:"writtenBytes"`
	LastSave          int64         `json:"lastSave"`
	Problem           string        `json:"problem"`
	StateProblem      string        `json:"stateProblem,omitempty"`
	BackupProblem     string        `json:"backupProblem,omitempty"`
	LastBackupSuccess int64         `json:"lastBackupSuccess,omitempty"`
	LastBackupFailure int64         `json:"lastBackupFailure,omitempty"`
	Busy              bool          `json:"busy"`
	LastOp            string        `json:"lastOp"`
	LastResult        string        `json:"lastResult"`
	LastAt            int64         `json:"lastAt"`
	Backups           []backupEntry `json:"backups"`
	NextBackup        int64         `json:"nextBackup"`
}

type diskJob struct {
	id, ref  string
	op, name string
	config   *storageConfig
	at       int64
	cutoff   int64
}

// Only the disk worker accesses Store and its mount identities. No disk I/O
// occurs in sampling, public reads or while holding the history lock.
type diskWorker struct {
	reportedConflict                               string
	server                                         *Server
	r                                              *Runtime
	sys                                            *systemService
	store                                          *Store
	state                                          *stateStore
	defaults                                       storageConfig
	options                                        atomic.Pointer[storageConfig]
	mu                                             sync.Mutex
	status                                         diskStatus
	jobs                                           chan diskJob
	loaded                                         bool
	wasLoaded                                      bool
	prepared                                       bool
	lastCompact                                    int64
	guards                                         map[string]*Store
	rebase                                         atomic.Bool
	interrupted                                    *int64
	stopping                                       bool
	planned                                        *storageConfig
	rescan                                         atomic.Bool
	inventoryFailed, manualFailed, scheduledFailed bool
}

// Called under d.mu. A successful checkpoint says nothing about the health
// of the separate backup destination, or of its scheduled subdirectory.
func (d *diskWorker) backupHealth() {
	st := &d.status
	st.BackupProblem = ""
	switch {
	case d.manualFailed && d.scheduledFailed:
		st.BackupProblem = "both"
	case d.scheduledFailed:
		st.BackupProblem = "scheduled"
	case d.manualFailed:
		st.BackupProblem = "manual"
	case d.inventoryFailed:
		st.BackupProblem = "inventory"
	}
	if st.Problem == "backup_unavailable" {
		st.Problem = ""
	}
	failed := 0.0
	if st.BackupProblem != "" {
		failed = 1
		if st.Problem == "" {
			st.Problem = "backup_unavailable"
		}
	}
	if d.r != nil {
		d.r.SetSignals("backup", map[string]float64{"failed": failed})
	}
}

func validMount(dir, mount string) bool {
	if mount == "" {
		return true
	}
	return len(mount) <= 240 && filepath.Clean(mount) == mount && strings.HasPrefix(mount, "/mnt/") && strings.HasPrefix(dir+"/", mount+"/") && !strings.ContainsAny(mount, "\x00\n\r")
}

func (d *diskWorker) backupMount(c *storageConfig) string {
	if c.BackupDir == "" || c.BackupDir == d.store.dir {
		return d.store.expectedMount()
	}
	guard := Store{dir: c.BackupDir, mountPoint: c.BackupMount}
	return guard.expectedMount()
}

func (d *diskWorker) validate(raw json.RawMessage) (any, error) {
	c := d.defaults
	if decodeArgs(raw, &c) != nil || c.Days < 1 || c.Days > 36500 || c.LimitMiB < 1 || c.LimitMiB > 4096 ||
		c.BackupHours < 0 || c.BackupHours > 8760 || c.BackupCount < 1 || c.BackupCount > 32 ||
		!validMount(c.BackupDir, c.BackupMount) || len(c.BackupDir) > 240 || c.BackupDir != "" && !validStorage(c.BackupDir) {
		return nil, errInvalid
	}
	return c, nil
}

func (d *diskWorker) module() Module {
	return Module{Validate: d.validate, Apply: func(r *Runtime, v any) {
		c := v.(storageConfig)
		d.mu.Lock()
		old := d.options.Swap(&c)
		if old != nil && (old.BackupDir != c.BackupDir || old.BackupMount != c.BackupMount) {
			d.status.Backups = []backupEntry{}
			d.inventoryFailed, d.manualFailed, d.scheduledFailed = false, false, false
			d.status.LastBackupFailure, d.status.LastBackupSuccess = 0, 0
			d.rescan.Store(true)
		}
		d.status.Limit = int64(c.LimitMiB) * MiB
		d.status.NextBackup = 0
		if c.BackupHours > 0 {
			d.status.NextBackup = r.now().Unix() + int64(c.BackupHours)*hour
		} else {
			d.scheduledFailed = false
		}
		d.backupHealth()
		d.mu.Unlock()
	}, Read: d.read, Write: d.write}
}

func (d *diskWorker) info() diskStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.status
}

func (d *diskWorker) read(ctx context.Context, r *Runtime, op string, raw json.RawMessage) (any, error) {
	if op != "status" {
		return nil, errMethod
	}
	if decodeArgs(raw, &struct{}{}) != nil {
		return nil, errInvalid
	}
	h, _, err := r.View(ctx)
	if err != nil {
		return nil, err
	}
	if err = queryLock(ctx, &d.mu); err != nil {
		return nil, err
	}
	st := d.status
	d.mu.Unlock()
	st.MemoryEarliest = h.first()
	if st.Bytes > 0 && st.LastSave > st.Earliest && st.Earliest > 0 {
		days := min(float64(d.options.Load().Days), float64(st.LastSave-st.Earliest)/float64(day)*float64(st.Limit)/float64(st.Bytes))
		st.EstimatedDays = &days
	}
	return st, nil
}

func (d *diskWorker) write(ctx context.Context, r *Runtime, op string, raw json.RawMessage) (any, error) {
	var name, ref string
	switch op {
	case "restore", "delete":
		var q struct {
			Name    string `json:"name"`
			Ref     string `json:"ref"`
			Confirm string `json:"confirm"`
		}
		if decodeArgs(raw, &q) != nil || q.Confirm != op || len(q.Name) > 100 || len(q.Ref) != 32 {
			return nil, errInvalid
		}
		name = q.Name
		ref = q.Ref
		kind, base, ok := strings.Cut(name, "/")
		if !ok || !backupName.MatchString(base) || (kind != "local" && kind != "scheduled" && kind != "manual") {
			return nil, errInvalid
		}
	case "maintain":
		var q struct {
			Confirm string `json:"confirm"`
		}
		if decodeArgs(raw, &q) != nil || q.Confirm != op {
			return nil, errInvalid
		}
	case "backup":
		if decodeArgs(raw, &struct{}{}) != nil {
			return nil, errInvalid
		}
	default:
		return nil, errMethod
	}
	if !d.sys.clock.Load() || d.rebase.Load() {
		return nil, errors.New("clock_unstable")
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, errors.New("unavailable")
	}
	id := hex.EncodeToString(nonce[:])
	if err := d.enqueue(diskJob{id: id, op: op, name: name, ref: ref, at: r.now().Unix()}); err != nil {
		return nil, err
	}
	return map[string]any{"accepted": true, "jobId": id}, nil
}

// A single outstanding task prevents repeated clicks from triggering multiple
// restores. Capture the policy at enqueue time, including its backup directory.
func (d *diskWorker) queue(op, name string, now int64) bool {
	return d.enqueue(diskJob{op: op, name: name, at: now}) == nil
}

func (d *diskWorker) enqueue(job diskJob) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.status.Busy || d.stopping || len(d.jobs) != 0 {
		return errors.New("busy")
	}
	job.config = d.options.Load()
	if job.op == "restore" || job.op == "delete" {
		if job.ref == "" || !slices.ContainsFunc(d.status.Backups, func(entry backupEntry) bool {
			return entry.Name == job.name && entry.Ref == job.ref
		}) {
			return errors.New("backup_changed")
		}
	}
	if job.op == "restore" {
		d.server.Lock()
		job.cutoff = d.server.h.last()
		d.server.h.restoreBoundary = job.cutoff
		d.server.Unlock()
	}
	select {
	case d.jobs <- job:
		d.status.Busy = true
		d.status.LastOp, d.status.LastAt, d.status.LastResult = job.op, job.at, "running"
		d.status.JobID = job.id
		if job.id != "" {
			recent := d.status.Jobs
			d.status.Jobs = append([]diskReceipt{{job.id, job.op, "running", job.at}}, recent[:min(len(recent), 7)]...)
		}
		return nil
	default:
		return errors.New("busy")
	}
}

func (d *diskWorker) directories(c *storageConfig) map[string]string {
	dest := c.BackupDir
	if dest == "" {
		dest = d.store.dir
	}
	dirs := map[string]string{"manual": dest, "scheduled": filepath.Join(dest, "scheduled", "wrtflow")}
	if dest != d.store.dir {
		dirs["local"] = d.store.dir
	}
	return dirs
}

func (d *diskWorker) resolve(c *storageConfig, name string) (dir, file string, err error) {
	kind, base, ok := strings.Cut(name, "/")
	dir = d.directories(c)[kind]
	if !ok || dir == "" || !backupName.MatchString(base) || len(base) > 80 {
		return "", "", errInvalid
	}
	return dir, base, nil
}

// Never create a missing path merely to list, remove or restore a backup.
func (d *diskWorker) checkSource(dir string) error {
	return d.bindDestination(dir, false)
}

// Only the first explicit write may create an unseen directory. Retain
// independent pins for the manual directory and its scheduled child, even
// when writes alternate between them.
func (d *diskWorker) bindDestination(dir string, create bool) error {
	if dir == d.store.dir {
		return d.store.check()
	}
	if d.guards == nil {
		d.guards = map[string]*Store{}
	}
	guard := d.guards[dir]
	if guard == nil || guard.mountPoint != d.store.backupMountPoint {
		fi, err := os.Lstat(dir)
		if err != nil && !(create && os.IsNotExist(err)) {
			return err
		}
		if os.IsNotExist(err) {
			// Creation may introduce a new child in a managed ancestor, for
			// example the first scheduled backup below the live directory.
			if err = reserveChild(d.store, dir, 2); err != nil {
				return err
			}
			for _, parent := range d.guards {
				if err = reserveChild(parent, dir, 1); err != nil {
					return err
				}
			}
		}
		guard = &Store{dir: dir, identity: fi, mountPoint: d.store.backupMountPoint}
	}
	if err := guard.check(); err != nil {
		return err
	}
	d.guards[dir] = guard
	d.store.external = guard
	return nil
}

func reserveChild(parent *Store, dir string, slots int) error {
	rest, nested := strings.CutPrefix(dir, parent.dir+"/")
	if !nested {
		return nil
	}
	first, _, _ := strings.Cut(rest, "/")
	if _, err := os.Lstat(filepath.Join(parent.dir, first)); !os.IsNotExist(err) {
		return err
	}
	if err := parent.check(); err != nil {
		return err
	}
	return parent.reserveBackupEntries(slots, false)
}

// WFB1 ends with the content digest. Binding it to the inode prevents
// accepting an in-place replacement with an identical size and timestamp.
// Inventory reads at most 32 bytes per file. Restore checks the whole copy.
func backupRef(dir string, fi os.FileInfo) string {
	return sourceRef(dir, fi, filepath.Join(dir, fi.Name()), true)
}

func sourceRef(dir string, fi os.FileInfo, path string, original bool) string {
	stat, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	f, err := regular(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || fi.Size() != st.Size() ||
		(original && (!os.SameFile(fi, st) || !fi.ModTime().Equal(st.ModTime()))) {
		return ""
	}
	var digest [sha256.Size]byte
	n := min(fi.Size(), int64(len(digest)))
	if _, err := f.ReadAt(digest[:n], fi.Size()-n); err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d:%d:%d:%d:%x", dir, fi.Name(), stat.Dev, stat.Ino, fi.Size(), fi.ModTime().UnixNano(), digest)))
	return hex.EncodeToString(sum[:16])
}

func (d *diskWorker) confirm(j diskJob) (string, error) {
	dir, base, err := d.resolve(j.config, j.name)
	if err != nil {
		return "", err
	}
	if err = d.checkSource(dir); err != nil {
		return "", err
	}
	path := filepath.Join(dir, base)
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || j.ref == "" || j.ref != backupRef(dir, fi) {
		return "", errors.New("backup_changed")
	}
	return path, nil
}

func (d *diskWorker) inventory(c *storageConfig) ([]backupEntry, error) {
	return d.listBackups(c, false)
}

func (d *diskWorker) listBackups(c *storageConfig, scheduledOnly bool) ([]backupEntry, error) {
	d.store.backupMountPoint = d.backupMount(c)
	var problem error
	files := []backupEntry{}
	dirs := d.directories(c)
	for path := range d.guards {
		if path != dirs["manual"] && path != dirs["scheduled"] {
			delete(d.guards, path)
		}
	}
	for kind, dir := range dirs {
		if scheduledOnly && kind != "scheduled" {
			continue
		}
		if err := d.checkSource(dir); err != nil {
			if !os.IsNotExist(err) || d.guards[dir] != nil {
				problem = err
			}
			continue
		}

		// History files may outnumber backups by several orders of magnitude.
		// Scan bounded batches and charge only actual backups to the list cap.
		budget, matched := maxStorageEntries, 0
		err := scanStorage(dir, &budget, func(item os.DirEntry) error {
			if !backupName.MatchString(item.Name()) || item.Type()&os.ModeSymlink != 0 {
				return nil
			}
			fi, err := item.Info()
			if err != nil {
				return err
			}
			if !fi.Mode().IsRegular() {
				return nil
			}
			at, err := strconv.ParseInt(strings.Split(item.Name(), "-")[1], 10, 64)
			if err != nil || at <= 0 {
				return nil
			}
			matched++
			if matched > maxBackupFiles {
				return errors.New("backup_directory_limit")
			}
			ref := backupRef(dir, fi)
			if ref == "" {
				return errors.New("backup_changed")
			}
			files = append(files, backupEntry{Name: kind + "/" + item.Name(), Ref: ref, At: at, Bytes: fi.Size(), Kind: kind})
			return nil
		})
		if err != nil {
			problem = err
		}

	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].At == files[j].At {
			return files[i].Name > files[j].Name
		}
		return files[i].At > files[j].At
	})
	return files, problem
}

func (d *diskWorker) rotate(c *storageConfig) error {
	list, err := d.listBackups(c, true)
	if err != nil {
		return err
	}
	count := 0
	for _, e := range list {
		if e.Kind == "scheduled" {
			count++
			if count > c.BackupCount {
				if err := d.removeReference(c, e.Name, e.Ref); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (d *diskWorker) remove(c *storageConfig, name string) error {
	return d.removeReference(c, name, "")
}

func (d *diskWorker) removeReference(c *storageConfig, name, ref string) error {
	dir, base, err := d.resolve(c, name)
	if err != nil {
		return err
	}
	if err = d.checkSource(dir); err != nil {
		return err
	}
	path := filepath.Join(dir, base)
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || ref != "" && backupRef(dir, fi) != ref {
		return errInvalid
	}
	if err = os.Remove(path); err != nil {
		return err
	}
	return syncDirectory(dir)
}

func (s *Server) freeze() *History {
	s.Lock()
	defer s.Unlock()
	return s.h.checkpoint()
}

// Swap a validated disk snapshot in one short transaction. Never attribute a
// frame twice when sampling continued during a restore or delayed mount.
func (s *Server) install(h *History, cutoff, now int64) {
	s.installWithPolicy(h, cutoff, now, nil)
}

func (s *Server) installWithPolicy(h *History, cutoff, now int64, d *diskWorker) {
	s.Lock()
	defer s.Unlock()
	old := s.h
	lo := max(cutoff, h.last())
	if d != nil {
		s.h = h
		s.applyBudget(d.sys.options.Load().Profile, d.options.Load().Days)
	}
	old.visit(lo, now+1, func(f Frame) {
		start := max(lo, f.Start, h.last())
		if f.End <= start || f.End > now {
			return
		}
		// A late mount can bisect a live sample. Keep its unclaimed part
		// using the same cumulative integer rounding as history queries.
		original := f
		f = clip(f, start, f.End)
		missing := map[string]bool{}
		for _, v := range f.Values {
			if v.Key == "wan" {
				continue
			}
			if _, ok := h.entities[v.Key]; !ok && len(h.entities) >= maxEntities {
				missing[v.Key] = true
				if strings.HasPrefix(v.Key, "d:") || v.Key == "ipv4" || v.Key == "ipv6" {
					f.Clients = false
				}
				continue
			}
			if e, ok := old.entities[v.Key]; ok {
				h.entities[v.Key] = e
			}
		}
		p := within(old.peaks[original.Start], f)
		if len(missing) > 0 {
			h.limited = true
			retained := make([]Value, 0, len(f.Values))
			peaks := make([]peakRate, 0, len(p))
			for i, v := range f.Values {
				if missing[v.Key] || !f.Clients && (strings.HasPrefix(v.Key, "d:") || v.Key == "ipv4" || v.Key == "ipv6") {
					continue
				}
				retained = append(retained, v)
				if len(p) > 0 {
					peaks = append(peaks, p[i])
				}
			}
			if len(p) > 0 {
				total := peakRate{}
				if f.Clients {
					total = p[len(f.Values)]
				}
				p = append(peaks, total)
			}
			f.Values = retained
		}
		h.insert(len(h.tiers)-1, f, p)
		h.age(f.End)
		if timing := old.latestTiming; original.Start == timing.start && f.End == timing.end {
			timing.start = f.Start
			timing.seconds *= float64(f.End-f.Start) / float64(original.End-original.Start)
			h.latestTiming = timing
		}
	})
	h.latestFailed = old.latestFailed || h.latestTiming.end != h.last()
	s.h = h
	s.cached = nil
}

func (d *diskWorker) load(c *storageConfig, now int64) error {
	if err := d.prepare(); err != nil {
		return err
	}
	d.store.limit = int64(c.LimitMiB) * MiB
	h := newHistory(c.Days)
	budget := profiles[d.sys.options.Load().Profile]
	h.setBudget(budget.Readings, budget.Frames)
	// A journal discovered before this process has ever loaded the volume
	// belongs to a prior boot. None of this boot's observations were part
	// of that rollback. A later interruption has an explicit job cutoff.
	if d.wasLoaded && d.interrupted == nil {
		if _, err := os.Lstat(filepath.Join(d.store.dir, journal)); err == nil {
			d.server.RLock()
			end := d.server.h.last()
			d.server.RUnlock()
			d.interrupted = &end
		}
	}
	if err := d.store.load(h, now); err != nil {
		return err
	}
	cutoff := int64(0)
	if d.interrupted != nil {
		cutoff = *d.interrupted
	}
	d.server.installWithPolicy(h, cutoff, d.r.now().Unix(), d)
	d.interrupted = nil
	d.loaded = true
	d.wasLoaded = true
	return nil
}

func (d *diskWorker) save(c *storageConfig, now int64, compact bool) (int64, error) {
	d.store.limit = int64(c.LimitMiB) * MiB
	frozen := d.server.freeze()
	err := d.store.save(frozen, now, compact)
	if err == nil && compact {
		d.lastCompact = now / day
	}
	return frozen.last(), err
}

func (d *diskWorker) synchronize(err error) {
	d.server.Lock()
	d.store.status(&d.server.status, err)
	d.server.Unlock()
}

func (d *diskWorker) refresh(c *storageConfig, now int64) {
	files, err := d.inventory(c)
	if len(files) > 512 {
		files = slices.Clone(files[:512])
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if current := d.options.Load(); c.BackupDir != current.BackupDir || c.BackupMount != current.BackupMount {
		return
	}
	d.rescan.Store(false)
	st := &d.status
	st.Path, st.Bytes, st.Limit, st.Written, st.LastSave = d.store.dir, d.store.usage, int64(d.options.Load().LimitMiB)*MiB, d.store.writtenBytes, d.store.saved
	st.Earliest = d.store.earliest
	st.Problem = d.server.currentStatus().StoreError
	d.inventoryFailed = err != nil
	d.backupHealth()
	st.Backups = files
	if c.BackupHours > 0 && c == d.options.Load() && d.planned != c {
		d.planned = c
		for _, item := range files {
			if item.Kind == "scheduled" && item.At <= now {
				st.NextBackup = item.At + int64(c.BackupHours)*hour
				break
			}
		}
	}
}

func (d *diskWorker) execute(j diskJob) error {
	c, now := j.config, d.r.now().Unix()
	if !d.sys.clock.Load() {
		return errors.New("clock_unstable")
	}
	if d.rebase.Swap(false) || !d.loaded {
		if err := d.load(d.options.Load(), now); err != nil {
			d.loaded = false
			d.synchronize(err)
			return err
		}
	}
	d.store.backupMountPoint = d.backupMount(c)
	if j.op == "reload" {
		d.synchronize(nil)
		return nil
	}
	if j.op == "delete" {
		path, err := d.confirm(j)
		if err != nil {
			return err
		}
		if err = os.Remove(path); err != nil {
			return err
		}
		return syncDirectory(filepath.Dir(path))
	}
	_, err := d.save(d.options.Load(), now, j.op == "maintain" || d.lastCompact != now/day)
	d.synchronize(err)
	if err != nil {
		return err
	}
	switch j.op {
	case "backup", "scheduled":
		dest := d.directories(c)["manual"]
		if err = d.bindDestination(dest, true); err != nil {
			return err
		}
		if j.op == "scheduled" {
			dest = d.directories(c)["scheduled"]
			if err = d.bindDestination(dest, true); err != nil {
				return err
			}
		}
		if _, err = d.store.backup(dest, now); err != nil {
			return err
		}
		if j.op == "scheduled" {
			return d.rotate(c)
		}
	case "restore":
		file, e := d.confirm(j)
		if e != nil {
			return e
		}
		next, e := d.store.restoreReference(file, now, j.ref)
		if e != nil {
			if _, pending := os.Lstat(filepath.Join(d.store.dir, journal)); pending == nil {
				d.interrupted = &j.cutoff
				d.loaded = false
				d.synchronize(e)
			}
			return e
		}
		d.server.installWithPolicy(next, j.cutoff, d.r.now().Unix(), d)
		// Samples acquired after submission survive the swap. Checkpoint
		// this tail before acknowledging the restore to the caller.
		d.server.RLock()
		saveTail := d.store.conflict != "" && next.last() > d.store.saved
		d.server.RUnlock()
		if saveTail {
			_, err = d.save(d.options.Load(), d.r.now().Unix(), false)
			d.synchronize(err)
			return err
		}
		d.synchronize(nil)
	}
	return nil
}

func (d *diskWorker) perform(j diskJob) {
	d.mu.Lock()
	d.status.JobID = j.id
	d.status.LastOp = j.op
	d.status.Busy = true
	d.status.LastResult = "running"
	d.mu.Unlock()
	var stateErr error
	if j.op == "save" && d.state != nil {
		stateErr = d.state.save(d.r, "")
		failed := 0.0
		if stateErr != nil {
			failed = 1
		}
		d.r.SetSignals("state", map[string]float64{"failed": failed})
	}
	err := d.execute(j)
	if name := d.store.conflict; name != "" && d.reportedConflict != name {
		d.reportedConflict = name
		d.r.Emit("system.storage", "archive_conflict", "日档与残余来源无法核对，已整日隔离，请离线检查 "+name+"/"+conflictRecord, "warning")
	}
	if j.op == "restore" && d.interrupted == nil {
		d.server.Lock()
		d.server.h.restoreBoundary = 0
		d.server.Unlock()
	}
	now := d.r.now().Unix()
	if d.loaded {
		d.refresh(d.options.Load(), now)
	}
	d.mu.Lock()
	if j.op == "save" {
		d.status.StateProblem = ""
		if stateErr != nil {
			d.status.StateProblem = "write"
			err = stateErr
		}
	}
	prior := d.status.Problem
	d.status.Busy = false
	d.status.LastAt = now
	d.status.LastResult = "ok"
	if err != nil {
		d.status.LastResult = "failed"
		if !d.loaded {
			d.status.Problem = "unavailable"
		}
	}
	if j.id != "" && len(d.status.Jobs) > 0 && d.status.Jobs[0].ID == j.id {
		// Published status slices may still be in use by concurrent readers.
		recent := slices.Clone(d.status.Jobs)
		recent[0].Result, recent[0].At = d.status.LastResult, now
		d.status.Jobs = recent
	}
	current := d.options.Load()
	sameDestination := j.config != nil && current != nil && j.config.BackupDir == current.BackupDir && j.config.BackupMount == current.BackupMount
	scheduled := j.op == "scheduled" && sameDestination && current.BackupHours > 0
	if scheduled {
		d.status.NextBackup = now + int64(current.BackupHours)*hour
		if err != nil {
			d.status.NextBackup = now + 3600
		}
	}
	if (j.op == "backup" && sameDestination) || scheduled {
		if j.op == "backup" {
			d.manualFailed = err != nil
		} else {
			d.scheduledFailed = err != nil
		}
		if err == nil {
			d.status.LastBackupSuccess = now
		} else {
			d.status.LastBackupFailure = now
		}
		d.backupHealth()
	}
	d.mu.Unlock()
	if err != nil {
		if prior != "unavailable" || j.op != "save" {
			d.r.Emit("system.storage", j.op, "存储操作未完成，请检查路径、容量、挂载和归档完整性", "warning")
		}
	} else if j.op != "save" && j.op != "reload" {
		d.r.Emit("system.storage", j.op, "存储操作已完成", "info")
	}
}

func (d *diskWorker) run(ctx context.Context, done chan<- struct{}) {
	defer close(done)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			d.mu.Lock()
			d.stopping = true
			d.mu.Unlock()
			select {
			case j := <-d.jobs:
				d.perform(j)
			default:
			}
			d.perform(diskJob{op: "save", config: d.options.Load(), at: d.r.now().Unix()})
			return
		case job := <-d.jobs:
			d.perform(job)
			if job.op == "save" {
				last = time.Now()
			}
		case <-tick.C:
			st := d.info()
			now := d.r.now().Unix()
			if time.Since(last) >= time.Duration(d.sys.options.Load().SaveMinutes)*time.Minute {
				d.queue("save", "", now)
			} else if !d.sys.clock.Load() {
				continue
			} else if d.rebase.Load() || !d.loaded && now-st.LastAt >= 60 {
				d.queue("reload", "", now)
			} else if st.NextBackup > 0 && st.NextBackup <= now {
				d.queue("scheduled", "", now)
			} else if d.loaded && d.rescan.Load() {
				d.refresh(d.options.Load(), now)
			}
		}
	}
}
