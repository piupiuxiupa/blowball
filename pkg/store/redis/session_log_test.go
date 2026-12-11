package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/sessionlog"
)

func redisSessionLogEvent(id string) model.SessionLogEvent {
	return model.SessionLogEvent{
		SchemaVersion: model.SessionLogSchemaVersion, EventID: id,
		EventType: model.SessionLogEventLLMResponse, EventTime: time.Date(2026, time.December, 10, 8, 0, 0, 0, time.UTC),
		EventSeq: 1, UserID: "user-1", SessionID: "session-1", TraceID: "trace-1",
		Source: model.SessionSourceInteractive, Content: "full",
	}
}

func TestSessionLogStreamLifecycle(t *testing.T) {
	server, err := miniredis.Run()
	require.NoError(t, err)
	store, err := New(server.Addr(), "", 0, time.Minute)
	require.NoError(t, err)
	defer store.Close()
	require.NoError(t, store.PushSessionLog(t.Context(), redisSessionLogEvent("event-1")))
	require.NoError(t, store.PushSessionLog(t.Context(), redisSessionLogEvent("event-2")))
	require.NoError(t, store.EnsureSessionLogGroup(t.Context(), sessionlog.DorisConsumerGroup))
	require.NoError(t, store.EnsureSessionLogGroup(t.Context(), sessionlog.DorisConsumerGroup))

	pending, err := store.ReadSessionLogPending(t.Context(), sessionlog.DorisConsumerGroup, "consumer-1", 10)
	require.NoError(t, err)
	assert.Empty(t, pending)

	first, err := store.ReadSessionLogNew(t.Context(), sessionlog.DorisConsumerGroup, "consumer-1", 1)
	require.NoError(t, err)
	require.Len(t, first, 1)
	assert.Equal(t, "event-1", first[0].Event.EventID)
	second, err := store.ReadSessionLogNew(t.Context(), sessionlog.DorisConsumerGroup, "consumer-1", 10)
	require.NoError(t, err)
	require.Len(t, second, 1)
	assert.Equal(t, "event-2", second[0].Event.EventID)
	pendingCount, err := store.SessionLogPendingCount(t.Context(), sessionlog.DorisConsumerGroup)
	require.NoError(t, err)
	assert.Equal(t, int64(2), pendingCount)

	require.NoError(t, store.AckSessionLogs(t.Context(), sessionlog.DorisConsumerGroup, []string{first[0].ID}))
	queueLen, err := store.SessionLogQueueLen(t.Context())
	require.NoError(t, err)
	assert.Equal(t, int64(1), queueLen)

	claimed, err := store.ClaimSessionLogPending(t.Context(), sessionlog.DorisConsumerGroup, "consumer-2", 0, 10)
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	assert.Equal(t, "event-2", claimed[0].Event.EventID)
	require.NoError(t, store.AckSessionLogs(t.Context(), sessionlog.DorisConsumerGroup, []string{claimed[0].ID}))
	queueLen, err = store.SessionLogQueueLen(t.Context())
	require.NoError(t, err)
	assert.Zero(t, queueLen)
}

func TestSessionLogQueueBytes(t *testing.T) {
	server, err := miniredis.Run()
	require.NoError(t, err)
	store, err := New(server.Addr(), "", 0, time.Minute)
	require.NoError(t, err)
	defer store.Close()
	first := redisSessionLogEvent("event-1")
	second := redisSessionLogEvent("event-2")
	firstRaw, err := json.Marshal(first)
	require.NoError(t, err)
	secondRaw, err := json.Marshal(second)
	require.NoError(t, err)
	require.NoError(t, store.PushSessionLog(t.Context(), first))
	require.NoError(t, store.PushSessionLog(t.Context(), second))

	bytes, err := store.SessionLogQueueBytes(t.Context(), 500)
	require.NoError(t, err)
	assert.Equal(t, int64(len(firstRaw)+len(secondRaw)), bytes)
	bytes, err = store.SessionLogQueueBytes(t.Context(), 1)
	require.NoError(t, err)
	assert.Equal(t, int64(len(firstRaw)), bytes)
}

func TestSessionLogReadNewEmptyDoesNotBlock(t *testing.T) {
	server, err := miniredis.Run()
	require.NoError(t, err)
	store, err := New(server.Addr(), "", 0, time.Minute)
	require.NoError(t, err)
	defer store.Close()
	require.NoError(t, store.EnsureSessionLogGroup(t.Context(), sessionlog.DorisConsumerGroup))
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	entries, err := store.ReadSessionLogNew(ctx, sessionlog.DorisConsumerGroup, "consumer-1", 1)
	require.NoError(t, err)
	assert.Empty(t, entries)
	assert.Less(t, time.Since(start), 200*time.Millisecond)
}

func TestSessionLogStreamDoesNotTrim(t *testing.T) {
	server, err := miniredis.Run()
	require.NoError(t, err)
	store, err := New(server.Addr(), "", 0, time.Minute)
	require.NoError(t, err)
	defer store.Close()

	const count = 1000
	for i := range count {
		require.NoError(t, store.PushSessionLog(t.Context(), redisSessionLogEvent(uuidForTest(i))))
	}
	length, err := store.SessionLogQueueLen(t.Context())
	require.NoError(t, err)
	assert.Equal(t, int64(count), length)
}

func uuidForTest(i int) string {
	return "00000000-0000-4000-8000-" + fmt.Sprintf("%012d", i)
}
