package todoist

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

type recorded struct {
	method, path string
	query        url.Values
	body         map[string]any
}

// toolbox calls the registered tools by name and records the API requests.
type toolbox struct {
	t        *testing.T
	client   *Client
	tools    map[string]*server.ServerTool
	requests []recorded
	answers  map[string]string // by path
}

func newToolbox(t *testing.T) *toolbox {
	b := &toolbox{t: t, answers: map[string]string{"/user": `{"tz_info":{"timezone":"Europe/Belgrade"}}`}}
	b.client, _ = newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		req := recorded{method: r.Method, path: r.URL.EscapedPath(), query: r.URL.Query()}
		if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			_ = json.NewDecoder(r.Body).Decode(&req.body)
		} else if r.Header.Get("Content-Type") == "text/csv" {
			data, _ := io.ReadAll(r.Body)
			req.body = map[string]any{"csv": string(data)}
		} else if commands := r.PostFormValue("commands"); commands != "" {
			var list []map[string]any
			_ = json.Unmarshal([]byte(commands), &list)
			req.body = map[string]any{list[0]["type"].(string): list[0]["args"]}
			b.requests = append(b.requests, req)
			status := b.answers["command"]
			if status == "" {
				status = `"ok"`
			}
			temp, _ := list[0]["temp_id"].(string)
			_, _ = fmt.Fprintf(w, `{"sync_status":{%q:%s},"temp_id_mapping":{%q:"new"}}`, list[0]["uuid"], status, temp)
			return
		} else if f, h, err := r.FormFile("file"); err == nil {
			data, _ := io.ReadAll(f)
			req.body = map[string]any{h.Filename: string(data)}
		}
		b.requests = append(b.requests, req)
		if answer, ok := b.answers[r.URL.Path]; ok {
			_, _ = io.WriteString(w, answer)
		} else if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"results":[],"next_cursor":null}`)
		} else {
			_, _ = io.WriteString(w, `{"id":"new"}`)
		}
	})
	srv := server.NewMCPServer("test", "1")
	NewMCPServer(b.client).RegisterTools(srv)
	b.tools = srv.ListTools()
	return b
}

func (b *toolbox) call(name string, a args) (string, bool) {
	b.t.Helper()
	b.requests = nil
	res, err := b.tools[name].Handler(context.Background(), callToolRequest(a))
	if err != nil {
		b.t.Fatal(name, err)
	}
	return res.Content[0].(mcp.TextContent).Text, !res.IsError
}

func TestTools_Requests(t *testing.T) {
	b := newToolbox(t)
	b.answers["/uploads"] = `{"file_url":"u"}`
	for _, tc := range []struct {
		tool   string
		args   args
		method string
		path   string
		want   args // body of a write, query of a read
	}{
		{"get_task", args{"task_id": "1"}, "GET", "/tasks/1", nil},
		{"reopen_task", args{"task_id": "1"}, "POST", "/tasks/1/reopen", nil},
		{"quick_add_task", args{"text": "a p1", "comment": "c", "reminder": "9am"}, "POST", "/tasks/quick", args{"text": "a p1", "note": "c", "reminder": "9am"}},
		{"create_task", args{"content": "a", "duration": 30.0, "deadline_date": "2027-01-01", "assignee_id": "42", "due_datetime": "2027-01-01T10:00:00"}, "POST", "/tasks",
			args{"content": "a", "duration": 30.0, "duration_unit": "minute", "deadline_date": "2027-01-01", "assignee_id": 42.0, "due_datetime": "2027-01-01T10:00:00"}},
		{"update_task", args{"task_id": "1", "clear_deadline": true, "clear_duration": true, "clear_assignee": true}, "POST", "/tasks/1",
			args{"deadline_date": nil, "duration": nil, "duration_unit": nil, "assignee_id": nil}},
		{"update_task", args{"task_id": "1", "content": "b", "deadline_date": "", "assignee_id": ""}, "POST", "/tasks/1", args{"content": "b"}},
		{"get_projects", args{"archived": true}, "GET", "/projects/archived", args{"limit": "200"}},
		{"get_collaborators", args{"project_id": "p"}, "GET", "/projects/p/collaborators", args{"limit": "200"}},
		{"create_project", args{"name": "P", "view_style": "board", "is_favorite": true}, "POST", "/projects", args{"name": "P", "view_style": "board", "is_favorite": true}},
		{"update_project", args{"project_id": "p", "is_favorite": false}, "POST", "/projects/p", args{"is_favorite": false}},
		{"archive_project", args{"project_id": "p"}, "POST", "/projects/p/archive", nil},
		{"archive_project", args{"project_id": "p", "unarchive": true}, "POST", "/projects/p/unarchive", nil},
		{"delete_project", args{"project_id": "p/../q"}, "DELETE", "/projects/p%2F..%2Fq", nil},
		{"get_sections", args{"project_id": "p"}, "GET", "/sections", args{"limit": "200", "project_id": "p"}},
		{"get_sections", args{"project_id": "p", "archived": true}, "GET", "/sections/archived", args{"limit": "200", "project_id": "p"}},
		{"create_section", args{"project_id": "p", "name": "S"}, "POST", "/sections", args{"project_id": "p", "name": "S"}},
		{"update_section", args{"section_id": "s", "description": ""}, "POST", "/sections/s", args{"description": nil}},
		{"archive_section", args{"section_id": "s"}, "POST", "/sections/s/archive", nil},
		{"delete_section", args{"section_id": "s"}, "DELETE", "/sections/s", nil},
		{"get_comments", args{"task_id": "1", "limit": 500.0, "cursor": "c"}, "GET", "/comments", args{"task_id": "1", "limit": "200", "cursor": "c"}},
		{"create_comment", args{"project_id": "p", "content": "hi", "notify_user_ids": []any{"7"}}, "POST", "/comments", args{"project_id": "p", "content": "hi", "uids_to_notify": []any{7.0}}},
		{"create_comment", args{"task_id": "1", "file_name": "a.txt", "file_base64": base64.StdEncoding.EncodeToString([]byte("data"))}, "POST", "/comments",
			args{"task_id": "1", "content": "a.txt", "attachment": map[string]any{"file_url": "u"}}},
		{"update_comment", args{"comment_id": "c", "content": "x"}, "POST", "/comments/c", args{"content": "x"}},
		{"delete_comment", args{"comment_id": "c"}, "DELETE", "/comments/c", nil},
		{"get_reminders", args{"task_id": "1"}, "GET", "/reminders", args{"limit": "200", "task_id": "1"}},
		{"create_reminder", args{"task_id": "1", "minutes_before": 0.0}, "POST", "/reminders", args{"task_id": "1", "reminder_type": "relative", "minute_offset": 0.0}},
		{"create_reminder", args{"task_id": "1", "at": "завтра в 9", "due_lang": "ru"}, "POST", "/reminders",
			args{"task_id": "1", "reminder_type": "absolute", "due": map[string]any{"string": "завтра в 9", "lang": "ru"}}},
		{"update_reminder", args{"reminder_id": "r", "at": "2027-01-01T09:00:00"}, "POST", "/reminders/r", args{"due": map[string]any{"date": "2027-01-01T09:00:00"}}},
		{"delete_reminder", args{"reminder_id": "r"}, "DELETE", "/reminders/r", nil},
	} {
		text, ok := b.call(tc.tool, tc.args)
		if !ok || len(b.requests) == 0 {
			t.Errorf("%s %v: %s", tc.tool, tc.args, text)
			continue
		}
		got := b.requests[len(b.requests)-1]
		sent := got.body
		if tc.method == http.MethodGet {
			sent = nil
			for k := range got.query {
				if sent == nil {
					sent = args{}
				}
				sent[k] = got.query.Get(k)
			}
		}
		if got.method != tc.method || got.path != tc.path || !reflect.DeepEqual(sent, map[string]any(tc.want)) {
			t.Errorf("%s: %s %s %v, want %s %s %v", tc.tool, got.method, got.path, sent, tc.method, tc.path, tc.want)
		}
	}
	b.call("create_comment", args{"task_id": "1", "file_name": "a.txt", "file_base64": "ZGF0YQ=="})
	if up := b.requests[0]; up.path != "/uploads" || up.body["a.txt"] != "data" {
		t.Errorf("upload: %+v", up)
	}
}

func TestTools_RejectBadArguments(t *testing.T) {
	b := newToolbox(t)
	for _, tc := range []struct {
		tool string
		args args
	}{
		{"create_comment", args{"content": "a"}},
		{"create_comment", args{"content": "a", "task_id": "1", "project_id": "p"}},
		{"create_comment", args{"task_id": "1"}},
		{"create_comment", args{"task_id": "1", "file_name": "a"}},
		{"create_comment", args{"task_id": "1", "file_name": "a", "file_base64": "%%"}},
		{"create_comment", args{"task_id": "1", "content": "a", "notify_user_ids": []any{"ann"}}},
		{"create_reminder", args{"task_id": "1"}},
		{"create_reminder", args{"task_id": "1", "minutes_before": 5.0, "at": "9am"}},
		{"update_reminder", args{"reminder_id": "r"}},
		{"update_project", args{"project_id": "p"}},
		{"update_section", args{"section_id": "s"}},
		{"get_sections", args{"archived": true}},
		{"create_task", args{"content": "a", "assignee_id": "ann"}},
		{"create_task", args{"content": "a", "duration_unit": "day"}},
		{"update_task", args{"task_id": "1", "deadline_date": "2027-01-01", "clear_deadline": true}},
		{"get_completed_tasks", args{"since": "yesterday"}},
		{"get_completed_tasks", args{"by": "priority"}},
		{"get_completed_tasks", args{"cursor": "c"}},
		{"get_completed_tasks", args{"since": "2027-01-02T00:00:00Z", "until": "2027-01-01T00:00:00Z"}},
	} {
		if text, ok := b.call(tc.tool, tc.args); ok || len(b.requests) > 0 {
			t.Errorf("%s %v accepted: %s, %d requests", tc.tool, tc.args, text, len(b.requests))
		}
	}
	for name, tool := range b.tools { // what the schema requires, the handler checks
		if req := tool.Tool.InputSchema.Required; len(req) > 0 {
			if text, ok := b.call(name, args{}); ok || len(b.requests) > 0 || !strings.Contains(text, "required") {
				t.Errorf("%s without arguments: %s", name, text)
			}
		}
	}
}

func TestGetCompletedTasks(t *testing.T) {
	b := newToolbox(t)
	const path = "/tasks/completed/by_completion_date"
	b.answers[path] = `{"items":[` + rawTask(1, "d") + `],"next_cursor":"c2"}`
	text, ok := b.call("get_completed_tasks", args{"since": "2026-10-24", "until": "2026-10-25", "filter": "@home"})
	q := b.requests[len(b.requests)-1].query
	// Belgrade leaves summer time in the night of 25 October.
	if !ok || q.Get("since") != "2026-10-24T00:00:00+02:00" || q.Get("until") != "2026-10-26T00:00:00+01:00" || q.Get("filter_query") != "@home" {
		t.Errorf("%v %s", q, text)
	}
	var out struct {
		Results      []map[string]any
		Items        any
		Cursor       string `json:"next_cursor"`
		Since, Until string
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil || len(out.Results) != 1 || out.Items != nil || out.Cursor != "c2" {
		t.Fatalf("%v: %s", err, text)
	}
	// The next page is requested with exactly the same period.
	b.call("get_completed_tasks", args{"since": out.Since, "until": out.Until, "cursor": out.Cursor})
	if next := b.requests[0].query; next.Get("since") != q.Get("since") || next.Get("until") != q.Get("until") || next.Get("cursor") != "c2" {
		t.Errorf("next page: %v", next)
	}

	b.call("get_completed_tasks", nil)
	q = b.requests[0].query
	since, _ := time.Parse(time.RFC3339, q.Get("since"))
	until, _ := time.Parse(time.RFC3339, q.Get("until"))
	if len(b.requests) != 1 || time.Since(until) > time.Minute || until.Sub(since) < 6*24*time.Hour {
		t.Errorf("default period: %v", q)
	}
}

func TestGetSections_Archived(t *testing.T) {
	b := newToolbox(t)
	b.answers["/sections/archived"] = `{"sections":[{"id":"s","name":"Old","is_archived":true}],"completed_info":[],"total":1,"has_more":false,"next_cursor":null}`
	if text, _ := b.call("get_sections", args{"project_id": "p", "archived": true}); text != `{"next_cursor":null,"results":[{"id":"s","is_archived":true,"name":"Old"}]}` {
		t.Error(text)
	}
}

func TestGetComments_CompactAndBounded(t *testing.T) {
	b := newToolbox(t)
	one := `{"id":"c","content":"` + strings.Repeat("я", 5000) + `","posted_uid":"7","posted_at":"2026-01-01T00:00:00Z","is_deleted":false,"reactions":null,"file_attachment":{"file_name":"a.png","file_url":"u","tn_l":["x",1,2],"upload_state":"completed"}}`
	b.answers["/comments"] = `{"results":[` + one + `],"next_cursor":null}`
	text, _ := b.call("get_comments", args{"task_id": "1"})
	if !strings.Contains(text, strings.Repeat("я", 5000)) || !strings.Contains(text, `"file_attachment":{"file_name":"a.png","file_url":"u"}`) {
		t.Error(text[len(text)-200:])
	}
	b.answers["/comments"] = `{"results":[` + strings.Join(slices.Repeat([]string{one}, 200), ",") + `],"next_cursor":"n"}`
	if text, _ = b.call("get_comments", args{"task_id": "1"}); len(text) > maxListBytes || !strings.Contains(text, `"note"`) {
		t.Errorf("%d bytes", len(text))
	}
}

func TestProjectChange_ReachesBotCache(t *testing.T) {
	b := newToolbox(t)
	cache := NewProjectCache(b.client, time.Hour)
	b.answers["/projects"] = `{"results":[{"id":"1","name":"Old"}]}`
	if id, _ := cache.IDByName(context.Background(), "old"); id != "1" {
		t.Fatal(id)
	}
	b.answers["/projects"] = `{"results":[{"id":"1","name":"New"}]}`
	b.call("update_project", args{"project_id": "1", "name": "New"})
	if id, _ := cache.IDByName(context.Background(), "old"); id != "" {
		t.Error("the bot still uses the old project name")
	}
}

func TestToolList_StaysSmall(t *testing.T) {
	b := newToolbox(t)
	var tools []mcp.Tool
	for _, tool := range b.tools {
		tools = append(tools, tool.Tool)
	}
	data, _ := json.Marshal(tools)
	t.Logf("%d tools, %d bytes", len(tools), len(data))
	if len(tools) != 66 || len(data) > 40<<10 {
		t.Errorf("%d tools, %d bytes", len(tools), len(data))
	}
}

func TestTask_SaysWhenDurationWasDropped(t *testing.T) {
	b := newToolbox(t)
	for _, tc := range []struct {
		answer string
		args   args
		note   bool
	}{
		{`{"id":"1","duration":null}`, args{"content": "a", "duration": 30.0}, true},
		{`{"id":"1","duration":{"amount":30,"unit":"minute"}}`, args{"content": "a", "duration": 30.0}, false},
		{`{"id":"1","duration":null}`, args{"content": "a"}, false},
	} {
		b.answers["/tasks"], b.answers["/tasks/1"] = tc.answer, tc.answer
		for _, tool := range []string{"create_task", "update_task"} {
			tc.args["task_id"] = "1"
			text, ok := b.call(tool, tc.args)
			if !ok || strings.Contains(text, `"note"`) != tc.note {
				t.Errorf("%s %v: %s", tool, tc.args, text)
			}
		}
	}
}
