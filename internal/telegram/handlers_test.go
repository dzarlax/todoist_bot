package telegram

import (
	"context"
	"strings"
	"testing"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

func command(user, text string) tgbotapi.Update {
	m := message(1)
	m.From = &tgbotapi.User{UserName: user, FirstName: "Ann"}
	m.Text = text
	m.Entities = []tgbotapi.MessageEntity{{Type: "bot_command", Length: len(strings.Fields(text)[0])}}
	return tgbotapi.Update{Message: m}
}

func TestCommands(t *testing.T) {
	b, f := newTestBot(t)
	b.cfg.BotAdmin = "boss"
	for _, tc := range []struct{ user, text, want string }{
		{"alice", "/start", "Привет"},
		{"alice", "/help", "/status"},
		{"boss", "/help", "/list"},
		{"alice", "/status", "@alice\n"},
		{"boss", "/status", "@boss (admin)"},
		{"", "/status", "Ann"},
		{"alice", "/list", ""},
		{"boss", "/list", "• buy milk [p4] 📅 2027-01-10 — Inbox"},
		{"boss", "/list inbox", "• buy milk"},
		{"boss", "/list nowhere", "не найден"},
		{"alice", "/unknown", ""},
	} {
		f.chat = nil
		b.handleUpdate(context.Background(), command(tc.user, tc.text))
		got := strings.Join(f.chat, "\n")
		if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
			t.Errorf("%s from %q: %q, want %q", tc.text, tc.user, got, tc.want)
		}
	}
	if len(b.buffers.tasks) != 0 {
		t.Error("a command became a task")
	}
}

func TestUpdatesThatMakeNoTask(t *testing.T) {
	b, _ := newTestBot(t)
	b.cfg.AllowAllUsers = false
	b.cfg.AllowedUsernames = map[string]struct{}{"bob": {}}
	stranger, edited := message(1), message(1)
	stranger.Text = "hi"
	edited.Text, edited.EditDate, edited.From.UserName = "hi", 1, "bob"
	for _, u := range []tgbotapi.Update{{}, {Message: stranger}, {Message: edited}} {
		b.handleUpdate(context.Background(), u)
	}
	if len(b.buffers.tasks) != 0 {
		t.Errorf("buffers: %v", b.buffers.tasks)
	}
}

func TestTask_ProjectAndToday(t *testing.T) {
	b, f := newTestBot(t)
	b.cfg.AutoAddDueDate = true
	b.cfg.ProjectUsers = map[string][]string{"Inbox": {"@alice"}, "Missing": {"@bob"}}
	m := message(1)
	m.Text = "buy milk"
	b.handleUpdate(context.Background(), tgbotapi.Update{Message: m})
	b.flushAll()
	if len(f.tasks) != 1 || f.tasks[0]["content"] != "alice: buy milk" || f.tasks[0]["labels"] != nil {
		t.Fatalf("task: %v", f.tasks)
	}
	if f.tasks[0]["due_string"] != "today" || f.tasks[0]["due_lang"] != "en" || f.tasks[0]["due_date"] != nil {
		t.Errorf("task: %v", f.tasks)
	}
	if len(f.chat) != 1 || !strings.Contains(f.chat[0], `добавлена в "Inbox"`) {
		t.Errorf("chat: %q", f.chat)
	}

	m = message(1)
	m.From.UserName, m.Text = "bob", "lost"
	b.handleUpdate(context.Background(), tgbotapi.Update{Message: m})
	b.flushAll()
	if len(f.tasks) != 1 || !strings.Contains(f.chat[len(f.chat)-1], `"Missing" не найден`) {
		t.Errorf("tasks %v, chat %q", f.tasks, f.chat)
	}
}

func TestRenderMedia(t *testing.T) {
	for _, tc := range []struct {
		msg        tgbotapi.Message
		text, file string
	}{
		{tgbotapi.Message{Video: &tgbotapi.Video{FileID: "f", FileName: "a.mp4"}}, "[видео (a.mp4)]", "a.mp4"},
		{tgbotapi.Message{Document: &tgbotapi.Document{FileID: "f", FileName: "a.pdf"}}, "[документ (a.pdf)]", "a.pdf"},
		{tgbotapi.Message{Audio: &tgbotapi.Audio{FileID: "f", Title: "T", Performer: "P", FileName: "a.mp3"}}, "[аудио (T - P)]", "a.mp3"},
		{tgbotapi.Message{Audio: &tgbotapi.Audio{FileID: "f", FileName: "a.mp3"}}, "[аудио (a.mp3)]", "a.mp3"},
		{tgbotapi.Message{Voice: &tgbotapi.Voice{FileID: "f"}}, "[голосовое сообщение]", ""},
		{tgbotapi.Message{Animation: &tgbotapi.Animation{FileID: "f", FileName: "a.gif"}}, "[анимация (a.gif)]", "a.gif"},
		{tgbotapi.Message{Sticker: &tgbotapi.Sticker{FileID: "f", Emoji: "😀"}}, "[стикер (😀)]", ""},
		{tgbotapi.Message{Location: &tgbotapi.Location{Latitude: 1, Longitude: 2}}, "[локация](https://www.google.com/maps?q=1,2)", "-"},
		{tgbotapi.Message{Contact: &tgbotapi.Contact{FirstName: "A", LastName: "B", PhoneNumber: "+1"}}, "[контакт](tel:+1) — A B: +1", "-"},
		{tgbotapi.Message{Poll: &tgbotapi.Poll{Question: "Q", Options: []tgbotapi.PollOption{{Text: "x"}, {Text: "y"}}}}, "опрос — Вопрос: Q\nВарианты: x, y", "-"},
		{tgbotapi.Message{Venue: &tgbotapi.Venue{Title: "V", Address: "A", Location: tgbotapi.Location{Latitude: 1, Longitude: 2}}}, "[место](https://www.google.com/maps?q=1,2) — V, A", "-"},
		{tgbotapi.Message{}, "", "-"},
	} {
		text, files := renderMessageContent(&tc.msg)
		if text != tc.text || (tc.file == "-") != (len(files) == 0) || len(files) > 0 && files[0].Name != tc.file {
			t.Errorf("got %q %v, want %q %q", text, files, tc.text, tc.file)
		}
	}
}

func TestSenderName(t *testing.T) {
	for want, m := range map[string]*tgbotapi.Message{
		"@fwd":        {ForwardFrom: &tgbotapi.User{UserName: "fwd"}, From: &tgbotapi.User{UserName: "me"}},
		"Ann Lee":     {ForwardFrom: &tgbotapi.User{FirstName: "Ann", LastName: "Lee"}},
		"News":        {ForwardFromChat: &tgbotapi.Chat{Title: "News"}, From: &tgbotapi.User{UserName: "me"}},
		"Lee":         {From: &tgbotapi.User{LastName: "Lee"}},
		"неизвестный": {},
	} {
		if got := senderName(m); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
