package todoist

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
)

func TestRetries_OnlyReads(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		call   func(*Client) error
		want   int32
	}{
		{"read 503", 503, func(c *Client) error { _, err := c.GetTask(t.Context(), "1"); return err }, 3},
		{"read 429", 429, func(c *Client) error { _, err := c.GetTask(t.Context(), "1"); return err }, 3},
		{"read 404", 404, func(c *Client) error { _, err := c.GetTask(t.Context(), "1"); return err }, 1},
		{"create 503", 503, func(c *Client) error { _, err := c.CreateTask(t.Context(), nil); return err }, 1},
		{"create 429", 429, func(c *Client) error { _, err := c.CreateTask(t.Context(), nil); return err }, 1},
		{"delete 503", 503, func(c *Client) error { return c.DeleteTask(t.Context(), "1") }, 1},
	} {
		var calls atomic.Int32
		c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.WriteHeader(tc.status)
		})
		c.SetRetries(2, time.Millisecond)
		if err := tc.call(c); err == nil || calls.Load() != tc.want {
			t.Errorf("%s: %d calls, want %d, error %v", tc.name, calls.Load(), tc.want, err)
		}
	}
}

func TestRetries_RecoverAndStop(t *testing.T) {
	var calls atomic.Int32
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, `{"id":"1"}`)
	})
	c.SetRetries(3, time.Millisecond)
	if _, err := c.GetTask(t.Context(), "1"); err != nil || calls.Load() != 2 {
		t.Errorf("%d calls, %v", calls.Load(), err)
	}

	// A long Retry-After doesn't hold the caller, a cancelled call ends at once.
	calls.Store(0)
	c, _ = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	c.SetRetries(3, time.Hour)
	start := time.Now()
	if _, err := c.GetTask(t.Context(), "1"); err == nil || calls.Load() != 1 {
		t.Errorf("%d calls, %v", calls.Load(), err)
	}
	c, _ = newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) })
	c.SetRetries(3, 20*time.Second)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.GetTask(ctx, "1"); err == nil || time.Since(start) > 5*time.Second {
		t.Errorf("took %v, %v", time.Since(start), err)
	}
}

func TestListCache(t *testing.T) {
	var reads atomic.Int32
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			reads.Add(1)
		}
		_, _ = io.WriteString(w, `{"results":[{"id":"1","name":"A"}]}`)
	})
	read := func(want int32, what string, get func(context.Context) ([]byte, error)) {
		t.Helper()
		if _, err := get(t.Context()); err != nil || reads.Load() != want {
			t.Errorf("%s: %d reads, want %d, %v", what, reads.Load(), want, err)
		}
	}
	read(1, "first", c.GetLabels)
	read(1, "cached", c.GetLabels)
	read(2, "projects are separate", c.GetProjects)
	_, _ = c.CreateLabel(t.Context(), nil)
	read(3, "after create", c.GetLabels)
	_, _ = c.UpdateLabel(t.Context(), "1", nil)
	read(4, "after update", c.GetLabels)
	_ = c.DeleteLabel(t.Context(), "1")
	read(5, "after delete", c.GetLabels)
	read(5, "projects still cached", c.GetProjects)
	if _, err := c.ListProjects(t.Context()); err != nil || reads.Load() != 6 {
		t.Errorf("the bot must read fresh projects: %d, %v", reads.Load(), err)
	}

	version := c.lists.version("/labels")
	c.lists.invalidate("/labels")
	c.lists.put("/labels", version, []byte("old"))
	if _, ok := c.lists.get("/labels"); ok {
		t.Error("a list read before a change was cached after it")
	}
}

func TestCompactList_NeverExceedsLimit(t *testing.T) {
	for _, n := range []int{3, 200, 400, 3000} {
		items := make([]string, n)
		for i := range items {
			items[i] = fmt.Sprintf(`{"id":"id%d","name":"Проект номер %d","color":"charcoal","view_style":"list","is_shared":false,"created_at":"2026-01-01T00:00:00Z","updated_at":"x","description":"","access":{"visibility":"restricted"}}`, i, i)
		}
		raw := `{"next_cursor":null,"results":[` + strings.Join(items, ",") + `]}`
		text := compactList([]byte(raw))
		var out struct {
			Results []struct{ ID, Name, Color string }
			Note    string
		}
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatal(err)
		}
		if len(text) > maxListBytes || len(out.Results) == 0 || out.Results[0].Name == "" {
			t.Errorf("%d: %d bytes, %d results", n, len(text), len(out.Results))
		}
		if short := out.Note == ""; short != (out.Results[0].Color != "") || len(out.Results) < n && short {
			t.Errorf("%d: %d results, note %q", n, len(out.Results), out.Note)
		}
		t.Logf("%d projects: %d -> %d bytes, %d kept", n, len(raw), len(text), len(out.Results))
	}
}

func TestCreateTask_AnswersCompactly(t *testing.T) {
	raw := rawTask(1, "note")
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, raw) })
	res, err := NewMCPServer(c).createTask(t.Context(), callToolRequest(map[string]any{"content": "a"}))
	if err != nil || res.IsError {
		t.Fatal(res, err)
	}
	want := `{"added_at":"2026-04-09T11:24:16.159596Z","content":"Water <the> plants 1","description":"note","due":{"date":"2027-01-10","is_recurring":true,"string":"every 2 weeks"},"id":"id1","priority":1,"project_id":"p1"}`
	text := res.Content[0].(mcp.TextContent).Text
	if text != want {
		t.Errorf("got %s", text)
	}
	var pretty any
	_ = json.Unmarshal([]byte(raw), &pretty)
	before, _ := json.MarshalIndent(pretty, "", "  ")
	t.Logf("one task: %d -> %d bytes", len(before), len(text))
}
