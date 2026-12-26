package todoist

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOtherTools_Requests(t *testing.T) {
	b := newToolbox(t)
	b.answers["/folders/7"] = `{"id":"7","workspace_id":"5"}`
	b.answers["/tasks/t2"] = `{"id":"t2","project_id":"p"}`
	b.answers["/tasks"] = `{"results":[{"id":"t1","order_key":"a1","project_id":"p"},{"id":"t2","order_key":"a2","project_id":"p"},{"id":"sub","order_key":"a0","project_id":"p","parent_id":"t1"}]}`
	b.answers["/projects"] = `{"results":[{"id":"p1","order_key":"a0"},{"id":"p2","order_key":"a5"},{"id":"team","order_key":null,"workspace_id":"5"}]}`
	sync := func(kind string, a args) args { return args{kind: map[string]any(a)} }
	for _, tc := range []struct {
		tool   string
		args   args
		method string
		path   string // with the query
		body   args
	}{
		{"create_filter", args{"name": "N", "query": "today", "is_favorite": true}, "POST", "/sync", sync("filter_add", args{"name": "N", "query": "today", "is_favorite": true})},
		{"update_filter", args{"filter_id": "1", "query": "p1", "is_favorite": false}, "POST", "/sync", sync("filter_update", args{"id": "1", "query": "p1", "is_favorite": false})},
		{"delete_filter", args{"filter_id": "1"}, "DELETE", "/filters/1", nil},
		{"reorder", args{"type": "task", "id": "t2"}, "POST", "/sync", sync("item_update", args{"id": "t2", "order_key": "a0"})}, // a0 is taken only among subtasks
		{"reorder", args{"type": "project", "id": "p1", "after_id": "p2"}, "POST", "/sync", sync("project_update", args{"id": "p1", "order_key": "a5"})},
		{"move_project", args{"project_id": "p", "parent_id": "q"}, "POST", "/sync", sync("project_move", args{"id": "p", "parent_id": "q"})},
		{"move_project", args{"project_id": "p", "to_top_level": true}, "POST", "/sync", sync("project_move", args{"id": "p", "parent_id": nil})},
		{"move_section", args{"section_id": "s", "project_id": "p"}, "POST", "/sync", sync("section_move", args{"id": "s", "project_id": "p"})},
		{"get_folders", args{"workspace_id": "5"}, "GET", "/folders?limit=200&workspace_id=5", nil},
		{"create_folder", args{"workspace_id": "5", "name": "F"}, "POST", "/folders", args{"workspace_id": 5.0, "name": "F"}},
		{"update_folder", args{"folder_id": "7", "add_project_ids": []any{"p"}}, "POST", "/sync", sync("folder_update", args{"id": "7", "workspace_id": "5", "add_project_ids": []any{"p"}})},
		{"delete_folder", args{"folder_id": "7"}, "DELETE", "/folders/7", nil},
		{"get_shared_labels", nil, "GET", "/labels/shared?limit=200&omit_personal=true", nil},
		{"rename_shared_label", args{"name": "a", "new_name": "b"}, "POST", "/labels/shared/rename", args{"name": "a", "new_name": "b"}},
		{"remove_shared_label", args{"name": "a"}, "POST", "/labels/shared/remove", args{"name": "a"}},
		{"get_templates", args{"query": "bugs", "locale": "ru"}, "GET", "/templates?limit=50&locale=ru&query=bugs&template_source=all&template_type=project", nil},
		{"use_template", args{"template_id": "t", "name": "N"}, "POST", "/projects/from_template", args{"template_id": "t", "name": "N"}},
		{"use_template", args{"template_id": "t", "project_id": "p"}, "POST", "/projects/p/import_template", args{"template_id": "t"}},
		{"create_template", args{"project_id": "p", "name": "N"}, "POST", "/templates/user", args{"template_type": "project", "project_id": "p", "name": "N", "description": "", "color": "charcoal"}},
		{"delete_template", args{"template_id": "UT_1"}, "DELETE", "/templates/user/UT_1", nil},
		{"get_project_csv", args{"project_id": "p"}, "GET", "/templates/file?project_id=p&use_relative_dates=false", nil},
		{"import_csv", args{"csv": "TYPE,CONTENT", "project_id": "p"}, "POST", "/projects/p/import", args{"csv": "TYPE,CONTENT"}},
		{"import_csv", args{"csv": "TYPE,CONTENT", "name": "A & B"}, "POST", "/projects/import?name=A+%26+B", args{"csv": "TYPE,CONTENT"}},
		{"update_goals", args{"daily_goal": 5.0, "vacation_mode": false}, "POST", "/sync", sync("update_goals", args{"daily_goal": 5.0, "vacation_mode": 0.0})},
		{"react_to_comment", args{"comment_id": "c", "reaction": "👍"}, "POST", "/comments/c/reactions", args{"reaction": "👍"}},
		{"react_to_comment", args{"comment_id": "c", "reaction": "👍", "remove": true}, "POST", "/comments/c/reactions/remove", args{"reaction": "👍"}},
		{"get_location_reminders", args{"task_id": "1"}, "GET", "/location_reminders?limit=200&task_id=1", nil},
		{"create_location_reminder", args{"task_id": "1", "name": "Home", "latitude": 44.8, "longitude": 0.0, "trigger": "on_enter"}, "POST", "/location_reminders", args{"task_id": "1", "name": "Home", "loc_lat": "44.8", "loc_long": "0", "loc_trigger": "on_enter"}},
		{"update_location_reminder", args{"reminder_id": "r", "radius": 50.0}, "POST", "/location_reminders/r", args{"radius": 50.0}},
		{"delete_location_reminder", args{"reminder_id": "r"}, "DELETE", "/location_reminders/r", nil},
		{"create_email_address", args{"project_id": "p"}, "PUT", "/emails", args{"obj_type": "project", "obj_id": "p"}},
		{"disable_email_address", args{"task_id": "1"}, "DELETE", "/emails?obj_id=1&obj_type=task", nil},
	} {
		if text, ok := b.call(tc.tool, tc.args); !ok || len(b.requests) == 0 {
			t.Errorf("%s: %s", tc.tool, text)
			continue
		}
		got := b.requests[len(b.requests)-1]
		path := got.path
		if len(got.query) > 0 {
			path += "?" + got.query.Encode()
		}
		if got.method != tc.method || path != tc.path || !reflect.DeepEqual(got.body, map[string]any(tc.body)) {
			t.Errorf("%s: %s %s %v", tc.tool, got.method, path, got.body)
		}
	}
}

