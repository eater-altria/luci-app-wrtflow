package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	maxRequest  = 72 << 10
	maxResponse = 2 * MiB
	adminSocket = runDir + "/manage.sock"
)

type apiRequest struct {
	Version int             `json:"version"`
	Method  string          `json:"method"`
	Args    json.RawMessage `json:"args"`
}

type apiResponse struct {
	Version int    `json:"version"`
	Data    any    `json:"data,omitempty"`
	Error   string `json:"error,omitempty"`
}

var methodPattern = regexp.MustCompile(`^[a-z]{1,24}\.[a-z][a-zA-Z0-9_]{0,31}$`)
var codePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)

type gateway struct {
	r           *Runtime
	config      *settings
	state       *stateStore
	manage      sync.Mutex
	group       sync.WaitGroup
	life        context.Context
	stream      chan struct{}
	readerLimit func() int
	readMu      sync.Mutex
	readers     int
	readable    chan struct{}
}

func errorCode(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "timeout"
	}
	if codePattern.MatchString(err.Error()) {
		return err.Error()
	}
	return "operation_failed"
}

func (g *gateway) events(ctx context.Context, args json.RawMessage) (any, error) {
	var q struct {
		After uint64 `json:"after"`
		Wait  int    `json:"wait"`
	}
	if decodeArgs(args, &q) != nil || q.Wait < 0 || q.Wait > 3 {
		return nil, errInvalid
	}
	r := g.r
	if err := acquireUntil(ctx, r.mu.TryRLock); err != nil {
		return nil, err
	}
	ch := r.changed
	current := r.seq
	r.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if q.Wait > 0 && current == q.After {
		select {
		case g.stream <- struct{}{}:
			defer func() { <-g.stream }()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-ch:
			case <-time.After(time.Duration(q.Wait) * time.Second):
			}
		default:
			return nil, errors.New("busy")
		}
	}
	if err := acquireUntil(ctx, r.mu.TryRLock); err != nil {
		return nil, err
	}
	defer r.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	events := make([]Event, 0)
	reset := q.After > r.seq || q.After > 0 && (q.After <= r.bootCursor || len(r.events) > 0 && r.events[0].ID > q.After+1)
	for _, e := range r.events {
		if reset || e.ID > q.After {
			events = append(events, e)
		}
	}
	return map[string]any{"events": events, "last": r.seq, "reset": reset}, nil
}

