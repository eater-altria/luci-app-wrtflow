package main

import (
	"crypto/sha256"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
)

// A stable sampling interval and synchronization to an external clock
// answer different questions. TIME_ERROR is 5 in Linux uapi/linux/timex.h.
func clockEvidence(state, status int, err error) string {
	if err != nil || state < 0 || state > 5 {
		return "unknown"
	}
	const unsynced = 0x0040 | 0x1000 // STA_UNSYNC, STA_CLOCKERR
	if state == 5 || status&unsynced != 0 {
		return "unsynchronized"
	}
	return "synchronized"
}

var bootPattern = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")

// Only a change of kernel boot needs a journal. An interrupted startup
// may have installed either the journal alone, or both it and the events.
// The cursor recorded before publication distinguishes the two cases.
type pendingReboot struct {
	Digest []byte `json:"digest"`
	After  uint64 `json:"after"`
}

func (p pendingReboot) finish(r *Runtime) error {
	ss := r.state
	if err := saveRebootEvent(r, p.After); err != nil {
		return err
	}
	return ss.write("boot", p.Digest)
}

func saveRebootEvent(r *Runtime, after uint64) error {
	for _, e := range r.Events() {
		if e.Kind == "system.reboot" && e.ID > after {
			return nil
		}
	}
	r.Emit("system.reboot", "", "检测到路由器重启", "info")
	return r.state.write("events", r.Events())
}

// This runs only at startup. A changed boot identity is evidence that the
// kernel restarted. An absent or unreadable receipt cannot establish it.
func recordBoot(r *Runtime, path string) {
	if r.state == nil {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, 38))
	id := strings.TrimSuffix(string(buf), "\n")
	if err != nil || !bootPattern.MatchString(id) {
		return
	}
	digest := sha256.Sum256([]byte(id))
	ss := r.state
	ss.mu.Lock()
	defer ss.mu.Unlock()
	raw, err := ss.read("boot")
	var old []byte
	known := err == nil && json.Unmarshal(raw, &old) == nil && len(old) == len(digest)
	warn := func() {
		r.Emit("system.storage", "boot", "无法保存系统启动记录，重启标记暂不可用", "warning")
	}
	if !known && err == nil {
		var p pendingReboot
		// Ignore missing and implausibly high receipts. Production boot
		// cursors are in Unix microseconds. The date ceiling leaves room
		// for repeated restarts and subsequent events below JS precision.
		const maxBootCursor = 7258118400 * 1000000 // 2200-01-01 UTC
		limit := uint64(maxBootCursor)
		// A prior durable event can be right at the calendar boundary.
		// Allow one cursor range and at most one event buffer of warnings
		// from restoring private state and settings, which may already have
		// been quarantined by the interrupted process.
		// Current startup warnings cannot vouch for a previous receipt.
		limit = max(limit, ss.restoredCursor+1<<16+256)
		if decodeArgs(raw, &p) == nil && len(p.Digest) == len(digest) && p.After > 0 && p.After <= limit && p.After < 1<<53-1<<41 {
			// A clock correction can put the fresh wall-based cursor
			// behind an interrupted start. Reserve the old cursor before
			// replay so another interruption cannot duplicate the event.
			r.seq = max(r.seq, p.After)
			r.bootCursor = max(r.bootCursor, p.After)
			if err := p.finish(r); err != nil {
				warn()
				return
			}
			old, known = p.Digest, true
		}
	}
	if known && [sha256.Size]byte(old) == digest {
		return
	}
	if !known {
		if err := ss.write("boot", digest[:]); err != nil {
			warn()
		}
		return
	}
	p := pendingReboot{Digest: digest[:], After: r.seq}
	if ss.write("boot", p) != nil || p.finish(r) != nil {
		warn()
	}
}
