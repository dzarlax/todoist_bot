package todoist

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
	_ "time/tzdata" // get_completed_tasks needs the user's time zone

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

type args = map[string]any

// addTool registers a tool whose handler returns the text of the answer.
func addTool(srv *server.MCPServer, name string, run func(context.Context, args) (string, error), opts ...mcp.ToolOption) {
	srv.AddTool(mcp.NewTool(name, opts...), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		text, err := run(ctx, req.GetArguments())
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText(text), nil
	})
}

// additive marks a write that destroys nothing.
func additive(t *mcp.Tool) { mcp.WithDestructiveHintAnnotation(false)(t) }

func (s *MCPServer) registerEverydayTools(srv *server.MCPServer) {
	id := func(name, what string) mcp.ToolOption {
		return mcp.WithString(name, mcp.Description(what), mcp.Required())
	}
	cursor := mcp.WithString("cursor", mcp.Description("next_cursor of the previous answer, to read the next page"))
	limit := mcp.WithNumber("limit", mcp.Description("Max results per page, 1-200 (default 50)"))

	// --- tasks ---
	addTool(srv, "get_task", s.getTask,
		mcp.WithDescription("Get one active task with its whole description. A missing field means empty, null or false."),
		readOnly, id("task_id", "Task ID"))
	addTool(srv, "get_completed_tasks", s.getCompletedTasks,
		mcp.WithDescription("Get completed tasks for a period, by default the last 7 days. A recurring task is listed only once it is completed for good. If the answer has next_cursor, repeat the call with that cursor and the since and until of the answer."),
		readOnly,
		mcp.WithString("since", mcp.Description("First day (YYYY-MM-DD, in the user's time zone) or exact time (RFC 3339)")),
		mcp.WithString("until", mcp.Description("Last day, included (YYYY-MM-DD), or exact time, excluded (RFC 3339). Default: now")),
		mcp.WithString("by", mcp.Description("Which date the period applies to: completion (default, up to 3 months) or due (up to 6 weeks)"), mcp.Enum("completion", "due")),
		mcp.WithString("project_id", mcp.Description("Only this project")),
		mcp.WithString("section_id", mcp.Description("Only this section")),
		mcp.WithString("parent_id", mcp.Description("Only subtasks of this task")),
		mcp.WithString("filter", mcp.Description("Todoist filter query, e.g. '@label' or 'search: word'")),
		cursor, limit)
	addTool(srv, "reopen_task", s.reopenTask,
		mcp.WithDescription("Reopen a completed task, together with its completed parent tasks."),
		additive, id("task_id", "Task ID"))
	addTool(srv, "quick_add_task", s.quickAddTask,
		mcp.WithDescription("Create a task from one line, as in the Todoist app: 'Call Ann tomorrow at 5pm #Work /Calls @phone p1 {friday}'. #project (a space in the name is written '\\ '), /section, @label, +assignee, p1 (urgent) to p4, {deadline}, // description. Dates are read in the language of the Todoist account, and one in another language is silently misread: write them as 2027-12-31 17:00, and check due in the answer. Use create_task when you have exact values."),
		additive,
		mcp.WithString("text", mcp.Description("Task line in Quick Add syntax"), mcp.Required()),
		mcp.WithString("comment", mcp.Description("Comment to add to the new task")),
		mcp.WithString("reminder", mcp.Description("Reminder time in natural language, e.g. 'tomorrow at 9'")))

	// --- projects ---
	addTool(srv, "get_collaborators", s.getCollaborators,
		mcp.WithDescription("List the people of a shared project; their IDs are used as assignee_id."),
		readOnly, id("project_id", "Project ID"))
	projectFields := []mcp.ToolOption{
		mcp.WithString("description", mcp.Description("Project description")),
		mcp.WithString("color", mcp.Description("Todoist color name, e.g. 'berry_red', 'blue', 'charcoal'")),
		mcp.WithBoolean("is_favorite", mcp.Description("Whether the project is a favorite")),
		mcp.WithString("view_style", mcp.Description("How the project is shown"), mcp.Enum("list", "board", "calendar", "table")),
	}
	addTool(srv, "create_project", s.createProject, append([]mcp.ToolOption{
		mcp.WithDescription("Create a project."), additive,
		mcp.WithString("name", mcp.Description("Project name"), mcp.Required()),
		mcp.WithString("parent_id", mcp.Description("Parent project ID, to create a sub-project")),
	}, projectFields...)...)
	addTool(srv, "update_project", s.updateProject, append([]mcp.ToolOption{
		mcp.WithDescription("Update a project."), id("project_id", "Project ID"),
		mcp.WithString("name", mcp.Description("New name")),
	}, projectFields...)...)
	addTool(srv, "archive_project", s.archive("project", "/projects/"),
		mcp.WithDescription("Archive a project, or bring it back from the archive. Its tasks are kept."),
		id("project_id", "Project ID"),
		mcp.WithBoolean("unarchive", mcp.Description("true brings the project back")))
	addTool(srv, "delete_project", s.remove("project", "/projects/"),
		mcp.WithDescription("Delete a project with ALL its sections and tasks. This can't be undone: prefer archive_project unless the user asked to delete."),
		id("project_id", "Project ID"))

	// --- sections ---
	addTool(srv, "get_sections", s.getSections,
		mcp.WithDescription("List sections, of one project or of all."),
		readOnly,
		mcp.WithString("project_id", mcp.Description("Only this project; required for archived sections")),
		mcp.WithBoolean("archived", mcp.Description("List archived sections instead of active ones")))
	addTool(srv, "create_section", s.createSection,
		mcp.WithDescription("Create a section at the end of a project."), additive,
		id("project_id", "Project ID"),
		mcp.WithString("name", mcp.Description("Section name"), mcp.Required()),
		mcp.WithString("description", mcp.Description("Section description")))
	addTool(srv, "update_section", s.updateSection,
		mcp.WithDescription("Rename a section or change its description."),
		id("section_id", "Section ID"),
		mcp.WithString("name", mcp.Description("New name")),
		mcp.WithString("description", mcp.Description("New description; an empty string clears it")))
	addTool(srv, "archive_section", s.archive("section", "/sections/"),
		mcp.WithDescription("Archive a section with its tasks, or bring it back from the archive."),
		id("section_id", "Section ID"),
		mcp.WithBoolean("unarchive", mcp.Description("true brings the section back")))
	addTool(srv, "delete_section", s.remove("section", "/sections/"),
		mcp.WithDescription("Delete a section with ALL its tasks. This can't be undone: prefer archive_section unless the user asked to delete."),
		id("section_id", "Section ID"))

	// --- comments ---
	addTool(srv, "get_comments", s.getComments,
		mcp.WithDescription("List the comments of a task or of a project, with links to attached files. Give exactly one of the two IDs."),
		readOnly,
		mcp.WithString("task_id", mcp.Description("Task ID")),
		mcp.WithString("project_id", mcp.Description("Project ID")),
		cursor, limit)
	addTool(srv, "create_comment", s.createComment,
		mcp.WithDescription("Comment on a task or a project, optionally with a file. Give exactly one of the two IDs."), additive,
		mcp.WithString("task_id", mcp.Description("Task ID")),
		mcp.WithString("project_id", mcp.Description("Project ID")),
		mcp.WithString("content", mcp.Description("Text, Markdown allowed. Required unless a file is given")),
		mcp.WithString("file_name", mcp.Description("Name of the attached file with its extension")),
		mcp.WithString("file_base64", mcp.Description("Content of the attached file in base64")),
		mcp.WithArray("notify_user_ids", mcp.Description("Collaborators to notify"), mcp.WithStringItems()))
	addTool(srv, "update_comment", s.updateComment,
		mcp.WithDescription("Replace the text of a comment."),
		id("comment_id", "Comment ID"),
		mcp.WithString("content", mcp.Description("New text"), mcp.Required()))
	addTool(srv, "delete_comment", s.remove("comment", "/comments/"),
		mcp.WithDescription("Delete a comment."), id("comment_id", "Comment ID"))

	// --- reminders ---
	when := []mcp.ToolOption{
		mcp.WithNumber("minutes_before", mcp.Description("Minutes before the due time of the task, 0 = at that time. The task must have a due time")),
		mcp.WithString("at", mcp.Description("Exact local time YYYY-MM-DDTHH:MM:SS, or natural language such as 'tomorrow at 9'")),
		mcp.WithString("due_lang", mcp.Description("Language of a natural language time, e.g. 'ru' (default en)")),
		mcp.WithString("notify_user_id", mcp.Description("Collaborator who gets the reminder (default: the user)")),
	}
	addTool(srv, "get_reminders", s.getReminders,
		mcp.WithDescription("List reminders, of one task or of all."),
		readOnly, mcp.WithString("task_id", mcp.Description("Only this task")))
	addTool(srv, "create_reminder", s.createReminder, append([]mcp.ToolOption{
		mcp.WithDescription("Add a reminder to a task. Give either minutes_before or at."), additive, id("task_id", "Task ID"),
	}, when...)...)
	addTool(srv, "update_reminder", s.updateReminder, append([]mcp.ToolOption{
		mcp.WithDescription("Change the time or the recipient of a reminder."), id("reminder_id", "Reminder ID"),
	}, when...)...)
	addTool(srv, "delete_reminder", s.remove("reminder", "/reminders/"),
		mcp.WithDescription("Delete a reminder."), id("reminder_id", "Reminder ID"))
}

