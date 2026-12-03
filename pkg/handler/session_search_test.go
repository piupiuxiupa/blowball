package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cursorpkg "github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/middleware"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/service"
)

func newSessionSearchTestRouter(m *handlerFakeMySQL) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := NewSessionHandler(service.NewSessionService(service.SessionDeps{MySQL: m}), nil, nil)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.UserIDKey, "user-a")
		c.Set(middleware.TraceIDKey, "trace-search")
	})
	r.GET("/api/v1/sessions/search", h.SearchSessionContent)
	return r
}

func driveSessionSearch(r *gin.Engine, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w
}

func decodeSearchError(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body.Error.Code
}

func TestSearchSessionContent_SuccessResponse(t *testing.T) {
	m := &handlerFakeMySQL{
		searchSessionContentRows: []model.SessionContentSearchResult{{
			SessionID:  "s-1",
			Title:      "Quarterly",
			UpdateTime: time.Date(2026, 12, 3, 14, 0, 0, 123000000, time.UTC),
			Match: model.SessionContentSearchMatch{
				MessageID: 9,
				TraceID:   "trace-message",
				MsgIndex:  2,
				MsgTime:   time.Date(2026, 12, 3, 13, 59, 0, 456000000, time.UTC),
				Role:      "assistant",
				Snippet:   "季度报告",
			},
		}},
		searchSessionContentNext: "next-token",
	}
	r := newSessionSearchTestRouter(m)
	w := driveSessionSearch(r, "/api/v1/sessions/search?q=%20%E5%AD%A3%E5%BA%A6%E6%8A%A5%E5%91%8A%20&limit=1")
	require.Equal(t, http.StatusOK, w.Code)
	var body model.SessionContentSearchResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, 1, body.Limit)
	assert.Equal(t, "next-token", body.NextCursor)
	require.Len(t, body.Sessions, 1)
	assert.Equal(t, "s-1", body.Sessions[0].SessionID)
	assert.Equal(t, "季度报告", body.Sessions[0].Match.Snippet)
	assert.Equal(t, "2026-12-03T14:00:00.123Z", body.Sessions[0].UpdateTime.Format(time.RFC3339Nano))
	assert.NotContains(t, w.Body.String(), "\"content\"")
	assert.NotContains(t, w.Body.String(), "\"count\"")
	assert.Equal(t, "user-a", m.searchSessionContentUserID)
	assert.Equal(t, "季度报告", m.searchSessionContentParams.Query)
}

func TestSearchSessionContent_EmptyResponse(t *testing.T) {
	m := &handlerFakeMySQL{}
	w := driveSessionSearch(newSessionSearchTestRouter(m), "/api/v1/sessions/search?q=report")
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"sessions":[],"limit":20,"next_cursor":""}`, w.Body.String())
}

func TestSearchSessionContent_RejectsInvalidInputBeforeStore(t *testing.T) {
	validCursor, err := cursorpkg.EncodeSessionSearch(cursorpkg.SessionSearchCursor{
		Version:    cursorpkg.SessionSearchCursorVersion,
		QueryHash:  cursorpkg.SessionSearchQueryHash("query-a"),
		UpdateTime: time.Unix(100, 123000000).UTC(),
		SessionID:  "session-1",
	})
	require.NoError(t, err)
	tests := []struct {
		name     string
		path     string
		wantCode string
	}{
		{name: "missing q", path: "/api/v1/sessions/search", wantCode: "INVALID_SEARCH_QUERY"},
		{name: "blank q", path: "/api/v1/sessions/search?q=%20%20", wantCode: "INVALID_SEARCH_QUERY"},
		{name: "short q", path: "/api/v1/sessions/search?q=x", wantCode: "INVALID_SEARCH_QUERY"},
		{name: "long q", path: "/api/v1/sessions/search?q=" + url.QueryEscape(strings.Repeat("界", 101)), wantCode: "INVALID_SEARCH_QUERY"},
		{name: "zero limit", path: "/api/v1/sessions/search?q=report&limit=0", wantCode: "INVALID_SEARCH_LIMIT"},
		{name: "large limit", path: "/api/v1/sessions/search?q=report&limit=101", wantCode: "INVALID_SEARCH_LIMIT"},
		{name: "noninteger limit", path: "/api/v1/sessions/search?q=report&limit=nope", wantCode: "INVALID_SEARCH_LIMIT"},
		{name: "bad cursor", path: "/api/v1/sessions/search?q=report&cursor=bad", wantCode: "INVALID_SEARCH_CURSOR"},
		{name: "cross query cursor", path: "/api/v1/sessions/search?q=query-b&cursor=" + validCursor, wantCode: "INVALID_SEARCH_CURSOR"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &handlerFakeMySQL{}
			w := driveSessionSearch(newSessionSearchTestRouter(m), tt.path)
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Equal(t, tt.wantCode, decodeSearchError(t, w))
			assert.Zero(t, m.searchSessionContentCalls)
		})
	}
}

func TestSearchSessionContent_MapsStorageErrors(t *testing.T) {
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
			m := &handlerFakeMySQL{searchSessionContentErr: tt.err}
			w := driveSessionSearch(newSessionSearchTestRouter(m), "/api/v1/sessions/search?q=report")
			assert.Equal(t, tt.wantStatus, w.Code)
			assert.Equal(t, tt.wantCode, decodeSearchError(t, w))
		})
	}
}
