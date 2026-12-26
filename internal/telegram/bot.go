package telegram

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"github.com/dzarlax/todoist-bot/internal/config"
	"github.com/dzarlax/todoist-bot/internal/todoist"
)

// mediaGroupFlushDelay is how long we wait for more parts of an album before
// treating the group as complete.
const mediaGroupFlushDelay = 800 * time.Millisecond

// shutdownTimeout bounds the creation of the last tasks when the process stops.
const shutdownTimeout = 20 * time.Second

type Bot struct {
	api          *tgbotapi.BotAPI
	cfg          *config.Config
	client       *todoist.Client
	projectCache *todoist.ProjectCache
	buffers      *bufferStore

	fileEndpoint string
	fileClient   *http.Client

	// work outlives the polling context, so that a task whose buffer has been
	// taken is still created while the process stops.
	work       context.Context
	cancelWork context.CancelFunc
	inFlight   sync.WaitGroup
}

func NewBot(cfg *config.Config, client *todoist.Client, cache *todoist.ProjectCache) (*Bot, error) {
	// Errors of the library quote request URLs, and those contain the token.
	_ = tgbotapi.SetLogger(redactingLogger{token: cfg.TelegramToken})
	api, err := tgbotapi.NewBotAPI(cfg.TelegramToken)
	if err != nil {
		return nil, redactError(cfg.TelegramToken, err)
	}
	return newBot(api, cfg, client, cache), nil
}

func newBot(api *tgbotapi.BotAPI, cfg *config.Config, client *todoist.Client, cache *todoist.ProjectCache) *Bot {
	work, cancel := context.WithCancel(context.Background())
	return &Bot{
		api:          api,
		cfg:          cfg,
		client:       client,
		projectCache: cache,
		buffers:      newBufferStore(),
		fileEndpoint: tgbotapi.FileEndpoint,
		fileClient:   &http.Client{Timeout: time.Minute},
		work:         work,
		cancelWork:   cancel,
	}
}

// Run polls Telegram for updates and dispatches them until ctx is cancelled,
// then turns everything still buffered into tasks before it returns.
func (b *Bot) Run(ctx context.Context) {
	u := tgbotapi.NewUpdate(0)
	u.Timeout = 30
	updates := b.api.GetUpdatesChan(u)

	slog.Info("telegram bot started", "user", b.api.Self.UserName)

	for {
		select {
		case <-ctx.Done():
			b.shutdown(updates)
			return
		case upd, ok := <-updates:
			if !ok {
				return
			}
			b.handleUpdate(ctx, upd)
		}
	}
}

func (b *Bot) handleUpdate(ctx context.Context, upd tgbotapi.Update) {
	msg := upd.Message
	if msg == nil {
		return
	}
	if msg.EditDate != 0 {
		return // edits are ignored
	}

	// Access control check happens first except for unauthenticated users
	// sending /start (we silently drop unknowns; matches old behaviour).
	username := ""
	if msg.From != nil {
		username = msg.From.UserName
	}
	if !b.cfg.IsAllowed(username) {
		return
	}

	if msg.IsCommand() {
		b.handleCommand(ctx, msg)
		return
	}

	if msg.MediaGroupID != "" {
		b.enqueueMediaGroup(msg)
		return
	}

	b.handleMessage(msg)
}

func (b *Bot) sendMessage(chatID int64, text string) {
	m := tgbotapi.NewMessage(chatID, text)
	m.ParseMode = tgbotapi.ModeMarkdown
	m.DisableWebPagePreview = true
	if _, err := b.api.Send(m); err != nil {
		slog.Error("telegram send failed", "chat_id", chatID, "error", redactError(b.api.Token, err))
	}
}

func (b *Bot) sendPlain(chatID int64, text string) {
	if _, err := b.api.Send(tgbotapi.NewMessage(chatID, text)); err != nil {
		slog.Error("telegram send failed", "chat_id", chatID, "error", redactError(b.api.Token, err))
	}
}

// senderName extracts the display name for attribution in the task description.
// Forwarded messages resolve to the original author; direct messages use the
// Telegram sender.
func senderName(msg *tgbotapi.Message) string {
	if msg.ForwardFrom != nil {
		if msg.ForwardFrom.UserName != "" {
			return "@" + msg.ForwardFrom.UserName
		}
		return joinName(msg.ForwardFrom.FirstName, msg.ForwardFrom.LastName)
	}
	if msg.ForwardFromChat != nil && msg.ForwardFromChat.Title != "" {
		return msg.ForwardFromChat.Title
	}
	if msg.From != nil {
		if msg.From.UserName != "" {
			return "@" + msg.From.UserName
		}
		return joinName(msg.From.FirstName, msg.From.LastName)
	}
	return "неизвестный"
}

func joinName(first, last string) string {
	switch {
	case first != "" && last != "":
		return first + " " + last
	case first != "":
		return first
	case last != "":
		return last
	default:
		return ""
	}
}

// shutdown handles the updates already received, then creates tasks from all
// buffers and waits for the ones being created, at most shutdownTimeout.
func (b *Bot) shutdown(updates tgbotapi.UpdatesChannel) {
	stopTimer := time.AfterFunc(shutdownTimeout, b.cancelWork)
	defer stopTimer.Stop()

	// The library has already confirmed these to Telegram: they won't come again.
	for received := true; received; {
		select {
		case upd, ok := <-updates:
			if received = ok; ok {
				b.handleUpdate(b.work, upd)
			}
		default:
			received = false
		}
	}
	b.api.StopReceivingUpdates()

	done := make(chan struct{})
	go func() {
		defer close(done)
		b.flushAll()
		b.inFlight.Wait()
	}()
	select {
	case <-done:
	case <-time.After(shutdownTimeout + time.Second): // calls to Telegram ignore b.work
		slog.Error("shutdown timed out, the last messages may be lost")
	}
}

// flushAll turns every pending album and message buffer into a task.
func (b *Bot) flushAll() {
	b.buffers.mu.Lock()
	groupIDs := make([]string, 0, len(b.buffers.groups))
	for id := range b.buffers.groups {
		groupIDs = append(groupIDs, id)
	}
	b.buffers.mu.Unlock()
	for _, id := range groupIDs {
		b.processMediaGroup(id)
	}

	b.buffers.mu.Lock()
	chatIDs := make([]int64, 0, len(b.buffers.tasks))
	for id := range b.buffers.tasks {
		chatIDs = append(chatIDs, id)
	}
	b.buffers.mu.Unlock()

	var wg sync.WaitGroup
	for _, id := range chatIDs {
		wg.Go(func() { b.flushTaskBuffer(id) })
	}
	wg.Wait()
}

// helpers for command argument parsing

func commandArgs(msg *tgbotapi.Message) string {
	// tgbotapi's msg.CommandArguments() already strips the command token.
	return strings.TrimSpace(msg.CommandArguments())
}
