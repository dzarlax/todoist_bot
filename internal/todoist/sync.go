package todoist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

// Filters, moves of projects and sections, and the order of things exist only
// in the Sync API: a list of commands sent to one endpoint.

// syncRequest posts to /sync. It is always safe to repeat: reads change
// nothing, and Todoist runs a command with the same UUID only once.
func (c *Client) syncRequest(ctx context.Context, form url.Values) ([]byte, error) {
	return c.repeat(ctx, func(ctx context.Context) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, requestTimeout)
		defer cancel()
		return c.send(ctx, http.MethodPost, "/sync", "application/x-www-form-urlencoded", strings.NewReader(form.Encode()))
	})
}

// syncRead returns complete resources by name, such as filters.
func (c *Client) syncRead(ctx context.Context, into any, resources ...string) error {
	types, _ := json.Marshal(resources)
	data, err := c.syncRequest(ctx, url.Values{"sync_token": {"*"}, "resource_types": {string(types)}})
	if err != nil {
		return err
	}
	return json.Unmarshal(data, into)
}

// command runs one Sync command and returns the ID of what it created, if any.
func (c *Client) command(ctx context.Context, kind string, arguments args) (string, error) {
	// Commands change lists that are cached for other callers.
	defer c.lists.invalidate("/projects")
	defer c.lists.invalidate("/labels")

	id, temp := uuid.NewString(), uuid.NewString()
	command := args{"type": kind, "uuid": id, "args": arguments}
	if strings.HasSuffix(kind, "_add") {
		command["temp_id"] = temp
	}
	commands, err := json.Marshal([]args{command})
	if err != nil {
		return "", err
	}
	data, err := c.syncRequest(ctx, url.Values{"commands": {string(commands)}})
	if err != nil {
		return "", err
	}
	var answer struct {
		Status map[string]json.RawMessage `json:"sync_status"`
		IDs    map[string]string          `json:"temp_id_mapping"`
	}
	if err := json.Unmarshal(data, &answer); err != nil {
		return "", err
	}
	// The request succeeds even if the command does not.
	if status := string(answer.Status[id]); status != `"ok"` {
		if status == "" {
			status = "no answer to the command"
		}
		return "", errors.New("todoist api: " + status)
	}
	return answer.IDs[temp], nil
}

// --- order -----------------------------------------------------------------

// Things are sorted by order_key, a string. To put one after another it gets
// the same key: Todoist then stores the next free key behind it.

func (s *MCPServer) reorder(ctx context.Context, a args) (string, error) {
	kind, err := required(a, "type")
	if err != nil {
		return "", err
	}
	id, err := required(a, "id")
	if err != nil {
		return "", err
	}
	command, ok := map[string]string{"task": "item_update", "section": "section_update", "project": "project_update",
		"label": "label_update", "filter": "filter_update"}[kind]
	if !ok {
		return "", fmt.Errorf("type must be task, section, project, label or filter, not %q", kind)
	}
	after := strParam(a, "after_id")
	if after == id {
		return "", fmt.Errorf("after_id must be another %s", kind)
	}
	siblings, err := s.siblings(ctx, kind, id)
	if err != nil {
		return "", err
	}

	key, first := "", ""
	for _, x := range siblings {
		if x.OrderKey == "" {
			return "", fmt.Errorf("todoist keeps no order key for this %s, so it can only be moved in the app", kind)
		}
		if x.ID == after {
			key = x.OrderKey
		}
		if x.ID != id && (first == "" || x.OrderKey < first) {
			first = x.OrderKey
		}
	}
	switch {
	case after != "" && key == "":
		return "", fmt.Errorf("%s %s is not in the same list as %s", kind, after, id)
	case after == "" && first == "":
		return "It is the only one in its list", nil
	case after == "":
		if key, err = keyBefore(first); err != nil {
			return "", err
		}
	}
	if _, err := s.client.command(ctx, command, args{"id": id, "order_key": key}); err != nil {
		return "", err
	}
	if after == "" {
		return fmt.Sprintf("Moved %s %s to the top", kind, id), nil
	}
	return fmt.Sprintf("Moved %s %s after %s", kind, id, after), nil
}

type sibling struct {
	ID        string `json:"id"`
	OrderKey  string `json:"order_key"`
	ProjectID string `json:"project_id"`
	SectionID string `json:"section_id"`
	ParentID  string `json:"parent_id"`
	Workspace string `json:"workspace_id"`
}

// siblings returns the list in which the thing is sorted, with the thing itself.
func (s *MCPServer) siblings(ctx context.Context, kind, id string) ([]sibling, error) {
	var all []sibling
	if kind == "filter" {
		filters, err := s.client.filters(ctx)
		if err != nil {
			return nil, err
		}
		for _, f := range filters {
			if f["workspace_id"] == nil {
				fid, _ := f["id"].(string)
				key, _ := f["order_key"].(string)
				all = append(all, sibling{ID: fid, OrderKey: key})
			}
		}
	} else {
		path, query := "/"+kind+"s", url.Values{}
		if kind == "task" || kind == "section" {
			data, err := s.client.do(ctx, http.MethodGet, path+"/"+url.PathEscape(id), nil)
			if err != nil {
				return nil, err
			}
			var self sibling
			if err := json.Unmarshal(data, &self); err != nil {
				return nil, err
			}
			query.Set("project_id", self.ProjectID)
		}
		data, err := s.client.getAll(ctx, path, query)
		if err != nil {
			return nil, err
		}
		var page struct {
			Results []sibling `json:"results"`
		}
		if err := json.Unmarshal(data, &page); err != nil {
			return nil, err
		}
		all = page.Results
	}
	for _, self := range all {
		if self.ID != id {
			continue
		}
		var out []sibling
		for _, x := range all {
			if x.ProjectID == self.ProjectID && x.SectionID == self.SectionID && x.ParentID == self.ParentID && x.Workspace == self.Workspace {
				out = append(out, x)
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("no active %s with ID %s", kind, id)
}

const keyDigits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// keyBefore returns a key that sorts before the given one. Keys follow the
// usual fractional indexing: the first letter gives the length of a whole
// number (a = 1 digit, b = 2; Z = 1, Y = 2 for the numbers below), and a
// fraction may follow.
func keyBefore(key string) (string, error) {
	bad := fmt.Errorf("unexpected order key %q", key)
	if key == "" {
		return "", bad
	}
	head, digits := key[0], 0
	switch {
	case head >= 'a' && head <= 'z':
		digits = int(head-'a') + 1
	case head >= 'A' && head <= 'Z':
		digits = int('Z'-head) + 1
	}
	if digits == 0 || len(key) < 1+digits {
		return "", bad
	}
	number := []byte(key[1 : 1+digits])
	if len(key) > 1+digits {
		return key[:1+digits], nil // without the fraction it is smaller
	}
	for i := len(number) - 1; i >= 0; i-- {
		d := strings.IndexByte(keyDigits, number[i])
		if d < 0 {
			return "", bad
		}
		if d > 0 {
			number[i] = keyDigits[d-1]
			return string(head) + string(number), nil
		}
		number[i] = 'z'
	}
	switch { // the number was zero: one length down
	case head == 'a':
		return "Zz", nil
	case head > 'a':
		return string(head-1) + string(number[1:]), nil
	case head > 'A'+1: // the smallest keys are reserved
		return string(head-1) + string(number) + "z", nil
	}
	return "", bad
}
