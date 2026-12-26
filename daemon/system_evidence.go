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
	if known && [sha256.Size]byte(old) == digest {
		return
	}
	if err := ss.write("boot", digest[:]); err != nil {
		r.Emit("system.storage", "boot", "无法保存系统启动记录，重启标记暂不可用", "warning")
		return
	}
	if known {
		r.Emit("system.reboot", "", "检测到路由器重启", "info")
	}
}
