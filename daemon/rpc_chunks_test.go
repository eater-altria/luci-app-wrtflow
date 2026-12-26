package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestRPCChunkSnapshot(t *testing.T) {
	for _, pattern := range []string{"测🟢试", "<>&", "\\\\", "\u2028"} {
		dir := t.TempDir()
		raw := []byte(`{"version":1,"data":[18446744073709551615,"` + strings.Repeat(pattern, (maxResponse-64)/len(pattern)) + `"]}`)
		if !json.Valid(raw) {
			t.Fatal("invalid sample")
		}
		original := bytes.Clone(raw)
		var wire bytes.Buffer
		if err := rpcOutput(&wire, dir, "A", true, true, raw); err != nil {
			t.Fatal(err)
		}
		clear(raw)
		var joined strings.Builder
		for i := 0; ; i++ {
			var p rpcPart
			if i >= 7 || wire.Len() >= 800<<10 || !utf8.Valid(wire.Bytes()) || json.Unmarshal(wire.Bytes(), &p) != nil || len(p.Response) == 0 {
				t.Fatal(i, wire.Len())
			}
			joined.WriteString(p.Response)
			if p.Next == "" {
				break
			}
			for _, bad := range []string{"../" + p.Next, p.Next[:32] + "00000001" + p.Next[40:], strings.Repeat("/", 48)} {
				if _, err := rpcContinue(dir, "A", bad); err == nil {
					t.Fatal("invalid token")
				}
			}
			if _, err := rpcContinue(dir, "B", p.Next); err == nil {
				t.Fatal("cross session")
			}
			next, err := rpcContinue(dir, "A", p.Next)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = rpcContinue(dir, "A", p.Next); err == nil {
				t.Fatal("reused")
			}
			wire.Reset()
			if err = next.encode(&wire); err != nil {
				t.Fatal(err)
			}
		}
		if !bytes.Equal(original, []byte(joined.String())) {
			t.Fatal("snapshot changed")
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
			t.Fatal(files, err)
		}
	}
}

func TestRPCChunkLimits(t *testing.T) {
	dir := t.TempDir()
	for _, mode := range [][2]bool{{false, true}, {false, false}, {true, false}} {
		var out bytes.Buffer
		if err := rpcOutput(&out, dir, "", mode[0], mode[1], bytes.Repeat([]byte("x"), rpcPartSize+1)); err != nil || !strings.Contains(out.String(), "response_limit") {
			t.Fatal(err)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	for _, method := range []string{"read", "manage"} {
		for _, input := range []string{`{"cursor":"abc","request":"{}"}`, `{"cursor":"abc","method":"system.status"}`, `{"cursor":"../../"}`} {
			if rpcPlugin([]string{"call", method}, strings.NewReader(input), io.Discard) == nil {
				t.Fatal(method, input)
			}
		}
	}
	var list bytes.Buffer
	if err := rpcPlugin([]string{"list"}, nil, &list); err != nil {
		t.Fatal(err)
	}
	var methods map[string]map[string]any
	if json.Unmarshal(list.Bytes(), &methods) != nil || methods["read"]["cursor"] != "" || methods["manage"]["cursor"] != nil {
		t.Fatal(list.String())
	}
}

func TestRPCChunkQuotaAndRace(t *testing.T) {
	dir := t.TempDir()
	const workers = 12
	tokens := make(chan string, workers)
	for i := 0; i < workers; i++ {
		go func() { token, _ := rpcStore(dir, "", []byte("tail")); tokens <- token }()
	}
	var stored []string
	for i := 0; i < workers; i++ {
		if token := <-tokens; token != "" {
			stored = append(stored, token)
		}
	}
	if len(stored) != rpcSlots {
		t.Fatal(len(stored))
	}
	for i := 0; i < workers; i++ {
		go func() { part, _ := rpcContinue(dir, "", stored[0]); tokens <- part.Response }()
	}
	successes := 0
	for i := 0; i < workers; i++ {
		if <-tokens == "tail" {
			successes++
		}
	}
	if successes != 1 {
		t.Fatal(successes)
	}
	old := time.Now().Add(-rpcLifetime - time.Second)
	for _, token := range stored[1:] {
		if err := os.Chtimes(filepath.Join(dir, rpcName("", token)), old, old); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := rpcContinue(dir, "", stored[1]); err == nil {
		t.Fatal("expired")
	}
	if _, err := rpcStore(dir, "", []byte("fresh")); err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
}

func TestRPCChunkRejectLinks(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := rpcStore(link, "", []byte("bad")); err == nil {
		t.Fatal("linked directory")
	}
	token, err := rpcStore(dir, "", []byte("good"))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, rpcName("", token))
	outside := filepath.Join(t.TempDir(), "original")
	if err = os.Rename(file, outside); err != nil {
		t.Fatal(err)
	}
	for _, makeLink := range []func(string, string) error{os.Symlink, os.Link} {
		if err = makeLink(outside, file); err != nil {
			t.Fatal(err)
		}
		if _, err = rpcContinue(dir, "", token); err == nil {
			t.Fatal("linked file")
		}
		if err = os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != "good" {
		t.Fatal(err)
	}
}

type rpcClosedPipe struct{}

func (rpcClosedPipe) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestRPCChunkFirstWriteFailure(t *testing.T) {
	dir := t.TempDir()
	raw := []byte(`"` + strings.Repeat("x", maxResponse-2) + `"`)
	for i := 0; i < rpcSlots; i++ {
		if err := rpcOutput(rpcClosedPipe{}, dir, "A", true, true, raw); err != io.ErrClosedPipe {
			t.Fatal(err)
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Errorf("leaked %d slots: %v", len(files), err)
	}
	var wire bytes.Buffer
	if err := rpcOutput(&wire, dir, "B", true, true, raw); err != nil {
		t.Fatal(err)
	}
	var part rpcPart
	if json.Unmarshal(wire.Bytes(), &part) != nil || part.Next == "" {
		t.Fatal("unavailable quota", wire.Len())
	}
	joined := part.Response
	for part.Next != "" {
		part, err = rpcContinue(dir, "B", part.Next)
		if err != nil {
			t.Fatal(err)
		}
		joined += part.Response
	}
	if joined != string(raw) {
		t.Fatal("changed response")
	}
}

func TestRPCChunkRotatedWriteFailure(t *testing.T) {
	dir := t.TempDir()
	other, err := rpcStore(dir, "B", []byte("safe"))
	if err != nil {
		t.Fatal(err)
	}
	token, err := rpcStore(dir, "A", bytes.Repeat([]byte("z"), rpcPartSize+1))
	if err != nil {
		t.Fatal(err)
	}
	part, err := rpcContinue(dir, "A", token)
	if err != nil || part.Next == "" {
		t.Fatal(err)
	}
	if err := part.send(rpcClosedPipe{}, dir, "A"); err != io.ErrClosedPipe {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	if tail, err := rpcContinue(dir, "B", other); err != nil || tail.Response != "safe" {
		t.Fatal(err)
	}
}
