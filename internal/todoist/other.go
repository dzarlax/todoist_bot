package todoist

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// The less common half of Todoist. Left out on purpose: billing, API tokens,
// members and invitations, creating or deleting workspaces, account settings
// and public links to projects. An agent must not reach them by mistake.

func (s *MCPServer) registerOtherTools(srv *server.MCPServer) {
	id := func(name, what string) mcp.ToolOption {
		return mcp.WithString(name, mcp.Description(what), mcp.Required())
	}
	str := func(name, what string) mcp.ToolOption { return mcp.WithString(name, mcp.Description(what)) }
	flag := func(name, what string) mcp.ToolOption { return mcp.WithBoolean(name, mcp.Description(what)) }
	num := func(name, what string) mcp.ToolOption { return mcp.WithNumber(name, mcp.Description(what)) }
	cursor := str("cursor", "next_cursor of the previous answer, to read the next page")
	limit := num("limit", "Max results per page, 1-200 (default 50)")
	text := mcp.WithDescription

	// --- filters ---
	addTool(srv, "get_filters", s.getFilters, text("List saved filters with their queries, in their order. Use a query as the filter of get_tasks."), readOnly)
	addTool(srv, "create_filter", s.createFilter, text("Save a filter."), additive,
		id("name", "Filter name"), id("query", "Todoist filter query, e.g. 'today & @work'"),
		str("color", "Color name, e.g. 'berry_red'"), flag("is_favorite", "Show among favorites"))
	addTool(srv, "update_filter", s.updateFilter, text("Change a saved filter."),
		id("filter_id", "Filter ID"), str("name", "New name"), str("query", "New query"),
		str("color", "Color name"), flag("is_favorite", "Show among favorites"))
	addTool(srv, "delete_filter", s.remove("filter", "/filters/"), text("Delete a saved filter. Its tasks stay."), id("filter_id", "Filter ID"))

	// --- structure and order ---
	addTool(srv, "reorder", s.reorder, text("Change the manual order: put a task, section, project, label or filter right after another one of the same list, or at the top."), additive,
		mcp.WithString("type", mcp.Description("What to move"), mcp.Required(), mcp.Enum("task", "section", "project", "label", "filter")),
		id("id", "ID of what to move"), str("after_id", "ID of the one it must follow. Leave out to move to the top"))
	addTool(srv, "move_project", s.moveProject, text("Move a personal project under another one, or to the top level."), additive,
		id("project_id", "Project ID"), str("parent_id", "New parent project"), flag("to_top_level", "true takes the project out of its parent"))
	addTool(srv, "move_section", s.moveSection, text("Move a section with its tasks to another project."), additive,
		id("section_id", "Section ID"), id("project_id", "Destination project"))
	addTool(srv, "get_workspaces", s.getWorkspaces, text("List the team workspaces of the user."), readOnly)
	addTool(srv, "get_folders", s.getFolders, text("List the project folders of a workspace. Personal projects have no folders."), readOnly, id("workspace_id", "Workspace ID"))
	addTool(srv, "create_folder", s.createFolder, text("Create a project folder in a workspace."), additive, id("workspace_id", "Workspace ID"), id("name", "Folder name"))
	addTool(srv, "update_folder", s.updateFolder, text("Rename a folder, or move workspace projects in or out of it."),
		id("folder_id", "Folder ID"), str("name", "New name"),
		mcp.WithArray("add_project_ids", mcp.Description("Projects to move into the folder"), mcp.WithStringItems()),
		mcp.WithArray("remove_project_ids", mcp.Description("Projects to move out of the folder"), mcp.WithStringItems()))
	addTool(srv, "delete_folder", s.remove("folder", "/folders/"), text("Delete a folder. Its projects move out of it and stay."), id("folder_id", "Folder ID"))

	// --- shared labels ---
	addTool(srv, "get_shared_labels", s.getSharedLabels, text("List label names that are used on tasks but are not personal labels of the user."), readOnly)
	addTool(srv, "rename_shared_label", s.renameSharedLabel, text("Rename a shared label on all active tasks, also for collaborators."), id("name", "Current name"), id("new_name", "New name"))
	addTool(srv, "remove_shared_label", s.removeSharedLabel, text("Remove a shared label from all active tasks, also for collaborators."), id("name", "Label name"))

	// --- templates and CSV ---
	addTool(srv, "get_templates", s.getTemplates, text("Find project templates, or read one with its full description."), readOnly,
		str("template_id", "Read only this template"), str("query", "Search words"),
		mcp.WithString("source", mcp.Description("Whose templates (default all)"), mcp.Enum("todoist", "user", "workspace", "all")),
		str("locale", "Language, e.g. 'ru' (default en)"), cursor, limit)
	addTool(srv, "use_template", s.useTemplate, text("Create a project from a template, or add the template to an existing project."), additive,
		id("template_id", "Template ID from get_templates"), str("project_id", "Existing project. Leave out to create a new one"),
		str("name", "Name of the new project (default: of the template)"), str("workspace_id", "Workspace of the new project (default: personal)"),
		str("folder_id", "Folder of the new project"), str("locale", "Language, e.g. 'ru' (default en)"))
	addTool(srv, "create_template", s.createTemplate, text("Save a project as a personal template."), additive,
		id("project_id", "Project ID"), id("name", "Template name"), str("description", "Template description"), str("color", "Color name (default charcoal)"))
	addTool(srv, "delete_template", s.remove("template", "/templates/user/"), text("Delete a template saved by the user."), id("template_id", "Template ID, starts with UT_"))
	addTool(srv, "get_project_csv", s.getProjectCSV, text("Export a project as CSV, the format of import_csv."), readOnly,
		id("project_id", "Project ID"), flag("relative_dates", "Write dates relative to today, for a template"))
	addTool(srv, "import_csv", s.importCSV, text("Add sections and tasks from a Todoist CSV to an existing project, or to a new one. Give exactly one of project_id and name. Every import adds everything again."), additive,
		id("csv", "CSV text with the columns TYPE and CONTENT at least; get_project_csv shows the format"),
		str("project_id", "Existing project"), str("name", "Name of a new project"))

	// --- history and statistics ---
	addTool(srv, "get_activity", s.getActivity, text("Get the log of changes, newest first, by default of the last 7 days. How far back it goes depends on the plan. If the answer has next_cursor, repeat the call with that cursor and the since and until of the answer."), readOnly,
		str("since", "First day (YYYY-MM-DD, in the user's time zone) or exact time (RFC 3339)"), str("until", "Last day, included, or exact time. Default: now"),
		str("project_id", "Only this project with its tasks and comments"), str("task_id", "Only this task with its comments"),
		mcp.WithString("type", mcp.Description("Only changes of these things"), mcp.Enum("task", "project", "section", "comment")),
		mcp.WithString("event", mcp.Description("Only this event"), mcp.Enum("added", "updated", "deleted", "completed", "uncompleted", "archived", "unarchived", "shared", "left", "moved")),
		str("user_id", "Only changes made by this user"), cursor, limit)
	addTool(srv, "get_productivity_stats", s.getStats, text("Get completed task counts by day and week, goals, streaks and karma."), readOnly)
	addTool(srv, "update_goals", s.updateGoals, text("Change the daily and weekly task goals, or vacation mode, which protects streaks."),
		num("daily_goal", "Tasks per day"), num("weekly_goal", "Tasks per week"), flag("vacation_mode", "Turn vacation mode on or off"))
	addTool(srv, "get_account", s.getAccount, text("Get the user's ID, language, time zone and the limits of the plan. A missing feature is not in the plan."), readOnly)
	addTool(srv, "get_backups", s.getBackups, text("List the automatic backups. Downloading needs the user's own sign-in. Todoist refuses the list to accounts with two-factor authentication."), readOnly)

	// --- the rest of tasks and comments ---
	addTool(srv, "react_to_comment", s.react, text("Add an emoji reaction of the user to a comment, or remove it."), additive,
		id("comment_id", "Comment ID"), id("reaction", "One emoji"), flag("remove", "true removes the reaction"))
	place := []mcp.ToolOption{
		str("name", "Name of the place"), num("latitude", "Latitude"), num("longitude", "Longitude"),
		mcp.WithString("trigger", mcp.Description("When to remind"), mcp.Enum("on_enter", "on_leave")), num("radius", "Radius in meters"),
	}
	addTool(srv, "get_location_reminders", s.getLocationReminders, text("List location reminders, of one task or of all."), readOnly, str("task_id", "Only this task"))
	addTool(srv, "create_location_reminder", s.createLocationReminder, append([]mcp.ToolOption{
		text("Remind when the user arrives at a place or leaves it. Needs name, latitude, longitude and trigger."), additive, id("task_id", "Task ID"),
	}, place...)...)
	addTool(srv, "update_location_reminder", s.updateLocationReminder, append([]mcp.ToolOption{
		text("Change a location reminder."), id("reminder_id", "Location reminder ID"),
	}, place...)...)
	addTool(srv, "delete_location_reminder", s.remove("reminder", "/location_reminders/"), text("Delete a location reminder."), id("reminder_id", "Location reminder ID"))
	addTool(srv, "create_email_address", s.createEmail, text("Get the email address that adds tasks to a project, or comments to a task. Anyone who knows it can write there. Give exactly one of the two IDs."), additive,
		str("project_id", "Project ID"), str("task_id", "Task ID"))
	addTool(srv, "disable_email_address", s.disableEmail, text("Turn off the email address of a project or a task. Give exactly one of the two IDs."),
		str("project_id", "Project ID"), str("task_id", "Task ID"))
}

