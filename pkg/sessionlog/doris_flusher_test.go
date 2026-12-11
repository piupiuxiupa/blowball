package sessionlog

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
)

type fakeDorisBuffer struct {
	mu      sync.Mutex
	fresh   []StreamEntry
	pending map[string][]StreamEntry
	acked   []string
}

func newFakeDorisBuffer() *fakeDorisBuffer {
	return &fakeDorisBuffer{pending: make(map[string][]StreamEntry)}
}

func (b *fakeDorisBuffer) EnsureSessionLogGroup(context.Context, string) error { return nil }

func (b *fakeDorisBuffer) ReadSessionLogPending(_ context.Context, _ string, consumer string, count int) ([]StreamEntry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return cloneStreamEntries(b.pending[consumer][:min(count, len(b.pending[consumer]))]), nil
}

func (b *fakeDorisBuffer) ClaimSessionLogPending(_ context.Context, _ string, consumer string, _ time.Duration, count int) ([]StreamEntry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var claimed []StreamEntry
	for owner, entries := range b.pending {
		if owner == consumer {
			continue
		}
		for _, entry := range entries {
			if len(claimed) >= count {
				break
			}
			claimed = append(claimed, entry)
			b.pending[consumer] = append(b.pending[consumer], entry)
		}
		if len(claimed) > 0 {
			b.pending[owner] = nil
		}
	}
	return claimed, nil
}

func (b *fakeDorisBuffer) ReadSessionLogNew(_ context.Context, _ string, consumer string, count int) ([]StreamEntry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	count = min(count, len(b.fresh))
	entries := cloneStreamEntries(b.fresh[:count])
	b.fresh = slices.Clone(b.fresh[count:])
	b.pending[consumer] = append(b.pending[consumer], entries...)
	return entries, nil
}

func (b *fakeDorisBuffer) AckSessionLogs(_ context.Context, _ string, ids []string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range ids {
		b.acked = append(b.acked, id)
		for owner, entries := range b.pending {
			b.pending[owner] = slices.DeleteFunc(entries, func(entry StreamEntry) bool { return entry.ID == id })
		}
	}
	return nil
}

func (b *fakeDorisBuffer) SessionLogQueueLen(context.Context) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(b.fresh)
	for _, entries := range b.pending {
		n += len(entries)
	}
	return int64(n), nil
}

func (b *fakeDorisBuffer) SessionLogQueueBytes(_ context.Context, count int) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var total int64
	remaining := count
	for _, entry := range b.fresh {
		if remaining == 0 {
			return total, nil
		}
		total += int64(len(entry.Raw))
		remaining--
	}
	for _, entries := range b.pending {
		for _, entry := range entries {
			if remaining == 0 {
				return total, nil
			}
			total += int64(len(entry.Raw))
			remaining--
		}
	}
	return total, nil
}

func cloneStreamEntries(entries []StreamEntry) []StreamEntry { return slices.Clone(entries) }

type fakeDorisLoader struct {
	mu     sync.Mutex
	labels []string
	calls  [][]model.SessionLogEvent
	errors []error
}

func (l *fakeDorisLoader) StreamLoad(_ context.Context, label string, events []model.SessionLogEvent) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.labels = append(l.labels, label)
	l.calls = append(l.calls, slices.Clone(events))
	if len(l.errors) == 0 {
		return nil
	}
	err := l.errors[0]
	l.errors = l.errors[1:]
	return err
}

func flusherTestEvent(id, content string) StreamEntry {
	event := model.SessionLogEvent{
		SchemaVersion: model.SessionLogSchemaVersion, EventID: id,
		EventType: model.SessionLogEventLLMResponse, EventTime: time.Date(2026, time.December, 10, 8, 0, 0, 0, time.UTC),
		EventSeq: 1, UserID: "user-1", SessionID: "session-1", TraceID: "trace-1",
		Source: model.SessionSourceInteractive, Content: content,
	}
	raw, _ := json.Marshal(event)
	return StreamEntry{ID: id + "-1", Raw: raw, Event: event}
}

func TestDorisFlusherBatchingAndAck(t *testing.T) {
	buffer := newFakeDorisBuffer()
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		buffer.fresh = append(buffer.fresh, flusherTestEvent(id, id))
	}
	loader := &fakeDorisLoader{}
	flusher := NewDorisFlusher(buffer, loader, "consumer-1", nil)
	flusher.maxBatchEvents = 2

	require.NoError(t, flusher.flush(t.Context()))
	require.Len(t, loader.calls, 3)
	assert.Len(t, loader.calls[0], 2)
	assert.Len(t, loader.calls[1], 2)
	assert.Len(t, loader.calls[2], 1)
	assert.Equal(t, "a", loader.calls[0][0].EventID)
	assert.Equal(t, "e", loader.calls[2][0].EventID)
	assert.Len(t, buffer.acked, 5)
	length, err := buffer.SessionLogQueueLen(t.Context())
	require.NoError(t, err)
	assert.Zero(t, length)
	assert.Equal(t, uint64(5), flusher.Stats().AcknowledgedEvents)
}

