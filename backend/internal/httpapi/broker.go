package httpapi

import "sync"

// EventBroker fans out lightweight per-case change notifications to active SSE streams.
// PostgreSQL remains the single source of truth; the broker is strictly a latency hint.
type EventBroker struct {
	mu          sync.RWMutex
	subscribers map[string]map[chan struct{}]struct{}
}

// NewEventBroker constructs an empty in-process EventBroker.
func NewEventBroker() *EventBroker {
	return &EventBroker{
		subscribers: make(map[string]map[chan struct{}]struct{}),
	}
}

// Subscribe registers a buffered wakeup channel for caseID and returns an idempotent unsubscribe cleanup function.
func (b *EventBroker) Subscribe(caseID string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	b.mu.Lock()
	if b.subscribers[caseID] == nil {
		b.subscribers[caseID] = make(map[chan struct{}]struct{})
	}
	b.subscribers[caseID][ch] = struct{}{}
	b.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			if subs := b.subscribers[caseID]; subs != nil {
				delete(subs, ch)
				if len(subs) == 0 {
					delete(b.subscribers, caseID)
				}
			}
			b.mu.Unlock()
		})
	}
}

// Publish notifies all current SSE listeners for caseID without blocking.
func (b *EventBroker) Publish(caseID string) {
	if b == nil || caseID == "" {
		return
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for ch := range b.subscribers[caseID] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// SubscriberCount returns the number of active SSE subscribers for caseID.
func (b *EventBroker) SubscriberCount(caseID string) int {
	if b == nil {
		return 0
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subscribers[caseID])
}

// TotalSubscribers returns the total number of active SSE subscribers across all cases.
func (b *EventBroker) TotalSubscribers() int {
	if b == nil {
		return 0
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	total := 0
	for _, subs := range b.subscribers {
		total += len(subs)
	}
	return total
}
