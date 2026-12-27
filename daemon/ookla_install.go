package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
)

const (
	ooklaPath       = "/usr/libexec/wrtflow-speedtest"
	ooklaMaxArchive = 2 << 20
	ooklaMaxBinary  = 4 << 20
)

var (
	errOoklaPlatform = errors.New("当前架构暂无受支持的 Ookla CLI，请使用支持的设备测速")
	errOoklaInstall  = errors.New("无法写入 /usr/libexec，请检查权限和剩余空间，若已有 wrtflow-speedtest 请核实后手动移走")
	errOoklaVerify   = errors.New("Ookla 安装包校验失败，请检查网络代理或更新 WrtFlow 后重试")
)

type ooklaBuild struct {
	arch, archive, binary, previous string
}

// SHA-256 of the official Linux 1.3.0 .tgz, its speedtest ELF and the
// unmodified 1.2.0 ELF (for users who already installed the official CLI).
var ooklaBuilds = map[string]ooklaBuild{
	"amd64": {"x86_64", "e0ab79b62393c1d8950ac35cbf49385544b7bc515b6d2c354475dbccca055a7d", "84645c4e3daa44787ede1dc8225abcbbbc71b42703634a1dea3bf1bf1b63442f", "31f1124c5ab8acdae6b9fe1741e704df420f9f2e7d429679fabe62075453c051"},
	"arm64": {"aarch64", "ef97c6f3c3717744e71ea986452599251c2f66105b84186fe7a364ebcb2279a6", "99ff9b62bb0b38c4c5656f97f4d0ad7906c2d5796eae0707a8d81d516238eb4b", "d99fa13293f658b53eaa79fe81f4b210db39fdfc1e9698f33da3f234a6008df7"},
	"386":   {"i386", "97356b34b36f81a0bb943c199c138dc58f7b030dc7c5d0251ef7ef44c1e4b1a7", "817f7e810a829f1f402849d0f7cc1da79b5d75a4f4c5ff6312499478767a9994", "8c600519568eddf31849fbbe9c65b1987dd6f81d69d9b443d4e4afdb3f4864b0"},
	"arm":   {"armel", "674354a1a2dbb52a5d4d91391307ab03a4956ba1b7cb8bd822631ae228b8d364", "53bca0b151d47e2ae7b08503a833b267b934979dbb6c0c97bdfb8bbfa83df877", "d103b5372da7720413f5263e0b557b6d477669785da2b6d7393d00e9708daf2b"},
}

func ooklaTrusted(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == 0 && info.Mode()&(0022|os.ModeSetuid|os.ModeSetgid) == 0
}

func ooklaSafeDir(dir string) bool {
	for ; dir != "/"; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || !ooklaTrusted(info) {
			return false
		}
	}
	return true
}

// Polls reuse the digest only while metadata is unchanged. Every execution
// rechecks the complete file and never consults PATH or invokes a probe binary.
var ooklaCache = struct {
	sync.Mutex
	entries map[string]struct {
		info  os.FileInfo
		valid bool
	}
}{entries: make(map[string]struct {
	info  os.FileInfo
	valid bool
})}

func (b ooklaBuild) verified(path string, info os.FileInfo, fresh bool) bool {
	if !info.Mode().IsRegular() || info.Mode()&0100 == 0 || !ooklaTrusted(info) || info.Size() > ooklaMaxBinary || !ooklaSafeDir(filepath.Dir(path)) {
		return false
	}
	ooklaCache.Lock()
	defer ooklaCache.Unlock()
	entry := ooklaCache.entries[path]
	if !fresh && entry.info != nil && os.SameFile(info, entry.info) && info.Size() == entry.info.Size() && info.ModTime() == entry.info.ModTime() {
		return entry.valid
	}
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, ooklaMaxBinary+1))
	if err != nil || n != info.Size() {
		return false
	}
	digest := fmt.Sprintf("%x", hash.Sum(nil))
	entry.info, entry.valid = info, digest == b.binary || digest == b.previous
	ooklaCache.entries[path] = entry
	return entry.valid
}

func ooklaFind(fresh bool) (state, arch, path string) {
	b, ok := ooklaBuilds[runtime.GOARCH]
	if !ok || runtime.GOOS != "linux" {
		return "unsupported", runtime.GOARCH, ""
	}
	state = "missing"
	for _, path := range []string{ooklaPath, "/usr/bin/speedtest", "/usr/local/bin/speedtest"} {
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err == nil && b.verified(path, info, fresh) {
			return "ready", b.arch, path
		}
		state = "invalid"
	}
	return state, b.arch, ""
}

func ooklaStatus() (state, arch string) {
	state, arch, _ = ooklaFind(false)
	return
}

func ooklaInstall(ctx context.Context) error {
	b, ok := ooklaBuilds[runtime.GOARCH]
	if !ok || runtime.GOOS != "linux" {
		return errOoklaPlatform
	}
	if !ooklaSafeDir(filepath.Dir(ooklaPath)) {
		return errOoklaInstall
	}
	if _, err := os.Lstat(ooklaPath); !os.IsNotExist(err) {
		return errOoklaInstall
	}
	url := "https://install.speedtest.net/app/cli/ookla-speedtest-1.3.0-linux-" + b.arch + ".tgz"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return errOoklaPlatform
	}
	client := &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("无法连接 Ookla 下载站，请检查 DNS、系统时间和 CA 证书后重试")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Ookla 下载站返回 HTTP %d，请检查网络或稍后重试", resp.StatusCode)
	}
	return b.install(ctx, resp.Body, ooklaPath)
}

func (b ooklaBuild) install(ctx context.Context, body io.Reader, dest string) error {
	data, err := io.ReadAll(io.LimitReader(body, ooklaMaxArchive+1))
	if err != nil || len(data) > ooklaMaxArchive || fmt.Sprintf("%x", sha256.Sum256(data)) != b.archive {
		return errOoklaVerify
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return errOoklaVerify
	}
	defer gz.Close()
	// Only read the first member of this pinned archive. Ignore all archive
	// paths and ownership metadata when publishing the verified executable.
	tr := tar.NewReader(io.LimitReader(gz, ooklaMaxBinary+4096))
	h, err := tr.Next()
	if err != nil || h.Name != "speedtest" || h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > ooklaMaxBinary {
		return errOoklaVerify
	}
	f, err := os.CreateTemp(filepath.Dir(dest), ".wrtflow-speedtest-*")
	if err != nil {
		return errOoklaInstall
	}
	defer os.Remove(f.Name())
	defer f.Close()
	hash := sha256.New()
	if _, err = io.Copy(io.MultiWriter(f, hash), tr); err != nil {
		return errOoklaInstall
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != b.binary {
		return errOoklaVerify
	}
	if f.Chmod(0755) != nil || f.Sync() != nil || f.Close() != nil {
		return errOoklaInstall
	}
	if ctx.Err() != nil {
		return errors.New("安装已取消或超时，请稍后重试")
	}
	// Same-filesystem, atomic no-replace publication.
	if os.Link(f.Name(), dest) != nil {
		return errOoklaInstall
	}
	return nil
}
