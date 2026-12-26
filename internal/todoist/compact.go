package todoist

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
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
	shortContent       = 120
	shortenedListsNote = "Long texts are shortened (…) or left out in long lists. For a whole one read fewer tasks, for example with the filter \"search: word\"."
)

var serviceFields = []string{
	"user_id", "added_by_uid", "assigned_by_uid", "attribution", "child_order", "day_order", "order_key",
	"is_collapsed", "is_deleted", "note_count", "completed_count", "postponed_count", "updated_at",
}

// parseList returns the answer and its results, or false for another shape.
func parseList(data []byte) (list map[string]any, items []map[string]any, ok bool) {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if d.Decode(&list) != nil {
		return nil, nil, false
	}
	raw, ok := list["results"].([]any)
	if !ok {
		return nil, nil, false
	}
	items = make([]map[string]any, len(raw))
	for i, x := range raw {
		if items[i], ok = x.(map[string]any); !ok {
			return nil, nil, false
		}
		dropService(items[i])
	}
	list["results"] = items
	return list, items, true
}

func dropService(m map[string]any) {
	for _, k := range serviceFields {
		delete(m, k)
	}
	dropEmpty(m)
	if due, ok := m["due"].(map[string]any); ok {
		delete(due, "lang")
		dropEmpty(due)
	}
}

// compactObject returns one task or label without empty and service fields.
func compactObject(data []byte) string {
	var m map[string]any
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if d.Decode(&m) != nil || m == nil {
		return formatJSON(data)
	}
	dropService(m)
	return compactJSON(m)
}

// compactList returns projects or labels without empty and service fields. A
// list above maxListBytes keeps only names and structure, and then is cut.
func compactList(data []byte) string {
	list, items, ok := parseList(data)
	if !ok {
		return formatJSON(data)
	}
	out := compactJSON(list)
	if len(out) <= maxListBytes {
		return out
	}
	for _, m := range items {
		for k := range m {
			if !slices.Contains([]string{"id", "name", "parent_id", "folder_id", "workspace_id"}, k) {
				delete(m, k)
			}
		}
	}
	list["note"] = "Only names and structure, because the list is long."
	if out = compactJSON(list); len(out) <= maxListBytes {
		return out
	}
	kept := sort.Search(len(items), func(n int) bool {
		list["results"] = items[:n+1]
		return len(compactJSON(list))+100 > maxListBytes // room for the longer note
	})
	list["results"] = items[:kept]
	list["note"] = fmt.Sprintf("Only the first %d of %d entries fit, with names and structure only.", kept, len(items))
	return compactJSON(list)
}

// compactTaskList is compactList for tasks. The result is never longer than
// maxListBytes: it shortens descriptions, then titles, and at last returns
// fewer tasks. Data in another shape is returned as it came.
func compactTaskList(data []byte) string {
	list, tasks, ok := parseList(data)
	if !ok {
		return formatJSON(data)
	}
	if len(tasks) > fullDescriptions && shorten(tasks, "description", shortDescription) {
		list["note"] = shortenedListsNote
	}
	out := compactJSON(list)
	for _, step := range []struct {
		field string
		limit int
	}{{"description", 1000}, {"description", shortDescription}, {"description", 0}, {"content", shortContent}} {
		if len(out) <= maxListBytes {
			return out
		}
		if shorten(tasks, step.field, step.limit) {
			list["note"] = shortenedListsNote
			out = compactJSON(list)
		}
	}
	if len(out) <= maxListBytes {
		return out
	}

	// The cursor points behind the tasks left out, so it goes too.
	delete(list, "next_cursor")
	kept := sort.Search(len(tasks), func(n int) bool {
		list["results"], list["note"] = tasks[:n+1], fewerTasksNote(n+1, len(tasks))
		return len(compactJSON(list)) > maxListBytes
	})
	list["results"], list["note"] = tasks[:kept], fewerTasksNote(kept, len(tasks))
	return compactJSON(list)
}

func fewerTasksNote(kept, total int) string {
	return fmt.Sprintf("Only the first %d of %d tasks fit. To read all, repeat with limit %d and follow next_cursor. Long texts are shortened (…).", kept, total, max(kept, 1))
}

// shorten cuts a text field of the tasks to limit characters, or removes it
// for limit 0, and reports whether anything changed.
func shorten(tasks []map[string]any, field string, limit int) (changed bool) {
	for _, t := range tasks {
		s, ok := t[field].(string)
		if !ok {
			continue
		}
		if limit == 0 {
			delete(t, field)
			changed = true
			continue
		}
		// +1: a text that is already cut ends with "…"
		if rs := []rune(s); len(rs) > limit+1 {
			t[field] = strings.TrimSpace(string(rs[:limit])) + "…"
			changed = true
		}
	}
	return changed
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