// --- tasks -----------------------------------------------------------------

func (s *MCPServer) getTask(ctx context.Context, a args) (string, error) {
	id, err := required(a, "task_id")
	if err != nil {
		return "", err
	}
	return object(s.client.GetTask(ctx, id))
}

func (s *MCPServer) getCompletedTasks(ctx context.Context, a args) (string, error) {
	path := "/tasks/completed/by_completion_date"
	switch by := strParam(a, "by"); by {
	case "", "completion":
	case "due":
		path = "/tasks/completed/by_due_date"
	default:
		return "", fmt.Errorf("by must be completion or due, not %q", by)
	}
	since, until, err := s.period(ctx, a)
	if err != nil {
		return "", err
	}
	q := url.Values{"since": {since.Format(time.RFC3339)}, "until": {until.Format(time.RFC3339)}}
	addQuery(q, a, "project_id", "section_id", "parent_id")
	addPage(q, a)
	if f := strParam(a, "filter"); f != "" {
		q.Set("filter_query", f)
	}
	data, err := s.client.do(ctx, http.MethodGet, path+"?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	return compactTaskList(withPeriod(data, since, until)), nil
}

// withPeriod adds the period to a page that is not the last: the next one
// needs the same, and the caller may have used the default.
func withPeriod(data []byte, since, until time.Time) []byte {
	var page map[string]any
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if d.Decode(&page) != nil || page["next_cursor"] == nil {
		return data
	}
	page["since"], page["until"] = since.Format(time.RFC3339), until.Format(time.RFC3339)
	return []byte(compactJSON(page))
}

// period reads since and until. A day means the whole day in the time zone of
// the user, which only Todoist knows.
func (s *MCPServer) period(ctx context.Context, a args) (since, until time.Time, err error) {
	now := time.Now()
	since, until = now.AddDate(0, 0, -7), now
	// The cursor belongs to the exact period, so defaults must not move between pages.
	if strParam(a, "cursor") != "" && (strParam(a, "since") == "" || strParam(a, "until") == "") {
		return since, until, fmt.Errorf("give since and until together with a cursor, the same as for the first page")
	}
	loc := time.UTC
	parse := func(key string, addDays int, def time.Time) (time.Time, error) {
		v := strParam(a, key)
		if v == "" {
			return def, nil
		}
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t, nil
		}
		if _, err := time.Parse(time.DateOnly, v); err != nil {
			return def, fmt.Errorf("%s must be YYYY-MM-DD or RFC 3339, not %q", key, v)
		}
		if loc, err = s.client.userLocation(ctx); err != nil {
			return def, err
		}
		day, err := time.ParseInLocation(time.DateOnly, v, loc)
		return day.AddDate(0, 0, addDays), err
	}
	if since, err = parse("since", 0, since); err != nil {
		return
	}
	if until, err = parse("until", 1, until); err != nil {
		return
	}
	if !since.Before(until) {
		err = fmt.Errorf("since must be before until")
	}
	return
}

