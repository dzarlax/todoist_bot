# Todoist Telegram Bot + MCP Server

[Russian version](Readme.ru.md)

## Table of Contents
- [Description](#description)
- [Key Features](#key-features)
- [Why Go?](#why-go)
- [Configuration](#configuration)
- [Commands](#commands)
- [Message Syntax](#message-syntax)
- [Media Support](#media-support)
- [MCP Server](#mcp-server)
- [Technologies](#technologies)
- [Getting Started](#getting-started)
- [Development](#development)
- [Migrating from the Node.js version](#migrating-from-the-nodejs-version)

---

## Description

Go service that does two things in one process, one container, one binary:

1. **Telegram → Todoist bot.** Forward messages or write text to the bot — it creates tasks in Todoist in the right project automatically. Messages arriving within the timer window merge into a single task.
2. **Todoist MCP server.** Exposes full CRUD over HTTP at `/todoist` so other AI agents (e.g. a personal assistant) can read and write your Todoist through standard MCP tools.

Originally a Node.js bot; rewritten in Go (2026-04) with the MCP server merged in from the `personal_memory` project — so everything Todoist-related now lives in one place.

## Key Features

- **Automatic task creation**: Text and forwarded messages become Todoist tasks. Messages within the timer window are merged into one task (first line = title, rest = description).
- **Priority via `!p1`–`!p4`**: Add `!p2` to your message — the task gets priority 2. Marker is stripped from the final title.
- **Labels via `#tag`**: Write `#work` or `#urgent` — the task gets those labels. Multiple tags supported. Does not match `#` inside URLs.
- **Media support**: Photos, videos, documents, audio, voice, animations, stickers, locations, contacts, polls, venues — files are uploaded to Todoist and attached to the task as comments, the rest becomes Markdown links.
- **Album / media-group support**: Telegram albums are aggregated and attached as multi-line task content.
- **URL & hyperlink detection**: Plain URLs, `www.` prefixes, and Telegram `text_link` entities become clickable Markdown links in Todoist.
- **Project mapping by username**: Each Telegram user routes to a Todoist project via `PROJECT_USERS_*` env vars. Unknown senders fall back to Inbox with a notification.
- **Auto-whitelist**: Users listed in `PROJECT_USERS_*` are automatically whitelisted — no duplicate config.
- **Bot-admin role**: One user is admin via `BOT_ADMIN`. Only they can run `/list`.
- **Optional due date**: `AUTO_ADD_DUE_DATE=true` → every new task gets today's date.
- **Embedded MCP server**: `/todoist` endpoint with 66 tools, `X-API-Key` protected. Call it from `personal-assistant`, Claude Desktop, or any MCP client.
- **Docker-ready**: Single static binary (~11 MB), alpine image, GitHub Actions builds & pushes to GHCR.

## Why Go?

This repo once held a Node.js bot; the MCP server came from `personal_memory`, which itself was Python before being rewritten. When it came time to unify them, Go was the obvious target:

- **Stack consistency.** Every other Go service in my Personal stack (`personal_memory`, `personal_assistant`, `book`, `calendar-mcp`) already uses the same libraries (`chi`, `mcp-go`, `slog`). Staying on Go means one toolchain, one set of idioms, and code can be copied between projects almost verbatim — which is literally what happened with `internal/todoist`.
- **`mcp-go` was already battle-tested.** The Go port of the MCP SDK was running in `personal_memory` for months. Rewriting the Python MCP server into Go gave `mcp-go` another real-world consumer without rewriting the wire protocol layer.
- **One static binary, no runtime.** `CGO_ENABLED=0 go build` → an ~11 MB binary that runs on `FROM alpine` with nothing but `ca-certificates`. The old Node image dragged in 200 MB of npm deps; a Python equivalent would pull in a similar amount of wheels.
- **Concurrency is free.** Telegram long-polling + HTTP server + debounce timers run as three goroutines with a single `sync.Mutex` around the message buffer. In Python this would mean `asyncio` + `aiohttp` + careful locking; in Node it was callback soup.
- **Strong typing catches bot-API mismatches at compile time.** `tgbotapi.Message.Photo[]` vs `.Video` vs `.Document` — the compiler forces you to handle every field rather than hoping `msg.photo?.[0]?.file_id` doesn't panic at runtime.

## Configuration

Parsed in `internal/config/config.go`. All values come from environment variables (`.env` is auto-loaded via `godotenv`).

| Variable | Required | Default | Description |
|---|---|---|---|
| `TELEGRAM_TOKEN` | yes | — | Bot token from @BotFather |
| `TODOIST_TOKEN` | yes | — | Todoist API token (Settings → Integrations → Developer) |
| `API_KEY` | recommended | — | Required header value (`X-API-Key`) for MCP `/todoist` calls. Empty = MCP is off. |
| `PORT` | — | `3000` | HTTP port for `/health` and `/todoist` |
| `BOT_ADMIN` | — | — | Admin Telegram username (with or without `@`). Gates `/list`. |
| `TIMER` | — | `5` | Seconds to buffer messages before creating a task |
| `AUTO_ADD_DUE_DATE` | — | `false` | `true` → every task gets today's date as due |
| `PROJECT_USERS_<NAME>` | — | — | Map project `<NAME>` to users, e.g. `PROJECT_USERS_Work="@alice,@bob"` |
| `ALLOWED_USERNAMES` | — | — | Extra whitelisted usernames, comma-separated, `@` optional |
| `ALLOW_ALL_USERS` | — | `false` | `true` lets every Telegram user create tasks. Without it, an empty whitelist lets nobody in |
| `MCP_ALLOW_NO_AUTH` | — | `false` | `true` serves MCP without a key, for local development only. Without it, an empty `API_KEY` switches MCP off |
| `MAX_RETRIES` | — | `3` | Retries of Todoist **reads** after a temporary failure (network, 429, 5xx), within 30 s in total. Writes are never repeated, so that no duplicate task appears (except Sync API commands, which Todoist runs only once) |
| `RETRY_DELAY` | — | `1000` | Initial retry backoff in ms (doubles each attempt) |

**Access control notes:**
- `BOT_ADMIN` and `@username` entries in `PROJECT_USERS_*` auto-add to the whitelist.
- Full-name entries (without `@`) are used for routing but not whitelisting.
- Empty whitelist = nobody is allowed. Earlier versions allowed everyone: set `ALLOW_ALL_USERS=true` to keep that.

## Commands

| Command | Who | Description |
|---|---|---|
| `/start` | Everyone | Welcome message |
| `/help` | Everyone | List commands (admin sees `/list`) |
| `/status` | Everyone | Bot status + your role + current timer/auto-date settings |
| `/list [project]` | Admin only | Show up to 20 active tasks, optionally filtered by project name |

## Message Syntax

```
Buy groceries !p2 #personal #home
```
- `!p2` → priority 2 (1 = normal, 4 = urgent). Defaults to 1 if absent.
- `#personal #home` → labels. Multiple supported.

Both markers are stripped from the final task title.

Examples of what the bot does with common inputs:

| You send | Task title in Todoist |
|---|---|
| `Call Mom !p3 #family` | `you: Call Mom` (priority 3, label `family`) |
| Photo with caption `Kitchen remodel !p2` | `you: Kitchen remodel [фото]` |
| Forwarded message from `@alice` | `alice: <original text>` |
| `Read https://example.com` | `you: Read [https://example.com](https://example.com)` |

## Media Support

Files (up to 20 MB, the Telegram limit for bots, and up to the upload limit of your Todoist plan) are uploaded to Todoist and attached to the task as comments; the task text only gets a marker. If a file can't be attached, the task is still created and the bot says so. Direct Telegram file URLs are never used, because they contain the bot token.

| Type | Rendered as |
|---|---|
| Photo | `[фото]` |
| Video | `[видео (file.mp4)]` |
| Document | `[документ (report.pdf)]` |
| Audio | `[аудио (Title - Artist)]` |
| Voice message | `[голосовое сообщение]` |
| Animation / GIF | `[анимация]` |
| Sticker | `[стикер (😀)]` |
| Location | `[локация](https://www.google.com/maps?q=…)` |
| Contact | `[контакт](tel:+123…) — Name: phone` |
| Poll | Inline question + options |
| Venue | `[место](https://…) — Name, address` |

## MCP Server

The `/todoist` endpoint uses `mcp-go`'s Streamable HTTP transport and is protected by `X-API-Key`.

**66 tools exposed:**

| Tool | Purpose |
|---|---|
| `get_projects` | List all Todoist projects (optional `archived`) |
| `get_labels` | List all labels |
| `create_label` | Create a personal label (`name` required; optional `color`, `order`, `is_favorite`) |
| `update_label` | Update a personal label (`label_id` required) |
| `delete_label` | Delete a personal label and remove it from tasks |
| `get_tasks` | List tasks (optional `project_id`, `section_id`, `parent_id`, `label`, `filter`, `limit`, `cursor`; `label` not together with `filter`) |
| `create_task` | Create a task (`content` required; optional `description`, `project_id`, `section_id`, `parent_id`, `due_string`/`due_date`/`due_datetime`, `due_lang`, `deadline_date`, `duration`, `assignee_id`, `priority`, `labels`) |
| `update_task` | Update an existing task (`task_id` required; optional the fields of `create_task` except the project, section and parent, and `clear_deadline`, `clear_duration`, `clear_assignee`) |
| `move_task` | Move a task to another project, section, or parent (`task_id` required) |
| `delete_task` | Delete a task |
| `complete_task` | Mark a task complete |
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

**Example `mcp.json` entry** for Claude Desktop or `personal-assistant`:

```json
{
  "mcpServers": {
    "todoist": {
      "url": "http://todoist-bot:3000/todoist",
      "headers": { "X-API-Key": "your-api-key" }
    }
  }
}
```

Deadlines, durations and reminders depend on your Todoist plan.

`GET /health` returns `{"status":"ok"}` and is unauthenticated — useful for Docker healthchecks and Traefik probes.

## Technologies

Go 1.27 · [`go-telegram-bot-api/v5`](https://github.com/go-telegram-bot-api/telegram-bot-api) · [`mark3labs/mcp-go`](https://github.com/mark3labs/mcp-go) · [`go-chi/chi/v5`](https://github.com/go-chi/chi) · [`joho/godotenv`](https://github.com/joho/godotenv) · Todoist REST API v1 · Docker · GitHub Actions → GHCR.

## Getting Started

### Prerequisites
- [Telegram](https://telegram.org/) account and bot token from @BotFather
- [Todoist](https://todoist.com/) account and API token (Settings → Integrations → Developer)
- [Docker](https://www.docker.com/) installed

### Installation

```bash
git clone https://github.com/dzarlax/todoist_bot.git
cd todoist_bot
cp docker-compose_example.yml docker-compose.yml
```

Edit `docker-compose.yml` and fill in your values:

```yaml
environment:
  TELEGRAM_TOKEN: your_botfather_token
  TODOIST_TOKEN: your_todoist_api_token
  API_KEY: pick-a-strong-key
  BOT_ADMIN: "@yourusername"
  PROJECT_USERS_Work: "@alice,@bob"
  PROJECT_USERS_Family: "@wife"
  TIMER: 5
  AUTO_ADD_DUE_DATE: "true"
```

### Launch

```bash
docker compose up -d
docker compose logs -f todoist-bot
```

### Stop

```bash
docker compose down
```

## Development

```bash
go run ./cmd/todoist-bot   # requires .env with TELEGRAM_TOKEN, TODOIST_TOKEN
go test ./...              # unit tests
go vet ./...
go build ./...
```

CI runs `go vet`, `go test -race`, `staticcheck`, `govulncheck` and an image build on every push/PR, and pushes `ghcr.io/dzarlax/todoist-bot:latest` + `:${sha}` on pushes to `main` (`.github/workflows/docker.yml`).

## Migrating from the Node.js version

If you're currently running the old Node bot (`dzarlax/todoist_bot` on Docker Hub), the upgrade is drop-in. Todoist data is untouched — the bot is stateless, it only talks to Todoist's cloud API.

**Changes you need to know:**
- **Image**: `dzarlax/todoist_bot` (Docker Hub) → `ghcr.io/dzarlax/todoist-bot` (GHCR). Note the **dash** in the new name.
- **Container name**: `todoist` → `todoist-bot` (by convention — you can still set whatever you want).
- **Healthcheck URL**: unchanged — `http://localhost:3000/health`.
- **Tokens**: `TELEGRAM_TOKEN` / `TODOIST_TOKEN` — unchanged, reuse them as-is.
- **Project/user config**: `PROJECT_USERS_*`, `BOT_ADMIN`, `ALLOWED_USERNAMES`, `TIMER`, `AUTO_ADD_DUE_DATE` — **all unchanged**.
- **New**: `API_KEY` — only needed if you plan to call the MCP `/todoist` endpoint from another service. Leave empty/unset for pure bot-mode.
- **Removed (no longer needed)**: `LOG_LEVEL`, `NODE_ENV`, `MAX_RETRIES`/`RETRY_DELAY` (now hardcoded sensible defaults — still overridable).

**Step-by-step:**

1. Stash your old token values. If they're in `docker-compose.yml`, pull them out now — moving them into `.env` is recommended for the new setup.

   ```bash
   grep -E 'TELEGRAM_TOKEN|TODOIST_TOKEN|BOT_ADMIN|PROJECT_USERS|ALLOWED_USERNAMES' docker-compose.yml
   ```

2. Stop and remove the old container. Don't worry — no volumes to lose.

   ```bash
   docker compose down
   ```

3. Pull the latest `docker-compose_example.yml` from this repo (or update your existing `docker-compose.yml` by hand):

   ```bash
   wget https://raw.githubusercontent.com/dzarlax/todoist_bot/main/docker-compose_example.yml -O docker-compose.yml
   ```

4. Create `.env` alongside `docker-compose.yml` with your tokens:

   ```env
   TELEGRAM_TOKEN=<existing value>
   TODOIST_TOKEN=<existing value>
   API_KEY=<new, pick a strong random string>
   ```

5. Edit `docker-compose.yml` to set `BOT_ADMIN`, `PROJECT_USERS_*`, etc. — values carry over 1:1.

6. Start up:

   ```bash
   docker compose pull
   docker compose up -d
   docker compose logs -f todoist-bot
   ```

   You should see `INFO starting todoist-bot` followed by `INFO telegram bot started user=<your_bot_username>` within a second. If the logs show `telegram init failed error="Not Found"`, double-check the Telegram token was copied intact (including the `:` and the secret part).

7. **Optional — wire up the MCP endpoint.** Point any MCP client at `http://<host>:3000/todoist` with `X-API-Key: <your API_KEY>`. If you were previously hitting a Todoist MCP hosted in another service, switch its URL and key here.

**Rollback**, if needed: `docker compose down` and put back the old `image: dzarlax/todoist_bot` line + restart. No data migration to undo.
