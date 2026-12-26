package todoist

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	defaultBaseURL = "https://api.todoist.com/api/v1"

	requestTimeout = 15 * time.Second
	uploadTimeout  = 2 * time.Minute
	readTimeout    = 30 * time.Second // all attempts of one read together

	maxErrorBody = 2 << 10

	maxPageSize = 200 // Todoist answers 400 above it
	maxPages    = 50
)

type Client struct {
	token      string
	baseURL    string
	httpClient *http.Client
	lists      listCache

	retries    int
	retryDelay time.Duration
}

func NewClient(token string) *Client {
	return NewClientWithBaseURL(token, defaultBaseURL)
}

// NewClientWithBaseURL is NewClient for another API address, such as a test server.
func NewClientWithBaseURL(token, baseURL string) *Client {
	return &Client{token: token, baseURL: baseURL, httpClient: &http.Client{}}
}

// SetRetries makes reads repeat after a temporary failure, at most n times.
// The delay doubles with every attempt. Call it before the client is used.
func (c *Client) SetRetries(n int, delay time.Duration) {
	c.retries, c.retryDelay = max(n, 0), max(delay, 0)
}

type httpError struct {
	StatusCode int
	Body       string
	RetryAfter time.Duration
}

func (e *httpError) Error() string {
	return fmt.Sprintf("todoist api: status %d: %s", e.StatusCode, e.Body)
}

// do makes a JSON request. Only reads are repeated: Todoist has no idempotency
// key for REST, so a repeated write could create a second task.
func (c *Client) do(ctx context.Context, method, path string, body interface{}) ([]byte, error) {
	if method != http.MethodGet {
		return c.doOnce(ctx, method, path, body)
	}
	return c.repeat(ctx, func(ctx context.Context) ([]byte, error) {
		return c.doOnce(ctx, method, path, body)
	})
}

// repeat runs a request that is safe to repeat until it succeeds, fails for
// good or runs out of attempts.
func (c *Client) repeat(ctx context.Context, request func(context.Context) ([]byte, error)) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	delay := c.retryDelay
	for attempt := 0; ; attempt++ {
		data, err := request(ctx)
		if err == nil || attempt >= c.retries || ctx.Err() != nil || !IsRetryable(err) {
			return data, err
		}
		wait := delay
		var he *httpError
		if errors.As(err, &he) {
			wait = max(wait, he.RetryAfter)
		}
		if deadline, _ := ctx.Deadline(); time.Until(deadline) <= wait {
			return nil, err // no time left for another attempt
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(wait):
		}
		delay *= 2
	}
}

func (c *Client) doOnce(ctx context.Context, method, path string, body interface{}) ([]byte, error) {
	var reqBody io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reqBody = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	return c.send(ctx, method, path, "application/json", reqBody)
}

// send makes one request; contentType is only sent along with a body.
func (c *Client) send(ctx context.Context, method, path, contentType string, reqBody io.Reader) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reqBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if reqBody != nil {
		req.Header.Set("Content-Type", contentType)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return nil, &httpError{
			StatusCode: resp.StatusCode,
			Body:       string(respBody[:min(len(respBody), maxErrorBody)]),
			RetryAfter: time.Duration(max(seconds, 0)) * time.Second,
		}
	}
	return respBody, nil
}