func (s *MCPServer) reopenTask(ctx context.Context, a args) (string, error) {
	id, err := required(a, "task_id")
	if err != nil {
		return "", err
	}
	if _, err := s.client.do(ctx, http.MethodPost, "/tasks/"+url.PathEscape(id)+"/reopen", nil); err != nil {
		return "", err
	}
	return "Reopened task " + id, nil
}

func (s *MCPServer) quickAddTask(ctx context.Context, a args) (string, error) {
	text, err := required(a, "text")
	if err != nil {
		return "", err
	}
	body := args{"text": text}
	if v := strParam(a, "comment"); v != "" {
		body["note"] = v
	}
	addStringFields(body, a, "reminder")
	return object(s.client.do(ctx, http.MethodPost, "/tasks/quick", body))
}

// addTaskDetails copies the fields that create_task and update_task share.
func addTaskDetails(task, a args) error {
	addStringFields(task, a, "due_datetime", "due_lang", "deadline_date")
	if v := strParam(a, "assignee_id"); v != "" {
		id, err := userID(v)
		if err != nil {
			return err
		}
		task["assignee_id"] = id
	}
	if v, ok := a["duration"]; ok && v != nil {
		task["duration"], task["duration_unit"] = v, "minute"
		if unit := strParam(a, "duration_unit"); unit != "" {
			task["duration_unit"] = unit
		}
	} else if strParam(a, "duration_unit") != "" {
		return fmt.Errorf("duration_unit needs duration")
	}
	return nil
}

