package model

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeScheduledSearchQuery(t *testing.T) {
	got, err := NormalizeScheduledSearchQuery("  季度报告  ")
	require.NoError(t, err)
	assert.Equal(t, "季度报告", got)

	for _, raw := range []string{"", " ", "x", strings.Repeat("界", 101), "ok\xff"} {
		_, err := NormalizeScheduledSearchQuery(raw)
		assert.ErrorIs(t, err, ErrInvalidScheduledSearchQuery, "q=%q", raw)
	}
}

func TestNormalizeScheduledSearchLimit(t *testing.T) {
	got, err := NormalizeScheduledSearchLimit(0)
	require.NoError(t, err)
	assert.Equal(t, DefaultScheduledSearchLimit, got)

	got, err = NormalizeScheduledSearchLimit(MaxScheduledSearchLimit)
	require.NoError(t, err)
	assert.Equal(t, MaxScheduledSearchLimit, got)

	for _, limit := range []int{-1, 101} {
		_, err := NormalizeScheduledSearchLimit(limit)
		assert.ErrorIs(t, err, ErrInvalidScheduledSearchLimit)
	}
}

func TestNormalizeScheduledSessionSearchScope(t *testing.T) {
	for _, want := range []string{ScheduledSessionSearchScopeTitle, ScheduledSessionSearchScopeContent} {
		got, err := NormalizeScheduledSessionSearchScope(want)
		require.NoError(t, err)
		assert.Equal(t, ScheduledSessionSearchScope(want), got)
	}
	for _, raw := range []string{"", "all", "Title", "CONTENT", " title ", "unknown"} {
		_, err := NormalizeScheduledSessionSearchScope(raw)
		assert.ErrorIs(t, err, ErrInvalidScheduledSearchScope, "scope=%q", raw)
	}
}

func TestNormalizeScheduledSessionSearchTaskID(t *testing.T) {
	assert.Empty(t, NormalizeScheduledSessionSearchTaskID("   "))
	assert.Equal(t, "task-1", NormalizeScheduledSessionSearchTaskID("  task-1 "))
}

func TestScheduledSearchTimeout(t *testing.T) {
	assert.Equal(t, 5*time.Second, ScheduledSearchTimeout)
}

func TestScheduledSessionSearchMatchJSONShape(t *testing.T) {
	titleRaw, err := json.Marshal(NewScheduledSessionTitleMatch("quarterly"))
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"title","snippet":"quarterly"}`, string(titleRaw))
	assert.NotContains(t, string(titleRaw), "message_id")
	assert.NotContains(t, string(titleRaw), "trace_id")
	assert.NotContains(t, string(titleRaw), "msg_index")
	assert.NotContains(t, string(titleRaw), "msg_time")
	assert.NotContains(t, string(titleRaw), "role")

	msgTime := time.Date(2026, 12, 3, 13, 59, 0, 456000000, time.UTC)
	contentRaw, err := json.Marshal(NewScheduledSessionContentMatch(42, "trace-1", 0, msgTime, "user", "quarterly"))
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(contentRaw, &decoded))
	assert.Equal(t, "content", decoded["type"])
	assert.Equal(t, "quarterly", decoded["snippet"])
	assert.EqualValues(t, 42, decoded["message_id"])
	assert.Equal(t, "trace-1", decoded["trace_id"])
	assert.EqualValues(t, 0, decoded["msg_index"], "msg_index=0 must stay present")
	assert.Equal(t, "user", decoded["role"])
	assert.Equal(t, "2026-12-03T13:59:00.456Z", decoded["msg_time"])
}

func TestBoundedSearchSnippet(t *testing.T) {
	longContent := strings.Repeat("前", 300) + "季度报告" + strings.Repeat("后", 300)
	tests := []struct {
		name     string
		content  string
		query    string
		contains string
		prefix   string
		suffix   string
	}{
		{name: "short", content: "季度报告", query: "季度报告", contains: "季度报告"},
		{name: "centered chinese", content: longContent, query: "季度报告", contains: "季度报告", prefix: "…", suffix: "…"},
		{name: "case insensitive english", content: strings.Repeat("a", 200) + "Quarterly Report" + strings.Repeat("b", 200), query: "quarterly report", contains: "Quarterly Report"},
		{name: "fallback prefix", content: "<mark>" + strings.Repeat("正文", 200), query: "不存在", prefix: "<mark>", suffix: "…"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := BoundedSearchSnippet(tt.content, tt.query)
			assert.LessOrEqual(t, len([]rune(got)), ScheduledSearchSnippetRunes)
			if tt.contains != "" {
				assert.Contains(t, got, tt.contains)
			}
			if tt.prefix != "" {
				assert.True(t, strings.HasPrefix(got, tt.prefix), "snippet %q", got)
			}
			if tt.suffix != "" {
				assert.True(t, strings.HasSuffix(got, tt.suffix), "snippet %q", got)
			}
			assert.NotContains(t, got, "<mark>季度</mark>")
		})
	}
}