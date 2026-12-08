package mobile

import (
	"bytes"
	"encoding/json"
	"sync"
	"time"
)

const maxWait = 25 * time.Second

type chatState struct {
	version int
	keys    [][]byte
	items   []json.RawMessage
	meta    json.RawMessage
	metaKey string
	log     []logEntry
}

type logEntry struct{ version, from int }

// Mirror is the latest state of the chat tabs as the page publishes it, with a version per
// change so the phone downloads only what changed since its last read.
type Mirror struct {
	mu          sync.Mutex
	tabsVersion int
	tabs        []json.RawMessage
	tabIDs      []string
	tabsKey     string
	chats       map[string]*chatState
	wake        chan struct{}
}

// NewMirror creates an empty mirror.
func NewMirror() *Mirror {
	return &Mirror{tabs: []json.RawMessage{}, tabsKey: "[]", chats: map[string]*chatState{}, wake: make(chan struct{})}
}

func (m *Mirror) notify() {
	close(m.wake)
	m.wake = make(chan struct{})
}

// PublishTabs stores the list of chat tabs.
func (m *Mirror) PublishTabs(list []json.RawMessage) {
	clean := []json.RawMessage{}
	ids := []string{}
	for _, raw := range list {
		var t struct {
			TabID *string `json:"tabId"`
		}
		if json.Unmarshal(raw, &t) != nil || t.TabID == nil {
			continue
		}
		clean = append(clean, json.RawMessage(compact(raw)))
		ids = append(ids, *t.TabID)
	}
	key, _ := json.Marshal(clean)
	m.mu.Lock()
	defer m.mu.Unlock()
	if string(key) == m.tabsKey {
		return
	}
	alive := map[string]bool{}
	for _, id := range ids {
		alive[id] = true
	}
	for id := range m.chats {
		if !alive[id] {
			delete(m.chats, id)
		}
	}
	m.tabs, m.tabIDs, m.tabsKey = clean, ids, string(key)
	m.tabsVersion++
	m.notify()
}

// Snapshot is what the page publishes for one chat.
type Snapshot struct {
	Items []json.RawMessage `json:"items"`
	Meta  json.RawMessage   `json:"meta"`
}

func compact(raw json.RawMessage) []byte {
	var buf bytes.Buffer
	if json.Compact(&buf, raw) != nil {
		return raw
	}
	return buf.Bytes()
}

// PublishChat stores one chat's items.
func (m *Mirror) PublishChat(tabID string, s *Snapshot) {
	if tabID == "" || s == nil || s.Items == nil {
		return
	}
	keys := make([][]byte, len(s.Items))
	for i, it := range s.Items {
		keys[i] = compact(it)
	}
	meta := s.Meta
	if len(meta) == 0 {
		meta = json.RawMessage("null")
	}
	metaKey := string(compact(meta))
	m.mu.Lock()
	defer m.mu.Unlock()
	prev := m.chats[tabID]
	if prev == nil {
		prev = &chatState{}
	}
	from := 0
	for from < len(keys) && from < len(prev.keys) && bytes.Equal(keys[from], prev.keys[from]) {
		from++
	}
	if from == len(keys) && len(keys) == len(prev.keys) && metaKey == prev.metaKey && prev.version > 0 {
		return
	}
	version := prev.version + 1
	log := append(append([]logEntry{}, prev.log...), logEntry{version, from})
	if len(log) > 300 {
		log = log[len(log)-300:]
	}
	m.chats[tabID] = &chatState{version: version, keys: keys, items: s.Items, meta: meta, metaKey: metaKey, log: log}
	m.notify()
}

// TabExists reports whether a chat tab is open.
func (m *Mirror) TabExists(tabID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range m.tabIDs {
		if id == tabID {
			return true
		}
	}
	return false
}

// Tabs returns the tabs and their version.
func (m *Mirror) Tabs() (int, []json.RawMessage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tabsVersion, m.tabs
}

// ChatVersion is a chat's version (0 when unknown).
func (m *Mirror) ChatVersion(tabID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c := m.chats[tabID]; c != nil {
		return c.version
	}
	return 0
}

// ChatDelta is yanote.chat.get's answer.
type ChatDelta struct {
	Version int               `json:"version"`
	From    int               `json:"from"`
	Total   int               `json:"total"`
	Items   []json.RawMessage `json:"items"`
	Meta    json.RawMessage   `json:"meta"`
}

// Chat returns the items changed after `since`: the phone keeps its first `from` items.
func (m *Mirror) Chat(tabID string, since int) *ChatDelta {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.chats[tabID]
	if c == nil {
		return nil
	}
	from := 0
	if since > 0 && since <= c.version {
		if since == c.version {
			from = len(c.items)
		} else if len(c.log) > 0 && since >= c.log[0].version-1 {
			from = -1
			for _, e := range c.log {
				if e.version > since && (from < 0 || e.from < from) {
					from = e.from
				}
			}
			if from < 0 {
				from = 0
			}
		}
	}
	if from > len(c.items) {
		from = len(c.items)
	}
	return &ChatDelta{Version: c.version, From: from, Total: len(c.items), Items: c.items[from:], Meta: c.meta}
}

// WaitFor waits until ready() or the timeout (capped at 25 s) or done closes.
func (m *Mirror) WaitFor(ready func() bool, timeout time.Duration, done <-chan struct{}) {
	if timeout > maxWait {
		timeout = maxWait
	}
	if timeout < 0 {
		timeout = 0
	}
	deadline := time.After(timeout)
	for {
		if ready() {
			return
		}
		m.mu.Lock()
		wake := m.wake
		m.mu.Unlock()
		select {
		case <-wake:
		case <-deadline:
			return
		case <-done:
			return
		}
	}
}
