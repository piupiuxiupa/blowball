package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/middleware"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/service"
	mysqlstore "github.com/lush/blowball/pkg/store/mysql"
)

type scheduledSessionSearchStoreStub struct {
	searchCalls       int
	searchUserID      string
	searchParams      model.ScheduledSessionSearchParams
	searchHasDeadline bool
	rows              []model.ScheduledSessionSearchResult
	next              string
	err               error
}

func (s *scheduledSessionSearchStoreStub) Source() model.SessionSource {
	return model.SessionSourceScheduled
}
func (s *scheduledSessionSearchStoreStub) CreateScheduledSession(context.Context, model.Session) (*model.Session, error) {
	return nil, nil
}
func (s *scheduledSessionSearchStoreStub) GetScheduledSessionByID(context.Context, string) (*model.Session, error) {
	return nil, nil
}
func (s *scheduledSessionSearchStoreStub) ListScheduledSessions(context.Context, string, string, model.HistoryListFilter) ([]mysqlstore.SessionWithTitle, int64, error) {
	return nil, 0, nil
}
func (s *scheduledSessionSearchStoreStub) SearchScheduledSessions(ctx context.Context, userID string, params model.ScheduledSessionSearchParams) ([]model.ScheduledSessionSearchResult, string, error) {
	s.searchCalls++
	s.searchUserID = userID
	s.searchParams = params
	_, s.searchHasDeadline = ctx.Deadline()
	if s.err != nil {
		return nil, "", s.err
	}
	return s.rows, s.next, nil
}
func (s *scheduledSessionSearchStoreStub) DeleteSession(context.Context, string) error { return nil }
func (s *scheduledSessionSearchStoreStub) MarkScheduledSessionResultViewed(context.Context, string, string) (bool, error) {
	return false, nil
}
func (s *scheduledSessionSearchStoreStub) ListMessagesPaged(context.Context, string, string, int, string, string) ([]model.Message, string, error) {
	return nil, "", nil
}
func (s *scheduledSessionSearchStoreStub) ListToolCalls(context.Context, string) ([]model.ToolCall, error) {
	return nil, nil
}
func (s *scheduledSessionSearchStoreStub) GetTitle(context.Context, string) (*model.Title, error) {
	return nil, nil
}

func newScheduledSessionSearchEnv(store *scheduledSessionSearchStoreStub, authenticated bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	svc := service.NewScheduledSessions(store, nil)
	h := NewScheduledSessionHandler(svc, nil, "model-default")
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if authenticated {
			c.Set(middleware.UserIDKey, "user-1")
		}
		c.Next()
	})
	r.GET("/api/v1/scheduled-sessions/search", h.Search)
	return r
}

