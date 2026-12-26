package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	// JSON strings containing valid JSON expand at most 2x without HTML escaping.
	rpcPartSize = 320 << 10
	// Native replies also undergo per-element blobmsg expansion in rpcd.
	rpcNativeLimit = 48 << 10
	rpcSlots       = 3
	rpcLifetime    = 20 * time.Second
	rpcPrefix      = ".rpc-"
)

type rpcPart struct {
	Response string `json:"response"`
	Next     string `json:"next,omitempty"`
}

func (p rpcPart) encode(out io.Writer) error {
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	return enc.Encode(p)
}

// Only a successful write publishes the next cursor. Never hold the directory
// lock across stdout I/O. A reader that already rotated the cursor owns its
// replacement, so cleanup is confined to this exact session and token.
func (p rpcPart) send(out io.Writer, dir, session string) (err error) {
	if p.Next == "" {
		return p.encode(out)
	}
	defer func() {
		if err == nil {
			return
		}
		lock, lockErr := rpcLock(dir)
		if lockErr != nil {
			return
		} // Expiry remains the fallback.
		defer lock.Close()
		path := filepath.Join(dir, rpcName(session, p.Next))
		if st, statErr := os.Lstat(path); statErr == nil && st.Mode().IsRegular() && rpcOwned(st) {
			_ = os.Remove(path)
		}
	}()
	// Go terminates on EPIPE to stdout. Write through a duplicate so that
	// a closed rpcd pipe returns an error and runs the deferred cleanup.
	if out == os.Stdout {
		fd, dupErr := syscall.Dup(int(os.Stdout.Fd()))
		if dupErr != nil {
			return dupErr
		}
		f := os.NewFile(uintptr(fd), "rpcd-output")
		defer f.Close()
		out = f
	}
	return p.encode(out)
}

func rpcCut(data []byte) int {
	n := min(len(data), rpcPartSize)
	for n < len(data) && n > 0 && !utf8.RuneStart(data[n]) {
		n--
	}
	return n
}

// Only a digest is ever used as a basename. Binding the session, offset and
// length to the random token prevents clients choosing a different region.
func rpcName(session, token string) string {
	sum := sha256.Sum256([]byte(session + "\x00" + token))
	return rpcPrefix + hex.EncodeToString(sum[:])
}

func rpcToken(offset, size int) (string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:16]); err != nil {
		return "", err
	}
	binary.BigEndian.PutUint32(b[16:], uint32(offset))
	binary.BigEndian.PutUint32(b[20:], uint32(size))
	return hex.EncodeToString(b[:]), nil
}

func rpcOwned(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid() && (info.IsDir() || (info.Mode().IsRegular() && stat.Nlink == 1 && info.Mode().Perm() == 0600))
}

// The plugin is a new process on each call. Serialize quota, expiration and
// single-use cursor rotation on the private directory, never across RPC I/O.
func rpcLock(dir string) (*os.File, error) {
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	st, err := d.Stat()
	if err != nil || !rpcOwned(st) || st.Mode().Perm()&0022 != 0 {
		d.Close()
		return nil, errInvalid
	}
	if err = syscall.Flock(int(d.Fd()), syscall.LOCK_EX); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func rpcExpired(st os.FileInfo) bool {
	age := time.Since(st.ModTime())
	return age < 0 || age >= rpcLifetime
}

func rpcStore(dir, session string, rest []byte) (string, error) {
	if len(rest) == 0 || len(rest) > maxResponse {
		return "", errInvalid
	}
	lock, err := rpcLock(dir)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	entries, err := lock.ReadDir(-1)
	if err != nil {
		return "", err
	}
	used := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, rpcPrefix) || len(name) != len(rpcPrefix)+64 {
			continue
		}
		st, err := entry.Info()
		if err != nil || !st.Mode().IsRegular() || !rpcOwned(st) {
			return "", errInvalid
		}
		if rpcExpired(st) {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				return "", err
			}
		} else {
			used++
		}
	}
	if used >= rpcSlots {
		return "", errInvalid
	}
	token, err := rpcToken(0, len(rest))
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, rpcName(session, token))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return "", err
	}
	_, err = f.Write(rest)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path)
		return "", err
	}
	return token, nil
}

func rpcContinue(dir, session, token string) (rpcPart, error) {
	var part rpcPart
	if len(token) != 48 {
		return part, errInvalid
	}
	raw, err := hex.DecodeString(token)
	if err != nil {
		return part, errInvalid
	}
	offset := int(binary.BigEndian.Uint32(raw[16:]))
	size := int(binary.BigEndian.Uint32(raw[20:]))
	if offset < 0 || size <= offset || size > maxResponse {
		return part, errInvalid
	}
	lock, err := rpcLock(dir)
	if err != nil {
		return part, err
	}
	defer lock.Close()
	path := filepath.Join(dir, rpcName(session, token))
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return part, errInvalid
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !rpcOwned(st) || st.Size() != int64(size) {
		return part, errInvalid
	}
	if rpcExpired(st) {
		os.Remove(path)
		return part, errInvalid
	}
	data := make([]byte, min(size-offset, rpcPartSize+1))
	if _, err = f.ReadAt(data, int64(offset)); err != nil {
		return part, err
	}
	n := rpcCut(data)
	if n == 0 || !utf8.Valid(data[:n]) {
		return part, errInvalid
	}
	part.Response = string(data[:n])
	if offset+n == size {
		err = os.Remove(path)
	} else {
		part.Next, err = rpcToken(offset+n, size)
		if err == nil {
			err = os.Rename(path, filepath.Join(dir, rpcName(session, part.Next)))
		}
	}
	return part, err
}

func rpcOutput(out io.Writer, dir, session string, wrapped, read bool, resp []byte) error {
	const limited = `{"version":1,"error":"response_limit"}`
	if !wrapped {
		if len(resp) > rpcNativeLimit {
			resp = []byte(limited)
		}
		_, err := out.Write(append(resp, '\n'))
		return err
	}
	if !utf8.Valid(resp) || len(resp) > maxResponse || (!read && len(resp) > rpcPartSize) {
		resp = []byte(limited)
	}
	n := rpcCut(resp)
	part := rpcPart{Response: string(resp[:n])}
	if n < len(resp) {
		next, err := rpcStore(dir, session, resp[n:])
		if err != nil {
			return (rpcPart{Response: limited}).encode(out)
		}
		part.Next = next
	}
	return part.send(out, dir, session)
}
