package events

import (
	"sync"

	"github.com/dshanpi/Forge/internal/domain"
)

// Hub fan-outs committed events. Database events remain the source of truth;
// slow clients are disconnected and can replay from their last sequence.
type Hub struct {
	mu          sync.RWMutex
	subscribers map[chan domain.Event]struct{}
	buffer      int
}

func NewHub(buffer int) *Hub {
	if buffer < 1 {
		buffer = 128
	}
	return &Hub{subscribers: make(map[chan domain.Event]struct{}), buffer: buffer}
}

func (h *Hub) Subscribe() (<-chan domain.Event, func()) {
	ch := make(chan domain.Event, h.buffer)
	h.mu.Lock()
	h.subscribers[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		if _, ok := h.subscribers[ch]; ok {
			delete(h.subscribers, ch)
			close(ch)
		}
		h.mu.Unlock()
	}
}

func (h *Hub) Publish(event domain.Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subscribers {
		select {
		case ch <- event:
		default:
			close(ch)
			delete(h.subscribers, ch)
		}
	}
}
