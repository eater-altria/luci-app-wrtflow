//go:build ignore

package main

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHTTPControl(t *testing.T) {
	original := client.Transport
	defer func() { client.Transport = original }()
	const good = `{"version":1,"data":{"last":0,"covered":0}}`
	const media = "application/json"
	full := good + strings.Repeat(" ", (4<<20)-len(good))
	for _, tc := range []struct {
		name, mime, body string
		ok               bool
	}{
		{"zero", "Application/JSON; charset=utf-8", good, true},
		{"limit", media, full, true},
		{"over", media, full + "!", false},
		{"wrong type", media + "p", good, false},
		{"version", media, strings.Replace(good, ":1", ":42", 1), false},
		{"error", media, `{"error":"private","version":1,"data":{"last":0,"covered":0}}`, false},
		{"missing", media, `{"version":1,"data":{}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) { checkResponse(t, tc.mime, tc.body, tc.ok) })
	}
	for _, bad := range []string{"null", "-1", "true", `"0"`, "1.5"} {
		checkResponse(t, media, strings.ReplaceAll(good, ":0", ":"+bad), false)
	}
}

func checkResponse(t *testing.T, mime, body string, ok bool) {
	t.Helper()
	client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {mime}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for _, m := range []string{"history.dashboard", "system.status"} {
		err := request(m, nil, 1234)
		if (err == nil) != ok || err != nil && strings.Contains(err.Error(), "private") {
			t.Fatalf("%s unexpected response, want success=%v", m, ok)
		}
	}
}

func TestHTTPDeadlinesAndPrivacy(t *testing.T) {
	original := client.Transport
	defer func() { client.Transport = original }()
	for _, m := range []string{"static", "system.status", "history.dashboard"} {
		want := 22 * time.Second
		if m == "static" {
			want = 5 * time.Second
		}
		client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			deadline, ok := r.Context().Deadline()
			if !ok || time.Until(deadline) > want || time.Until(deadline) < want-time.Second {
				t.Errorf("%s deadline", m)
			}
			return nil, errors.New("Set-Cookie: private")
		})
		if err := request(m, nil, 1234); err == nil || strings.Contains(err.Error(), "private") {
			t.Errorf("%s transport failure exposed", m)
		}
	}
}
