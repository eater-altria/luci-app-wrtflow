package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOoklaCLIArgs(t *testing.T) {
	want := []string{"--accept-license", "--accept-gdpr", "--format=jsonl", "--progress=yes", "--progress-update-interval=500", "--server-id=123", "--interface=pppoe-wan"}
	if args, err := ooklaArgs("pppoe-wan", 123, false); err != nil || !slices.Equal(args, want) {
		t.Fatalf("args %v %v", args, err)
	}
	want = []string{"--accept-license", "--accept-gdpr", "--servers", "--format=json", "--interface=eth0.2"}
	if args, err := ooklaArgs("eth0.2", 0, true); err != nil || !slices.Equal(args, want) {
		t.Fatalf("list %v %v", args, err)
	}
	if args, err := ooklaArgs("", 0, false); err != nil || len(args) != 5 {
		t.Fatalf("auto %v %v", args, err)
	}
	for _, device := range []string{"lo", "-I", "eth0 --help", "eth0;pwd", "a/b", "eth0\x00", "abcdefghijklmnop"} {
		if _, err := ooklaArgs(device, 0, false); err != errOoklaDevice {
			t.Fatal(device, err)
		}
	}
	if _, err := ooklaArgs("", -1, false); err != errOoklaServer {
		t.Fatal(err)
	}
	if _, err := ooklaArgs("", 1, true); err != errOoklaServer {
		t.Fatal(err)
	}
}

const ooklaResultJSON = `{"type":"result","download":{"bytes":3400000000,"bandwidth":120000000,"latency":{"iqm":18.32}},"upload":{"bytes":20898421,"bandwidth":3000000,"latency":{"iqm":32.1}},"ping":{"latency":3.21,"jitter":0.77},"packetLoss":0,"server":{"id":123,"name":"Example","ip":"private"},"interface":{"name":"pppoe-wan","internalIp":"private","macAddr":"private"},"result":{"url":"private"}}`

func TestOoklaStream(t *testing.T) {
	var points []ooklaProgress
	stream := ooklaStream{device: "pppoe-wan", serverID: 123, progress: func(p ooklaProgress) { points = append(points, p) }}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/cat")
	cmd.Stdin = strings.NewReader(`{"type":"testStart","interface":{"name":"pppoe-wan"},"server":{"id":123}}
{"type":"ping","ping":{"latency":3.25,"progress":0.5}}
{"type":"download","download":{"bandwidth":1250000,"latency":{"iqm":6.54},"progress":0.22}}
{"type":"upload","upload":{"bandwidth":500000,"latency":{"iqm":10.5},"progress":1}}
` + ooklaResultJSON)
	if err := ooklaRead(ctx, cmd, stream.consume); err != nil {
		t.Fatal(err)
	}
	if len(points) != 3 || points[0].Phase != "ping" || *points[0].Idle != 3.25 || points[1].Phase != "download" || points[1].Progress != .22 || *points[1].Down != 10 || *points[1].DownLoaded != 6.54 || points[2].Phase != "upload" || *points[2].Up != 4 || *points[2].UpLoaded != 10.5 {
		t.Fatal(points)
	}
	s := stream.result
	if !s.OK || s.Server != "Example" || s.ServerID != 123 || *s.Down != 960 || *s.Up != 24 || s.DownBytes != 3400000000 || s.UpBytes != 20898421 || *s.Idle != 3.21 || *s.DownLoaded != 18.32 || *s.UpLoaded != 32.1 || *s.Loaded != 32.1 || *s.Jitter != .77 || *s.Loss != 0 {
		t.Fatal(s)
	}
	out, _ := json.Marshal(s)
	if bytes.Contains(out, []byte("private")) {
		t.Fatal("unexpected private CLI fields")
	}
}

