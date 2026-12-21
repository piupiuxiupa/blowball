package cursor

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScheduledTaskSearchCursor_RoundTripBindsQuery(t *testing.T) {
	want := ScheduledTaskSearchCursor{
		Version:    ScheduledTaskSearchCursorVersion,
		QueryHash:  ScheduledTaskSearchQueryHash("季度报告"),
		UpdateTime: time.Date(2026, time.December, 3, 14, 15, 16, 123456789, time.UTC),
		TaskID:     "task-1",
	}
	token, err := EncodeScheduledTaskSearch(want)
	require.NoError(t, err)
	assert.NotContains(t, token, "task-1")

	got, err := DecodeScheduledTaskSearch(token, " 季度报告 ")
	require.NoError(t, err)
	assert.Equal(t, want, got)

	_, err = DecodeScheduledTaskSearch(token, "另一个查询")
	assert.ErrorIs(t, err, ErrInvalidScheduledSearchCursor)
}

func TestScheduledSessionSearchCursor_RoundTripBindsFullFingerprint(t *testing.T) {
	want := ScheduledSessionSearchCursor{
		Version:    ScheduledSessionSearchCursorVersion,
		QueryHash:  ScheduledSessionSearchQueryHash("季度报告", "title", " task-1 "),
		Scope:      "title",
		TaskID:     "task-1",
		UpdateTime: time.Date(2026, time.December, 3, 14, 15, 16, 123456789, time.UTC),
		SessionID:  "session-1",
	}
	token, err := EncodeScheduledSessionSearch(want)
	require.NoError(t, err)
	got, err := DecodeScheduledSessionSearch(token, " 季度报告 ", "title", "task-1")
	require.NoError(t, err)
	assert.Equal(t, want, got)

	for _, tc := range []struct {
		name   string
		query  string
		scope  string
		taskID string
	}{
		{name: "different query", query: "季度报告2", scope: "title", taskID: "task-1"},
		{name: "different scope", query: "季度报告", scope: "content", taskID: "task-1"},
		{name: "different task", query: "季度报告", scope: "title", taskID: "task-2"},
		{name: "global task", query: "季度报告", scope: "title", taskID: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeScheduledSessionSearch(token, tc.query, tc.scope, tc.taskID)
			assert.ErrorIs(t, err, ErrInvalidScheduledSearchCursor)
		})
	}
}

func TestScheduledSearchCursors_EmptyTokenIsFirstPage(t *testing.T) {
	taskCursor, err := DecodeScheduledTaskSearch("", "report")
	require.NoError(t, err)
	assert.Equal(t, ScheduledTaskSearchCursor{}, taskCursor)

	sessionCursor, err := DecodeScheduledSessionSearch("", "report", "title", "task-1")
	require.NoError(t, err)
	assert.Equal(t, ScheduledSessionSearchCursor{}, sessionCursor)
}

func TestScheduledSearchCursors_RejectTamperingAndCrossResourceUse(t *testing.T) {
	now := time.Unix(100, 123000000).UTC()
	validTime := now.Format(time.RFC3339Nano)
	taskToken, err := EncodeScheduledTaskSearch(ScheduledTaskSearchCursor{
		Version: ScheduledTaskSearchCursorVersion, QueryHash: ScheduledTaskSearchQueryHash("report"),
		UpdateTime: now, TaskID: "task-1",
	})
	require.NoError(t, err)
	sessionToken, err := EncodeScheduledSessionSearch(ScheduledSessionSearchCursor{
		Version: ScheduledSessionSearchCursorVersion, QueryHash: ScheduledSessionSearchQueryHash("report", "content", ""),
		Scope: "content", TaskID: "", UpdateTime: now, SessionID: "session-1",
	})
	require.NoError(t, err)

	_, err = DecodeScheduledSessionSearch(taskToken, "report", "content", "")
	assert.ErrorIs(t, err, ErrInvalidScheduledSearchCursor, "task cursor must not decode as a session cursor")
	_, err = DecodeScheduledTaskSearch(sessionToken, "report")
	assert.ErrorIs(t, err, ErrInvalidScheduledSearchCursor, "session cursor must not decode as a task cursor")

	bad := []struct {
		name string
		raw  string
	}{
		{name: "bad base64", raw: "!!!"},
		{name: "bad json", raw: base64.RawURLEncoding.EncodeToString([]byte("not json"))},
		{name: "bad version", raw: `{"v":2,"q":"` + ScheduledTaskSearchQueryHash("report") + `","update_time":"` + validTime + `","task_id":"task-1"}`},
		{name: "missing query hash", raw: `{"v":1,"update_time":"` + validTime + `","task_id":"task-1"}`},
		{name: "missing task id", raw: `{"v":1,"q":"` + ScheduledTaskSearchQueryHash("report") + `","update_time":"` + validTime + `"}`},
		{name: "untrimmed task id", raw: `{"v":1,"q":"` + ScheduledTaskSearchQueryHash("report") + `","update_time":"` + validTime + `","task_id":" task-1"}`},
		{name: "zero time", raw: `{"v":1,"q":"` + ScheduledTaskSearchQueryHash("report") + `","update_time":"0001-01-01T00:00:00Z","task_id":"task-1"}`},
		{name: "bad time", raw: `{"v":1,"q":"` + ScheduledTaskSearchQueryHash("report") + `","update_time":"nope","task_id":"task-1"}`},
		{name: "unknown field", raw: `{"v":1,"q":"` + ScheduledTaskSearchQueryHash("report") + `","update_time":"` + validTime + `","task_id":"task-1","extra":1}`},
	}
	for _, tt := range bad {
		t.Run(tt.name, func(t *testing.T) {
			token := base64.RawURLEncoding.EncodeToString([]byte(tt.raw))
			if tt.raw == "!!!" || tt.raw == "not json" {
				token = tt.raw
			}
			_, err := DecodeScheduledTaskSearch(token, "report")
			assert.ErrorIs(t, err, ErrInvalidScheduledSearchCursor)
		})
	}

	badSession := []string{
		base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"q":"` + ScheduledSessionSearchQueryHash("report", "content", "") + `","scope":"all","task_id":"","update_time":"` + validTime + `","session_id":"s"}`)),
		base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"q":"` + ScheduledSessionSearchQueryHash("report", "content", "") + `","scope":"content","task_id":"task-1 ","update_time":"` + validTime + `","session_id":"s"}`)),
		base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"q":"` + ScheduledSessionSearchQueryHash("report", "content", "") + `","scope":"content","task_id":"","update_time":"` + validTime + `","session_id":""}`)),
	}
	for _, token := range badSession {
		_, err := DecodeScheduledSessionSearch(token, "report", "content", "")
		assert.ErrorIs(t, err, ErrInvalidScheduledSearchCursor)
	}
}