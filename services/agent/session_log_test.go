package agentserver

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/model"
	redisstore "github.com/lush/blowball/pkg/store/redis"
)

func TestSessionLogBackendDefaultsLocal(t *testing.T) {
	dataDir := t.TempDir()
	backend, err := newSessionLogBackend(config.SessionLoggingConfig{Backend: config.SessionLoggingBackendLocal}, dataDir, nil)
	require.NoError(t, err)
	require.NotNil(t, backend.sink)
	assert.NotNil(t, backend.writer)
	assert.Nil(t, backend.flusher)

	event := model.SessionLogEvent{
		SchemaVersion: model.SessionLogSchemaVersion, EventID: "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		EventType: model.SessionLogEventTurnStarted, EventTime: time.Now().UTC(), EventSeq: 1,
		UserID: "11111111-1111-1111-1111-111111111111", SessionID: "22222222-2222-2222-2222-222222222222",
		TraceID: "33333333-3333-3333-3333-333333333333", Source: model.SessionSourceInteractive,
	}
	require.NoError(t, backend.sink.Append(t.Context(), event))
	backend.Close()
	backend.Close()

	path := filepath.Join(dataDir, "logs", "sessions", event.UserID, event.SessionID, event.TraceID+".jsonl")
	_, err = os.Stat(path)
	assert.NoError(t, err)
}

func TestSessionLogBackendDorisDoesNotContactDorisAtStartup(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"Status":"Fail"}`)
	}))
	defer server.Close()
	redisServer, err := miniredis.Run()
	require.NoError(t, err)
	redisStore, err := redisstore.New(redisServer.Addr(), "", 0, time.Minute)
	require.NoError(t, err)
	defer redisStore.Close()

	backend, err := newSessionLogBackend(config.SessionLoggingConfig{
		Backend: config.SessionLoggingBackendDoris,
		Doris: config.DorisSessionLogConfig{
			Endpoint: server.URL, Database: "audit", Username: "writer", Password: "secret",
		},
	}, t.TempDir(), redisStore)
	require.NoError(t, err)
	require.NotNil(t, backend.sink)
	assert.Nil(t, backend.writer)
	assert.NotNil(t, backend.flusher)
	assert.Zero(t, calls.Load())

	event := model.SessionLogEvent{
		SchemaVersion: model.SessionLogSchemaVersion, EventID: "event-1", EventType: model.SessionLogEventTurnStarted,
		EventTime: time.Now().UTC(), EventSeq: 1, UserID: "user-1", SessionID: "session-1", TraceID: "trace-1",
		Source: model.SessionSourceInteractive,
	}
	require.NoError(t, backend.sink.Append(t.Context(), event))
	length, err := redisStore.SessionLogQueueLen(t.Context())
	require.NoError(t, err)
	assert.Equal(t, int64(1), length)
	backend.Close()
	// The only call is the bounded final drain of the event appended above.
	assert.Equal(t, int64(1), calls.Load())
}
