// Package events is the Inraid event bus: internal publishers feed a hub
// that fans out to WebSocket clients (the Unraid nchan equivalent).
package events

import (
	"encoding/json"
	"sync"
)

// Event is a broadcast message.
type Event struct {
	Name string      `json:"event"`
	Data any         `json:"data,omitempty"`
}

// Hub fans events out to subscribers.
type Hub struct {
	mu   sync.RWMutex
	subs map[chan Event]struct{}
}

// NewHub creates an empty hub.
func NewHub() *Hub {
	return &Hub{subs: make(map[chan Event]struct{})}
}

// Subscribe returns a channel that receives all events until closed.
func (h *Hub) Subscribe() chan Event {
	ch := make(chan Event, 64)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

// Unsubscribe removes a subscriber channel.
func (h *Hub) Unsubscribe(ch chan Event) {
	h.mu.Lock()
	delete(h.subs, ch)
	h.mu.Unlock()
	close(ch)
}

// Publish sends an event to all subscribers (non-blocking; drops if full).
func (h *Hub) Publish(name string, data any) {
	ev := Event{Name: name, Data: data}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for ch := range h.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

// PublishJSON publishes with pre-marshaled data.
func (h *Hub) PublishJSON(name string, v any) {
	b, _ := json.Marshal(v)
	h.Publish(name, json.RawMessage(b))
}