func TestOtherTools_RejectBadArguments(t *testing.T) {
	b := newToolbox(t)
	for _, tc := range []struct {
		tool string
		args args
	}{
		{"update_filter", args{"filter_id": "1"}},
		{"reorder", args{"type": "comment", "id": "1"}},
		{"reorder", args{"type": "task", "id": "1", "after_id": "1"}},
		{"move_project", args{"project_id": "p"}},
		{"move_project", args{"project_id": "p", "parent_id": "q", "to_top_level": true}},
		{"create_folder", args{"workspace_id": "team", "name": "F"}},
		{"update_folder", args{"folder_id": "7"}},
		{"use_template", args{"template_id": "t", "project_id": "p", "name": "N"}},
		{"import_csv", args{"csv": "x"}},
		{"import_csv", args{"csv": "x", "project_id": "p", "name": "N"}},
		{"get_activity", args{"type": "label"}},
		{"get_activity", args{"cursor": "c"}},
		{"update_goals", nil},
		{"create_location_reminder", args{"task_id": "1", "name": "Home", "latitude": 1.0, "trigger": "on_enter"}},
		{"update_location_reminder", args{"reminder_id": "r"}},
		{"create_email_address", nil},
	} {
		if text, ok := b.call(tc.tool, tc.args); ok || len(b.requests) > 0 {
			t.Errorf("%s %v accepted: %s, %d requests", tc.tool, tc.args, text, len(b.requests))
		}
	}
}