func (g *gateway) call(ctx context.Context, q apiRequest, write bool) (any, error) {
	if q.Version != 1 {
		return nil, errors.New("unsupported_version")
	}
	if !methodPattern.MatchString(q.Method) {
		return nil, errMethod
	}
	if len(q.Args) == 0 {
		q.Args = json.RawMessage("{}")
	}
	if p := bytes.TrimSpace(q.Args); len(p) == 0 || p[0] != '{' {
		return nil, errInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if write {
		if !g.manage.TryLock() {
			return nil, errors.New("busy")
		}
		defer g.manage.Unlock()
	}
	switch q.Method {
	case "config.get", "config.set":
		if write != (q.Method == "config.set") {
			return nil, errors.New("forbidden")
		}
		out, err := g.config.handleContext(ctx, write, q.Args)
		if write && (err == nil || errors.Is(err, errSync)) {
			// A profile change may increase the limit while every existing
			// reader is still busy. Wake queued requests to recheck it.
			g.readMu.Lock()
			g.wakeReaders()
			g.readMu.Unlock()
		}
		return out, err
	case "events.list":
		if write {
			return nil, errMethod
		}
		return g.events(ctx, q.Args)
	case "history.query", "history.dashboard":
		var params Query
		if write || decodeArgs(q.Args, &params) != nil {
			return nil, errInvalid
		}
		if q.Method == "history.dashboard" {
			return g.r.dashboard(ctx, params)
		}
		h, st, err := g.r.View(ctx)
		if err != nil {
			return nil, err
		}
		return h.queryContext(ctx, params, st, g.r.now().Unix(), nil)
	}
	name, op, _ := strings.Cut(q.Method, ".")
	mod, exists := g.r.modules[name]
	if !exists {
		return nil, errMethod
	}
	handler := mod.Read
	if write {
		handler = mod.Write
	}
	if handler == nil {
		return nil, errMethod
	}
	guarded := q.Method == "integrations.summary" || q.Method == "integrations.metrics" || q.Method == "storage.status" ||
		q.Method == "alerts.status" || q.Method == "alerts.history" || q.Method == "quality.summary"
	var revision string
	if guarded && g.config != nil {
		var err error
		_, revision, err = g.config.record(ctx, name)
		if err != nil {
			return nil, err
		}
	}
	needsVersion := q.Method == "integrations.confirmCleanup" || q.Method == "quality.speed" ||
		q.Method == "alerts.test" || q.Method == "alerts.ack" || q.Method == "alerts.mute"
	if write && (name == "storage" || needsVersion) {
		var a map[string]json.RawMessage
		if json.Unmarshal(q.Args, &a) != nil || g.config == nil {
			return nil, errInvalid
		}
		if _, ok := a["revision"]; ok || needsVersion {
			_, current, err := g.config.record(ctx, name)
			if err != nil {
				return nil, err
			}
			if json.Unmarshal(a["revision"], &revision) != nil || revision == "" || revision != current {
				return nil, errors.New("config_changed")
			}
			delete(a, "revision")
			q.Args, _ = json.Marshal(a)
		}
	}
	out, err := handler(ctx, g.r, op, q.Args)
	if err == nil && guarded && g.config != nil {
		// A revision crossing a read invalidates the entire result. Never
		// pair a stale inventory with a newly fetched editor or vice versa.
		_, current, err := g.config.record(ctx, name)
		if err != nil {
			return nil, err
		}
		if revision != current {
			return nil, errors.New("config_changed")
		}
		switch v := out.(type) {
		case diskStatus:
			v.Revision = revision
			out = v
		case alertSnapshot:
			out = struct {
				alertSnapshot
				Revision string `json:"revision"`
			}{v, revision}
		case map[string]any:
			v["revision"] = revision
		}
	}
	if err == nil && write && mod.Snapshot != nil && g.state != nil {
		if g.state.save(g.r, name) != nil {
			g.r.Emit("system.storage", name, "操作已在内存生效，状态尚未写入", "warning")
			return nil, errors.New("state_not_saved")
		}
	}
	return out, err
}

func (g *gateway) response(ctx context.Context, raw json.RawMessage, write bool) []byte {
	var q apiRequest
	var out any
	err := decodeArgs(raw, &q)
	if write && !uniqueJSON(raw) {
		err = errInvalid
	}
	// Commands installed before v2 used a bare Query on data.sock.
	legacy := false
	if err != nil && !write {
		var old Query
		if decodeArgs(raw, &old) == nil && old.Target != "" {
			legacy = true
			q = apiRequest{1, "history.query", raw}
			err = nil
		}
	}
	if err == nil {
		out, err = g.call(ctx, q, write)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		out = apiResponse{Version: 1, Error: errorCode(err)}
	} else if !legacy {
		out = apiResponse{Version: 1, Data: out}
	}
	buf, e := json.Marshal(out)
	if ctx.Err() != nil && !write {
		return []byte(`{"version":1,"error":"timeout"}`)
	}
	if e != nil || len(buf) > maxResponse {
		return []byte(`{"version":1,"error":"response_limit"}`)
	}
	return buf
}

// EOF can also mean a traditional one-shot client has half-closed its
// request. An empty Unix write distinguishes EPIPE without sending data.
func watchReadPeer(ctx context.Context, c *net.UnixConn, cancel context.CancelFunc) {
	var extra [1]byte
	_, err := c.Read(extra[:])
	if errors.Is(err, io.EOF) {
		raw, e := c.SyscallConn()
		if e == nil {
			// A half-closed client can stop reading later. EOF is sticky so
			// polling Read again would spin. Only these clients need a timer.
			ticker := time.NewTicker(75 * time.Millisecond)
			defer ticker.Stop()
			for {
				var probe error
				if raw.Control(func(fd uintptr) { _, probe = syscall.Write(int(fd), nil) }) != nil || probe != nil {
					break
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}
	}
	cancel()
}

// Connections remain capped in accept. Keep a short, cancellable queue for
// simultaneous status/history reads, without admitting extra large queries.
func (g *gateway) enterRead(ctx context.Context) bool {
	g.readMu.Lock()
	defer g.readMu.Unlock()
	var timer *time.Timer
	for g.readers >= g.readerLimit() {
		if timer == nil {
			timer = time.NewTimer(350 * time.Millisecond)
			defer timer.Stop()
		}
		if g.readable == nil {
			g.readable = make(chan struct{})
		}
		wake := g.readable
		g.readMu.Unlock()
		select {
		case <-ctx.Done():
			g.readMu.Lock()
			return false
		case <-timer.C:
			g.readMu.Lock()
			return false
		case <-wake:
		}
		g.readMu.Lock()
	}
	if ctx.Err() != nil {
		return false
	}
	g.readers++
	return true
}

func (g *gateway) leaveRead() {
	g.readMu.Lock()
	g.readers--
	g.wakeReaders()
	g.readMu.Unlock()
}

func (g *gateway) wakeReaders() {
	if g.readable != nil {
		close(g.readable)
		g.readable = nil
	}
}

func (g *gateway) reply(c net.Conn, write bool) {
	defer c.Close()
	// A module error must not stop the sampler. Never log the request or panic data.
	defer func() {
		if recover() != nil {
			_, _ = io.WriteString(c, "{\"version\":1,\"error\":\"operation_failed\"}\n")
		}
	}()
	ttl := 5 * time.Second
	if write {
		ttl = 14 * time.Second
	}
	end := time.Now().Add(ttl)
	c.SetDeadline(end)
	stop := context.AfterFunc(g.life, func() { c.SetDeadline(time.Now()) })
	defer stop()
	// Exactly one complete newline-delimited frame per connection.
	raw, err := bufio.NewReader(io.LimitReader(c, maxRequest+1)).ReadBytes('\n')
	if err != nil || !json.Valid(raw) {
		_, _ = io.WriteString(c, "{\"version\":1,\"error\":\"invalid_arguments\"}\n")
		return
	}
	ctx, cancel := context.WithDeadline(g.life, end.Add(-100*time.Millisecond))
	defer cancel()
	if conn, ok := c.(*net.UnixConn); ok && !write {
		go watchReadPeer(ctx, conn, cancel)
	}
	if !write && g.readerLimit != nil {
		if !g.enterRead(ctx) {
			_, _ = io.WriteString(c, "{\"version\":1,\"error\":\"busy\"}\n")
			return
		}
		defer g.leaveRead()
	}
	_, _ = c.Write(append(g.response(ctx, raw, write), '\n'))
}

// Each socket has its own connection limit. A long administrator operation
// cannot consume the read budget and no requests start a new sampler.
func (g *gateway) accept(l net.Listener, write bool, n int) {
	slots := make(chan struct{}, n)
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		if len(slots) < cap(slots) {
			slots <- struct{}{}
			g.group.Add(1)
			go func() { defer g.group.Done(); defer func() { <-slots }(); g.reply(c, write) }()
		} else {
			c.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
			_, _ = io.WriteString(c, "{\"version\":1,\"error\":\"busy\"}\n")
			c.Close()
		}
	}
}

func rpcExchange(path string, payload []byte) ([]byte, error) {
	var frame bytes.Buffer
	if len(payload) > maxRequest || json.Compact(&frame, payload) != nil {
		return nil, errInvalid
	}
	c, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	deadline := 6 * time.Second
	if path == adminSocket {
		deadline = 15 * time.Second
	}
	c.SetDeadline(time.Now().Add(deadline))
	if _, err = c.Write(append(frame.Bytes(), '\n')); err != nil {
		return nil, err
	}
	buf, err := io.ReadAll(io.LimitReader(c, maxResponse+2))
	if err != nil || len(buf) > maxResponse+1 || !json.Valid(buf) {
		return nil, errors.New("unavailable")
	}
	return bytes.TrimSpace(buf), nil
}

// rpcd invokes a fixed executable with "list" or "call" and a method.
// Secrets and arbitrary parameters only travel over stdin and private sockets.
func rpcPlugin(args []string, input io.Reader, output io.Writer) error {
	if len(args) == 1 && args[0] == "list" {
		_, err := fmt.Fprintln(output, `{"read":{"version":0,"method":"","args":{},"request":"","cursor":""},"manage":{"version":0,"method":"","args":{},"request":""}}`)
		return err
	}
	if len(args) != 2 || args[0] != "call" || (args[1] != "read" && args[1] != "manage") {
		return errMethod
	}
	var params struct {
		apiRequest
		Request string `json:"request"`
		Session string `json:"ubus_rpc_session"`
		Cursor  string `json:"cursor"`
	}
	const maxEnvelope = 2*maxRequest + 1024
	body, inputErr := io.ReadAll(io.LimitReader(input, maxEnvelope+1))
	if inputErr != nil || len(body) > maxEnvelope || decodeArgs(body, &params) != nil {
		return errInvalid
	}
	if params.Cursor != "" {
		if args[1] != "read" || params.Request != "" || params.Version != 0 || params.Method != "" || params.Args != nil {
			return errInvalid
		}
		part, err := rpcContinue(runDir, params.Session, params.Cursor)
		if err != nil {
			return errInvalid
		}
		return part.send(output, runDir, params.Session)
	}
	if params.Version == 0 {
		params.Version = 1
	}
	buf, err := json.Marshal(params.apiRequest)
	if err != nil {
		return errInvalid
	}
	if params.Request != "" {
		buf = []byte(params.Request)
	}
	path := socketPath
	if args[1] == "manage" {
		path = adminSocket
	}
	resp, err := rpcExchange(path, buf)
	if err != nil {
		resp = []byte(`{"version":1,"error":"unavailable"}`)
	}
	// Preserve 64-bit integers and avoid blob conversion for the LuCI bridge.
	return rpcOutput(output, runDir, params.Session, params.Request != "", args[1] == "read", resp)
}

func bindSocket(path string) (net.Listener, error) {
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("unsafe_socket")
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	return net.Listen("unix", path)
}