func TestOoklaIncompleteAndWrongRoute(t *testing.T) {
	var result ooklaEvent
	if err := json.Unmarshal([]byte(ooklaResultJSON), &result); err != nil {
		t.Fatal(err)
	}
	if err := result.check("eth1", 123); err != errOoklaDevice {
		t.Fatal(err)
	}
	if err := result.check("pppoe-wan", 456); err != errOoklaServer {
		t.Fatal(err)
	}
	result.Interface.Name = ""
	if err := result.check("eth1", 123); err != errOoklaDevice {
		t.Fatal(err)
	}
	for _, input := range []string{
		`{"type":"result"}`, `{"type":"ping","ping":{"latency":-1}}`, `{"type":"result","packetLoss":101}`,
		strings.Replace(ooklaResultJSON, "120000000", "null", 1), strings.Replace(ooklaResultJSON, "3400000000", "-1", 1),
	} {
		var e ooklaEvent
		if err := json.Unmarshal([]byte(input), &e); err != nil {
			t.Fatal(err)
		}
		if err := new(ooklaStream).consume(e); err != errOoklaOutput {
			t.Fatal(input, err)
		}
	}
	var list ooklaEvent
	if err := json.Unmarshal([]byte(`{"type":"serverList","servers":[{"id":123,"name":"Example","location":"Paris","country":"France"},{"id":0,"name":"bad"},{"id":1,"name":"bad\r"}]}`), &list); err != nil || len(list.Servers) != 3 || !list.Servers[0].valid() || list.Servers[1].valid() || list.Servers[2].valid() {
		t.Fatal(list, err)
	}
}

func TestOoklaProcessBounds(t *testing.T) {
	for _, input := range []string{"bad json", strings.Repeat("x", 70000), strings.Repeat("\n", 1<<20), `{"type":"error","message":"Failed to resolve secret.example"}`} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cmd := exec.CommandContext(ctx, "/bin/cat")
		cmd.Stdin = strings.NewReader(input)
		err := ooklaRead(ctx, cmd, new(ooklaStream).consume)
		cancel()
		if err == nil || strings.Contains(err.Error(), "secret.example") || cmd.ProcessState == nil {
			t.Fatalf("err %v state %v", err, cmd.ProcessState)
		}
		if strings.Contains(input, "resolve") && !strings.Contains(err.Error(), "DNS") {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sleep", "60")
	err := ooklaRead(ctx, cmd, new(ooklaStream).consume)
	if err == nil || !strings.Contains(err.Error(), "超时") || cmd.ProcessState == nil || cmd.ProcessState.Success() {
		t.Fatalf("err %v state %v", err, cmd.ProcessState)
	}
	var log ooklaDiagnostic
	for range 5 {
		n, err := log.Write(make([]byte, 4096))
		if err != nil || n != 4096 {
			t.Fatal(n, err)
		}
	}
	if len(log) != 4096 {
		t.Fatal(len(log))
	}
}

func TestOoklaArchive(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "speedtest")
	makeArchive := func(name string, kind byte, size int64) (ooklaBuild, []byte) {
		t.Helper()
		var archive bytes.Buffer
		gz := gzip.NewWriter(&archive)
		tw := tar.NewWriter(gz)
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: kind, Size: size, Mode: 0777}); err != nil {
			t.Fatal(err)
		}
		data := bytes.Repeat([]byte{'x'}, int(size))
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
		if tw.Close() != nil || gz.Close() != nil {
			t.Fatal("archive")
		}
		return ooklaBuild{binary: fmt.Sprintf("%x", sha256.Sum256(data)), archive: fmt.Sprintf("%x", sha256.Sum256(archive.Bytes()))}, archive.Bytes()
	}
	for _, tc := range []struct {
		name string
		kind byte
		size int64
	}{
		{"../speedtest", tar.TypeReg, 1}, {"speedtest", tar.TypeSymlink, 0}, {"speedtest", tar.TypeReg, ooklaMaxBinary + 1}, {"speedtest", tar.TypeReg, 0},
	} {
		b, data := makeArchive(tc.name, tc.kind, tc.size)
		if err := b.install(context.Background(), bytes.NewReader(data), dest); err != errOoklaVerify {
			t.Fatal(tc, err)
		}
	}
	b, data := makeArchive("speedtest", tar.TypeReg, 10)
	modified := b
	modified.binary = "wrong"
	if err := modified.install(context.Background(), bytes.NewReader(data), dest); err != errOoklaVerify {
		t.Fatal(err)
	}
	if err := b.install(context.Background(), bytes.NewReader(data[1:]), dest); err != errOoklaVerify {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := b.install(ctx, bytes.NewReader(data), dest); err == nil {
		t.Fatal("cancelled install published")
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("temporary files", files, err)
	}
	if err := b.install(context.Background(), bytes.NewReader(data), dest); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(dest); err != nil || info.Mode() != 0755 || info.Size() != 10 {
		t.Fatal(info, err)
	}
	if err := b.install(context.Background(), bytes.NewReader(data), dest); err != errOoklaInstall {
		t.Fatal(err)
	}
}