func TestDorisFlusherByteThresholdTriggersEarlyFlush(t *testing.T) {
	buffer := newFakeDorisBuffer()
	buffer.fresh = append(buffer.fresh, flusherTestEvent("a", "first"), flusherTestEvent("b", "second"))
	loader := &fakeDorisLoader{}
	notify := make(chan struct{}, 1)
	flusher := NewDorisFlusher(buffer, loader, "consumer-1", notify)
	flusher.maxBatchBytes = len(buffer.fresh[0].Raw) + len(buffer.fresh[1].Raw)
	flusher.Start()
	defer flusher.Close()

	notify <- struct{}{}
	require.Eventually(t, func() bool {
		loader.mu.Lock()
		defer loader.mu.Unlock()
		return len(loader.calls) == 1
	}, time.Second, 10*time.Millisecond)

	loader.mu.Lock()
	calls := slices.Clone(loader.calls)
	loader.mu.Unlock()
	require.Len(t, calls, 1)
	require.Len(t, calls[0], 2)
	assert.Equal(t, "a", calls[0][0].EventID)
	assert.Equal(t, "b", calls[0][1].EventID)
}

func TestDorisFlusherByteLimitKeepsLargeEventFull(t *testing.T) {
	buffer := newFakeDorisBuffer()
	large := string(make([]byte, 256*1024))
	buffer.fresh = append(buffer.fresh, flusherTestEvent("large", large))
	loader := &fakeDorisLoader{}
	flusher := NewDorisFlusher(buffer, loader, "consumer-1", nil)
	flusher.maxBatchBytes = 1024

	require.NoError(t, flusher.flush(t.Context()))
	require.Len(t, loader.calls, 1)
	assert.Equal(t, large, loader.calls[0][0].Content)
}

func TestDorisFlusherRetriesSamePendingBatch(t *testing.T) {
	buffer := newFakeDorisBuffer()
	buffer.fresh = append(buffer.fresh, flusherTestEvent("a", "first"), flusherTestEvent("b", "second"))
	loader := &fakeDorisLoader{errors: []error{errors.New("doris unavailable"), nil}}
	flusher := NewDorisFlusher(buffer, loader, "consumer-1", nil)

	require.Error(t, flusher.flush(t.Context()))
	assert.Empty(t, buffer.acked)
	require.Len(t, buffer.pending["consumer-1"], 2)
	require.NoError(t, flusher.flush(t.Context()))
	require.Len(t, loader.calls, 2)
	assert.Equal(t, loader.labels[0], loader.labels[1])
	assert.Equal(t, loader.calls[0][0].EventID, loader.calls[1][0].EventID)
	assert.Empty(t, buffer.pending["consumer-1"])
	assert.Equal(t, uint64(1), flusher.Stats().FlushFailures)
}

func TestDorisFlusherRecoversPendingBeforeFresh(t *testing.T) {
	buffer := newFakeDorisBuffer()
	buffer.pending["crashed"] = []StreamEntry{flusherTestEvent("pending", "pending")}
	buffer.fresh = append(buffer.fresh, flusherTestEvent("fresh", "fresh"))
	loader := &fakeDorisLoader{}
	flusher := NewDorisFlusher(buffer, loader, "consumer-2", nil)
	flusher.claimIdle = 0

	require.NoError(t, flusher.flush(t.Context()))
	require.Len(t, loader.calls, 2)
	assert.Equal(t, "pending", loader.calls[0][0].EventID)
	assert.Equal(t, "fresh", loader.calls[1][0].EventID)
	assert.Empty(t, buffer.pending["crashed"])
}

func TestDorisFlusherPermanentFailureKeepsPending(t *testing.T) {
	buffer := newFakeDorisBuffer()
	buffer.fresh = append(buffer.fresh, flusherTestEvent("bad", "full"))
	loader := &fakeDorisLoader{errors: []error{errors.New("schema rejected")}}
	flusher := NewDorisFlusher(buffer, loader, "consumer-1", nil)

	require.Error(t, flusher.flush(t.Context()))
	assert.Empty(t, buffer.acked)
	assert.Len(t, buffer.pending["consumer-1"], 1)
	assert.Equal(t, uint64(1), flusher.Stats().FlushFailures)
}

func TestDorisFlusherCloseRunsFinalDrain(t *testing.T) {
	buffer := newFakeDorisBuffer()
	buffer.fresh = append(buffer.fresh, flusherTestEvent("last", "full"))
	loader := &fakeDorisLoader{}
	flusher := NewDorisFlusher(buffer, loader, "consumer-1", nil)

	flusher.Close()
	require.Len(t, loader.calls, 1)
	length, err := buffer.SessionLogQueueLen(t.Context())
	require.NoError(t, err)
	assert.Zero(t, length)
}
