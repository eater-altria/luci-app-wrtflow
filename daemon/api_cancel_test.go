package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReadDeadlineWhileHistoryBusy(t *testing.T) {
	a, _ := isolatedService(t)
	for _, request := range []string{
		`{"version":1,"method":"analytics.report","args":{"from":1,"to":20,"zone":"UTC"}}`,
		`{"version":1,"method":"history.dashboard","args":{"target":"wan","from":1,"to":20}}`,
		`{"version":1,"method":"history.query","args":{"target":"wan","from":1,"to":20}}`,
		`{"version":1,"method":"system.summary","args":{"zone":"UTC"}}`,
		`{"version":1,"method":"system.status","args":{}}`,
		`{"version":1,"method":"storage.status","args":{}}`,
		`{"version":1,"method":"traffic.diagnostics","args":{"from":1,"to":20}}`,
	} {
		a.server.Lock()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		done := make(chan string, 1)
		go func() { done <- string(a.api.response(ctx, []byte(request), false)) }()
		select {
		case out := <-done:
			if !strings.Contains(out, `"error":"timeout"`) {
				t.Errorf("%s: %s", request, out)
			}
		case <-time.After(250 * time.Millisecond):
			t.Errorf("%s waited for a stale lock after deadline", request)
		}
		cancel()
		a.server.Unlock()
	}
}

func TestReadDisconnectCancelsLongPoll(t *testing.T) {
	a, c := isolatedService(t)
	addr := filepath.Join(filepath.Dir(c.history), "api")
	closeSockets, e := a.api.listen(addr, addr+"-admin")
	if e != nil {
		t.Fatal(e)
	}
	defer closeSockets()
	client, e := net.Dial("unix", addr)
	if e != nil {
		t.Fatal(e)
	}
	_, e = fmt.Fprintf(client, "{\"version\":1,\"method\":\"events.list\",\"args\":{\"after\":%d,\"wait\":3}}\n", a.r.seq)
	if e != nil {
		t.Fatal(e)
	}
	for _, want := range []int{1, 0} {
		if want == 0 {
			client.Close()
		}
		end := time.Now().Add(350 * time.Millisecond)
		for len(a.api.stream) != want && time.Now().Before(end) {
			time.Sleep(time.Millisecond)
		}
		if len(a.api.stream) != want {
			a.r.Emit("system.start", "", "test", "info")
			t.Fatalf("expected %d long polls after transition, have %d", want, len(a.api.stream))
		}
	}
}

func TestReadHalfCloseReturnsFullReply(t *testing.T) {
	a, c := isolatedService(t)
	addr := filepath.Join(filepath.Dir(c.history), "api")
	closeSockets, e := a.api.listen(addr, addr+"-admin")
	if e != nil {
		t.Fatal(e)
	}
	defer closeSockets()
	client, e := net.Dial("unix", addr)
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	client.SetDeadline(time.Now().Add(time.Second))
	if _, e = fmt.Fprintln(client, `{"version":1,"method":"system.status"}`); e != nil {
		t.Fatal(e)
	}
	if e = client.(*net.UnixConn).CloseWrite(); e != nil {
		t.Fatal(e)
	}
	out, e := io.ReadAll(client)
	if e != nil || !json.Valid(out) || !strings.Contains(string(out), `"data"`) {
		t.Fatalf("partial response %s %v", out, e)
	}
}