// --- filters ---------------------------------------------------------------

// filters returns the personal filters in their order, then those of workspaces.
func (c *Client) filters(ctx context.Context) ([]args, error) {
	var answer struct {
		Filters   []args `json:"filters"`
		Workspace []args `json:"workspace_filters"`
	}
	if err := c.syncRead(ctx, &answer, "filters", "workspace_filters"); err != nil {
		return nil, err
	}
	key := func(f args) string { k, _ := f["order_key"].(string); return k }
	slices.SortStableFunc(answer.Filters, func(a, b args) int { return strings.Compare(key(a), key(b)) })
	out := []args{}
	for _, f := range append(answer.Filters, answer.Workspace...) {
		if !boolParam(f, "is_deleted") {
			out = append(out, f)
		}
	}
	return out, nil
}

func (s *MCPServer) getFilters(ctx context.Context, _ args) (string, error) {
	filters, err := s.client.filters(ctx)
	if err != nil {
		return "", err
	}
	for _, f := range filters {
		delete(f, "item_order")
	}
	return results(filters), nil
}

func (s *MCPServer) createFilter(ctx context.Context, a args) (string, error) {
	filter := args{}
	for _, k := range []string{"name", "query"} {
		v, err := required(a, k)
		if err != nil {
			return "", err
		}
		filter[k] = v
	}
	addStringFields(filter, a, "color")
	addRawFields(filter, a, "is_favorite")
	id, err := s.client.command(ctx, "filter_add", filter)
	if err != nil {
		return "", err
	}
	filter["id"] = id
	return compactJSON(filter), nil
}

