# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

Todoist Telegram Bot is a Go service that does two things in one process:

1. **Telegram → Todoist bot.** Long-polls Telegram, buffers incoming messages per chat, and creates a Todoist task when the debounce timer fires.
2. **Todoist MCP server.** Exposes Todoist CRUD as MCP tools over HTTP at `/todoist` (Streamable HTTP transport, X-API-Key auth) so other services (e.g. `personal-assistant`) can call Todoist through this bot.

Originally a Node.js bot, rewritten in Go (2026-04) with the MCP server merged in from the `personal_memory` project. Docker image: `ghcr.io/dzarlax/todoist-bot`.

## Environment Variables

Parsed in `internal/config/config.go`.

| Variable | Required | Default | Description |
|---|---|---|---|
| `TELEGRAM_TOKEN` | yes | — | Telegram bot token from @BotFather |
| `TODOIST_TOKEN` | yes | — | Todoist API token |
| `API_KEY` | — | — | X-API-Key value required for MCP `/todoist` calls. Empty = MCP is off. |
| `PORT` | — | `3000` | HTTP port (`/health`, `/todoist`) |
| `BOT_ADMIN` | — | — | Admin Telegram username (with or without `@`). Gates `/list`. |
| `TIMER` | — | `5` | Seconds to buffer messages before creating a task |
| `MAX_RETRIES` | — | `3` | Retries of Todoist reads after a temporary failure (REST writes are never repeated) |
| `RETRY_DELAY` | — | `1000` | First retry delay in ms, doubles each time |
| `AUTO_ADD_DUE_DATE` | — | `false` | `true` → every task gets today's date as due |
| `PROJECT_USERS_<NAME>` | — | — | Map project `<NAME>` to users, e.g. `PROJECT_USERS_Work: "@alice,@bob"` |
| `ALLOWED_USERNAMES` | — | — | Extra whitelisted usernames (comma-separated, `@` optional) |
| `ALLOW_ALL_USERS` | — | `false` | `true` lets every Telegram user create tasks. Without it, an empty whitelist lets nobody in |
| `MCP_ALLOW_NO_AUTH` | — | `false` | `true` serves MCP without a key, for local development only. Without it, an empty `API_KEY` switches MCP off |

**Access control:** `@username` entries in `PROJECT_USERS_*` are auto-added to the whitelist. So is `BOT_ADMIN`. `ALLOWED_USERNAMES` adds extras. Access is closed by default: an empty whitelist lets nobody in and an empty `API_KEY` switches MCP off.

## Architecture

```
cmd/todoist-bot/main.go     # composition root: config → clients → bot + HTTP server
internal/
  config/                   # env parsing, whitelist derivation, IsAllowed/IsAdmin
  todoist/
    client.go               # HTTP client for Todoist REST API v1 (handles {results:[...]} wrapper)
    server.go               # MCP tools for tasks and labels
    tools.go                # MCP tools for sections, comments, reminders, projects, completed tasks
    other.go                # MCP tools for filters, folders, templates, activity, statistics and the rest
    sync.go                 # Sync API commands (filters, moves, order) and the reorder tool
    listcache.go            # 1-min cache of the projects and labels lists for MCP
    compact.go              # short MCP answers, always below 44 KiB for lists
    cache.go                # 10-min TTL project name→id cache (bot side only)
  telegram/
    bot.go                  # polling loop, Bot type, graceful shutdown
    handlers.go             # command routing, message & media-group task pipelines
    buffer.go               # per-chat taskBuffer + per-groupID mediaGroupBuffer
    media.go                # Telegram media → `[type]` marker + file to attach
    files.go                # Telegram file → Todoist upload + comment; token redaction
  formatter/                # ParseTaskMeta, FormatTextWithLinks, FindProjectNameForUser
  middleware/               # APIKeyAuth for /todoist
```

**Process model:** one binary, one process. `cmd/todoist-bot/main.go` starts the Telegram polling loop and an HTTP server (chi router: `/health` unauthenticated, `/todoist` with X-API-Key auth) in separate goroutines. SIGINT/SIGTERM triggers graceful shutdown of both.

## Message Processing Flow

1. **Reception:** `tgbotapi.BotAPI.GetUpdatesChan` long-polls. `EditDate != 0` messages are dropped.
2. **Access check:** `cfg.IsAllowed(username)`.
3. **Commands vs data:** `msg.IsCommand()` → `handleCommand`; `MediaGroupID != ""` → `enqueueMediaGroup`; otherwise `handleMessage`.
4. **Sender resolution:** `ForwardFrom` > `ForwardFromChat.Title` > `From.UserName`/full name.
5. **Content rendering:** Text messages go through `formatter.FormatTextWithLinks`. Media → `getMedia` returning a `[type]` marker and the file to attach. Never put a direct Telegram file URL into a task or a log: it contains the bot token. Captions combine both.
6. **Buffering:** First line sets priority/labels via `ParseTaskMeta`; subsequent lines appended. `time.AfterFunc` debounce timer fires `flushTaskBuffer`.
7. **Task creation:** Project resolved via `ProjectCache.IDByName`. Falls back to "Inbox" with a user notification if no mapping. Posts a Russian confirmation on success.

## MCP Server

Served at `POST /todoist` (and `/todoist/`) using `mcp-go`'s `StreamableHTTPServer`. Protected by `APIKeyAuth(cfg.APIKey)`. 66 tools (`server.go` has the original ones, `tools.go` the everyday ones, `other.go` the rest):

