package todoist

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func callToolRequest(args map[string]any) mcp.CallToolRequest {
	return mcp.CallToolRequest{
		Params: mcp.CallToolParams{
			Arguments: args,
		},
	}
}

func TestMCPServer_CreateTask_MapsLabelsAndParent(t *testing.T) {
	var gotBody map[string]any
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/tasks" {
			t.Errorf("request: %s %s", r.Method, r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &gotBody); err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(`{"id":"task1"}`))
	})

	srv := NewMCPServer(client)
	result, err := srv.createTask(context.Background(), callToolRequest(map[string]any{
		"content":   "child",
		"parent_id": "parent1",
		"labels":    []any{"health", "todoist-bot"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("unexpected tool error: %+v", result)
	}
	if gotBody["content"] != "child" || gotBody["parent_id"] != "parent1" {
		t.Errorf("payload: %v", gotBody)
	}
	labels, ok := gotBody["labels"].([]any)
	if !ok || len(labels) != 2 || labels[0] != "health" || labels[1] != "todoist-bot" {
		t.Errorf("labels: %v", gotBody["labels"])
	}
}

func TestMCPServer_UpdateLabel_RequiresMutableField(t *testing.T) {
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("unexpected HTTP request")
	})
	srv := NewMCPServer(client)

	result, err := srv.updateLabel(context.Background(), callToolRequest(map[string]any{
		"label_id": "label1",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatalf("expected tool error, got %+v", result)
	}
}

func TestMCPServer_UpdateTask_AllowsClearingLabels(t *testing.T) {
	var gotBody map[string]any
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/tasks/task1" {
			t.Errorf("request: %s %s", r.Method, r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &gotBody); err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(`{"id":"task1"}`))
	})

	srv := NewMCPServer(client)
	result, err := srv.updateTask(context.Background(), callToolRequest(map[string]any{
		"task_id": "task1",
		"labels":  []any{},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("unexpected tool error: %+v", result)
	}
	labels, ok := gotBody["labels"].([]any)
	if !ok || len(labels) != 0 {
		t.Errorf("labels: %v", gotBody["labels"])
	}
}

func TestMCPServer_MoveTask_ClearsParentWithinCurrentProject(t *testing.T) {
	var gotBody map[string]any
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/tasks/task1":
			_, _ = w.Write([]byte(`{"id":"task1","project_id":"project1"}`))
			return
		case r.Method == http.MethodPost && r.URL.Path == "/tasks/task1/move":
		default:
			t.Fatalf("request: %s %s", r.Method, r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &gotBody); err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(`{"id":"task1"}`))
	})

	srv := NewMCPServer(client)
	result, err := srv.moveTask(context.Background(), callToolRequest(map[string]any{
		"task_id":      "task1",
		"clear_parent": true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("unexpected tool error: %+v", result)
	}
	if _, ok := gotBody["parent_id"]; !ok {
		t.Fatalf("parent_id missing from payload: %v", gotBody)
	}
	if gotBody["parent_id"] != nil {
		t.Errorf("parent_id: got %v, want nil", gotBody["parent_id"])
	}
	if gotBody["project_id"] != "project1" {
		t.Errorf("project_id: got %v, want project1", gotBody["project_id"])
	}
}

func TestMCPServer_MoveTask_RejectsConflictingParentArgs(t *testing.T) {
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("unexpected HTTP request")
	})
	srv := NewMCPServer(client)

	result, err := srv.moveTask(context.Background(), callToolRequest(map[string]any{
		"task_id":      "task1",
		"parent_id":    "parent1",
		"clear_parent": true,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatalf("expected tool error, got %+v", result)
	}
}

func TestMCPServer_GetTasks_FilterKeepsOtherConditions(t *testing.T) {
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/tasks/filter" || q.Get("query") != "today | overdue" || q.Get("project_id") != "p1" ||
			q.Get("cursor") != "c1" || q.Get("limit") != "200" {
			t.Errorf("request: %s", r.URL)
		}
		_, _ = w.Write([]byte(`{"results":[]}`))
	})
	srv := NewMCPServer(client)
	args := map[string]any{"filter": "today | overdue", "project_id": "p1", "cursor": "c1", "limit": 500.0}
	if res, err := srv.getTasks(context.Background(), callToolRequest(args)); err != nil || res.IsError {
		t.Fatal(res, err)
	}
	args["label"] = "home"
	if res, _ := srv.getTasks(context.Background(), callToolRequest(args)); !res.IsError {
		t.Error("filter with label accepted")
	}
}

func TestMCPServer_UpdateTask_ClearsDescription(t *testing.T) {
	var body string
	client, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		_, _ = w.Write([]byte(`{"id":"1"}`))
	})
	srv := NewMCPServer(client)
	res, _ := srv.updateTask(context.Background(), callToolRequest(map[string]any{"task_id": "1", "description": ""}))
	if res.IsError || body != `{"description":""}` {
		t.Errorf("%q %v", body, res)
	}
	body = ""
	res, _ = srv.updateTask(context.Background(), callToolRequest(map[string]any{"task_id": "1"}))
	if !res.IsError || body != "" {
		t.Errorf("empty update sent: %q", body)
	}
}

func TestMCPServer_OnlyReadsAreMarkedReadOnly(t *testing.T) {
	srv := server.NewMCPServer("test", "1")
	NewMCPServer(NewClient("token")).RegisterTools(srv)
	for name, tool := range srv.ListTools() {
		hint := tool.Tool.Annotations.ReadOnlyHint
		if got := hint != nil && *hint; got != strings.HasPrefix(name, "get_") {
			t.Errorf("%s: read-only %v", name, got)
		}
	}
}