// taskAnswer is compactObject for a task that was sent with the given fields.
// Todoist drops a duration that the plan doesn't include without an error.
func taskAnswer(sent args, data []byte) string {
	var got struct {
		Duration any `json:"duration"`
	}
	if sent["duration"] == nil || json.Unmarshal(data, &got) != nil || got.Duration != nil {
		return compactObject(data)
	}
	var task args
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if d.Decode(&task) != nil || task == nil {
		return compactObject(data)
	}
	task["note"] = "Todoist did not save the duration: it needs a due time and a plan that includes durations."
	return compactObject([]byte(compactJSON(task)))
}

// clearTaskDetails sends the null that clears a field. The flags are separate,
// because an agent that fills unused arguments with "" must not erase anything.
func clearTaskDetails(task, a args) error {
	for flag, fields := range map[string][]string{
		"clear_deadline": {"deadline_date"},
		"clear_duration": {"duration", "duration_unit"},
		"clear_assignee": {"assignee_id"},
	} {
		if !boolParam(a, flag) {
			continue
		}
		for _, f := range fields {
			if _, set := task[f]; set {
				return fmt.Errorf("%s and %s cannot both be set", f, flag)
			}
			task[f] = nil
		}
	}
	return nil
}

// --- projects and sections -------------------------------------------------

func (s *MCPServer) getCollaborators(ctx context.Context, a args) (string, error) {
	id, err := required(a, "project_id")
	if err != nil {
		return "", err
	}
	return list(s.client.getAll(ctx, "/projects/"+url.PathEscape(id)+"/collaborators", nil))
}

func (s *MCPServer) createProject(ctx context.Context, a args) (string, error) {
	name, err := required(a, "name")
	if err != nil {
		return "", err
	}
	body := args{"name": name}
	addStringFields(body, a, "description", "parent_id", "color", "view_style")
	addRawFields(body, a, "is_favorite")
	return object(s.client.changeProjects(ctx, http.MethodPost, "/projects", body))
}

func (s *MCPServer) updateProject(ctx context.Context, a args) (string, error) {
	id, err := required(a, "project_id")
	if err != nil {
		return "", err
	}
	body := args{}
	addStringFields(body, a, "name", "description", "color", "view_style")
	addRawFields(body, a, "is_favorite")
	if len(body) == 0 {
		return "", fmt.Errorf("at least one project field is required")
	}
	return object(s.client.changeProjects(ctx, http.MethodPost, "/projects/"+url.PathEscape(id), body))
}

func (s *MCPServer) getSections(ctx context.Context, a args) (string, error) {
	q := url.Values{}
	addQuery(q, a, "project_id")
	if !boolParam(a, "archived") {
		return list(s.client.getAll(ctx, "/sections", q))
	}
	if q.Get("project_id") == "" {
		return "", fmt.Errorf("project_id is required for archived sections")
	}
	return list(s.client.getAll(ctx, "/sections/archived", q))
}

