package main

import (
	"context"
	"encoding/json"
	"path/filepath"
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
