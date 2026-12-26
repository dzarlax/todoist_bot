package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dzarlax/todoist-bot/internal/config"
	"github.com/dzarlax/todoist-bot/internal/todoist"
)

func request(cfg *config.Config, method, path, key, body string) int {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("X-API-Key", key)
	w := httptest.NewRecorder()
	newHandler(cfg, todoist.NewClient("token")).ServeHTTP(w, r)
	return w.Code
}

func TestHandler_Access(t *testing.T) {
	const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`
	withKey := &config.Config{APIKey: "secret"}
	for _, tc := range []struct {
		name         string
		cfg          *config.Config
		method, path string
		key, body    string
		want         int
	}{
		{"health is open", withKey, "GET", "/health", "", "", 200},
		{"right key", withKey, "POST", "/todoist", "secret", initialize, 200},
		{"right key, slash", withKey, "POST", "/todoist/", "secret", initialize, 200},
		{"no key", withKey, "POST", "/todoist", "", initialize, 401},
		{"wrong key", withKey, "POST", "/todoist", "secret2", initialize, 401},
		{"key not configured", &config.Config{}, "POST", "/todoist", "", initialize, 503},
		{"key not configured, health", &config.Config{}, "GET", "/health", "", "", 200},
		{"no auth on purpose", &config.Config{MCPAllowNoAuth: true}, "POST", "/todoist", "", initialize, 200},
	} {
		if got := request(tc.cfg, tc.method, tc.path, tc.key, tc.body); got != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, got, tc.want)
		}
	}
	// The library refuses more than 4 MB unless told otherwise.
	for size, tooLarge := range map[int]bool{27 << 20: false, maxRequestBytes: true} {
		got := request(withKey, "POST", "/todoist", "secret", `{"x":"`+strings.Repeat("a", size)+`"}`)
		if (got == http.StatusRequestEntityTooLarge) != tooLarge {
			t.Errorf("request of %d bytes: %d", size, got)
		}
	}
}