func (s *MCPServer) createSection(ctx context.Context, a args) (string, error) {
	project, err := required(a, "project_id")
	if err != nil {
		return "", err
	}
	name, err := required(a, "name")
	if err != nil {
		return "", err
	}
	body := args{"project_id": project, "name": name}
	addStringFields(body, a, "description")
	return object(s.client.do(ctx, http.MethodPost, "/sections", body))
}

func (s *MCPServer) updateSection(ctx context.Context, a args) (string, error) {
	id, err := required(a, "section_id")
	if err != nil {
		return "", err
	}
	body := args{}
	addStringFields(body, a, "name")
	if v, ok := a["description"].(string); ok {
		if body["description"] = v; v == "" {
			body["description"] = nil
		}
	}
	if len(body) == 0 {
		return "", fmt.Errorf("at least one section field is required")
	}
	return object(s.client.do(ctx, http.MethodPost, "/sections/"+url.PathEscape(id), body))
}

// archive and remove serve the tools that take only the ID of a thing.
func (s *MCPServer) archive(what, path string) func(context.Context, args) (string, error) {
	return func(ctx context.Context, a args) (string, error) {
		id, err := required(a, what+"_id")
		if err != nil {
			return "", err
		}
		action, done := "/archive", "Archived"
		if boolParam(a, "unarchive") {
			action, done = "/unarchive", "Unarchived"
		}
		if _, err := s.client.changeProjects(ctx, http.MethodPost, path+url.PathEscape(id)+action, nil); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s %s %s", done, what, id), nil
	}
}

func (s *MCPServer) remove(what, path string) func(context.Context, args) (string, error) {
	return func(ctx context.Context, a args) (string, error) {
		id, err := required(a, what+"_id")
		if err != nil {
			return "", err
		}
		if _, err := s.client.changeProjects(ctx, http.MethodDelete, path+url.PathEscape(id), nil); err != nil {
			return "", err
		}
		return fmt.Sprintf("Deleted %s %s", what, id), nil
	}
}

// --- comments and reminders ------------------------------------------------

// taskOrProject returns the one of the two IDs that is set.
func taskOrProject(a args) (key, id string, err error) {
	task, project := strParam(a, "task_id"), strParam(a, "project_id")
	switch {
	case (task == "") == (project == ""):
		return "", "", fmt.Errorf("exactly one of task_id and project_id is required")
	case task != "":
		return "task_id", task, nil
	}
	return "project_id", project, nil
}

func (s *MCPServer) getComments(ctx context.Context, a args) (string, error) {
	key, id, err := taskOrProject(a)
	if err != nil {
		return "", err
	}
	q := url.Values{key: {id}}
	addPage(q, a)
	data, err := s.client.do(ctx, http.MethodGet, "/comments?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	return compactCommentList(data), nil
}

func (s *MCPServer) createComment(ctx context.Context, a args) (string, error) {
	key, id, err := taskOrProject(a)
	if err != nil {
		return "", err
	}
	content, name, encoded := strParam(a, "content"), strParam(a, "file_name"), strParam(a, "file_base64")
	if (name == "") != (encoded == "") {
		return "", fmt.Errorf("file_name and file_base64 are only valid together")
	}
	if content == "" {
		content = name
	}
	if content == "" {
		return "", fmt.Errorf("content or a file is required")
	}
	body := args{key: id, "content": content}
	if ids, ok := stringSliceParam(a, "notify_user_ids"); ok && len(ids) > 0 {
		users := make([]int64, len(ids))
		for i, v := range ids {
			if users[i], err = userID(v); err != nil {
				return "", err
			}
		}
		body["uids_to_notify"] = users
	}
	if encoded != "" {
		file, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return "", fmt.Errorf("file_base64: %w", err)
		}
		project := ""
		if key == "project_id" {
			project = id
		}
		if body["attachment"], err = s.client.UploadFile(ctx, name, project, file); err != nil {
			return "", err
		}
	}
	return comment(s.client.do(ctx, http.MethodPost, "/comments", body))
}

func (s *MCPServer) updateComment(ctx context.Context, a args) (string, error) {
	id, err := required(a, "comment_id")
	if err != nil {
		return "", err
	}
	content, err := required(a, "content")
	if err != nil {
		return "", err
	}
	return comment(s.client.do(ctx, http.MethodPost, "/comments/"+url.PathEscape(id), args{"content": content}))
}

