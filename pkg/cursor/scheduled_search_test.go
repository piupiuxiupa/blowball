package cursor

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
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
	start := time.Date(2026, time.January, 1, 8, 0, 0, 0, time.FixedZone("CST", 8*3600))
	end := time.Date(2026, time.January, 2, 0, 0, 0, 123000000, time.UTC)
	filter := ScheduledSessionSearchFilter{
		TimeField:    "create_time",
		StartTime:    &start,
		EndTime:      &end,
		ResultViewed: model.ResultViewedFalse,
	}
	timeField, startText, endText, viewed := filter.Binding()
	want := ScheduledSessionSearchCursor{
		Version:      ScheduledSessionSearchCursorVersion,
		QueryHash:    ScheduledSessionSearchQueryHash("季度报告", "title", " task-1 ", filter),
		Scope:        "title",
		TaskID:       "task-1",
		TimeField:    timeField,
		StartTime:    startText,
		EndTime:      endText,
		ResultViewed: viewed,
		UpdateTime:   time.Date(2026, time.December, 3, 14, 15, 16, 123456789, time.UTC),
		SessionID:    "session-1",
	}
	token, err := EncodeScheduledSessionSearch(want)
	require.NoError(t, err)
	got, err := DecodeScheduledSessionSearch(token, " 季度报告 ", "title", "task-1", filter)
	require.NoError(t, err)
	assert.Equal(t, want, got)

	laterStart := start.Add(time.Nanosecond)
	laterEnd := end.Add(-time.Nanosecond)
	for _, tc := range []struct {
		name   string
		query  string
		scope  string
		taskID string
		filter ScheduledSessionSearchFilter
	}{
		{name: "different query", query: "季度报告2", scope: "title", taskID: "task-1", filter: filter},
		{name: "different scope", query: "季度报告", scope: "content", taskID: "task-1", filter: filter},
		{name: "different task", query: "季度报告", scope: "title", taskID: "task-2", filter: filter},
		{name: "global task", query: "季度报告", scope: "title", taskID: "", filter: filter},
		{name: "different time field", query: "季度报告", scope: "title", taskID: "task-1", filter: ScheduledSessionSearchFilter{
			TimeField: "update_time", StartTime: &start, EndTime: &end, ResultViewed: model.ResultViewedFalse,
		}},
		{name: "different start", query: "季度报告", scope: "title", taskID: "task-1", filter: ScheduledSessionSearchFilter{
			TimeField: "create_time", StartTime: &laterStart, EndTime: &end, ResultViewed: model.ResultViewedFalse,
		}},
		{name: "different end", query: "季度报告", scope: "title", taskID: "task-1", filter: ScheduledSessionSearchFilter{
			TimeField: "create_time", StartTime: &start, EndTime: &laterEnd, ResultViewed: model.ResultViewedFalse,
		}},
		{name: "different viewed", query: "季度报告", scope: "title", taskID: "task-1", filter: ScheduledSessionSearchFilter{
			TimeField: "create_time", StartTime: &start, EndTime: &end, ResultViewed: model.ResultViewedNull,
		}},
		{name: "omitted viewed", query: "季度报告", scope: "title", taskID: "task-1", filter: ScheduledSessionSearchFilter{
			TimeField: "create_time", StartTime: &start, EndTime: &end,
		}},
		{name: "omitted bounds", query: "季度报告", scope: "title", taskID: "task-1", filter: ScheduledSessionSearchFilter{
			TimeField: "create_time", ResultViewed: model.ResultViewedFalse,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeScheduledSessionSearch(token, tc.query, tc.scope, tc.taskID, tc.filter)
			assert.ErrorIs(t, err, ErrInvalidScheduledSearchCursor)
		})
	}
}

func TestScheduledSearchCursors_EmptyTokenIsFirstPage(t *testing.T) {
	taskCursor, err := DecodeScheduledTaskSearch("", "report")
	require.NoError(t, err)
	assert.Equal(t, ScheduledTaskSearchCursor{}, taskCursor)

	sessionCursor, err := DecodeScheduledSessionSearch("", "report", "title", "task-1", ScheduledSessionSearchFilter{})
	require.NoError(t, err)
	assert.Equal(t, ScheduledSessionSearchCursor{}, sessionCursor)
}

func TestScheduledSearchCursors_RejectTamperingAndCrossResourceUse(t *testing.T) {
	now := time.Unix(100, 123000000).UTC()
	nowText := now.Format(time.RFC3339Nano)
	validTime := nowText
	emptyFilter := ScheduledSessionSearchFilter{}
	taskToken, err := EncodeScheduledTaskSearch(ScheduledTaskSearchCursor{
		Version: ScheduledTaskSearchCursorVersion, QueryHash: ScheduledTaskSearchQueryHash("report"),
		UpdateTime: now, TaskID: "task-1",
	})
	require.NoError(t, err)
	sessionToken, err := EncodeScheduledSessionSearch(ScheduledSessionSearchCursor{
		Version: ScheduledSessionSearchCursorVersion,
		QueryHash: ScheduledSessionSearchQueryHash("report", "content", "", emptyFilter),
		Scope: "content", TaskID: "", TimeField: "update_time", UpdateTime: now, SessionID: "session-1",
	})
	require.NoError(t, err)

	_, err = DecodeScheduledSessionSearch(taskToken, "report", "content", "", emptyFilter)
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

	sessionHash := ScheduledSessionSearchQueryHash("report", "content", "", emptyFilter)
	rawSession := func(fields string) string {
		return base64.RawURLEncoding.EncodeToString([]byte(`{"v":2,"q":"` + sessionHash + `","scope":"content","task_id":"","time_field":"update_time","update_time":"` + validTime + `","session_id":"s"` + fields + `}`))
	}
	badSession := []string{
		base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"q":"` + sessionHash + `","scope":"content","task_id":"","update_time":"` + validTime + `","session_id":"s"}`)),
		base64.RawURLEncoding.EncodeToString([]byte(`{"v":2,"q":"` + sessionHash + `","scope":"all","task_id":"","time_field":"update_time","update_time":"` + validTime + `","session_id":"s"}`)),
		base64.RawURLEncoding.EncodeToString([]byte(`{"v":2,"q":"` + sessionHash + `","scope":"content","task_id":"task-1 ","time_field":"update_time","update_time":"` + validTime + `","session_id":"s"}`)),
		base64.RawURLEncoding.EncodeToString([]byte(`{"v":2,"q":"` + sessionHash + `","scope":"content","task_id":"","time_field":"update_time","update_time":"` + validTime + `","session_id":""}`)),
		base64.RawURLEncoding.EncodeToString([]byte(`{"v":2,"q":"` + sessionHash + `","scope":"content","task_id":"","time_field":"scheduled_for","update_time":"` + validTime + `","session_id":"s"}`)),
		rawSession(`,"result_viewed":"maybe"`),
		rawSession(`,"start_time":"bad"`),
		rawSession(`,"start_time":"` + nowText + `","end_time":"` + nowText + `"`),
	}
	for _, token := range badSession {
		_, err := DecodeScheduledSessionSearch(token, "report", "content", "", emptyFilter)
		assert.ErrorIs(t, err, ErrInvalidScheduledSearchCursor)
	}
}
