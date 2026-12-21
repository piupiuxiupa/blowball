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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	schedulerv1 "github.com/lush/blowball/api/gen/go/scheduler/v1"
	"github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/rpcx"
)

func TestScheduledTaskSearch_SuccessResponse(t *testing.T) {
	rpc := &fakeScheduledTaskRPC{searchResp: &schedulerv1.SearchTasksResponse{
		Tasks: []*schedulerv1.Task{sampleTask()}, Limit: 20, NextCursor: "next-token",
	}}
	engine := newScheduledTaskHandlerTestEnv(rpc, true)

	w := scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-tasks/search?q=%20%E5%AD%A3%E5%BA%A6%E6%8A%A5%E5%91%8A%20", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body scheduledTaskSearchResponseDTO
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, 20, body.Limit)
	assert.Equal(t, "next-token", body.NextCursor)
	require.Len(t, body.Tasks, 1)
	assert.Equal(t, "task-1", body.Tasks[0].TaskID)
	assert.Equal(t, "daily", body.Tasks[0].Name)
	assert.Equal(t, "report", body.Tasks[0].Prompt)
	assert.Equal(t, "model-a", body.Tasks[0].Model)
	assert.Equal(t, "new", body.Tasks[0].Session.Mode)
	assert.Equal(t, "at", body.Tasks[0].Schedule.Type)
	assert.Equal(t, int64(3), body.Tasks[0].Revision)
	assert.NotContains(t, w.Body.String(), `"count"`)
	require.NotNil(t, rpc.searchReq)
	assert.Equal(t, "user-1", rpc.searchReq.GetActor().GetUserId())
	assert.Equal(t, "季度报告", rpc.searchReq.GetQ())
	assert.Zero(t, rpc.searchReq.GetLimit())
	assert.Empty(t, rpc.searchReq.GetCursor())
}

func TestScheduledTaskSearch_EmptyResponseHasStableArray(t *testing.T) {
	rpc := &fakeScheduledTaskRPC{searchResp: &schedulerv1.SearchTasksResponse{Limit: 20}}
	engine := newScheduledTaskHandlerTestEnv(rpc, true)
	w := scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-tasks/search?q=report&limit=5", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"tasks":[],"limit":20,"next_cursor":""}`, w.Body.String())
	assert.Equal(t, int32(5), rpc.searchReq.GetLimit())
}

func TestScheduledTaskSearch_RejectsInvalidInputBeforeRPC(t *testing.T) {
	validCursor, err := cursor.EncodeScheduledTaskSearch(cursor.ScheduledTaskSearchCursor{
		Version:    cursor.ScheduledTaskSearchCursorVersion,
		QueryHash:  cursor.ScheduledTaskSearchQueryHash("query-a"),
		UpdateTime: time.Unix(100, 123000000).UTC(),
		TaskID:     "task-1",
	})
	require.NoError(t, err)

	tests := []struct {
		name     string
		path     string
		wantCode string
	}{
		{name: "missing q", path: "/api/v1/scheduled-tasks/search", wantCode: "INVALID_SEARCH_QUERY"},
		{name: "blank q", path: "/api/v1/scheduled-tasks/search?q=%20%20", wantCode: "INVALID_SEARCH_QUERY"},
		{name: "short q", path: "/api/v1/scheduled-tasks/search?q=x", wantCode: "INVALID_SEARCH_QUERY"},
		{name: "long q", path: "/api/v1/scheduled-tasks/search?q=" + url.QueryEscape(strings.Repeat("界", 101)), wantCode: "INVALID_SEARCH_QUERY"},
		{name: "zero limit", path: "/api/v1/scheduled-tasks/search?q=report&limit=0", wantCode: "INVALID_SEARCH_LIMIT"},
		{name: "large limit", path: "/api/v1/scheduled-tasks/search?q=report&limit=101", wantCode: "INVALID_SEARCH_LIMIT"},
		{name: "noninteger limit", path: "/api/v1/scheduled-tasks/search?q=report&limit=nope", wantCode: "INVALID_SEARCH_LIMIT"},
		{name: "bad cursor", path: "/api/v1/scheduled-tasks/search?q=report&cursor=bad", wantCode: "INVALID_SEARCH_CURSOR"},
		{name: "cross query cursor", path: "/api/v1/scheduled-tasks/search?q=query-b&cursor=" + validCursor, wantCode: "INVALID_SEARCH_CURSOR"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rpc := &fakeScheduledTaskRPC{}
			w := scheduledTaskRequest(newScheduledTaskHandlerTestEnv(rpc, true), http.MethodGet, tt.path, "")
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.Equal(t, tt.wantCode, decodeSearchError(t, w))
			assert.Zero(t, rpc.searchCalls, "validation must happen before the Scheduler RPC")
		})
	}
}

func TestScheduledTaskSearch_Unauthorized(t *testing.T) {
	rpc := &fakeScheduledTaskRPC{}
	w := scheduledTaskRequest(newScheduledTaskHandlerTestEnv(rpc, false), http.MethodGet, "/api/v1/scheduled-tasks/search?q=report", "")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Zero(t, rpc.searchCalls)
}

func TestScheduledTaskSearch_MapsDependencyErrors(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{name: "rpc invalid query", err: rpcx.Errorf(rpcx.CodeInvalidSearchQuery, "bad"), wantStatus: http.StatusBadRequest, wantCode: "INVALID_SEARCH_QUERY"},
		{name: "rpc invalid limit", err: rpcx.Errorf(rpcx.CodeInvalidSearchLimit, "bad"), wantStatus: http.StatusBadRequest, wantCode: "INVALID_SEARCH_LIMIT"},
		{name: "rpc invalid cursor", err: rpcx.Errorf(rpcx.CodeInvalidSearchCursor, "bad"), wantStatus: http.StatusBadRequest, wantCode: "INVALID_SEARCH_CURSOR"},
		{name: "search unavailable", err: rpcx.Errorf(rpcx.CodeSearchUnavailable, "timeout"), wantStatus: http.StatusServiceUnavailable, wantCode: "SEARCH_UNAVAILABLE"},
		{name: "scheduler unavailable", err: rpcx.Errorf(rpcx.CodeUnavailable, "offline"), wantStatus: http.StatusServiceUnavailable, wantCode: "SEARCH_UNAVAILABLE"},
		{name: "deadline", err: rpcx.Errorf(rpcx.CodeDeadlineExceeded, "timeout"), wantStatus: http.StatusServiceUnavailable, wantCode: "SEARCH_UNAVAILABLE"},
		{name: "context deadline", err: context.DeadlineExceeded, wantStatus: http.StatusServiceUnavailable, wantCode: "SEARCH_UNAVAILABLE"},
		{name: "context canceled", err: context.Canceled, wantStatus: http.StatusServiceUnavailable, wantCode: "SEARCH_UNAVAILABLE"},
		{name: "other", err: errors.New("internal"), wantStatus: http.StatusInternalServerError, wantCode: "INTERNAL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rpc := &fakeScheduledTaskRPC{err: tt.err}
			w := scheduledTaskRequest(newScheduledTaskHandlerTestEnv(rpc, true), http.MethodGet, "/api/v1/scheduled-tasks/search?q=report", "")
			assert.Equal(t, tt.wantStatus, w.Code)
			assert.Equal(t, tt.wantCode, decodeSearchError(t, w))
			assert.Equal(t, 1, rpc.searchCalls)
		})
	}
}