func (s *MCPServer) getReminders(ctx context.Context, a args) (string, error) {
	q := url.Values{}
	addQuery(q, a, "task_id")
	return list(s.client.getAll(ctx, "/reminders", q))
}

// reminderFields translates minutes_before and at into the fields of Todoist.
func reminderFields(a args) (args, error) {
	body := args{}
	minutes, relative := a["minutes_before"]
	relative = relative && minutes != nil
	at := strParam(a, "at")
	if relative && at != "" {
		return nil, fmt.Errorf("minutes_before and at cannot both be set")
	}
	if relative {
		body["minute_offset"] = minutes
	}
	if at != "" {
		due := args{"string": at}
		if _, err := time.Parse("2006-01-02T15:04:05", at); err == nil {
			due = args{"date": at}
		} else if lang := strParam(a, "due_lang"); lang != "" {
			due["lang"] = lang
		}
		body["due"] = due
	}
	if v := strParam(a, "notify_user_id"); v != "" {
		body["notify_uid"] = v
	}
	return body, nil
}

func (s *MCPServer) createReminder(ctx context.Context, a args) (string, error) {
	id, err := required(a, "task_id")
	if err != nil {
		return "", err
	}
	body, err := reminderFields(a)
	if err != nil {
		return "", err
	}
	switch {
	case body["due"] != nil:
		body["reminder_type"] = "absolute"
	case body["minute_offset"] != nil:
		body["reminder_type"] = "relative"
	default:
		return "", fmt.Errorf("minutes_before or at is required")
	}
	body["task_id"] = id
	return object(s.client.do(ctx, http.MethodPost, "/reminders", body))
}

func (s *MCPServer) updateReminder(ctx context.Context, a args) (string, error) {
	id, err := required(a, "reminder_id")
	if err != nil {
		return "", err
	}
	body, err := reminderFields(a)
	if err != nil {
		return "", err
	}
	if len(body) == 0 {
		return "", fmt.Errorf("at least one reminder field is required")
	}
	return object(s.client.do(ctx, http.MethodPost, "/reminders/"+url.PathEscape(id), body))
}

// --- helpers ---------------------------------------------------------------

func required(a args, key string) (string, error) {
	if v := strParam(a, key); v != "" {
		return v, nil
	}
	return "", fmt.Errorf("%s is required", key)
}

func userID(v string) (int64, error) {
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a user ID: take it from get_collaborators", v)
	}
	return id, nil
}

func addQuery(q url.Values, a args, keys ...string) {
	for _, k := range keys {
		if v := strParam(a, k); v != "" {
			q.Set(k, v)
		}
	}
}

func addPage(q url.Values, a args) {
	addQuery(q, a, "cursor")
	n := intParam(a, "limit", 0)
	if n <= 0 {
		n = 50
	}
	q.Set("limit", strconv.Itoa(min(n, maxPageSize)))
}

func object(data []byte, err error) (string, error)  { return format(compactObject, data, err) }
func list(data []byte, err error) (string, error)    { return format(compactList, data, err) }
func comment(data []byte, err error) (string, error) { return format(compactComment, data, err) }

func format(f func([]byte) string, data []byte, err error) (string, error) {
	if err != nil {
		return "", err
	}
	return f(data), nil
}

// changeProjects is do for writes that may change the list of projects.
func (c *Client) changeProjects(ctx context.Context, method, path string, body any) ([]byte, error) {
	defer c.lists.invalidate("/projects")
	return c.do(ctx, method, path, body)
}

// userLocation returns the time zone set in the Todoist profile.
func (c *Client) userLocation(ctx context.Context) (*time.Location, error) {
	data, ok := c.lists.get("/user")
	if !ok {
		version := c.lists.version("/user")
		var err error
		if data, err = c.do(ctx, http.MethodGet, "/user", nil); err != nil {
			return nil, err
		}
		c.lists.put("/user", version, data)
	}
	var user struct {
		TZInfo struct {
			Timezone string `json:"timezone"`
		} `json:"tz_info"`
	}
	if err := json.Unmarshal(data, &user); err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(user.TZInfo.Timezone)
	if err != nil || user.TZInfo.Timezone == "" {
		return nil, fmt.Errorf("unknown time zone %q in the Todoist profile: give exact times (RFC 3339)", user.TZInfo.Timezone)
	}
	return loc, nil
}