func (s *MCPServer) updateFilter(ctx context.Context, a args) (string, error) {
	id, err := required(a, "filter_id")
	if err != nil {
		return "", err
	}
	filter := args{"id": id}
	addStringFields(filter, a, "name", "query", "color")
	addRawFields(filter, a, "is_favorite")
	if len(filter) == 1 {
		return "", fmt.Errorf("at least one filter field is required")
	}
	if _, err := s.client.command(ctx, "filter_update", filter); err != nil {
		return "", err
	}
	return "Updated filter " + id, nil
}

// --- structure -------------------------------------------------------------

func (s *MCPServer) moveProject(ctx context.Context, a args) (string, error) {
	id, err := required(a, "project_id")
	if err != nil {
		return "", err
	}
	move := args{"id": id, "parent_id": nil}
	parent := strParam(a, "parent_id")
	if (parent == "") == !boolParam(a, "to_top_level") {
		return "", fmt.Errorf("exactly one of parent_id and to_top_level is required")
	}
	if parent != "" {
		move["parent_id"] = parent
	}
	if _, err := s.client.command(ctx, "project_move", move); err != nil {
		return "", err
	}
	return "Moved project " + id, nil
}

func (s *MCPServer) moveSection(ctx context.Context, a args) (string, error) {
	id, err := required(a, "section_id")
	if err != nil {
		return "", err
	}
	project, err := required(a, "project_id")
	if err != nil {
		return "", err
	}
	if _, err := s.client.command(ctx, "section_move", args{"id": id, "project_id": project}); err != nil {
		return "", err
	}
	return "Moved section " + id, nil
}

