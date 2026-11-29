package hostagent

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/griffin/core/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeEventSender struct {
	mu     sync.Mutex
	posted map[string][]domain.IngestEventItem
}

func newFakeEventSender() *fakeEventSender {
	return &fakeEventSender{posted: make(map[string][]domain.IngestEventItem)}
}

func (f *fakeEventSender) PostEvents(ctx context.Context, taskID string, events []domain.IngestEventItem) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.posted[taskID] = append(f.posted[taskID], events...)
	return nil
}

func TestEventBatcher_EmitAndFlush(t *testing.T) {
	sender := newFakeEventSender()
	taskID := "task-123"
	batcher := NewEventBatcher(sender, taskID)
	defer batcher.Close()

	// 1. Emit single event
	err := batcher.Emit("stdout", map[string]string{
		"text": "Hello world with secret AIzaSyAbCdEfGhIjKlMnOpQrStUvWxYz12345678", // secret-scan:allow
	})
	require.NoError(t, err)

	// Before flush, sender has not received (since maxDelay is 1s)
	assert.Empty(t, sender.posted[taskID])

	// 2. Synchronous flush sends it
	err = batcher.Flush(context.Background())
	require.NoError(t, err)

	sender.mu.Lock()
	events := sender.posted[taskID]
	sender.mu.Unlock()

	require.Len(t, events, 1)
	assert.Equal(t, "stdout", events[0].Kind)
	payloadStr := string(events[0].Payload)
	assert.Contains(t, payloadStr, "[REDACTED]")
	assert.False(t, strings.Contains(payloadStr, "AIzaSy"))

	// 3. Auto-flush on batch limit (4KB)
	largeStr := strings.Repeat("log entry with standard sentence words ", 30)
	for i := 0; i < 5; i++ {
		_ = batcher.Emit("stdout", map[string]string{"data": largeStr})
	}

	// Buffer exceeded 4KB, should flush in background
	time.Sleep(50 * time.Millisecond)
	sender.mu.Lock()
	allEvents := sender.posted[taskID]
	sender.mu.Unlock()

	assert.GreaterOrEqual(t, len(allEvents), 5)
}
