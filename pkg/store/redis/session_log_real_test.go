//go:build integration

package redis

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/sessionlog"
	dorisstore "github.com/lush/blowball/pkg/store/doris"
)

func realRedisTestStore(t *testing.T) *Store {
	t.Helper()
	addr := os.Getenv("REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("REDIS_TEST_ADDR is required for real Redis integration tests")
	}
	store, err := New(addr, "", 0, time.Hour)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestRealRedisSessionLogMultiConsumerRecovery(t *testing.T) {
	store := realRedisTestStore(t)
	require.NoError(t, store.EnsureSessionLogGroup(t.Context(), sessionlog.DorisConsumerGroup))
	const total = 100
	const first = 20
	for i := range total {
		require.NoError(t, store.PushSessionLog(t.Context(), redisSessionLogEvent(uuidForTest(i))))
	}

	batch1, err := store.ReadSessionLogNew(t.Context(), sessionlog.DorisConsumerGroup, "real-1", first)
	require.NoError(t, err)
	batch2, err := store.ReadSessionLogNew(t.Context(), sessionlog.DorisConsumerGroup, "real-2", first)
	require.NoError(t, err)
	require.Len(t, batch1, first)
	require.Len(t, batch2, first)
	assert.NotEqual(t, batch1[0].Event.EventID, batch2[0].Event.EventID)

	ids1 := make([]string, len(batch1))
	ids2 := make([]string, len(batch2))
	for i := range batch1 {
		ids1[i] = batch1[i].ID
	}
	for i := range batch2 {
		ids2[i] = batch2[i].ID
	}
	require.NoError(t, store.AckSessionLogs(t.Context(), sessionlog.DorisConsumerGroup, ids1))
	// real-2 now represents an abandoned consumer; real-3 claims its pending work.
	claimed, err := store.ClaimSessionLogPending(t.Context(), sessionlog.DorisConsumerGroup, "real-3", 0, first)
	require.NoError(t, err)
	require.Len(t, claimed, first)
	assert.Equal(t, batch2[0].Event.EventID, claimed[0].Event.EventID)
	require.NoError(t, store.AckSessionLogs(t.Context(), sessionlog.DorisConsumerGroup, ids2))

	remaining, err := store.ReadSessionLogNew(t.Context(), sessionlog.DorisConsumerGroup, "real-3", total)
	require.NoError(t, err)
	assert.Len(t, remaining, total-2*first)
	ids := make([]string, len(remaining))
	for i := range remaining {
		ids[i] = remaining[i].ID
	}
	require.NoError(t, store.AckSessionLogs(t.Context(), sessionlog.DorisConsumerGroup, ids))
	length, err := store.SessionLogQueueLen(t.Context())
	require.NoError(t, err)
	assert.Zero(t, length)
}

func TestRealRedisSessionLogDorisFailureRecovery(t *testing.T) {
	store := realRedisTestStore(t)
	var attempts atomic.Int64
	var loaded atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, `{"Status":"Success"}`)
		loaded.Add(1)
	}))
	defer server.Close()
	defer server.CloseClientConnections()

	const events = 10
	for i := range events {
		require.NoError(t, store.PushSessionLog(t.Context(), redisSessionLogEvent(uuidForTest(1000+i))))
	}
	flusher := sessionlog.NewDorisFlusher(store, dorisstore.NewStreamLoader(dorisstore.Config{
		Endpoint: server.URL, Database: "audit", Username: "writer", Password: "secret",
	}), "real-recovery", nil)
	flusher.Start()
	defer flusher.Close()

	require.Eventuallyf(t, func() bool { return loaded.Load() > 0 }, 20*time.Second, 50*time.Millisecond,
		func() string {
			length, _ := store.SessionLogQueueLen(t.Context())
			return fmt.Sprintf("attempts=%d loaded=%d queue=%d stats=%+v", attempts.Load(), loaded.Load(), length, flusher.Stats())
		}())
	require.Eventually(t, func() bool {
		length, err := store.SessionLogQueueLen(t.Context())
		return err == nil && length == 0
	}, 10*time.Second, 50*time.Millisecond)
	assert.GreaterOrEqual(t, attempts.Load(), int64(2))
}
