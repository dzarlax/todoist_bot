package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/joho/godotenv"
	"github.com/mark3labs/mcp-go/server"

	"github.com/dzarlax/todoist-bot/internal/config"
	"github.com/dzarlax/todoist-bot/internal/middleware"
	"github.com/dzarlax/todoist-bot/internal/telegram"
	"github.com/dzarlax/todoist-bot/internal/todoist"
)

// maxRequestBytes leaves room for a 20 MB file in base64 (create_comment).
const maxRequestBytes = 32 << 20

func main() {
	_ = godotenv.Load() // optional; ignore if absent

	cfg, err := config.Load()
	if err != nil {
		slog.Error("config error", "error", err)
		os.Exit(1)
	}

	slog.Info("starting todoist-bot",
		"port", cfg.Port,
		"timer_sec", cfg.Timer,
		"auto_due", cfg.AutoAddDueDate,
		"projects", len(cfg.ProjectUsers),
		"whitelist", len(cfg.AllowedUsernames),
	)

	todoistClient := todoist.NewClient(cfg.TodoistToken)
	todoistClient.SetRetries(cfg.MaxRetries, time.Duration(cfg.RetryDelayMs)*time.Millisecond)
	projectCache := todoist.NewProjectCache(todoistClient, 10*time.Minute)

	bot, err := telegram.NewBot(cfg, todoistClient, projectCache)
	if err != nil {
		slog.Error("telegram init failed", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if len(cfg.AllowedUsernames) == 0 && !cfg.AllowAllUsers {
		slog.Warn("no users are allowed: set BOT_ADMIN, PROJECT_USERS_* or ALLOWED_USERNAMES")
	}

	httpSrv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           newHandler(cfg, todoistClient),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       time.Minute,
		IdleTimeout:       2 * time.Minute,
		// No WriteTimeout: MCP clients may keep an event stream open.
	}

	// --- run bot + server -------------------------------------------------
	botDone := make(chan struct{})
	go func() {
		defer close(botDone)
		bot.Run(ctx)
	}()

	go func() {
		slog.Info("http server listening", "addr", httpSrv.Addr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http server error", "error", err)
			stop()
		}
	}()

	<-ctx.Done()
	slog.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		slog.Error("http shutdown error", "error", err)
	}
	<-botDone // the last buffered messages are now tasks
}

// newHandler serves /health to everyone and MCP at /todoist to holders of the
// API key.
func newHandler(cfg *config.Config, client *todoist.Client) http.Handler {
	r := chi.NewRouter()
	r.Use(chimw.Recoverer)

	r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	if cfg.APIKey == "" && !cfg.MCPAllowNoAuth {
		slog.Warn("MCP is off: set API_KEY, or MCP_ALLOW_NO_AUTH=true for local development")
		off := func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "MCP is off: API_KEY is not set", http.StatusServiceUnavailable)
		}
		r.HandleFunc("/todoist", off)
		r.HandleFunc("/todoist/", off)
		return r
	}

	mcpSrv := server.NewMCPServer("todoist-bot", "1.0.0",
		server.WithToolCapabilities(true),
	)
	todoist.NewMCPServer(client).RegisterTools(mcpSrv)
	mcpHTTP := server.NewStreamableHTTPServer(mcpSrv, server.WithMaxRequestBodyBytes(maxRequestBytes))

	r.Group(func(r chi.Router) {
		r.Use(middleware.APIKeyAuth(cfg.APIKey))
		r.Handle("/todoist", mcpHTTP)
		r.Handle("/todoist/", mcpHTTP)
	})
	return r
}
