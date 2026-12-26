package telegram

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"github.com/dzarlax/todoist-bot/internal/formatter"
)

// ---- commands ----------------------------------------------------------

func (b *Bot) handleCommand(ctx context.Context, msg *tgbotapi.Message) {
	switch msg.Command() {
	case "start":
		b.sendPlain(msg.Chat.ID, "Привет! Я бот для добавления задач в Todoist. Просто перешли мне сообщение или напиши текст, и я создам задачу.")
	case "help":
		help := "Доступные команды:\n/start - Начать работу\n/help - Справка\n/status - Проверить статус"
		if b.cfg.IsAdmin(usernameOf(msg)) {
			help += "\n/list [проект] - Список активных задач"
		}
		b.sendPlain(msg.Chat.ID, help)
	case "status":
		user := "@" + msg.From.UserName
		if msg.From.UserName == "" {
			user = msg.From.FirstName
		}
		role := ""
		if b.cfg.IsAdmin(usernameOf(msg)) {
			role = " (admin)"
		}
		autoDate := "Выкл"
		if b.cfg.AutoAddDueDate {
			autoDate = "Вкл"
		}
		b.sendPlain(msg.Chat.ID, fmt.Sprintf(
			"Бот активен.\nВы вошли как: %s%s\nТаймер склейки: %d сек.\nАвто-дата: %s",
			user, role, b.cfg.Timer, autoDate))
	case "list":
		b.handleListCommand(ctx, msg)
	}
}

func (b *Bot) handleListCommand(ctx context.Context, msg *tgbotapi.Message) {
	if !b.cfg.IsAdmin(usernameOf(msg)) {
		return
	}

	projectFilter := commandArgs(msg)
	var projectID string
	var projectsByID map[string]string

	projects, err := b.projectCache.All(ctx)
	if err != nil {
		slog.Error("fetch projects failed", "error", err)
		b.sendPlain(msg.Chat.ID, "❌ Ошибка при получении задач.")
		return
	}
	projectsByID = make(map[string]string, len(projects))
	for _, p := range projects {
		projectsByID[p.ID] = p.Name
		if projectFilter != "" && strings.EqualFold(p.Name, projectFilter) {
			projectID = p.ID
		}
	}
	if projectFilter != "" && projectID == "" {
		b.sendPlain(msg.Chat.ID, fmt.Sprintf(`Проект "%s" не найден.`, projectFilter))
		return
	}

	tasks, err := b.client.ListTasks(ctx, projectID, 50)
	if err != nil {
		slog.Error("fetch tasks failed", "error", err)
		b.sendPlain(msg.Chat.ID, "❌ Ошибка при получении задач.")
		return
	}
	if len(tasks) == 0 {
		b.sendPlain(msg.Chat.ID, "Нет активных задач.")
		return
	}
	if len(tasks) > 20 {
		tasks = tasks[:20]
	}

	var lines []string
	for _, t := range tasks {
		line := "• " + t.Content
		if t.Priority > 1 {
			line += fmt.Sprintf(" [p%d]", t.Priority)
		}
		if t.Due != nil && t.Due.Date != "" {
			line += " 📅 " + t.Due.Date
		}
		if name := projectsByID[t.ProjectID]; name != "" {
			line += " — " + name
		}
		lines = append(lines, line)
	}
	b.sendPlain(msg.Chat.ID, strings.Join(lines, "\n"))
}

// ---- plain messages ----------------------------------------------------

func (b *Bot) handleMessage(msg *tgbotapi.Message) {
	content, files := renderMessageContent(msg)
	if content == "" {
		content = "[неизвестный тип медиа]"
	}
	b.appendToBuffer(msg.Chat.ID, senderName(msg), content, files)
}

// renderMessageContent turns a single Telegram message into its markdown body
// and the files to attach to the task.
func renderMessageContent(msg *tgbotapi.Message) (string, []attachment) {
	if msg.Text != "" {
		return formatter.FormatTextWithLinks(msg.Text, msg.Entities), nil
	}

	var parts []string
	if msg.Caption != "" {
		parts = append(parts, formatter.FormatTextWithLinks(msg.Caption, msg.CaptionEntities))
	}
	var files []attachment
	if media := getMedia(msg); media != nil {
		parts = append(parts, media.asMarkdown())
		if media.File != nil {
			files = append(files, *media.File)
		}
	}
	return strings.Join(parts, " "), files
}

// appendToBuffer adds a prepared line to the chat's task buffer, (re)starting
// the debounce timer. Priority and labels come from the first line.
func (b *Bot) appendToBuffer(chatID int64, sender, content string, files []attachment) {
	b.buffers.mu.Lock()
	defer b.buffers.mu.Unlock()
	b.appendLocked(chatID, sender, content, files)
}

