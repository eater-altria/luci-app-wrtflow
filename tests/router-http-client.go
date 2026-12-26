//go:build ignore

// Run only inside the disposable ARM64 guest. Use fresh loopback connections
// and a private LuCI session, never the host's session or a proxy.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"
)

const base = "http://127.0.0.1"
const luci = base + "/cgi-bin/luci/admin/status/wrtflow"

var client = http.Client{
	Transport:     &http.Transport{DisableKeepAlives: true},
	Timeout:       22 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func request(method string, cookies []*http.Cookie, now int64) error {
	if method == "static" {
		r, err := client.Get(base + "/j14-probe.txt")
		if err != nil {
			return err
		}
		defer r.Body.Close()
		b, err := io.ReadAll(io.LimitReader(r.Body, 32))
		if err != nil || r.StatusCode != 200 || string(b) != "j14\n" {
			return fmt.Errorf("invalid static response (%d)", r.StatusCode)
		}
		return nil
	}
	args := map[string]any{}
	key := "last"
	if method == "history.dashboard" {
		args = map[string]any{"from": now - 300, "to": now, "target": "wan"}
		key = "covered"
	}
	b, err := json.Marshal(map[string]any{"version": 1, "method": method, "args": args})
	if err != nil {
		return err
	}
	form := url.Values{"request": {string(b)}}
	req, err := http.NewRequest("POST", luci+"/api", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	r, err := client.Do(req)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	var doc struct {
		Data  map[string]json.RawMessage
		Error any
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil || r.StatusCode != 200 ||
		!strings.Contains(r.Header.Get("Content-Type"), "application/json") ||
		json.Unmarshal(body, &doc) != nil || doc.Error != nil || doc.Data[key] == nil {
		return fmt.Errorf("invalid %s response (%d)", method, r.StatusCode)
	}
	return nil
}

func main() {
	if runtime.GOOS != "linux" || runtime.GOARCH != "arm64" || os.Args[0] != "/root/http-client" {
		panic("expected disposable guest fixture")
	}
	r, err := client.PostForm(luci, url.Values{"luci_username": {"root"}, "luci_password": {""}})
	if err != nil {
		panic(err)
	}
	r.Body.Close()
	cookies := r.Cookies()
	if (r.StatusCode != 302 && r.StatusCode != 303) || len(cookies) == 0 {
		panic("guest login failed")
	}
	now := time.Now().Unix()
	for i := 0; i < 4; i++ {
		for _, pair := range [][2]string{{"history.dashboard", "system.status"}, {"static", "static"}} {
			var ready, done sync.WaitGroup
			ready.Add(2)
			done.Add(2)
			start := make(chan struct{})
			var results [2]error
			for j, m := range pair {
				go func() {
					defer done.Done()
					ready.Done()
					<-start
					results[j] = request(m, cookies, now)
				}()
			}
			ready.Wait()
			close(start)
			done.Wait()
			if results[0] != nil || results[1] != nil {
				panic(fmt.Sprintf("round %d %v: %v", i, pair, results))
			}
		}
		time.Sleep(time.Second)
	}
	fmt.Println("guest-loopback 16/16")
}
