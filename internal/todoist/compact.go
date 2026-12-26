package todoist

import (
	"bytes"
	"encoding/json"
	"strings"
)

// A raw task carries about 700 bytes of service fields, most of them empty.
// Callers cut or drop long results (the MCP Gateway above 64 KiB), so a list
// lost its end. get_tasks answers in the same shape without what no caller
// needs.
const (
	maxListBytes       = 44 << 10
	fullDescriptions   = 10 // lists up to this size keep whole descriptions
	shortDescription   = 120
	shortenedListsNote = "Long descriptions are shortened (…) or left out in long lists. For a whole one read fewer tasks, for example with the filter \"search: word\"."
)

var serviceFields = []string{
	"user_id", "added_by_uid", "assigned_by_uid", "attribution", "child_order", "day_order", "order_key",
	"is_collapsed", "is_deleted", "note_count", "completed_count", "postponed_count", "updated_at",
}

// compactTaskList returns the list as compact JSON. Data in another shape is
// returned as it came.
func compactTaskList(data []byte) string {
	var list map[string]any
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if d.Decode(&list) != nil {
		return formatJSON(data)
	}
	raw, ok := list["results"].([]any)
	if !ok {
		return formatJSON(data)
	}
	tasks := make([]map[string]any, len(raw))
	for i, x := range raw {
		if tasks[i], ok = x.(map[string]any); !ok {
			return formatJSON(data)
		}
	}
	shortened := false
	for _, t := range tasks {
		for _, k := range serviceFields {
			delete(t, k)
		}
		dropEmpty(t)
		if due, ok := t["due"].(map[string]any); ok {
			delete(due, "lang")
			dropEmpty(due)
		}
		if s, ok := t["description"].(string); ok && len(tasks) > fullDescriptions {
			if rs := []rune(s); len(rs) > shortDescription {
				t["description"] = strings.TrimSpace(string(rs[:shortDescription])) + "…"
				shortened = true
			}
		}
	}
	list["results"] = tasks
	if shortened {
		list["note"] = shortenedListsNote
	}
	out := compactJSON(list)
	if len(out) <= maxListBytes || len(tasks) <= fullDescriptions {
		return out
	}
	for _, t := range tasks {
		delete(t, "description")
	}
	list["note"] = shortenedListsNote
	return compactJSON(list)
}

// dropEmpty removes null, false, "" and empty lists and objects: a missing
// field means the same.
func dropEmpty(m map[string]any) {
	for k, v := range m {
		switch x := v.(type) {
		case nil:
			delete(m, k)
		case bool:
			if !x {
				delete(m, k)
			}
		case string:
			if x == "" {
				delete(m, k)
			}
		case []any:
			if len(x) == 0 {
				delete(m, k)
			}
		case map[string]any:
			if len(x) == 0 {
				delete(m, k)
			}
		}
	}
}

func compactJSON(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return "{}"
	}
	return strings.TrimSpace(b.String())
}
