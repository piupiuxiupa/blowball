package doris

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
)

func dorisTestEvent(id, content string) model.SessionLogEvent {
	return model.SessionLogEvent{
		SchemaVersion: model.SessionLogSchemaVersion, EventID: id,
		EventType: model.SessionLogEventLLMResponse,
		EventTime: time.Date(2026, time.December, 10, 8, 0, 0, 123000000, time.UTC),
		EventSeq:  1, UserID: "user-1", SessionID: "session-1", TraceID: "trace-1",
		Source: model.SessionSourceInteractive, Content: content,
	}
}

func TestStreamLoadWritesNDJSONWithAuth(t *testing.T) {
	longText := strings.Repeat("全文", 10000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPut, r.Method)
		assert.Equal(t, "/api/audit/session_event_log/_stream_load", r.URL.Path)
		user, pass, ok := r.BasicAuth()
		assert.True(t, ok)
		assert.Equal(t, "writer", user)
		assert.Equal(t, "secret", pass)
		assert.Equal(t, "batch-1", r.Header.Get("label"))
		assert.Equal(t, "json", r.Header.Get("format"))
		assert.Equal(t, "true", r.Header.Get("read_json_by_line"))
		assert.Equal(t, "true", r.Header.Get("strict_mode"))
		assert.Equal(t, "0", r.Header.Get("max_filter_ratio"))
		assert.Equal(t, "100-continue", r.Header.Get("Expect"))
		assert.Equal(t, "application/x-ndjson", r.Header.Get("Content-Type"))

		scanner := bufio.NewScanner(r.Body)
		var rows []map[string]any
		for scanner.Scan() {
			var row map[string]any
			require.NoError(t, json.Unmarshal(scanner.Bytes(), &row))
			rows = append(rows, row)
		}
		require.NoError(t, scanner.Err())
		require.Len(t, rows, 2)
		assert.Equal(t, "2026-12-10 08:00:00.123", rows[0]["event_time"])
		assert.Equal(t, longText, rows[0]["content"])
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"Status":"Success","Label":"batch-1","NumberLoadedRows":2}`)
	}))
	defer server.Close()

	client := NewStreamLoader(Config{Endpoint: server.URL, Database: "audit", Username: "writer", Password: "secret"})
	err := client.StreamLoad(t.Context(), "batch-1", []model.SessionLogEvent{
		dorisTestEvent("event-1", longText), dorisTestEvent("event-2", "second"),
	})
	require.NoError(t, err)
}

func TestStreamLoadFailureClassification(t *testing.T) {
	tests := []struct {
		name       string
		httpStatus int
		body       string
		want       StreamLoadFailureKind
	}{
		{name: "data or schema failure", httpStatus: 200, body: `{"Status":"Fail","Message":"schema mismatch"}`, want: StreamLoadFailurePermanent},
		{name: "publish timeout is unknown", httpStatus: 200, body: `{"Status":"Publish Timeout"}`, want: StreamLoadFailureUnknown},
		{name: "label exists without job state is unknown", httpStatus: 200, body: `{"Status":"Label Already Exists"}`, want: StreamLoadFailureUnknown},
		{name: "label exists but running is unknown", httpStatus: 200, body: `{"Status":"Label Already Exists","ExistingJobStatus":"RUNNING"}`, want: StreamLoadFailureUnknown},
		{name: "label exists but cancelled is unknown", httpStatus: 200, body: `{"Status":"Label Already Exists","ExistingJobStatus":"CANCELLED"}`, want: StreamLoadFailureUnknown},
		{name: "server busy", httpStatus: 503, body: `busy`, want: StreamLoadFailureTemporary},
		{name: "permission denied", httpStatus: 401, body: `denied`, want: StreamLoadFailurePermanent},
		{name: "malformed success response", httpStatus: 200, body: `not-json`, want: StreamLoadFailureUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.httpStatus)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()
			client := NewStreamLoader(Config{Endpoint: server.URL, Database: "audit", Username: "writer", Password: "secret"})

			err := client.StreamLoad(t.Context(), "batch-1", []model.SessionLogEvent{dorisTestEvent("event-1", "full")})
			var loadErr *StreamLoadError
			matched, ok := errors.AsType[*StreamLoadError](err)
			require.True(t, ok)
			loadErr = matched
			assert.Equal(t, tt.want, loadErr.Kind)
			assert.Equal(t, "batch-1", loadErr.Label)
		})
	}
}

func TestStreamLoadFinishedLabelRetryIsSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{
			"Status":"Label Already Exists",
			"ExistingJobStatus":"FINISHED",
			"Message":"Label [batch-1] has already been used, relate to txn [44], status [VISIBLE]."
		}`)
	}))
	defer server.Close()
	client := NewStreamLoader(Config{Endpoint: server.URL, Database: "audit", Username: "writer", Password: "secret"})

	// The first attempt committed in Doris but its response was lost. FINISHED is
	// explicit confirmation that the stable-label retry need not write again.
	require.NoError(t, client.StreamLoad(t.Context(), "batch-1", []model.SessionLogEvent{dorisTestEvent("event-1", "full")}))
}

func TestStreamLoadRedirectKeepsClusterAuthentication(t *testing.T) {
	var backendCalls atomic.Int64
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backendCalls.Add(1)
		_, _, ok := r.BasicAuth()
		assert.True(t, ok)
		_, _ = io.WriteString(w, `{"Status":"Success"}`)
	}))
	defer backend.Close()
	frontend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", backend.URL+r.URL.Path)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer frontend.Close()
	client := NewStreamLoader(Config{Endpoint: frontend.URL, Database: "audit", Username: "writer", Password: "secret"})

	err := client.StreamLoad(t.Context(), "batch-1", []model.SessionLogEvent{dorisTestEvent("event-1", "full")})
	require.NoError(t, err)
	assert.Equal(t, int64(1), backendCalls.Load())
}
