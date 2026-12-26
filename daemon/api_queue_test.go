package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Each dashboard asks for both history and status. With a single active
// reader, simultaneous pages must be able to share it without a retry storm.
func TestDashboardReadBurst(t *testing.T) {
	for _, busy := range []bool{false, true} {
		name := "burst"
		if busy {
			name = "bounded"
		}
		t.Run(name, func(t *testing.T) {
			a, c := isolatedService(t)
			addr := filepath.Join(filepath.Dir(c.history), "burst.sock")
			a.api.readerLimit = func() int { return 1 }
			entered, release := make(chan struct{}, 8), make(chan struct{})
			a.r.modules["burst"] = Module{Read: func(ctx context.Context, r *Runtime, op string, raw json.RawMessage) (any, error) {
				entered <- struct{}{}
				select {
				case <-release:
					return 1, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}}
			stop, err := a.api.listen(addr, addr+".admin")
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
			results := make(chan string, 8)
			query := func() {
				got, err := rpcExchange(addr, []byte(`{"version":1,"method":"burst.read"}`))
				var out apiResponse
				if err != nil || json.Unmarshal(got, &out) != nil {
					results <- "connection failed"
					return
				}
				if out.Error == "" && out.Data != float64(1) {
					results <- "invalid payload"
					return
				}
				results <- out.Error
			}
			go query()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				close(release)
				t.Fatal("first reader did not enter")
			}
			for i := 0; i < 7; i++ {
				go query()
			}
			time.Sleep(45 * time.Millisecond)
			if len(entered) > 0 || len(results) > 0 {
				t.Errorf("while first request was active, %d ran and %d terminated", len(entered), len(results))
			}
			if busy {
				for i := 0; i < 7; i++ {
					select {
					case result := <-results:
						if result != "busy" {
							t.Errorf("unbounded wait %q", result)
						}
					case <-time.After(time.Second):
						close(release)
						t.Fatal("queue exceeded one second")
					}
				}
			}
			close(release)
			remaining := 8
			if busy {
				remaining = 1
			}
			for i := 0; i < remaining; i++ {
				if result := <-results; result != "" {
					t.Errorf("burst request %q", result)
				}
			}
			query()
			if result := <-results; result != "" {
				t.Fatal("reader slot leaked", result)
			}
		})
	}
}

func TestEventsReadBudget(t *testing.T) {
	a, _ := isolatedService(t)
	a.r.mu.Lock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	done := make(chan string, 1)
	go func() {
		done <- string(a.api.response(ctx, []byte(`{"version":1,"method":"events.list","args":{"wait":0}}`), false))
	}()
	time.Sleep(180 * time.Millisecond)
	if len(done) == 0 {
		t.Error("events.list still blocked after deadline")
	}
	a.r.mu.Unlock()
	if got := <-done; !strings.Contains(got, "timeout") {
		t.Error(got)
	}
}
func TestReadersObserveProfileIncrease(t *testing.T) {
	t.Run("saved", func(t *testing.T) { checkReaderIncrease(t, false) })
	t.Run("sync error", func(t *testing.T) { checkReaderIncrease(t, true) })
}
func checkReaderIncrease(t *testing.T, failSync bool) {
	a, _ := isolatedService(t)
	g := a.api
	profile := func(name string) {
		out := g.response(context.Background(), []byte(fmt.Sprintf(`{"version":1,"method":"config.set","args":{"module":"system","config":{"profile":%q}}}`, name)), true)
		want := "\"data\""
		if failSync && name == "standard" {
			want = `"error":"config_sync_uncertain"`
		}
		if !bytes.Contains(out, []byte(want)) {
			t.Fatal(string(out))
		}
	}
	profile("lite")
	for i := 0; i < 2; i++ {
		if !g.enterRead(context.Background()) {
			t.Fatal()
		}
		defer g.leaveRead()
	}
	old := make(chan bool, 1)
	start := time.Now()
	go func() { old <- g.enterRead(context.Background()) }()
	deadline := time.Now().Add(time.Second)
	for {
		if time.Now().After(deadline) {
			t.Fatal("queue not reached")
		}
		g.readMu.Lock()
		queued := g.readable != nil
		g.readMu.Unlock()
		if queued {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if failSync {
		save := g.config.write
		g.config.write = func(key string, v []byte) error {
			if err := save(key, v); err != nil {
				return err
			}
			return errSync
		}
	}
	profile("standard")
	fresh := g.enterRead(context.Background())
	if fresh {
		defer g.leaveRead()
	}
	admitted := <-old
	if admitted {
		defer g.leaveRead()
	}
	if !admitted || !fresh {
		t.Error("older waiter missed capacity increase")
	}
	t.Log("limit", g.readerLimit(), "fresh", fresh, "queued", admitted, "elapsed", time.Since(start))
}
func TestEventsWakeCancellation(t *testing.T) {
	a, _ := isolatedService(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	args := []byte(fmt.Sprintf(`{"wait":3,"after":%d}`, a.r.seq))
	go func() { _, e := a.api.events(ctx, args); done <- e }()
	deadline := time.Now().Add(time.Second)
	for len(a.api.stream) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("stream not occupied")
		}
		time.Sleep(time.Millisecond)
	}
	a.r.mu.Lock()
	close(a.r.changed)
	a.r.changed = make(chan struct{})
	time.Sleep(30 * time.Millisecond)
	cancel()
	time.Sleep(120 * time.Millisecond)
	if len(a.api.stream) != 0 {
		t.Error("cancelled event waiter retained stream slot")
	}
	t.Log("after cancel stream", len(a.api.stream), "returned", len(done))
	a.r.mu.Unlock()
	if err := <-done; err != context.Canceled {
		t.Fatal(err)
	}
}