func TestReorder_NeedsTheSameList(t *testing.T) {
	b := newToolbox(t)
	b.answers["/projects"] = `{"results":[{"id":"a","order_key":"a0"},{"id":"b","order_key":"a1","parent_id":"a"},{"id":"w","order_key":null,"workspace_id":"5"}]}`
	for _, a := range []args{
		{"type": "project", "id": "a", "after_id": "b"},  // another parent
		{"type": "project", "id": "gone"},                // unknown
		{"type": "project", "id": "a", "after_id": "no"}, // unknown neighbour
	} {
		if text, ok := b.call("reorder", a); ok {
			t.Errorf("%v: %s", a, text)
		}
	}
	for _, r := range b.requests {
		if r.path == "/sync" {
			t.Error("a command was sent")
		}
	}
}

func TestCommand_ReportsErrors(t *testing.T) {
	b := newToolbox(t)
	b.answers["command"] = `{"error_tag":"INVALID_SEARCH_QUERY","error":"Invalid search query"}`
	if text, ok := b.call("create_filter", args{"name": "N", "query": "&&"}); ok || !strings.Contains(text, "INVALID_SEARCH_QUERY") {
		t.Error(text)
	}
	if len(b.requests) != 1 {
		t.Errorf("%d requests", len(b.requests))
	}
	delete(b.answers, "command")
	if text, ok := b.call("create_filter", args{"name": "N", "query": "today"}); !ok || !strings.Contains(text, `"id":"new"`) {
		t.Error(text)
	}
}

// A command may be repeated after a failure, but only with the same UUID.
func TestCommand_RepeatsWithTheSameUUID(t *testing.T) {
	var sent []string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		commands := r.PostFormValue("commands")
		if sent = append(sent, commands); len(sent) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		id := strings.Split(strings.Split(commands, `"uuid":"`)[1], `"`)[0]
		_, _ = fmt.Fprintf(w, `{"sync_status":{%q:"ok"}}`, id)
	})
	c.retries, c.retryDelay = 2, time.Millisecond
	if _, err := c.command(t.Context(), "filter_update", args{"id": "1"}); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || sent[0] != sent[1] {
		t.Errorf("%q", sent)
	}
}

func TestKeyBefore(t *testing.T) {
	for key, want := range map[string]string{
		"a5": "a4", "a1V": "a1", "aA": "a9", "a0": "Zz", "b10": "b0z", "b00": "az", "Zz": "Zy", "Z0": "Yzz", "Y00": "Xzzz",
	} {
		got, err := keyBefore(key)
		if err != nil || got != want || got >= key {
			t.Errorf("%s: %s %v, want %s", key, got, err, want)
		}
	}
	for _, key := range []string{"", "a", "b1", "5", "a-", "A" + strings.Repeat("0", 26)} {
		if got, err := keyBefore(key); err == nil {
			t.Errorf("%q: %s", key, got)
		}
	}
}

func TestGetFilters_SortedWithoutDeleted(t *testing.T) {
	b := newToolbox(t)
	b.answers["/sync"] = `{"filters":[{"id":"2","name":"B","query":"p1","order_key":"a2","item_order":1},{"id":"1","name":"A","query":"today","order_key":"a1"},{"id":"3","order_key":"a0","is_deleted":true}],"workspace_filters":[]}`
	if text, _ := b.call("get_filters", nil); text != `{"next_cursor":null,"results":[{"id":"1","name":"A","query":"today"},{"id":"2","name":"B","query":"p1"}]}` {
		t.Error(text)
	}
}

