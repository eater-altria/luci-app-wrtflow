package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCLIFramingBudget(t *testing.T) {
	raw := "{}" + strings.Repeat(" ", maxRequest-2)
	for _, s := range []string{raw, raw + "\n"} {
		if b, err := readCommandFrame(strings.NewReader(s)); err != nil || string(b) != raw {
			t.Fatal(len(b), err)
		}
	}
	for _, suffix := range []string{" ", " \n", "\n\n", "\n{}"} {
		if _, err := readCommandFrame(strings.NewReader(raw + suffix)); !errors.Is(err, errInvalid) {
			t.Fatalf("accepted extra bytes %q", suffix)
		}
	}
}

func testGateway(t *testing.T) *gateway {
	t.Helper()
	r := isolatedRuntime()
	c := openSettings(t.TempDir(), r)
	return &gateway{r: r, config: c, life: context.Background(), stream: make(chan struct{}, 1)}
}

func TestAPISeparation(t *testing.T) {
	g := testGateway(t)
	count := 0
	g.r.modules["test"] = Module{
		Read: func(ctx context.Context, r *Runtime, op string, args json.RawMessage) (any, error) {
			if op == "expose" {
				return nil, errors.New("https://credential.invalid/path")
			}
			if op == "panic" {
				panic("credentials")
			}
			if op != "status" {
				return nil, errMethod
			}
			return count, nil
		},
		Write: func(ctx context.Context, r *Runtime, op string, args json.RawMessage) (any, error) {
			if op != "increment" {
				return nil, errMethod
			}
			count++
			return count, nil
		}}
	for _, tc := range []struct {
		payload string
		write   bool
		want    string
	}{
		{`{"version":1,"method":"test.increment"}`, false, `"error":"unknown_method"`},
		{`{"version":1,"method":"test.status"}`, false, `"data":0`},
		{`{"version":1,"method":"test.increment","admin":true}`, false, `"error":"invalid_arguments"`},
		{`{"version":2,"method":"test.increment"}`, true, `"error":"unsupported_version"`},
		{`{"version":1,"method":"config.set"}`, false, `"error":"forbidden"`},
		{`{"version":1,"method":"test.increment"}`, true, `"data":1`},
		{`{"version":1,"method":"test.status"}`, false, `"data":1`},
		{`{"version":1,"method":"test.expose"}`, false, `"error":"operation_failed"`},
		{`{"version":1,"method":"test.panic"}`, false, `"error":"operation_failed"`},
		{`{"from":-600,"to":0,"target":"wan"}`, false, `"target":"wan"`},
		{`{"from":-600,"to":0,"target":"wan"}`, true, `"error":"invalid_arguments"`},
	} {
		a, b := net.Pipe()
		go g.reply(a, tc.write)
		b.SetDeadline(time.Now().Add(time.Second))
		if _, err := io.WriteString(b, tc.payload+"\n"); err != nil {
			t.Fatal(err)
		}
		resp, err := io.ReadAll(b)
		b.Close()
		if err != nil || !json.Valid(resp) || !strings.Contains(string(resp), tc.want) || bytes.Contains(resp, []byte("credential")) {
			t.Error(tc, err, string(resp))
		}
	}
}
func TestEventsResumeAndCancel(t *testing.T) {
	g := testGateway(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	g.r.Emit("wan.down", "wan", "down", "warning")
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		result, err := g.events(ctx, []byte(`{"after":1,"wait":2}`))
		if err != nil {
			t.Error(err)
			return
		}
		ev := result.(map[string]any)["events"].([]Event)
		if len(ev) != 1 || ev[0].ID != 2 {
			t.Error("unexpected event batch", ev)
		}
	}()
	g.r.Emit("wan.up", "wan", "up", "info")
	wg.Wait()
	cancel()
	if _, err := g.events(ctx, []byte(`{"after":2,"wait":1}`)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := g.events(context.Background(), []byte(`{"wait":99}`)); err == nil {
		t.Fatal("unbounded event stream")
	}
}
func TestRPCSignature(t *testing.T) {
	var b bytes.Buffer
	if err := rpcPlugin([]string{"list"}, nil, &b); err != nil {
		t.Fatal(err)
	}
	var methods map[string]map[string]any
	if err := json.Unmarshal(b.Bytes(), &methods); err != nil || len(methods) != 2 || methods["read"] == nil || methods["manage"] == nil {
		t.Fatal(err, b.String())
	}
	if rpcPlugin([]string{"call", "other"}, strings.NewReader("{}"), &b) == nil {
		t.Fatal("unregistered rpcd method")
	}
}

func TestGatewayRejectsTrailingFrames(t *testing.T) {
	g := testGateway(t)
	called := false
	g.r.modules["test"] = Module{Write: func(ctx context.Context, r *Runtime, op string, args json.RawMessage) (any, error) {
		called = true
		return 42, nil
	}}
	a, b := net.Pipe()
	go g.reply(a, true)
	b.SetDeadline(time.Now().Add(time.Second))
	if _, err := io.WriteString(b, "{\"version\":1,\"method\":\"test.change\"} {}\n"); err != nil {
		t.Fatal(err)
	}
	reply, err := io.ReadAll(b)
	b.Close()
	if err != nil || called || !strings.Contains(string(reply), "invalid_arguments") {
		t.Errorf("bad frame executed %v %s", err, reply)
	}
	for _, text := range []string{"{} {}", "{}" + strings.Repeat(" ", maxRequest*3)} {
		if err := rpcPlugin([]string{"call", "manage"}, strings.NewReader(text), io.Discard); !errors.Is(err, errInvalid) {
			t.Error("rpc stdin accepted trailing input")
		}
	}
}
