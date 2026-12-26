package telegram

import (
	"sync"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// taskBuffer accumulates messages for a chat within a debounce window before
// they're turned into a single Todoist task.
type taskBuffer struct {
	sender   string // of the first message; decides the project
	messages []string
	priority int
	labels   []string
	files    []attachment
	timer    *time.Timer
}

// mediaGroupBuffer accumulates Telegram messages sharing the same MediaGroupID
// so an album can be processed as one task (like node-telegram-bot-api's
// `mediagroup` event).
type mediaGroupBuffer struct {
	messages []*tgbotapi.Message
	timer    *time.Timer
}

// bufferStore bundles both buffer maps under one mutex.
type bufferStore struct {
	mu     sync.Mutex
	tasks  map[int64]*taskBuffer
	groups map[string]*mediaGroupBuffer
}

func newBufferStore() *bufferStore {
	return &bufferStore{
		tasks:  map[int64]*taskBuffer{},
		groups: map[string]*mediaGroupBuffer{},
	}
}