| Tool | Purpose |
|---|---|
| `get_projects` | List all Todoist projects (`archived`) |
| `get_labels` | List all labels |
| `create_label` | Create a personal label |
| `update_label` | Update a personal label |
| `delete_label` | Delete a personal label |
| `get_tasks` | List tasks (optional `project_id`, `section_id`, `parent_id`, `label`, `filter`, `limit`, `cursor`; `label` not together with `filter`). Answers without empty and service fields and never above 44 KiB (`compact.go`), so that it fits the 64 KiB of the MCP Gateway. The Gateway trusts the read-only hint of `get_*` tools; a manual read review there is bound to the schema and goes stale when it changes |
| `create_task` | Create a task (`content` required; optional `description`, `project_id`, `section_id`, `parent_id`, `due_string`/`due_date`/`due_datetime`, `due_lang`, `deadline_date`, `duration`, `assignee_id`, `priority`, `labels`) |
| `update_task` | Update a task (`task_id` required; the fields of `create_task`, and `clear_deadline`, `clear_duration`, `clear_assignee`) |
| `move_task` | Move a task to another project, section, or parent |
| `delete_task` | Delete a task |
| `complete_task` | Mark task complete |
| `get_task` | Get one active task with its whole description |
| `get_completed_tasks` | Completed tasks for a period (`since`, `until`, `by` completion or due date, `project_id`, `section_id`, `parent_id`, `filter`, `limit`, `cursor`) |
| `reopen_task` | Reopen a completed task |
| `quick_add_task` | Create a task from one line in Quick Add syntax |
| `get_collaborators` | People of a shared project, for `assignee_id` |
| `create_project`, `update_project`, `archive_project`, `delete_project` | Manage projects |
| `get_sections`, `create_section`, `update_section`, `archive_section`, `delete_section` | Manage sections |
| `get_comments`, `create_comment`, `update_comment`, `delete_comment` | Comments of tasks and projects, with files up to 20 MB (`file_name` + `file_base64`) |
| `get_reminders`, `create_reminder`, `update_reminder`, `delete_reminder` | Reminders, relative (`minutes_before`) or absolute (`at`) |
| `get_filters`, `create_filter`, `update_filter`, `delete_filter` | Saved filters |
| `reorder` | Put a task, section, project, label or filter after another one, or at the top |
| `move_project`, `move_section` | Move a project under another one, or a section to another project |
| `get_workspaces`, `get_folders`, `create_folder`, `update_folder`, `delete_folder` | Team workspaces and their project folders |
| `get_shared_labels`, `rename_shared_label`, `remove_shared_label` | Labels that came with shared projects |
| `get_templates`, `use_template`, `create_template`, `delete_template` | Project templates of Todoist, of the user and of workspaces |
| `get_project_csv`, `import_csv` | Export a project as CSV (up to 44 KiB) and import CSV |
| `get_activity` | Log of changes for a period |
| `get_productivity_stats`, `update_goals` | Completed tasks by day and week, karma, goals and vacation mode |
| `get_account`, `get_backups` | Language, time zone and plan limits; list of backups |
| `react_to_comment` | Add or remove an emoji reaction |
| `get_location_reminders`, `create_location_reminder`, `update_location_reminder`, `delete_location_reminder` | Reminders at a place |
| `create_email_address`, `disable_email_address` | Email address that adds tasks to a project or comments to a task |

Left out on purpose: billing, API tokens, members and invitations, creating or deleting workspaces, account settings and public links to projects.

History: these tools were first built in `github.com/Dzarlax-AI/personal-memory/internal/todoist`. The `/todoist` route still exists there as a transitional duplicate — consumers will be migrated to this bot's endpoint separately.

## Language Conventions

- Russian for bot messages to users and comments that document user-facing behaviour.
- English for code, identifiers, and logs.

## Development

### Commands (root of repo)

```bash
go run ./cmd/todoist-bot   # requires .env in repo root or exported env
go test ./...              # all unit tests
go vet ./...
go build ./...
```

For local dev put `TELEGRAM_TOKEN`, `TODOIST_TOKEN`, `BOT_ADMIN`, `PROJECT_USERS_*`, `API_KEY` into a `.env` file. `godotenv.Load()` runs at startup.

### Docker

```bash
cp docker-compose_example.yml docker-compose.yml
# edit tokens
docker compose up -d --build
docker compose logs -f todoist-bot
```

### CI

`.github/workflows/docker.yml` runs `go vet`, `go test -race`, `staticcheck`, `govulncheck` and an image build on every push and PR, and pushes `ghcr.io/dzarlax/todoist-bot:latest` + `:${sha}` on pushes to `main`.

## Key Implementation Details

- **Todoist API v1** response format is `{"results":[...]}`. `unwrapResults` handles both that and plain-array responses.
- **RE2 has no lookaround.** `ParseTaskMeta` uses `\b` plus `(^|\s)` with `$1` replacement to preserve boundary whitespace.
- **Sync API** (`/sync`) is used only for what REST does not have. A command carries a UUID, so unlike a REST write it may be repeated. Its errors come in `sync_status` with HTTP 200. Order is set by `order_key` (fractional indexing); the `*_reorder` commands are deprecated.
- **Media groups** are not a built-in concept in `go-telegram-bot-api/v5` — `enqueueMediaGroup` collects parts by `MediaGroupID` and flushes after `mediaGroupFlushDelay` (800ms).
- **Shutdown** handles the updates already received, turns pending albums and buffers into tasks and waits for them up to 20s (give the container a stop grace period above that). The MCP server uses `http.Server.Shutdown` with a 10s timeout.