func (s *MCPServer) getWorkspaces(ctx context.Context, _ args) (string, error) {
	data, err := s.client.do(ctx, http.MethodGet, "/workspaces", nil)
	if err != nil {
		return "", err
	}
	var all []args
	if err := json.Unmarshal(data, &all); err != nil {
		return "", err
	}
	for i := range all { // the answer also has the invitation code
		all[i] = pick(all[i], "id", "name", "description", "role", "plan", "current_member_count", "current_active_projects")
	}
	return results(all), nil
}

func (s *MCPServer) getFolders(ctx context.Context, a args) (string, error) {
	id, err := required(a, "workspace_id")
	if err != nil {
		return "", err
	}
	return list(s.client.getAll(ctx, "/folders", url.Values{"workspace_id": {id}}))
}

func (s *MCPServer) createFolder(ctx context.Context, a args) (string, error) {
	workspace, err := required(a, "workspace_id")
	if err != nil {
		return "", err
	}
	name, err := required(a, "name")
	if err != nil {
		return "", err
	}
	number, err := strconv.ParseInt(workspace, 10, 64)
	if err != nil {
		return "", fmt.Errorf("%q is not a workspace ID: take it from get_workspaces", workspace)
	}
	return object(s.client.do(ctx, http.MethodPost, "/folders", args{"workspace_id": number, "name": name}))
}

func (s *MCPServer) updateFolder(ctx context.Context, a args) (string, error) {
	id, err := required(a, "folder_id")
	if err != nil {
		return "", err
	}
	update := args{"id": id}
	addStringFields(update, a, "name")
	for _, k := range []string{"add_project_ids", "remove_project_ids"} {
		if ids, ok := stringSliceParam(a, k); ok && len(ids) > 0 {
			update[k] = ids
		}
	}
	if len(update) == 1 {
		return "", fmt.Errorf("at least one folder field is required")
	}
	data, err := s.client.do(ctx, http.MethodGet, "/folders/"+url.PathEscape(id), nil)
	if err != nil {
		return "", err
	}
	var folder struct {
		WorkspaceID string `json:"workspace_id"`
	}
	if err := json.Unmarshal(data, &folder); err != nil {
		return "", err
	}
	update["workspace_id"] = folder.WorkspaceID
	if _, err := s.client.command(ctx, "folder_update", update); err != nil {
		return "", err
	}
	return "Updated folder " + id, nil
}

// --- shared labels ---------------------------------------------------------

func (s *MCPServer) getSharedLabels(ctx context.Context, _ args) (string, error) {
	return list(s.client.getAll(ctx, "/labels/shared", url.Values{"omit_personal": {"true"}}))
}

func (s *MCPServer) renameSharedLabel(ctx context.Context, a args) (string, error) {
	name, err := required(a, "name")
	if err != nil {
		return "", err
	}
	newName, err := required(a, "new_name")
	if err != nil {
		return "", err
	}
	if _, err := s.client.do(ctx, http.MethodPost, "/labels/shared/rename", args{"name": name, "new_name": newName}); err != nil {
		return "", err
	}
	return fmt.Sprintf("Renamed shared label %q to %q", name, newName), nil
}

func (s *MCPServer) removeSharedLabel(ctx context.Context, a args) (string, error) {
	name, err := required(a, "name")
	if err != nil {
		return "", err
	}
	if _, err := s.client.do(ctx, http.MethodPost, "/labels/shared/remove", args{"name": name}); err != nil {
		return "", err
	}
	return fmt.Sprintf("Removed shared label %q", name), nil
}

// --- templates and CSV -----------------------------------------------------