// Some Todoist answers contain keys to the account or to a team.
func TestReads_HideSecrets(t *testing.T) {
	b := newToolbox(t)
	b.answers["/sync"] = `{"user":{"id":"1","full_name":"Ann","token":"SECRET","websocket_url":"wss://SECRET","tz_info":{"timezone":"Europe/Belgrade"}},"user_plan_limits":{"current":{"plan_name":"free","filters":true,"deadlines":false}}}`
	b.answers["/workspaces"] = `[{"id":"5","name":"Team","invite_code":"SECRET","role":"ADMIN"}]`
	if text, ok := b.call("get_account", nil); !ok || text != `{"full_name":"Ann","id":"1","plan":{"filters":true,"plan_name":"free"},"timezone":"Europe/Belgrade"}` {
		t.Error(text)
	}
	if text, ok := b.call("get_workspaces", nil); !ok || text != `{"next_cursor":null,"results":[{"id":"5","name":"Team","role":"ADMIN"}]}` {
		t.Error(text)
	}
}

func TestGetActivity(t *testing.T) {
	b := newToolbox(t)
	event := `{"id":9,"object_type":"item","object_id":"1","event_type":"updated","event_date":"2026-12-01T10:00:00Z","extra_data_id":3,"extra_data":{"content":"` + strings.Repeat("я", 900) + `","client":""}}`
	b.answers["/activities"] = `{"results":[` + strings.Join(slices.Repeat([]string{event}, 200), ",") + `],"next_cursor":"c2"}`
	text, ok := b.call("get_activity", args{"type": "task", "event": "updated", "project_id": "p", "since": "2026-12-01", "until": "2026-12-01", "limit": 200.0})
	q := b.requests[len(b.requests)-1].query
	if !ok || q.Get("object_type") != "item" || q.Get("event_type") != "updated" || q.Get("parent_project_id") != "p" ||
		q.Get("date_from") != "2026-12-01T00:00:00+01:00" || q.Get("date_to") != "2026-12-02T00:00:00+01:00" {
		t.Errorf("%v", q)
	}
	if len(text) > maxListBytes || !strings.Contains(text, `"since":"2026-12-01T00:00:00+01:00"`) || !strings.Contains(text, `"note"`) || strings.Contains(text, "extra_data_id") {
		t.Errorf("%d bytes: %.300s", len(text), text)
	}

	b.call("get_activity", nil)
	since, err := time.Parse(time.RFC3339, b.requests[0].query.Get("date_from"))
	if age := time.Since(since); err != nil || age >= 7*24*time.Hour || age < 6*24*time.Hour {
		t.Errorf("default period starts %s ago, %v", age, err)
	}
}

func TestProjectCSV(t *testing.T) {
	b := newToolbox(t)
	b.answers["/templates/file"] = "TYPE,CONTENT\ntask,Milk\n"
	if text, ok := b.call("get_project_csv", args{"project_id": "p"}); !ok || text != b.answers["/templates/file"] {
		t.Error(text)
	}
	b.answers["/templates/file"] = strings.Repeat("task,Milk\n", 6000)
	if text, ok := b.call("get_project_csv", args{"project_id": "p"}); ok {
		t.Errorf("a file of %d bytes was returned", len(text))
	}
	b.answers["/projects/import"] = `{"status":"ok","project_id":"new","sections":[{}],"tasks":[{},{}],"comments":[],"discarded_fields":[]}`
	if text, _ := b.call("import_csv", args{"csv": "x", "name": "N"}); text != `{"project_id":"new","sections":1,"tasks":2}` {
		t.Error(text)
	}
}

func TestGetTemplates_OnlyText(t *testing.T) {
	b := newToolbox(t)
	template := `{"id":"bugs","name":"Bugs","short_description":"Track","long_description":"Long","thumbnail_image":"https://x/y.png","template_type":"project"}`
	b.answers["/templates"] = `{"results":[` + template + `],"next_cursor":"n"}`
	b.answers["/templates/bugs"] = template
	if text, _ := b.call("get_templates", nil); text != `{"next_cursor":"n","results":[{"id":"bugs","name":"Bugs","short_description":"Track"}]}` {
		t.Error(text)
	}
	if text, _ := b.call("get_templates", args{"template_id": "bugs"}); !strings.Contains(text, `"long_description":"Long"`) || strings.Contains(text, "png") {
		t.Error(text)
	}
}
