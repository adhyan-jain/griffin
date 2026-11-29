package hostagent

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/griffin/core/internal/domain"
)

// EventSender sends a batch of task streaming events to the server.
type EventSender interface {
	PostEvents(ctx context.Context, taskID string, events []domain.IngestEventItem) error
}

// EventBatcher batches streaming task execution events (<= 1s delay or 4KB buffer)
// before flushing to the server.
type EventBatcher struct {
	sender   EventSender
	taskID   string
	maxDelay time.Duration
	maxBytes int

	mu       sync.Mutex
	items    []domain.IngestEventItem
	curBytes int
	timer    *time.Timer
	ctx      context.Context
	cancel   context.CancelFunc
}

// NewEventBatcher constructs an EventBatcher with standard 1s timeout and 4KB buffer.
func NewEventBatcher(sender EventSender, taskID string) *EventBatcher {
	ctx, cancel := context.WithCancel(context.Background())
	return &EventBatcher{
		sender:   sender,
		taskID:   taskID,
		maxDelay: 1 * time.Second,
		maxBytes: 4096,
		ctx:      ctx,
		cancel:   cancel,
	}
}

// Emit enqueues an event, redacting sensitive content, and flushes if batch limits are reached.
func (b *EventBatcher) Emit(kind string, payload any) error {
	var pBytes []byte
	switch v := payload.(type) {
	case []byte:
		pBytes = v
	case string:
		pBytes = []byte(domain.RedactSecrets(v))
	default:
		marshaled, err := json.Marshal(payload)
		if err != nil {
			pBytes = []byte("{}")
		} else {
			pBytes = domain.RedactJSON(marshaled)
		}
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	item := domain.IngestEventItem{
		Kind:    kind,
		Payload: pBytes,
	}
	b.items = append(b.items, item)
	b.curBytes += len(pBytes) + len(kind)

	if b.curBytes >= b.maxBytes || len(b.items) >= 200 {
		return b.flushLocked()
	}

	if b.timer == nil {
		b.timer = time.AfterFunc(b.maxDelay, func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			_ = b.flushLocked()
		})
	}

	return nil
}

func (b *EventBatcher) flushLocked() error {
	if len(b.items) == 0 {
		return nil
	}
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}

	batch := b.items
	b.items = nil
	b.curBytes = 0

	go func(items []domain.IngestEventItem) {
		_ = b.sender.PostEvents(b.ctx, b.taskID, items)
	}(batch)

	return nil
}

// Flush sends all pending events synchronously.
func (b *EventBatcher) Flush(ctx context.Context) error {
	b.mu.Lock()
	if len(b.items) == 0 {
		b.mu.Unlock()
		return nil
	}
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	batch := b.items
	b.items = nil
	b.curBytes = 0
	b.mu.Unlock()

	return b.sender.PostEvents(ctx, b.taskID, batch)
}

// Close stops timers and cancels background flush context.
func (b *EventBatcher) Close() error {
	b.cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	return nil
}
