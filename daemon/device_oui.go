package main

import (
	"bufio"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
)

const deviceOUIPath = "/etc/wrtflow-oui.txt"
const deviceOUILimit = 4 << 20

// Track file identity and the set of requested prefixes. A full vendor map
// would retain tens of thousands of entries on small routers.
type deviceOUICache struct {
	file     os.FileInfo
	prefixes []string
}

func devicePrefix(s string) string {
	if len(s) == 8 && (s[2] == ':' || s[2] == '-') && s[5] == s[2] {
		s = s[:2] + s[3:5] + s[6:]
	}
	if len(s) != 6 {
		return ""
	}
	s = strings.ToLower(s)
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return ""
		}
	}
	if !strings.ContainsRune("048c", rune(s[1])) {
		return ""
	}
	return s[:2] + ":" + s[2:4] + ":" + s[4:]
}

func deviceOUIRows(in io.Reader, prefixes []string) map[string]string {
	vendors := map[string]string{}
	limited := &io.LimitedReader{R: in, N: deviceOUILimit + 1}
	lines := bufio.NewScanner(limited)
	lines.Buffer(make([]byte, 4096), 4096)
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		i := strings.IndexAny(line, " \t")
		if i < 0 {
			continue
		}
		prefix := devicePrefix(line[:i])
		if prefix == "" || vendors[prefix] != "" {
			continue
		}
		if _, found := slices.BinarySearch(prefixes, prefix); !found {
			continue
		}
		name := strings.TrimSpace(line[i:])
		for _, marker := range []string{"(hex)", "(base 16)"} {
			if rest, found := strings.CutPrefix(name, marker); found {
				name = strings.TrimSpace(rest)
				break
			}
		}
		if name != "" && len(name) <= 96 && utf8.ValidString(name) && deviceClean(name) {
			vendors[prefix] = name
		}
	}
	if lines.Err() != nil || limited.N == 0 {
		return nil
	}
	return vendors
}
func deviceOUIFile(info os.FileInfo, uid uint32) bool {
	if info == nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 || info.Size() > deviceOUILimit {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uid
}
func (b *deviceBook) refreshOUI(cache *deviceOUICache, path string, uid uint32) {
	info, err := os.Lstat(path)
	var matches map[string]string
	defer func() {
		if cache.file == nil {
			b.Lock()
			b.vendors = nil
			b.Unlock()
		}
	}()
	if err != nil || !deviceOUIFile(info, uid) {
		*cache = deviceOUICache{}
		return
	}
	b.Lock()
	prefixes := make([]string, 0, len(b.records))
	for k := range b.records {
		if strings.ContainsRune("048c", rune(k[3])) {
			prefixes = append(prefixes, k[2:10])
		}
	}
	b.Unlock()
	slices.Sort(prefixes)
	prefixes = slices.Compact(prefixes)
	if cache.file != nil && os.SameFile(cache.file, info) && cache.file.ModTime() == info.ModTime() && cache.file.Size() == info.Size() && slices.Equal(cache.prefixes, prefixes) {
		return
	}
	*cache = deviceOUICache{}
	if len(prefixes) == 0 {
		return
	}
	// O_NONBLOCK prevents a substituted FIFO from blocking the sampling worker.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !deviceOUIFile(opened, uid) || !os.SameFile(info, opened) {
		return
	}
	matches = deviceOUIRows(f, prefixes)
	if matches == nil {
		return
	}
	b.Lock()
	b.vendors = matches
	b.Unlock()
	*cache = deviceOUICache{opened, prefixes}
}
