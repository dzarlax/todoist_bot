# Todoist Telegram Bot + MCP-сервер

[English version](Readme.md)

## Содержание
- [Описание](#описание)
- [Основные функции](#основные-функции)
- [Почему Go?](#почему-go)
- [Конфигурация](#конфигурация)
- [Команды](#команды)
- [Синтаксис сообщений](#синтаксис-сообщений)
- [Поддержка медиа](#поддержка-медиа)
- [MCP-сервер](#mcp-сервер)
- [Технологии](#технологии)
- [Начало работы](#начало-работы)
- [Разработка](#разработка)
- [Миграция с Node.js-версии](#миграция-с-nodejs-версии)

## Описание

Go-сервис, который делает две вещи в одном процессе, одном контейнере, одном бинарнике:

1. **Telegram → Todoist бот.** Пересылаете сообщение или пишете текст — бот создаёт задачу в нужном проекте Todoist. Сообщения в пределах таймера склеиваются в одну задачу.
2. **Todoist MCP-сервер.** Полный CRUD по HTTP на `/todoist`, чтобы другие AI-агенты (например, `personal-assistant`) могли читать и писать ваш Todoist через стандартные MCP-инструменты.

Изначально был Node.js-бот; переписан на Go (2026-04) с интеграцией MCP-сервера из проекта `personal_memory` — теперь всё, что касается Todoist, в одном месте.

## Основные функции

- **Автоматическое создание задач**: Текстовые и пересланные сообщения становятся задачами Todoist. Сообщения в пределах таймера объединяются в одну задачу (первая строка — заголовок, остальные — описание).
- **Приоритет через `!p1`–`!p4`**: Добавьте `!p2` в сообщение — задача получит приоритет 2. Маркер удаляется из итогового заголовка.
- **Ярлыки через `#tag`**: Пишете `#work` или `#срочно` — задача получит эти метки. Несколько поддерживается. Не ловит `#` внутри URL.
- **Поддержка медиа**: Фото, видео, документы, аудио, голосовые, анимации, стикеры, локации, контакты, опросы, места — файлы загружаются в Todoist и прикрепляются к задаче комментариями, остальное становится Markdown-ссылками.
- **Альбомы / медиа-группы**: Альбомы Telegram агрегируются и вкладываются многострочным описанием.
- **Распознавание URL и гиперссылок**: Обычные URL, `www.` префиксы и Telegram `text_link` становятся кликабельными Markdown-ссылками в Todoist.
- **Маппинг проектов по пользователю**: Каждый Telegram-пользователь роутится в Todoist-проект через `PROJECT_USERS_*`. Неизвестные отправители — в Inbox с уведомлением.
- **Автоматический вайтлист**: Пользователи из `PROJECT_USERS_*` автоматически добавляются в whitelist — без дубля конфига.
- **Роль админа**: Один пользователь — админ через `BOT_ADMIN`. Только он может вызывать `/list`.
- **Опциональная дата выполнения**: `AUTO_ADD_DUE_DATE=true` → каждая новая задача получает срок на сегодня.
- **Встроенный MCP-сервер**: Эндпоинт `/todoist` с 66 инструментами, защищён `X-API-Key`. Подключается из `personal-assistant`, Claude Desktop или любого MCP-клиента.
- **Docker-ready**: Один статический бинарник (~11 МБ), alpine-образ, GitHub Actions пушат в GHCR.

## Почему Go?

Раньше тут жил Node.js-бот; MCP-сервер пришёл из `personal_memory`, который сам был на Python до переписывания. Когда встала задача объединить всё это в одном месте, Go был очевидным выбором:

- **Консистентность стека.** Все остальные Go-сервисы в моём Personal-стеке (`personal_memory`, `personal_assistant`, `book`, `calendar-mcp`) уже используют одни и те же библиотеки (`chi`, `mcp-go`, `slog`). Остаться на Go — значит иметь один тулчейн, одни идиомы и возможность буквально копировать код между проектами — что и случилось с `internal/todoist`.
- **`mcp-go` уже обкатан.** Go-порт MCP SDK работал в `personal_memory` несколько месяцев. Переписывая Python-версию MCP-сервера на Go, я получил ещё одного боевого потребителя `mcp-go` без переписывания уровня протокола.
- **Один статический бинарник, без runtime.** `CGO_ENABLED=0 go build` → ~11 МБ бинарник на `FROM alpine` и `ca-certificates`. Старый Node-образ тянул 200 МБ npm-зависимостей; Python-эквивалент притащил бы похожий объём wheels.
- **Конкурентность бесплатная.** Telegram long-polling + HTTP-сервер + debounce-таймеры — три горутины с одним `sync.Mutex` вокруг буфера сообщений. На Python — `asyncio` + `aiohttp` + аккуратная блокировка; на Node — callback-суп.
- **Строгая типизация ловит несовпадения с bot API на компиляции.** `tgbotapi.Message.Photo[]` против `.Video` против `.Document` — компилятор заставляет обработать каждое поле, а не надеяться, что `msg.photo?.[0]?.file_id` не упадёт в рантайме.

## Конфигурация

Парсится в `internal/config/config.go`. Все значения — из переменных окружения (`.env` автозагружается через `godotenv`).

| Переменная | Обяз. | По умолчанию | Описание |
|---|---|---|---|
| `TELEGRAM_TOKEN` | да | — | Токен бота от @BotFather |
| `TODOIST_TOKEN` | да | — | API-токен Todoist (Настройки → Интеграции → Разработчик) |
| `API_KEY` | рекоменд. | — | Значение заголовка `X-API-Key` для MCP-вызовов `/todoist`. Пустой = MCP выключен. |
| `PORT` | — | `3000` | HTTP-порт для `/health` и `/todoist` |
| `BOT_ADMIN` | — | — | Админ Telegram username (с `@` или без). Открывает `/list`. |
| `TIMER` | — | `5` | Секунды буферизации сообщений перед созданием задачи |
| `AUTO_ADD_DUE_DATE` | — | `false` | `true` → каждая задача получает срок на сегодня |
| `PROJECT_USERS_<NAME>` | — | — | Маппинг проекта `<NAME>` на пользователей, например `PROJECT_USERS_Work="@alice,@bob"` |
| `ALLOWED_USERNAMES` | — | — | Дополнительные разрешённые пользователи, через запятую, `@` опционально |
| `ALLOW_ALL_USERS` | — | `false` | `true` разрешает создавать задачи любому пользователю Telegram. Без этого пустой whitelist не пускает никого |
| `MCP_ALLOW_NO_AUTH` | — | `false` | `true` открывает MCP без ключа, только для локальной разработки. Без этого пустой `API_KEY` выключает MCP |
| `MAX_RETRIES` | — | `3` | Повторы **чтения** из Todoist после временной ошибки (сеть, 429, 5xx), не дольше 30 с в сумме. Запись никогда не повторяется, чтобы не появлялись дубли задач (кроме команд Sync API: их Todoist выполняет только один раз) |
| `RETRY_DELAY` | — | `1000` | Начальный retry backoff в мс (удваивается с каждой попыткой) |

**Про контроль доступа:**
- `BOT_ADMIN` и записи `@username` в `PROJECT_USERS_*` автоматически добавляются в whitelist.
- Записи с полным именем (без `@`) используются для роутинга, но не для whitelist.
- Пустой whitelist = не пускать никого. Прежние версии пускали всех: чтобы вернуть это, задайте `ALLOW_ALL_USERS=true`.

## Команды

| Команда | Кому | Описание |
|---|---|---|
| `/start` | Всем | Приветственное сообщение |
| `/help` | Всем | Список команд (админ видит `/list`) |
| `/status` | Всем | Статус бота + ваша роль + текущий таймер и авто-дата |
| `/list [проект]` | Только админ | До 20 активных задач, опционально фильтр по проекту |

## Синтаксис сообщений

```
Купить продукты !p2 #личное #дом
```
- `!p2` → приоритет 2 (1 = обычный, 4 = срочный). По умолчанию 1 если нет маркера.
- `#личное #дом` → ярлыки. Несколько поддерживается.

Оба маркера удаляются из итогового заголовка задачи.

Примеры того, что бот делает с типичными вводами:

| Вы шлёте | Заголовок задачи в Todoist |
|---|---|
| `Позвонить маме !p3 #семья` | `вы: Позвонить маме` (приоритет 3, ярлык `семья`) |
| Фото с подписью `Ремонт кухни !p2` | `вы: Ремонт кухни [фото]` |
| Пересланное от `@alice` | `alice: <оригинальный текст>` |
| `Почитать https://example.com` | `вы: Почитать [https://example.com](https://example.com)` |

## Поддержка медиа

Файлы (до 20 МБ — предел Telegram для ботов — и до предела загрузки вашего тарифа Todoist) загружаются в Todoist и прикрепляются к задаче комментариями; в тексте задачи остаётся только маркер. Если файл прикрепить не удалось, задача всё равно создаётся, а бот об этом сообщает. Прямые ссылки на файлы Telegram не используются: в них есть токен бота.

| Тип | Рендерится как |
|---|---|
| Фото | `[фото]` |
| Видео | `[видео (file.mp4)]` |
| Документ | `[документ (report.pdf)]` |
| Аудио | `[аудио (Название - Исполнитель)]` |
| Голосовое | `[голосовое сообщение]` |
| Анимация / GIF | `[анимация]` |
| Стикер | `[стикер (😀)]` |
| Локация | `[локация](https://www.google.com/maps?q=…)` |
| Контакт | `[контакт](tel:+123…) — Имя: телефон` |
| Опрос | Вопрос + варианты встроенно |
| Место | `[место](https://…) — Название, адрес` |

## MCP-сервер

Эндпоинт `/todoist` использует Streamable HTTP транспорт из `mcp-go` и защищён `X-API-Key`.

**Экспонируется 66 инструментов:**

| Инструмент | Назначение |
|---|---|
| `get_projects` | Список всех проектов Todoist (опционально `archived`) |
| `get_labels` | Список всех меток |
| `create_label` | Создать персональную метку (`name` обязателен; опционально `color`, `order`, `is_favorite`) |
| `update_label` | Обновить персональную метку (`label_id` обязателен) |
| `delete_label` | Удалить персональную метку и снять её с задач |
| `get_tasks` | Список задач (опционально `project_id`, `section_id`, `parent_id`, `label`, `filter`, `limit`, `cursor`; `label` нельзя вместе с `filter`) |
| `create_task` | Создать задачу (`content` обязателен; опционально `description`, `project_id`, `section_id`, `parent_id`, `due_string`/`due_date`/`due_datetime`, `due_lang`, `deadline_date`, `duration`, `assignee_id`, `priority`, `labels`) |
| `update_task` | Обновить существующую задачу (`task_id` обязателен; опционально поля `create_task`, кроме проекта, секции и родителя, и `clear_deadline`, `clear_duration`, `clear_assignee`) |
| `move_task` | Переместить задачу в другой проект, секцию или под родителя (`task_id` обязателен) |
| `delete_task` | Удалить задачу |
| `complete_task` | Завершить задачу |
| `get_task` | Одна активная задача с полным описанием |
| `get_completed_tasks` | Выполненные задачи за период (`since`, `until`, `by` — по дате выполнения или сроку, `project_id`, `section_id`, `parent_id`, `filter`, `limit`, `cursor`) |
| `reopen_task` | Вернуть выполненную задачу |
| `quick_add_task` | Создать задачу одной строкой в синтаксисе Quick Add |
| `get_collaborators` | Участники общего проекта, для `assignee_id` |
| `create_project`, `update_project`, `archive_project`, `delete_project` | Управление проектами |
| `get_sections`, `create_section`, `update_section`, `archive_section`, `delete_section` | Управление секциями |
| `get_comments`, `create_comment`, `update_comment`, `delete_comment` | Комментарии к задачам и проектам, в том числе с файлами до 20 МБ (`file_name` + `file_base64`) |
| `get_reminders`, `create_reminder`, `update_reminder`, `delete_reminder` | Напоминания: за время до срока (`minutes_before`) или точные (`at`) |
| `get_filters`, `create_filter`, `update_filter`, `delete_filter` | Сохранённые фильтры |
| `reorder` | Поставить задачу, секцию, проект, метку или фильтр после другого элемента или в начало |
| `move_project`, `move_section` | Перенести проект под другой проект, секцию — в другой проект |
| `get_workspaces`, `get_folders`, `create_folder`, `update_folder`, `delete_folder` | Рабочие пространства команд и папки проектов в них |
| `get_shared_labels`, `rename_shared_label`, `remove_shared_label` | Метки, пришедшие с общими проектами |
| `get_templates`, `use_template`, `create_template`, `delete_template` | Шаблоны проектов: Todoist, свои и рабочих пространств |
| `get_project_csv`, `import_csv` | Выгрузить проект в CSV (до 44 КиБ) и загрузить CSV |
| `get_activity` | Журнал изменений за период |
| `get_productivity_stats`, `update_goals` | Выполненные задачи по дням и неделям, карма, цели и режим отпуска |
| `get_account`, `get_backups` | Язык, часовой пояс и ограничения тарифа; список резервных копий |
| `react_to_comment` | Поставить или убрать реакцию |
| `get_location_reminders`, `create_location_reminder`, `update_location_reminder`, `delete_location_reminder` | Напоминания по месту |
| `create_email_address`, `disable_email_address` | Почтовый адрес, который добавляет задачи в проект или комментарии к задаче |

Намеренно не поддерживаются: оплата, API-токены, участники и приглашения, создание и удаление рабочих пространств, настройки аккаунта и публичные ссылки на проекты.

**Пример записи в `mcp.json`** для Claude Desktop или `personal-assistant`:

```json
{
  "mcpServers": {
    "todoist": {
      "url": "http://todoist-bot:3000/todoist",
      "headers": { "X-API-Key": "ваш-api-ключ" }
    }
  }
}
```

Дедлайны, длительность и напоминания зависят от вашего тарифа Todoist.

`GET /health` возвращает `{"status":"ok"}` и не требует аутентификации — удобно для Docker healthcheck'ов и Traefik-проб.

## Технологии

Go 1.27 · [`go-telegram-bot-api/v5`](https://github.com/go-telegram-bot-api/telegram-bot-api) · [`mark3labs/mcp-go`](https://github.com/mark3labs/mcp-go) · [`go-chi/chi/v5`](https://github.com/go-chi/chi) · [`joho/godotenv`](https://github.com/joho/godotenv) · Todoist REST API v1 · Docker · GitHub Actions → GHCR.

## Начало работы

### Предварительные требования
- Аккаунт [Telegram](https://telegram.org/) и токен бота от @BotFather
- Аккаунт [Todoist](https://todoist.com/) и API-токен (Настройки → Интеграции → Разработчик)
- Установленный [Docker](https://www.docker.com/)

### Установка

```bash
git clone https://github.com/dzarlax/todoist_bot.git
cd todoist_bot
cp docker-compose_example.yml docker-compose.yml
```

Откройте `docker-compose.yml` и заполните переменные:

```yaml
environment:
  TELEGRAM_TOKEN: ваш_токен_от_botfather
  TODOIST_TOKEN: ваш_todoist_api_токен
  API_KEY: выберите-сильный-ключ
  BOT_ADMIN: "@ваш_username"
  PROJECT_USERS_Work: "@alice,@bob"
  PROJECT_USERS_Family: "@wife"
  TIMER: 5
  AUTO_ADD_DUE_DATE: "true"
```

### Запуск

```bash
docker compose up -d
docker compose logs -f todoist-bot
```

### Остановка

```bash
docker compose down
```

## Разработка

```bash
go run ./cmd/todoist-bot   # нужен .env с TELEGRAM_TOKEN, TODOIST_TOKEN
go test ./...              # юнит-тесты
go vet ./...
go build ./...
```

CI запускает `go vet`, `go test -race`, `staticcheck`, `govulncheck` и сборку образа на каждый push/PR, а также пушит `ghcr.io/dzarlax/todoist-bot:latest` + `:${sha}` при пушах в `main` (`.github/workflows/docker.yml`).

## Миграция с Node.js-версии

Если сейчас у вас запущен старый Node-бот (`dzarlax/todoist_bot` на Docker Hub), обновление — drop-in. Данные Todoist не трогаются — бот stateless, он просто ходит в облачный API Todoist.

**Что изменилось:**
- **Образ**: `dzarlax/todoist_bot` (Docker Hub) → `ghcr.io/dzarlax/todoist-bot` (GHCR). Обратите внимание на **дефис** в новом имени.
- **Имя контейнера**: `todoist` → `todoist-bot` (по соглашению — можно ставить любое).
- **Healthcheck URL**: не изменился — `http://localhost:3000/health`.
- **Токены**: `TELEGRAM_TOKEN` / `TODOIST_TOKEN` — без изменений, переиспользуйте as-is.
- **Конфиг проектов/пользователей**: `PROJECT_USERS_*`, `BOT_ADMIN`, `ALLOWED_USERNAMES`, `TIMER`, `AUTO_ADD_DUE_DATE` — **без изменений**.
- **Новое**: `API_KEY` — нужен только если будете вызывать MCP `/todoist` из другого сервиса. Для чисто бот-режима можно не задавать.
- **Убрано (больше не нужно)**: `LOG_LEVEL`, `NODE_ENV`, `MAX_RETRIES`/`RETRY_DELAY` (теперь sensible defaults зашиты в код, но всё ещё переопределяемые).

**Пошагово:**

1. Запишите куда-нибудь значения старых токенов. Если они прямо в `docker-compose.yml` — вытащите их сейчас, в новом setup'е их рекомендуется держать в `.env`.

   ```bash
   grep -E 'TELEGRAM_TOKEN|TODOIST_TOKEN|BOT_ADMIN|PROJECT_USERS|ALLOWED_USERNAMES' docker-compose.yml
   ```

2. Остановите и удалите старый контейнер. Волноваться не о чем — volumes для потери нет.

   ```bash
   docker compose down
   ```

3. Подтяните свежий `docker-compose_example.yml` из этого репо (или обновите свой вручную):

   ```bash
   wget https://raw.githubusercontent.com/dzarlax/todoist_bot/main/docker-compose_example.yml -O docker-compose.yml
   ```

4. Создайте `.env` рядом с `docker-compose.yml` с токенами:

   ```env
   TELEGRAM_TOKEN=<старое значение>
   TODOIST_TOKEN=<старое значение>
   API_KEY=<новое, сгенерируйте сильную случайную строку>
   ```

5. Отредактируйте `docker-compose.yml`: проставьте `BOT_ADMIN`, `PROJECT_USERS_*` и т.д. — значения переносятся 1:1.

6. Запускайте:

   ```bash
   docker compose pull
   docker compose up -d
   docker compose logs -f todoist-bot
   ```

   В логах в течение секунды должны появиться `INFO starting todoist-bot` и `INFO telegram bot started user=<имя_вашего_бота>`. Если видите `telegram init failed error="Not Found"` — проверьте, что Telegram-токен скопирован целиком (включая `:` и секретную часть).

7. **Опционально — подключите MCP-эндпоинт.** Направьте любой MCP-клиент на `http://<host>:3000/todoist` с `X-API-Key: <ваш API_KEY>`. Если раньше ходили в Todoist MCP, хостящийся в другом сервисе, — смените URL и ключ здесь.

**Откатиться**, если понадобится: `docker compose down` и вернуть старую строку `image: dzarlax/todoist_bot` + перезапуск. Никакой миграции данных откатывать не нужно.
