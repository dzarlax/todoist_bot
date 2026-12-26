package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"github.com/dzarlax/todoist-bot/internal/config"
	"github.com/dzarlax/todoist-bot/internal/todoist"
)

const testToken = "123:SECRET"

// fakes records what the bot sends to Todoist and to the chat.
type fakes struct {
	mu       sync.Mutex
	tasks    []map[string]any
	comments []map[string]any
	uploads  []string // "name:content"
	chat     []string
	sent     string // all request bodies to Todoist

	failDownload bool
}

func newTestBot(t *testing.T) (*Bot, *fakes) {
	t.Helper()
	f := &fakes{}
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		reply := func(result string) { _, _ = io.WriteString(w, `{"ok":true,"result":`+result+`}`) }
		switch {
		case strings.HasPrefix(r.URL.Path, "/file/"):
			if f.failDownload {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = io.WriteString(w, "bytes")
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			reply(`{"id":1,"username":"bot"}`)
		case strings.HasSuffix(r.URL.Path, "/getFile"):
			reply(`{"file_id":"f","file_path":"photos/file_1.jpg"}`)
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			f.chat = append(f.chat, r.FormValue("text"))
			reply(`{"message_id":1}`)
		default:
			reply(`[]`)
		}
	}))
	t.Cleanup(tg.Close)
	td := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.Path == "/uploads" {
			file, head, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				return
			}
			data, _ := io.ReadAll(file)
			f.uploads = append(f.uploads, head.Filename+":"+string(data))
			_, _ = io.WriteString(w, `{"file_url":"https://files.example/1","resource_type":"file"}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		f.sent += string(body)
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		switch r.URL.Path {
		case "/projects":
			_, _ = io.WriteString(w, `{"results":[{"id":"p1","name":"Inbox"}]}`)
		case "/tasks":
			if r.Method == http.MethodGet {
				_, _ = io.WriteString(w, `{"results":[{"content":"buy milk","priority":4,"project_id":"p1","due":{"date":"2027-01-10"}}]}`)
				return
			}
			f.tasks = append(f.tasks, m)
			_, _ = io.WriteString(w, `{"id":"t1"}`)
		case "/comments":
			f.comments = append(f.comments, m)
			_, _ = io.WriteString(w, `{"id":"c1"}`)
		}
	}))
	t.Cleanup(td.Close)

	api, err := tgbotapi.NewBotAPIWithAPIEndpoint(testToken, tg.URL+"/bot%s/%s")
	if err != nil {
		t.Fatal(err)
	}
	client := todoist.NewClientWithBaseURL("token", td.URL)
	cfg := &config.Config{Timer: 3600, AllowAllUsers: true} // only a shutdown flushes
	b := newBot(api, cfg, client, todoist.NewProjectCache(client, time.Minute))
	b.fileEndpoint = tg.URL + "/file/bot%s/%s"
	return b, f
}

func message(chatID int64) *tgbotapi.Message {
	return &tgbotapi.Message{
		Chat: &tgbotapi.Chat{ID: chatID},
		From: &tgbotapi.User{UserName: "alice"},
	}
}

func photo(chatID int64, group, caption string) tgbotapi.Update {
	m := message(chatID)
	m.Photo = []tgbotapi.PhotoSize{{FileID: "f"}}
	m.MediaGroupID = group
	m.Caption = caption
	return tgbotapi.Update{Message: m}
}

func TestShutdown_CreatesTasksFromEverythingPending(t *testing.T) {
	b, f := newTestBot(t)
	text := message(1)
	text.Text = "buy milk !p2 #home"
	b.handleUpdate(context.Background(), tgbotapi.Update{Message: text})
	b.handleUpdate(context.Background(), photo(2, "album", "kitchen"))
	b.handleUpdate(context.Background(), photo(2, "album", ""))
	received := make(chan tgbotapi.Update, 1)
	received <- photo(3, "", "still in the channel")

	b.shutdown(received)

	byTitle := map[string]map[string]any{}
	for _, task := range f.tasks {
		byTitle[task["content"].(string)] = task
	}
	if len(f.tasks) != 3 {
		t.Fatalf("tasks: %v", f.tasks)
	}
	if milk := byTitle["@alice: buy milk"]; milk == nil || milk["priority"] != 2.0 {
		t.Errorf("text task: %v", f.tasks)
	}
	if album := byTitle["@alice: kitchen [фото]"]; album == nil || album["description"] != "@alice: [фото]" {
		t.Errorf("album task: %v", f.tasks)
	}
	if byTitle["@alice: still in the channel [фото]"] == nil {
		t.Errorf("received update lost: %v", f.tasks)
	}
	if len(f.uploads) != 3 || f.uploads[0] != "фото.jpg:bytes" || len(f.comments) != 3 {
		t.Errorf("uploads %v, comments %v", f.uploads, f.comments)
	}
	if c := f.comments[0]; c["task_id"] != "t1" || c["attachment"].(map[string]any)["file_url"] != "https://files.example/1" {
		t.Errorf("comment: %v", c)
	}
	if strings.Contains(f.sent, "SECRET") {
		t.Error("bot token sent to Todoist")
	}
}

func TestAttachFailure_KeepsTaskAndTellsChat(t *testing.T) {
	b, f := newTestBot(t)
	f.failDownload = true
	b.handleUpdate(context.Background(), photo(1, "", "receipt"))
	b.flushAll()
	if len(f.tasks) != 1 || len(f.comments) != 0 {
		t.Fatalf("tasks %v, comments %v", f.tasks, f.comments)
	}
	if last := f.chat[len(f.chat)-1]; last != "⚠️ Не удалось прикрепить к задаче: фото." {
		t.Errorf("chat: %q", f.chat)
	}
}

func TestErrorsDoNotShowToken(t *testing.T) {
	var logs strings.Builder
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)

	b, _ := newTestBot(t)
	b.api.SetAPIEndpoint("http://127.0.0.1:1/bot%s/%s")
	b.sendPlain(1, "hi")
	b.attachFiles(context.Background(), 1, []byte(`{"id":"t1"}`), "p1", []attachment{{FileID: "f", Label: "фото"}})
	redactingLogger{token: testToken}.Println(errors.New("Post https://x/bot" + testToken + "/getUpdates"))
	if out := logs.String(); strings.Contains(out, "SECRET") || !strings.Contains(out, "<token>") {
		t.Error(out)
	}
}