// appendLocked is appendToBuffer for callers that hold b.buffers.mu.
func (b *Bot) appendLocked(chatID int64, sender, content string, files []attachment) {
	buf, exists := b.buffers.tasks[chatID]
	if !exists {
		buf = &taskBuffer{}
		buf.priority, buf.labels, content = formatter.ParseTaskMeta(content)
		b.buffers.tasks[chatID] = buf
	} else if buf.timer != nil {
		buf.timer.Stop()
	}
	buf.messages = append(buf.messages, fmt.Sprintf("%s: %s", sender, content))
	buf.files = append(buf.files, files...)
	buf.timer = time.AfterFunc(time.Duration(b.cfg.Timer)*time.Second, func() {
		b.flushTaskBuffer(chatID)
	})
}

// ---- media groups ------------------------------------------------------

func (b *Bot) enqueueMediaGroup(msg *tgbotapi.Message) {
	id := msg.MediaGroupID
	b.buffers.mu.Lock()
	defer b.buffers.mu.Unlock()

	g, ok := b.buffers.groups[id]
	if !ok {
		g = &mediaGroupBuffer{}
		b.buffers.groups[id] = g
	}
	g.messages = append(g.messages, msg)
	if g.timer != nil {
		g.timer.Stop()
	}
	g.timer = time.AfterFunc(mediaGroupFlushDelay, func() {
		b.processMediaGroup(id)
	})
}

// processMediaGroup moves a complete album into the chat's task buffer. Both
// steps happen under one lock, so a shutdown always sees the album in one of
// the two places.
func (b *Bot) processMediaGroup(groupID string) {
	b.buffers.mu.Lock()
	defer b.buffers.mu.Unlock()
	g, ok := b.buffers.groups[groupID]
	if !ok {
		return
	}
	delete(b.buffers.groups, groupID)

	sender := senderName(g.messages[0])
	for _, m := range g.messages {
		content, files := renderMessageContent(m)
		if content == "" {
			content = "[медиа группа]"
		}
		b.appendLocked(m.Chat.ID, sender, content, files)
	}
}

// ---- task creation -----------------------------------------------------

func (b *Bot) flushTaskBuffer(chatID int64) {
	ctx := b.work
	b.buffers.mu.Lock()
	buf, ok := b.buffers.tasks[chatID]
	if !ok {
		b.buffers.mu.Unlock()
		return
	}
	delete(b.buffers.tasks, chatID)
	b.inFlight.Add(1) // under the lock, so that shutdown can't miss it
	b.buffers.mu.Unlock()
	defer b.inFlight.Done()

	if len(buf.messages) == 0 {
		return
	}

	title := buf.messages[0]
	description := strings.Join(buf.messages[1:], "\n")

	// Extract sender prefix ("@user: …" or "Name: …") to look up project.
	sender := title
	if idx := strings.Index(title, ": "); idx > 0 {
		sender = title[:idx]
	}

	projectName := formatter.FindProjectNameForUser(sender, b.cfg.ProjectUsers)
	notifyFallback := false
	if projectName == "" {
		projectName = "Inbox"
		notifyFallback = true
	}

	projectID, err := b.projectCache.IDByName(ctx, projectName)
	if err != nil {
		slog.Error("project lookup failed", "error", err, "project", projectName)
		b.sendPlain(chatID, "❌ Ошибка при добавлении задачи в Todoist.")
		return
	}
	if projectID == "" {
		slog.Error("project not found in todoist", "project", projectName, "chat_id", chatID)
		b.sendPlain(chatID, fmt.Sprintf(`Проект "%s" не найден.`, projectName))
		return
	}
	if notifyFallback {
		b.sendPlain(chatID, fmt.Sprintf(`Проект для пользователя "%s" не найден, задача будет помещена во входящие.`, sender))
	}

	task := map[string]interface{}{
		"content":     title,
		"description": description,
		"project_id":  projectID,
	}
	if b.cfg.AutoAddDueDate {
		// Todoist knows the time zone of the user, the container runs in UTC.
		task["due_string"], task["due_lang"] = "today", "en"
	}
	if buf.priority > 1 {
		task["priority"] = buf.priority
	}
	if len(buf.labels) > 0 {
		task["labels"] = buf.labels
	}

	created, err := b.client.CreateTask(ctx, task)
	if err != nil {
		slog.Error("create task failed", "error", err, "project", projectName, "chat_id", chatID)
		b.sendPlain(chatID, "❌ Ошибка при добавлении задачи в Todoist.")
		return
	}

	// Success confirmation mirrors original format.
	priorityStr := ""
	if buf.priority > 1 {
		priorityStr = fmt.Sprintf(" [p%d]", buf.priority)
	}
	labelsStr := ""
	if len(buf.labels) > 0 {
		labelsStr = " [" + strings.Join(buf.labels, ", ") + "]"
	}
	dueStr := ""
	if b.cfg.AutoAddDueDate {
		dueStr = " (срок на сегодня)"
	}
	b.sendPlain(chatID, fmt.Sprintf(`✅ Задача добавлена в "%s"%s%s%s.`, projectName, priorityStr, labelsStr, dueStr))

	b.attachFiles(ctx, chatID, created, projectID, buf.files)
}

// usernameOf returns the sender's username (no '@'), or "".
func usernameOf(msg *tgbotapi.Message) string {
	if msg == nil || msg.From == nil {
		return ""
	}
	return msg.From.UserName
}
