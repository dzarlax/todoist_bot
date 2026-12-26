package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strings"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// maxFileBytes is the most a bot may download from Telegram.
const maxFileBytes = 20 << 20

// attachFiles uploads the files to Todoist and attaches them to the task as
// comments. The task already exists, so a failure is only reported to the chat.
func (b *Bot) attachFiles(ctx context.Context, chatID int64, created []byte, projectID string, files []attachment) {
	if len(files) == 0 {
		return
	}
	var task struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(created, &task); err != nil || task.ID == "" {
		slog.Error("created task has no id, files not attached", "error", err, "chat_id", chatID)
		b.sendPlain(chatID, "⚠️ Не удалось прикрепить вложения к задаче.")
		return
	}
	var failed []string
	for _, f := range files {
		if err := b.attachFile(ctx, task.ID, projectID, f); err != nil {
			slog.Error("attach file failed", "error", redactError(b.api.Token, err), "chat_id", chatID)
			name := f.Label
			if f.Name != "" {
				name += " " + f.Name
			}
			failed = append(failed, name)
		}
	}
	if len(failed) > 0 {
		b.sendPlain(chatID, "⚠️ Не удалось прикрепить к задаче: "+strings.Join(failed, ", ")+".")
	}
}

func (b *Bot) attachFile(ctx context.Context, taskID, projectID string, f attachment) error {
	name, data, err := b.downloadFile(ctx, f)
	if err != nil {
		return err
	}
	uploaded, err := b.client.UploadFile(ctx, name, projectID, data)
	if err != nil {
		return err
	}
	return b.client.AddTaskAttachment(ctx, taskID, name, uploaded)
}

func (b *Bot) downloadFile(ctx context.Context, f attachment) (name string, data []byte, err error) {
	file, err := b.api.GetFile(tgbotapi.FileConfig{FileID: f.FileID})
	if err != nil {
		return "", nil, fmt.Errorf("get file: %w", err)
	}
	name = f.Name
	if name == "" {
		name = f.Label + path.Ext(file.FilePath)
	}

	url := fmt.Sprintf(b.fileEndpoint, b.api.Token, file.FilePath)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", nil, err
	}
	resp, err := b.fileClient.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("download file: status %d", resp.StatusCode)
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, maxFileBytes+1))
	if err != nil {
		return "", nil, err
	}
	if len(data) > maxFileBytes {
		return "", nil, errors.New("download file: too large")
	}
	return name, data, nil
}

// redact removes the bot token, which Telegram puts into request URLs and
// net/http into its errors.
func redact(token, s string) string {
	if token == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "<token>")
}

func redactError(token string, err error) error {
	if err == nil {
		return nil
	}
	return errors.New(redact(token, err.Error()))
}

// redactingLogger replaces the logger of the Telegram library.
type redactingLogger struct{ token string }

func (l redactingLogger) Println(v ...interface{}) {
	slog.Warn("telegram", "message", redact(l.token, strings.TrimSpace(fmt.Sprintln(v...))))
}

func (l redactingLogger) Printf(format string, v ...interface{}) {
	slog.Warn("telegram", "message", redact(l.token, strings.TrimSpace(fmt.Sprintf(format, v...))))
}
