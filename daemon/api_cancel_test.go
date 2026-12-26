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

func TestCloseAfterHalfCloseCancelsPendingRead(t *testing.T) {
	a, c := isolatedService(t)
	addr := filepath.Join(filepath.Dir(c.history), "api")
	closeSockets, err := a.api.listen(addr, addr+"-admin")
	checkedF01(t, err)
	defer closeSockets()
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: addr, Net: "unix"})
	checkedF01(t, err)
	defer conn.Close()
	_, err = fmt.Fprintf(conn, "{\"version\":1,\"method\":\"events.list\",\"args\":{\"after\":%d,\"wait\":3}}\n", a.r.seq)
	checkedF01(t, err)
	until := time.Now().Add(500 * time.Millisecond)
	for len(a.api.stream) == 0 && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	checkedF01(t, conn.CloseWrite())
	time.Sleep(100 * time.Millisecond)
	if len(a.api.stream) != 1 {
		t.Fatal("half-close lost the requested reply")
	}
	checkedF01(t, conn.Close())
	until = time.Now().Add(350 * time.Millisecond)
	for len(a.api.stream) != 0 && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if len(a.api.stream) != 0 {
		a.r.Emit("system.start", "", "finish", "info")
		t.Fatal("stream still held after full close")
	}
}

func TestReadDeadlineDuringConfigSync(t *testing.T) {
	a, _ := isolatedService(t)
	entered, release := make(chan struct{}), make(chan struct{})
	a.api.config.write = func(string, []byte) error { close(entered); <-release; return nil }
	saved := make(chan []byte, 1)
	go func() {
		saved <- a.api.response(context.Background(), []byte(`{"version":1,"method":"config.set","args":{"module":"system","config":{"interval":6}}}`), true)
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("expected config write")
	}
	defer func() {
		close(release)
		if out := <-saved; !strings.Contains(string(out), `"revision"`) {
			t.Error(string(out))
		}
	}()
	for _, method := range []string{"config.get", "storage.status", "integrations.summary"} {
		args := "{}"
		if method == "config.get" {
			args = `{"module":"storage"}`
		}
		req := fmt.Sprintf(`{"version":1,"method":%q,"args":%s}`, method, args)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		done := make(chan []byte, 1)
		go func() { done <- a.api.response(ctx, []byte(req), false) }()
		select {
		case out := <-done:
			if !strings.Contains(string(out), `"error":"timeout"`) && !strings.Contains(string(out), `"data"`) {
				t.Error(method, string(out))
			}
		case <-time.After(220 * time.Millisecond):
			t.Errorf("%s is still waiting for a write after the query deadline", method)
		}
		cancel()
	}
}