// unwrapResults handles the `{results: [...]}` wrapper returned by Todoist API v1.
// If the payload is already a bare JSON array (legacy v2 behaviour), it's returned as-is.
func unwrapResults(data []byte) (json.RawMessage, error) {
	trimmed := bytes.TrimLeft(data, " \t\r\n")
	if len(trimmed) > 0 && trimmed[0] == '[' {
		return data, nil
	}
	var wrapper struct {
		Results json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal(data, &wrapper); err != nil {
		return nil, err
	}
	if len(wrapper.Results) == 0 {
		return data, nil
	}
	return wrapper.Results, nil
}

// --- raw calls used by MCP ---

// getAll reads every page of a list and answers in the shape of a single page.
func (c *Client) getAll(ctx context.Context, path string, query url.Values) ([]byte, error) {
	values := url.Values{"limit": {fmt.Sprint(maxPageSize)}}
	maps.Copy(values, query)
	all := []json.RawMessage{}
	for range maxPages {
		data, err := c.do(ctx, http.MethodGet, path+"?"+values.Encode(), nil)
		if err != nil {
			return nil, err
		}
		if trimmed := bytes.TrimSpace(data); len(trimmed) > 0 && trimmed[0] == '[' {
			return data, nil // legacy answer without pages
		}
		var page struct {
			Results    []json.RawMessage `json:"results"`
			Sections   []json.RawMessage `json:"sections"` // archived sections
			NextCursor string            `json:"next_cursor"`
		}
		if err := json.Unmarshal(data, &page); err != nil {
			return nil, err
		}
		all = append(append(all, page.Results...), page.Sections...)
		if page.NextCursor == "" {
			return json.Marshal(map[string]any{"results": all, "next_cursor": nil})
		}
		values.Set("cursor", page.NextCursor)
	}
	return nil, fmt.Errorf("todoist api: %s has more than %d pages", path, maxPages)
}

func (c *Client) GetProjects(ctx context.Context) ([]byte, error) {
	return c.cachedAll(ctx, "/projects")
}

func (c *Client) GetLabels(ctx context.Context) ([]byte, error) {
	return c.cachedAll(ctx, "/labels")
}

func (c *Client) CreateLabel(ctx context.Context, label map[string]interface{}) ([]byte, error) {
	defer c.lists.invalidate("/labels") // also after an error: the change may have been made
	return c.do(ctx, http.MethodPost, "/labels", label)
}

func (c *Client) UpdateLabel(ctx context.Context, labelID string, update map[string]interface{}) ([]byte, error) {
	defer c.lists.invalidate("/labels")
	return c.do(ctx, http.MethodPost, "/labels/"+url.PathEscape(labelID), update)
}

func (c *Client) DeleteLabel(ctx context.Context, labelID string) error {
	defer c.lists.invalidate("/labels")
	_, err := c.do(ctx, http.MethodDelete, "/labels/"+url.PathEscape(labelID), nil)
	return err
}

type TaskListOptions struct {
	ProjectID string
	SectionID string
	ParentID  string
	Label     string // not supported together with Filter
	Filter    string // Todoist filter query
	Cursor    string // next_cursor of the previous page
	Limit     int
}

func (c *Client) GetTasks(ctx context.Context, projectID string, limit int) ([]byte, error) {
	return c.GetTasksWithOptions(ctx, TaskListOptions{
		ProjectID: projectID,
		Limit:     limit,
	})
}

func (c *Client) GetTasksWithOptions(ctx context.Context, opts TaskListOptions) ([]byte, error) {
	if opts.Limit <= 0 {
		opts.Limit = 20
	}
	values := url.Values{}
	values.Set("limit", fmt.Sprintf("%d", min(opts.Limit, maxPageSize)))
	if opts.ProjectID != "" {
		values.Set("project_id", opts.ProjectID)
	}
	if opts.SectionID != "" {
		values.Set("section_id", opts.SectionID)
	}
	if opts.ParentID != "" {
		values.Set("parent_id", opts.ParentID)
	}
	if opts.Label != "" {
		values.Set("label", opts.Label)
	}
	if opts.Cursor != "" {
		values.Set("cursor", opts.Cursor)
	}
	path := "/tasks"
	if opts.Filter != "" {
		path = "/tasks/filter"
		values.Set("query", opts.Filter)
	}
	return c.do(ctx, http.MethodGet, path+"?"+values.Encode(), nil)
}

func (c *Client) GetTask(ctx context.Context, taskID string) ([]byte, error) {
	return c.do(ctx, http.MethodGet, "/tasks/"+url.PathEscape(taskID), nil)
}

func (c *Client) CreateTask(ctx context.Context, task map[string]interface{}) ([]byte, error) {
	return c.do(ctx, http.MethodPost, "/tasks", task)
}

func (c *Client) UpdateTask(ctx context.Context, taskID string, update map[string]interface{}) ([]byte, error) {
	return c.do(ctx, http.MethodPost, "/tasks/"+url.PathEscape(taskID), update)
}

func (c *Client) MoveTask(ctx context.Context, taskID string, move map[string]interface{}) ([]byte, error) {
	return c.do(ctx, http.MethodPost, "/tasks/"+url.PathEscape(taskID)+"/move", move)
}

func (c *Client) DeleteTask(ctx context.Context, taskID string) error {
	_, err := c.do(ctx, http.MethodDelete, "/tasks/"+url.PathEscape(taskID), nil)
	return err
}

func (c *Client) CompleteTask(ctx context.Context, taskID string) error {
	_, err := c.do(ctx, http.MethodPost, "/tasks/"+url.PathEscape(taskID)+"/close", nil)
	return err
}

// UploadFile stores a file in Todoist and returns the attachment object that
// AddTaskAttachment expects. The project decides which size limit applies.
func (c *Client) UploadFile(ctx context.Context, name, projectID string, data []byte) (json.RawMessage, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("file_name", name); err != nil {
		return nil, err
	}
	if projectID != "" {
		if err := form.WriteField("project_id", projectID); err != nil {
			return nil, err
		}
	}
	part, err := form.CreateFormFile("file", name)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(data); err != nil {
		return nil, err
	}
	if err := form.Close(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()
	return c.send(ctx, http.MethodPost, "/uploads", form.FormDataContentType(), &body)
}

// AddTaskAttachment comments on a task with a file returned by UploadFile.
func (c *Client) AddTaskAttachment(ctx context.Context, taskID, text string, file json.RawMessage) error {
	_, err := c.do(ctx, http.MethodPost, "/comments", map[string]any{
		"task_id": taskID, "content": text, "attachment": file,
	})
	return err
}

// --- typed helpers used by the Telegram side ---

type Project struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Task struct {
	ID          string   `json:"id"`
	Content     string   `json:"content"`
	Description string   `json:"description"`
	ProjectID   string   `json:"project_id"`
	Priority    int      `json:"priority"`
	Labels      []string `json:"labels"`
	Due         *struct {
		Date string `json:"date"`
	} `json:"due"`
}

// ListProjects always asks Todoist: ProjectCache keeps the result itself.
func (c *Client) ListProjects(ctx context.Context) ([]Project, error) {
	data, err := c.freshAll(ctx, "/projects")
	if err != nil {
		return nil, err
	}
	results, err := unwrapResults(data)
	if err != nil {
		return nil, err
	}
	var projects []Project
	if err := json.Unmarshal(results, &projects); err != nil {
		return nil, err
	}
	return projects, nil
}

func (c *Client) ListTasks(ctx context.Context, projectID string, limit int) ([]Task, error) {
	if limit <= 0 {
		limit = 50
	}
	data, err := c.GetTasks(ctx, projectID, limit)
	if err != nil {
		return nil, err
	}
	results, err := unwrapResults(data)
	if err != nil {
		return nil, err
	}
	var tasks []Task
	if err := json.Unmarshal(results, &tasks); err != nil {
		return nil, err
	}
	return tasks, nil
}

// IsRetryable reports whether err is worth retrying (network errors, 429, 5xx).
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	var he *httpError
	if errors.As(err, &he) {
		return he.StatusCode == http.StatusTooManyRequests || he.StatusCode >= 500
	}
	return true // network/timeout errors
}
