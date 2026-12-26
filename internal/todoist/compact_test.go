package todoist

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

func rawTask(id int, description string) string {
	return fmt.Sprintf(`{"added_at":"2026-04-09T11:24:16.159596Z","added_by_uid":"4","assigned_by_uid":null,"attribution":{},"checked":false,"child_order":1,"completed_at":null,"completed_by_uid":null,"completed_count":0,"content":"Water <the> plants %d","day_order":-1,"deadline":null,"description":%q,"due":{"date":"2027-01-10","is_recurring":true,"lang":"en","string":"every 2 weeks","timezone":null},"duration":null,"id":"id%d","is_collapsed":false,"is_deleted":false,"labels":[],"note_count":0,"order_key":"a1","parent_id":null,"postponed_count":0,"priority":1,"project_id":"p1","responsible_uid":null,"section_id":null,"updated_at":"2026-09-14T10:30:28.640152Z","user_id":"4"}`, id, description, id)
}

func listTasks(t *testing.T, n int, description string) (string, map[string]any) {
	t.Helper()
	tasks := make([]string, n)
	for i := range tasks {
		tasks[i] = rawTask(i, description)
	}
	client, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"next_cursor":"c1","results":[` + strings.Join(tasks, ",") + `]}`))
	})
	res, err := NewMCPServer(client).getTasks(context.Background(), callToolRequest(nil))
	if err != nil || res.IsError {
		t.Fatal(res, err)
	}
	text := res.Content[0].(mcp.TextContent).Text
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if got := len(out["results"].([]any)); got != n || out["next_cursor"] != "c1" {
		t.Fatalf("%d of %d tasks, cursor %v", got, n, out["next_cursor"])
	}
	return text, out
}

func TestGetTasks_ShortListKeepsWhatPeopleSee(t *testing.T) {
	long := strings.Repeat("я", 500)
	text, out := listTasks(t, 2, long)
	got, _ := json.Marshal(out["results"].([]any)[1])
	want := `{"added_at":"2026-04-09T11:24:16.159596Z","content":"Water \u003cthe\u003e plants 1","description":"` + long + `","due":{"date":"2027-01-10","is_recurring":true,"string":"every 2 weeks"},"id":"id1","priority":1,"project_id":"p1"}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if out["note"] != nil || !strings.Contains(text, "<the>") {
		t.Error(text)
	}
}

func TestGetTasks_LongListFits(t *testing.T) {
	text, out := listTasks(t, 50, strings.Repeat("я", 500))
	if !strings.Contains(text, strings.Repeat("я", 120)+"…") || strings.Contains(text, strings.Repeat("я", 121)) || out["note"] == nil {
		t.Error("descriptions not shortened")
	}
	text, out = listTasks(t, 200, strings.Repeat("я", 500))
	if len(text) > maxListBytes || strings.Contains(text, "яя") || out["note"] == nil {
		t.Errorf("%d bytes", len(text))
	}
}

func TestCompactTaskList_OtherShapes(t *testing.T) {
	for _, in := range []string{`[{"id":"1"}]`, `{"error":"x"}`, `{"results":["a"]}`, `not json`} {
		if got := compactTaskList([]byte(in)); got != formatJSON([]byte(in)) {
			t.Errorf("%s -> %s", in, got)
		}
	}
}

func TestCompactTaskList_NeverExceedsLimit(t *testing.T) {
	list := func(n int, content, description string) string {
		tasks := make([]string, n)
		for i := range tasks {
			tasks[i] = fmt.Sprintf(`{"id":"id%d","content":%q,"description":%q,"due":{"date":"2027-01-10"}}`, i, content, description)
		}
		return `{"next_cursor":"c1","results":[` + strings.Join(tasks, ",") + `]}`
	}
	long := strings.Repeat("я", 10000)
	for _, tc := range []struct {
		n       int
		content string
		all     bool
	}{{1, "a", true}, {10, "a", true}, {100, long, true}, {200, long, false}} {
		text := compactTaskList([]byte(list(tc.n, tc.content, long)))
		var out struct {
			Results []struct {
				ID, Content string
				Due         map[string]any
			}
			Cursor string `json:"next_cursor"`
			Note   string
		}
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatal(err)
		}
		if len(text) > maxListBytes || out.Note == "" && len(text) > 30000 {
			t.Errorf("%d tasks: %d bytes, note %q", tc.n, len(text), out.Note)
		}
		if all := len(out.Results) == tc.n; all != tc.all || all != (out.Cursor == "c1") || len(out.Results) == 0 {
			t.Errorf("%d tasks: got %d, cursor %q", tc.n, len(out.Results), out.Cursor)
		}
		for _, r := range out.Results {
			if r.ID == "" || r.Content == "" || r.Due["date"] == nil {
				t.Fatalf("fields lost: %+v", r)
			}
		}
	}
}