func TestScheduledSessionSearch_TitleResponseShape(t *testing.T) {
	store := &scheduledSessionSearchStoreStub{
		rows: []model.ScheduledSessionSearchResult{{
			SessionID: "ss-1", TaskID: "task-1", OccurrenceID: "occ-1", RunID: "run-1",
			Title:      "季度报告 标题",
			UpdateTime: time.Date(2026, 12, 3, 14, 0, 0, 123000000, time.UTC),
			Match:      model.NewScheduledSessionTitleMatch("季度报告 标题"),
		}},
		next: "next-token",
	}
	engine := newScheduledSessionSearchEnv(store, true)
	w := scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-sessions/search?q="+url.QueryEscape("季度报告")+"&scope=title&task_id=%20task-1%20&limit=1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Sessions   []map[string]any `json:"sessions"`
		Limit      int              `json:"limit"`
		NextCursor string           `json:"next_cursor"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, 1, body.Limit)
	assert.Equal(t, "next-token", body.NextCursor)
	require.Len(t, body.Sessions, 1)
	entry := body.Sessions[0]
	assert.Equal(t, "ss-1", entry["session_id"])
	assert.Equal(t, "task-1", entry["task_id"])
	assert.Equal(t, "occ-1", entry["occurrence_id"])
	assert.Equal(t, "run-1", entry["run_id"])
	assert.Equal(t, "季度报告 标题", entry["title"])
	assert.Equal(t, "title", entry["match"].(map[string]any)["type"])
	assert.Equal(t, "季度报告 标题", entry["match"].(map[string]any)["snippet"])
	assert.NotContains(t, w.Body.String(), `"message_id"`)
	assert.NotContains(t, w.Body.String(), `"trace_id"`)
	assert.NotContains(t, w.Body.String(), `"msg_index"`)
	assert.NotContains(t, w.Body.String(), `"msg_time"`)
	assert.NotContains(t, w.Body.String(), `"role"`)
	assert.NotContains(t, w.Body.String(), `"count"`)
	assert.Equal(t, "user-1", store.searchUserID)
	assert.Equal(t, "季度报告", store.searchParams.Query)
	assert.Equal(t, model.ScheduledSessionSearchScope("title"), store.searchParams.Scope)
	assert.Equal(t, "task-1", store.searchParams.TaskID)
	assert.Equal(t, 1, store.searchParams.Limit)
	assert.True(t, store.searchHasDeadline)
}

func TestScheduledSessionSearch_ContentResponseShape(t *testing.T) {
	msgTime := time.Date(2026, 12, 3, 13, 59, 0, 456000000, time.UTC)
	store := &scheduledSessionSearchStoreStub{
		rows: []model.ScheduledSessionSearchResult{{
			SessionID: "ss-1", TaskID: "task-1", OccurrenceID: "occ-1", RunID: "run-1",
			Title:      "季度报告",
			UpdateTime: time.Date(2026, 12, 3, 14, 0, 0, 123000000, time.UTC),
			Match:      model.NewScheduledSessionContentMatch(9, "trace-msg", 0, msgTime, "user", "季度报告 最新"),
		}},
	}
	engine := newScheduledSessionSearchEnv(store, true)
	w := scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-sessions/search?q=report&scope=content", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Sessions []struct {
			Match map[string]any `json:"match"`
		} `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Len(t, body.Sessions, 1)
	match := body.Sessions[0].Match
	assert.Equal(t, "content", match["type"])
	assert.Equal(t, "季度报告 最新", match["snippet"])
	assert.EqualValues(t, 9, match["message_id"])
	assert.Equal(t, "trace-msg", match["trace_id"])
	assert.EqualValues(t, 0, match["msg_index"])
	assert.Equal(t, "2026-12-03T13:59:00.456Z", match["msg_time"])
	assert.Equal(t, "user", match["role"])
}