func (s *MCPServer) getTemplates(ctx context.Context, a args) (string, error) {
	q := url.Values{}
	addQuery(q, a, "locale")
	fields := []string{"id", "name", "short_description", "view_type"}
	if id := strParam(a, "template_id"); id != "" {
		data, err := s.client.do(ctx, http.MethodGet, "/templates/"+url.PathEscape(id)+"?"+q.Encode(), nil)
		if err != nil {
			return "", err
		}
		var template args
		if err := json.Unmarshal(data, &template); err != nil {
			return "", err
		}
		return compactJSON(pick(template, append(fields, "template_type", "long_description", "instructions")...)), nil
	}
	q.Set("template_type", "project") // a setup can't be used by use_template
	q.Set("template_source", "all")
	if v := strParam(a, "source"); v != "" {
		q.Set("template_source", v)
	}
	addQuery(q, a, "query")
	addPage(q, a)
	data, err := s.client.do(ctx, http.MethodGet, "/templates?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	page, templates, ok := parseList(data)
	if !ok {
		return "", fmt.Errorf("unexpected answer of todoist to a list of templates")
	}
	for i := range templates { // most of the rest are pictures
		templates[i] = pick(templates[i], fields...)
	}
	page["results"] = templates
	return fit(page, templates, []step{{"short_description", shortDescription}}), nil
}

func (s *MCPServer) useTemplate(ctx context.Context, a args) (string, error) {
	id, err := required(a, "template_id")
	if err != nil {
		return "", err
	}
	body := args{"template_id": id}
	addStringFields(body, a, "locale")
	path := "/projects/from_template"
	project := strParam(a, "project_id")
	if project != "" {
		for _, k := range []string{"name", "workspace_id", "folder_id"} {
			if strParam(a, k) != "" {
				return "", fmt.Errorf("%s is only for a new project, not together with project_id", k)
			}
		}
		path = "/projects/" + url.PathEscape(project) + "/import_template"
	} else {
		addStringFields(body, a, "name", "workspace_id", "folder_id")
	}
	data, err := s.client.changeProjects(ctx, http.MethodPost, path, body)
	if err != nil {
		return "", err
	}
	return imported(data, project)
}

func (s *MCPServer) createTemplate(ctx context.Context, a args) (string, error) {
	project, err := required(a, "project_id")
	if err != nil {
		return "", err
	}
	name, err := required(a, "name")
	if err != nil {
		return "", err
	}
	body := args{"template_type": "project", "project_id": project, "name": name, "description": strParam(a, "description"), "color": "charcoal"}
	addStringFields(body, a, "color")
	data, err := s.client.do(ctx, http.MethodPost, "/templates/user", body)
	if err != nil {
		return "", err
	}
	var template args
	if err := json.Unmarshal(data, &template); err != nil {
		return "", err
	}
	return compactJSON(pick(template, "id", "name", "short_description")), nil
}

func (s *MCPServer) getProjectCSV(ctx context.Context, a args) (string, error) {
	id, err := required(a, "project_id")
	if err != nil {
		return "", err
	}
	q := url.Values{"project_id": {id}, "use_relative_dates": {strconv.FormatBool(boolParam(a, "relative_dates"))}}
	data, err := s.client.do(ctx, http.MethodGet, "/templates/file?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	if len(data) > maxListBytes { // a part of the file would look like the whole
		return "", fmt.Errorf("the CSV has %d bytes, more than the %d that fit in an answer: read the project with get_tasks", len(data), maxListBytes)
	}
	return string(data), nil
}

func (s *MCPServer) importCSV(ctx context.Context, a args) (string, error) {
	csv, err := required(a, "csv")
	if err != nil {
		return "", err
	}
	project, name := strParam(a, "project_id"), strParam(a, "name")
	if (project == "") == (name == "") {
		return "", fmt.Errorf("exactly one of project_id and name is required")
	}
	path := "/projects/import?" + url.Values{"name": {name}}.Encode()
	if project != "" {
		path = "/projects/" + url.PathEscape(project) + "/import"
	}
	defer s.client.lists.invalidate("/projects")
	ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()
	data, err := s.client.send(ctx, http.MethodPost, path, "text/csv", strings.NewReader(csv))
	if err != nil {
		return "", err
	}
	return imported(data, project)
}

// imported sums up an import: Todoist answers with every created thing.
func imported(data []byte, project string) (string, error) {
	var answer struct {
		ProjectID string            `json:"project_id"`
		Sections  []json.RawMessage `json:"sections"`
		Tasks     []json.RawMessage `json:"tasks"`
		Comments  []json.RawMessage `json:"comments"`
		Discarded []any             `json:"discarded_fields"`
	}
	if err := json.Unmarshal(data, &answer); err != nil {
		return "", err
	}
	if answer.ProjectID != "" {
		project = answer.ProjectID
	}
	out := args{"project_id": project}
	for k, n := range map[string]int{"sections": len(answer.Sections), "tasks": len(answer.Tasks), "comments": len(answer.Comments)} {
		if n > 0 {
			out[k] = n
		}
	}
	if n := len(answer.Discarded); n > 0 {
		out["discarded_fields"] = answer.Discarded[:min(n, 20)]
	}
	return compactJSON(out), nil
}

// --- history and statistics ------------------------------------------------

func (s *MCPServer) getActivity(ctx context.Context, a args) (string, error) {
	q := url.Values{"annotate_parents": {"true"}, "annotate_notes": {"true"}}
	if kind := strParam(a, "type"); kind != "" {
		object, ok := map[string]string{"task": "item", "project": "project", "section": "section", "comment": "note"}[kind]
		if !ok {
			return "", fmt.Errorf("type must be task, project, section or comment, not %q", kind)
		}
		q.Set("object_type", object)
	}
	for from, to := range map[string]string{"project_id": "parent_project_id", "task_id": "parent_item_id", "event": "event_type", "user_id": "initiator_id"} {
		if v := strParam(a, from); v != "" {
			q.Set(to, v)
		}
	}
	since, until, err := s.period(ctx, a)
	if err != nil {
		return "", err
	}
	if strParam(a, "since") == "" {
		// Free plans refuse anything older than exactly 7 days.
		since = since.Add(10 * time.Minute)
	}
	q.Set("date_from", since.Format(time.RFC3339))
	q.Set("date_to", until.Format(time.RFC3339))
	addPage(q, a)
	data, err := s.client.do(ctx, http.MethodGet, "/activities?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	page, events, ok := parseList(withPeriod(data, since, until))
	if !ok {
		return "", fmt.Errorf("unexpected answer of todoist to the activity log")
	}
	for _, e := range events {
		delete(e, "id")
		delete(e, "extra_data_id")
		extra, _ := e["extra_data"].(map[string]any)
		dropEmpty(extra)
		for k := range extra {
			shorten([]map[string]any{extra}, k, 300)
		}
	}
	return fit(page, events, nil), nil
}

func (s *MCPServer) getStats(ctx context.Context, _ args) (string, error) {
	data, err := s.client.do(ctx, http.MethodGet, "/tasks/completed/stats", nil)
	if err != nil {
		return "", err
	}
	var stats args
	if err := json.Unmarshal(data, &stats); err != nil {
		return "", err
	}
	return compactJSON(pick(stats, "days_items", "week_items", "completed_count", "karma", "karma_trend", "goals")), nil
}

func (s *MCPServer) updateGoals(ctx context.Context, a args) (string, error) {
	goals := args{}
	addRawFields(goals, a, "daily_goal", "weekly_goal")
	if on, ok := a["vacation_mode"].(bool); ok {
		goals["vacation_mode"] = 0
		if on {
			goals["vacation_mode"] = 1
		}
	}
	if len(goals) == 0 {
		return "", fmt.Errorf("at least one goal field is required")
	}
	if _, err := s.client.command(ctx, "update_goals", goals); err != nil {
		return "", err
	}
	return "Updated goals", nil
}

func (s *MCPServer) getAccount(ctx context.Context, _ args) (string, error) {
	var answer struct {
		User   args `json:"user"`
		Limits struct {
			Current args `json:"current"`
		} `json:"user_plan_limits"`
	}
	if err := s.client.syncRead(ctx, &answer, "user", "user_plan_limits"); err != nil {
		return "", err
	}
	// Never the whole user: it contains the API token.
	account := pick(answer.User, "id", "full_name", "email", "lang", "start_day", "inbox_project_id", "premium_until")
	if tz, ok := answer.User["tz_info"].(map[string]any); ok {
		account["timezone"] = tz["timezone"]
	}
	dropEmpty(answer.Limits.Current)
	account["plan"] = answer.Limits.Current
	return compactJSON(account), nil
}

func (s *MCPServer) getBackups(ctx context.Context, _ args) (string, error) {
	data, err := s.client.do(ctx, http.MethodGet, "/backups", nil)
	if err != nil {
		return "", err
	}
	var all []args
	if err := json.Unmarshal(data, &all); err != nil {
		return "", err
	}
	return results(all), nil
}

// --- the rest of tasks and comments ----------------------------------------

func (s *MCPServer) react(ctx context.Context, a args) (string, error) {
	id, err := required(a, "comment_id")
	if err != nil {
		return "", err
	}
	reaction, err := required(a, "reaction")
	if err != nil {
		return "", err
	}
	path, done := "/comments/"+url.PathEscape(id)+"/reactions", "Added"
	if boolParam(a, "remove") {
		path, done = path+"/remove", "Removed"
	}
	if _, err := s.client.do(ctx, http.MethodPost, path, args{"reaction": reaction}); err != nil {
		return "", err
	}
	return done + " reaction " + reaction, nil
}

func (s *MCPServer) getLocationReminders(ctx context.Context, a args) (string, error) {
	q := url.Values{}
	addQuery(q, a, "task_id")
	return list(s.client.getAll(ctx, "/location_reminders", q))
}

func placeFields(a args) args {
	body := args{}
	addStringFields(body, a, "name")
	addRawFields(body, a, "radius")
	if v := strParam(a, "trigger"); v != "" {
		body["loc_trigger"] = v
	}
	for from, to := range map[string]string{"latitude": "loc_lat", "longitude": "loc_long"} {
		if v, ok := a[from].(float64); ok {
			body[to] = strconv.FormatFloat(v, 'f', -1, 64)
		}
	}
	return body
}

func (s *MCPServer) createLocationReminder(ctx context.Context, a args) (string, error) {
	id, err := required(a, "task_id")
	if err != nil {
		return "", err
	}
	body := placeFields(a)
	for field, name := range map[string]string{"name": "name", "loc_lat": "latitude", "loc_long": "longitude", "loc_trigger": "trigger"} {
		if body[field] == nil {
			return "", fmt.Errorf("%s is required", name)
		}
	}
	body["task_id"] = id
	return object(s.client.do(ctx, http.MethodPost, "/location_reminders", body))
}

func (s *MCPServer) updateLocationReminder(ctx context.Context, a args) (string, error) {
	id, err := required(a, "reminder_id")
	if err != nil {
		return "", err
	}
	body := placeFields(a)
	if len(body) == 0 {
		return "", fmt.Errorf("at least one reminder field is required")
	}
	return object(s.client.do(ctx, http.MethodPost, "/location_reminders/"+url.PathEscape(id), body))
}

func (s *MCPServer) createEmail(ctx context.Context, a args) (string, error) {
	key, id, err := taskOrProject(a)
	if err != nil {
		return "", err
	}
	return object(s.client.do(ctx, http.MethodPut, "/emails", args{"obj_type": strings.TrimSuffix(key, "_id"), "obj_id": id}))
}

func (s *MCPServer) disableEmail(ctx context.Context, a args) (string, error) {
	key, id, err := taskOrProject(a)
	if err != nil {
		return "", err
	}
	what := strings.TrimSuffix(key, "_id")
	q := url.Values{"obj_type": {what}, "obj_id": {id}}
	if _, err := s.client.do(ctx, http.MethodDelete, "/emails?"+q.Encode(), nil); err != nil {
		return "", err
	}
	return fmt.Sprintf("Turned off the email address of %s %s", what, id), nil
}

// --- helpers ---------------------------------------------------------------

// pick keeps the named fields that are not empty.
func pick(m args, keys ...string) args {
	out := args{}
	addRawFields(out, m, keys...)
	dropEmpty(out)
	return out
}

// results answers with a complete list in the usual shape.
func results(items []args) string {
	data, _ := json.Marshal(args{"results": items, "next_cursor": nil})
	return compactList(data)
}