func TestScheduledSessionSearch_EmptyResponseHasStableArray(t *testing.T) {
	store := &scheduledSessionSearchStoreStub{}
	w := scheduledTaskRequest(newScheduledSessionSearchEnv(store, true), http.MethodGet, "/api/v1/scheduled-sessions/search?q=report&scope=title", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"sessions":[],"limit":20,"next_cursor":""}`, w.Body.String())
}

func TestScheduledSessionSearch_RejectsInvalidInputBeforeStore(t *testing.T) {
	validCursor, err := cursor.EncodeScheduledSessionSearch(cursor.ScheduledSessionSearchCursor{
		Version:    cursor.ScheduledSessionSearchCursorVersion,
		QueryHash:  cursor.ScheduledSessionSearchQueryHash("query-a", "title", "task-1"),
		Scope:      "title",
		TaskID:     "task-1",
		UpdateTime: time.Unix(100, 123000000).UTC(),
		SessionID:  "ss-1",
	})
	require.NoError(t, err)

	tests := []struct {
		name     string
		path     string
		wantCode string
	}{
		{name: "missing q", path: "/api/v1/scheduled-sessions/search?scope=title", wantCode: "INVALID_SEARCH_QUERY"},
		{name: "short q", path: "/api/v1/scheduled-sessions/search?q=x&scope=title", wantCode: "INVALID_SEARCH_QUERY"},
		{name: "long q", path: "/api/v1/scheduled-sessions/search?q=" + url.QueryEscape(strings.Repeat("界", 101)) + "&scope=title", wantCode: "INVALID_SEARCH_QUERY"},
		{name: "missing scope", path: "/api/v1/scheduled-sessions/search?q=report", wantCode: "INVALID_SEARCH_SCOPE"},
		{name: "all scope", path: "/api/v1/scheduled-sessions/search?q=report&scope=all", wantCode: "INVALID_SEARCH_SCOPE"},
		{name: "upper scope", path: "/api/v1/scheduled-sessions/search?q=report&scope=Title", wantCode: "INVALID_SEARCH_SCOPE"},
		{name: "unknown scope", path: "/api/v1/scheduled-sessions/search?q=report&scope=body", wantCode: "INVALID_SEARCH_SCOPE"},
		{name: "zero limit", path: "/api/v1/scheduled-sessions/search?q=report&scope=title&limit=0", wantCode: "INVALID_SEARCH_LIMIT"},
		{name: "large limit", path: "/api/v1/scheduled-sessions/search?q=report&scope=title&limit=101", wantCode: "INVALID_SEARCH_LIMIT"},
		{name: "noninteger limit", path: "/api/v1/scheduled-sessions/search?q=report&scope=title&limit=nope", wantCode: "INVALID_SEARCH_LIMIT"},
		{name: "bad cursor", path: "/api/v1/scheduled-sessions/search?q=report&scope=title&cursor=bad", wantCode: "INVALID_SEARCH_CURSOR"},
		{name: "cross scope cursor", path: "/api/v1/scheduled-sessions/search?q=query-a&scope=content&task_id=task-1&cursor=" + validCursor, wantCode: "INVALID_SEARCH_CURSOR"},
		{name: "cross task cursor", path: "/api/v1/scheduled-sessions/search?q=query-a&scope=title&task_id=task-2&cursor=" + validCursor, wantCode: "INVALID_SEARCH_CURSOR"},
		{name: "cross query cursor", path: "/api/v1/scheduled-sessions/search?q=query-b&scope=title&task_id=task-1&cursor=" + validCursor, wantCode: "INVALID_SEARCH_CURSOR"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &scheduledSessionSearchStoreStub{}
			w := scheduledTaskRequest(newScheduledSessionSearchEnv(store, true), http.MethodGet, tt.path, "")
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Equal(t, tt.wantCode, decodeSearchError(t, w))
			assert.Zero(t, store.searchCalls, "validation must happen before storage")
		})
	}
}

func TestScheduledSessionSearch_Unauthorized(t *testing.T) {
	store := &scheduledSessionSearchStoreStub{}
	w := scheduledTaskRequest(newScheduledSessionSearchEnv(store, false), http.MethodGet, "/api/v1/scheduled-sessions/search?q=report&scope=title", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Zero(t, store.searchCalls)
}

func TestScheduledSessionSearch_MapsStorageErrors(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{name: "deadline", err: context.DeadlineExceeded, wantStatus: http.StatusServiceUnavailable, wantCode: "SEARCH_UNAVAILABLE"},
		{name: "canceled", err: context.Canceled, wantStatus: http.StatusServiceUnavailable, wantCode: "SEARCH_UNAVAILABLE"},
		{name: "other", err: errors.New("database down"), wantStatus: http.StatusInternalServerError, wantCode: "INTERNAL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &scheduledSessionSearchStoreStub{err: tt.err}
			w := scheduledTaskRequest(newScheduledSessionSearchEnv(store, true), http.MethodGet, "/api/v1/scheduled-sessions/search?q=report&scope=content", "")
			assert.Equal(t, tt.wantStatus, w.Code)
			assert.Equal(t, tt.wantCode, decodeSearchError(t, w))
			assert.Equal(t, 1, store.searchCalls)
		})
	}
}
