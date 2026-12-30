package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	schedulerv1 "github.com/lush/blowball/api/gen/go/scheduler/v1"
	"github.com/lush/blowball/pkg/middleware"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/resource"
	"github.com/lush/blowball/pkg/service"
)

type fakeScheduledSessions struct {
	summaries  []service.ScheduledSessionSummary
	listCalls  int
	listCount  int64
	listFilter model.HistoryListFilter
	listTaskID string
	detail     *service.ScheduledSessionDetail
	messages   []model.Message
	calls      []model.ToolCall
	err        error
	deleted    []string
	convertID  string
	convertErr error
	converted  []string
	viewed     []string
	viewedErr  error

	searchCalls  int
	searchUserID string
	searchReq    model.ScheduledSessionSearchRequest
	searchResp   *model.ScheduledSessionSearchResponse
	searchErr    error
}

func (f *fakeScheduledSessions) List(_ context.Context, _ string, taskID string, filter model.HistoryListFilter) ([]service.ScheduledSessionSummary, int64, error) {
	f.listCalls++
	f.listTaskID = taskID
	f.listFilter = filter
	return f.summaries, f.listCount, f.err
}
func (f *fakeScheduledSessions) Search(_ context.Context, userID string, request model.ScheduledSessionSearchRequest) (model.ScheduledSessionSearchResponse, error) {
	f.searchCalls++
	f.searchUserID = userID
	f.searchReq = request
	if f.searchErr != nil {
		return model.ScheduledSessionSearchResponse{}, f.searchErr
	}
	if f.searchResp != nil {
		return *f.searchResp, nil
	}
	return model.ScheduledSessionSearchResponse{Sessions: []model.ScheduledSessionSearchResult{}, Limit: 20}, nil
}
func (f *fakeScheduledSessions) GetDetail(context.Context, string, string) (*service.ScheduledSessionDetail, error) {
	return f.detail, f.err
}
func (f *fakeScheduledSessions) Messages(context.Context, string, string, string, int, string, string) ([]model.Message, string, error) {
	return f.messages, "next", f.err
}
func (f *fakeScheduledSessions) ToolCalls(context.Context, string, string) ([]model.ToolCall, error) {
	return f.calls, nil
}
func (f *fakeScheduledSessions) Delete(_ context.Context, _, sessionID string) error {
	f.deleted = append(f.deleted, sessionID)
	return f.err
}
func (f *fakeScheduledSessions) Convert(_ context.Context, _, sessionID string) (string, error) {
	f.converted = append(f.converted, sessionID)
	return f.convertID, f.convertErr
}
func (f *fakeScheduledSessions) MarkResultViewed(_ context.Context, _, sessionID string) error {
	f.viewed = append(f.viewed, sessionID)
	return f.viewedErr
}

type fakeOccurrenceLookup struct {
	resp *schedulerv1.GetOccurrenceResponse
}

func (f fakeOccurrenceLookup) GetOccurrence(context.Context, *schedulerv1.GetOccurrenceRequest) (*schedulerv1.GetOccurrenceResponse, error) {
	return f.resp, nil
}

func scheduledSessionEnv(authenticated bool, svc *fakeScheduledSessions, occ ScheduledOccurrenceLookup) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := NewScheduledSessionHandler(svc, occ, "model-default").WithConverter(svc)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if authenticated {
			c.Set(middleware.UserIDKey, "user-1")
		}
		c.Next()
	})
	r.GET("/api/v1/scheduled-sessions", h.List)
	r.GET("/api/v1/scheduled-sessions/search", h.Search)
	r.GET("/api/v1/scheduled-sessions/:session_id", h.Get)
	r.PUT("/api/v1/scheduled-sessions/:session_id/viewed", h.MarkViewed)
	r.GET("/api/v1/scheduled-sessions/:session_id/messages", h.Messages)
	r.DELETE("/api/v1/scheduled-sessions/:session_id", h.Delete)
	r.POST("/api/v1/scheduled-sessions/:session_id/convert", h.Convert)
	return r
}

func TestScheduledSessionHandlerListAndDetail(t *testing.T) {
	svc := &fakeScheduledSessions{
		summaries: []service.ScheduledSessionSummary{{
			SessionID: "ss-1", TaskID: "task-1", OccurrenceID: "occ-1", RunID: "run-1",
			Source: model.SessionSourceScheduled, Title: "nightly",
		}},
		listCount: 1,
		detail: &service.ScheduledSessionDetail{Session: model.Session{
			SessionID: "ss-1", UserID: "user-1", TaskID: "task-1", OccurrenceID: "occ-1", RunID: "run-1",
			CreateTime: time.Unix(1_700_000_000, 0).UTC(), UpdateTime: time.Unix(1_700_000_001, 0).UTC(),
		}, Title: "nightly"},
	}
	occ := fakeOccurrenceLookup{resp: &schedulerv1.GetOccurrenceResponse{Occurrence: &schedulerv1.Occurrence{
		OccurrenceId: "occ-1", SnapshotJson: `{"model":""}`, SessionSource: schedulerv1.SessionSource_SESSION_SOURCE_SCHEDULED,
	}}}
	engine := scheduledSessionEnv(true, svc, occ)

	w := scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-sessions?task_id=task-1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"session_id":"ss-1"`)
	require.Contains(t, w.Body.String(), `"session_source":"scheduled"`)
	require.Contains(t, w.Body.String(), `"count":1`)
	require.Contains(t, w.Body.String(), `"limit":20`)
	require.Contains(t, w.Body.String(), `"offset":0`)
	require.Equal(t, "task-1", svc.listTaskID)
	require.Equal(t, model.HistoryListFilter{TimeField: "update_time", Limit: 20}, svc.listFilter)

	w = scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-sessions/ss-1", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"snapshot":{"model":""}`)
	require.Contains(t, w.Body.String(), `"actual_model":"model-default"`)
}

func TestScheduledSessionHandlerListTimeRangeAndEmptyPage(t *testing.T) {
	svc := &fakeScheduledSessions{listCount: 2}
	engine := scheduledSessionEnv(true, svc, nil)
	w := scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-sessions?task_id=task-1&time_field=create_time&start_time=2026-01-01T08:00:00%2B08:00&end_time=2026-01-02T08:00:00%2B08:00&limit=1&offset=2", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Sessions []service.ScheduledSessionSummary `json:"sessions"`
		Count    int64                             `json:"count"`
		Limit    int                               `json:"limit"`
		Offset   int                               `json:"offset"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.NotNil(t, body.Sessions)
	require.Empty(t, body.Sessions)
	require.Equal(t, int64(2), body.Count)
	require.Equal(t, 1, body.Limit)
	require.Equal(t, 2, body.Offset)
	require.Equal(t, "create_time", svc.listFilter.TimeField)
	require.NotNil(t, svc.listFilter.StartTime)
	require.NotNil(t, svc.listFilter.EndTime)
	require.Equal(t, "2026-01-01T00:00:00Z", svc.listFilter.StartTime.Format(time.RFC3339))
	require.Equal(t, "2026-01-02T00:00:00Z", svc.listFilter.EndTime.Format(time.RFC3339))
}

func TestScheduledSessionHandlerListResultViewedFilter(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  model.ResultViewedFilter
	}{
		{query: "result_viewed=true", want: model.ResultViewedTrue},
		{query: "result_viewed=false", want: model.ResultViewedFalse},
		{query: "result_viewed=null", want: model.ResultViewedNull},
		{query: "", want: model.ResultViewedAny},
	} {
		t.Run(tc.query, func(t *testing.T) {
			svc := &fakeScheduledSessions{listCount: 2}
			engine := scheduledSessionEnv(true, svc, nil)
			path := "/api/v1/scheduled-sessions"
			if tc.query != "" {
				path += "?" + tc.query
			}
			w := scheduledTaskRequest(engine, http.MethodGet, path, "")
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Equal(t, tc.want, svc.listFilter.ResultViewed)
		})
	}
}

func TestScheduledSessionHandlerDefaultPageCount(t *testing.T) {
	svc := &fakeScheduledSessions{listCount: 25}
	for range 20 {
		svc.summaries = append(svc.summaries, service.ScheduledSessionSummary{SessionID: "ss-page"})
	}
	engine := scheduledSessionEnv(true, svc, nil)
	w := scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-sessions", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Sessions []service.ScheduledSessionSummary `json:"sessions"`
		Count    int64                             `json:"count"`
		Limit    int                               `json:"limit"`
		Offset   int                               `json:"offset"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Len(t, body.Sessions, 20)
	require.Equal(t, int64(25), body.Count)
	require.Equal(t, 20, body.Limit)
	require.Zero(t, body.Offset)
}

func TestScheduledSessionHandlerRejectsInvalidListFiltersBeforeStore(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query string
		code  string
	}{
		{name: "run field", query: "time_field=scheduled_for", code: "INVALID_TIME_FIELD"},
		{name: "invalid end", query: "end_time=bad", code: "INVALID_TIME_RANGE"},
		{name: "equal bounds", query: "start_time=2026-01-01T00:00:00Z&end_time=2026-01-01T00:00:00Z", code: "INVALID_TIME_RANGE"},
		{name: "invalid viewed", query: "result_viewed=maybe", code: "INVALID_RESULT_VIEWED"},
		{name: "invalid limit", query: "limit=0", code: "INVALID_PAGINATION"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeScheduledSessions{}
			engine := scheduledSessionEnv(true, svc, nil)
			w := scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-sessions?"+tc.query, "")
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), `"code":"`+tc.code+`"`)
			require.Zero(t, svc.listCalls)
		})
	}
}

func TestScheduledSessionHandlerRejectsOrdinaryAndForeign(t *testing.T) {
	svc := &fakeScheduledSessions{detail: nil}
	engine := scheduledSessionEnv(true, svc, nil)
	w := scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-sessions/ordinary-id", "")
	require.Equal(t, http.StatusNotFound, w.Code)

	svc.err = service.ErrScheduledSessionNotFound
	w = scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-sessions/foreign", "")
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestScheduledSessionHandlerDeleteStates(t *testing.T) {
	svc := &fakeScheduledSessions{}
	engine := scheduledSessionEnv(true, svc, nil)
	w := scheduledTaskRequest(engine, http.MethodDelete, "/api/v1/scheduled-sessions/ss-1", "")
	require.Equal(t, http.StatusNoContent, w.Code)
	require.Equal(t, []string{"ss-1"}, svc.deleted)

	svc.err = service.ErrScheduledSessionActive
	w = scheduledTaskRequest(engine, http.MethodDelete, "/api/v1/scheduled-sessions/ss-1", "")
	require.Equal(t, http.StatusConflict, w.Code)
	require.Contains(t, w.Body.String(), "EXECUTION_STOP_NOT_PROVEN")

	svc.err = service.ErrScheduledSessionNotFound
	w = scheduledTaskRequest(engine, http.MethodDelete, "/api/v1/scheduled-sessions/ss-1", "")
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestScheduledSessionHandlerConvert(t *testing.T) {
	svc := &fakeScheduledSessions{convertID: "interactive-copy"}
	engine := scheduledSessionEnv(true, svc, nil)
	w := scheduledTaskRequest(engine, http.MethodPost, "/api/v1/scheduled-sessions/ss-1/convert", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.JSONEq(t, `{"session_id":"interactive-copy"}`, w.Body.String())
	require.Equal(t, []string{"ss-1"}, svc.converted)

	for _, tc := range []struct {
		name    string
		err     error
		status  int
		code    string
		message string
	}{
		{name: "not found", err: service.ErrScheduledSessionNotFound, status: http.StatusNotFound, code: "NOT_FOUND"},
		{name: "not stopped", err: service.ErrScheduledSessionActive, status: http.StatusConflict, code: "EXECUTION_STOP_NOT_PROVEN", message: "before converting"},
		{name: "internal", err: errors.New("copy failed"), status: http.StatusInternalServerError, code: "INTERNAL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc.convertErr = tc.err
			w := scheduledTaskRequest(engine, http.MethodPost, "/api/v1/scheduled-sessions/ss-1/convert", "")
			require.Equal(t, tc.status, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), `"code":"`+tc.code+`"`)
			if tc.message != "" {
				require.Contains(t, w.Body.String(), tc.message)
				require.NotContains(t, w.Body.String(), "before deleting")
			}
		})
	}
}

func TestScheduledSessionHandlerConvertRequiresAuth(t *testing.T) {
	svc := &fakeScheduledSessions{convertID: "interactive-copy"}
	engine := scheduledSessionEnv(false, svc, nil)
	w := scheduledTaskRequest(engine, http.MethodPost, "/api/v1/scheduled-sessions/ss-1/convert", "")
	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Empty(t, svc.converted)
}

func TestScheduledSessionHandlerDeleteErrorTextUnchanged(t *testing.T) {
	svc := &fakeScheduledSessions{err: service.ErrScheduledSessionActive}
	engine := scheduledSessionEnv(true, svc, nil)
	w := scheduledTaskRequest(engine, http.MethodDelete, "/api/v1/scheduled-sessions/ss-1", "")
	require.Equal(t, http.StatusConflict, w.Code)
	require.Contains(t, w.Body.String(), "before deleting")
	require.NotContains(t, w.Body.String(), "before converting")
}

func TestScheduledSessionHandlerRequiresAuth(t *testing.T) {
	engine := scheduledSessionEnv(false, &fakeScheduledSessions{}, nil)
	w := scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-sessions", "")
	require.Equal(t, http.StatusUnauthorized, w.Code)
}

type fakeResources struct {
	draft     *resource.DraftInfo
	versions  []model.ScheduledResourceVersion
	published *model.ScheduledResourceVersion
	err       error
}

func (f fakeResources) GetDraft(context.Context, string, string) (*resource.DraftInfo, error) {
	return f.draft, f.err
}
func (f fakeResources) ListVersions(context.Context, string, string) ([]model.ScheduledResourceVersion, error) {
	return f.versions, f.err
}
func (f fakeResources) Publish(context.Context, string, string, uint64, string) (*model.ScheduledResourceVersion, error) {
	return f.published, f.err
}

func resourceEnv(authenticated bool, svc ScheduledResourceService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := NewScheduledResourceHandler(svc)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if authenticated {
			c.Set(middleware.UserIDKey, "user-1")
		}
		c.Next()
	})
	r.GET("/api/v1/scheduled-tasks/:task_id/resources", h.Get)
	r.POST("/api/v1/scheduled-tasks/:task_id/resources/publish", h.Publish)
	return r
}

func TestScheduledResourceHandlerGetAndPublish(t *testing.T) {
	svc := fakeResources{
		draft:     &resource.DraftInfo{TaskID: "task-1", DraftRevision: 4, Files: []resource.FileEntry{{Path: "a.txt", Size: 3}}},
		versions:  []model.ScheduledResourceVersion{{TaskID: "task-1", Revision: 2, ManifestHash: "h", FileCount: 1, TotalBytes: 3}},
		published: &model.ScheduledResourceVersion{TaskID: "task-1", Revision: 3, ManifestHash: "h3", FileCount: 2, TotalBytes: 9},
	}
	engine := resourceEnv(true, svc)
	w := scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-tasks/task-1/resources", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"draft_revision":4`)
	require.Contains(t, w.Body.String(), `"resource_revision":2`)

	w = scheduledTaskRequest(engine, http.MethodPost, "/api/v1/scheduled-tasks/task-1/resources/publish",
		`{"expected_draft_revision":4,"request_id":"req-1"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"resource_revision":3`)
}

func TestScheduledResourceHandlerErrors(t *testing.T) {
	engine := resourceEnv(true, fakeResources{err: resource.ErrDraftConflict})
	w := scheduledTaskRequest(engine, http.MethodPost, "/api/v1/scheduled-tasks/task-1/resources/publish",
		`{"request_id":"req-1"}`)
	require.Equal(t, http.StatusConflict, w.Code)
	require.Contains(t, w.Body.String(), "REVISION_CONFLICT")

	engine = resourceEnv(true, fakeResources{err: resource.ErrNotFound})
	w = scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-tasks/foreign/resources", "")
	require.Equal(t, http.StatusNotFound, w.Code)

	engine = resourceEnv(true, fakeResources{err: resource.ErrUnavailable})
	w = scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-tasks/task-1/resources", "")
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestScheduledSessionHandlerResultViewedTriState(t *testing.T) {
	unviewed, viewed := false, true
	svc := &fakeScheduledSessions{
		listCount: 3,
		summaries: []service.ScheduledSessionSummary{
			{SessionID: "ss-null", Source: model.SessionSourceScheduled},
			{SessionID: "ss-false", Source: model.SessionSourceScheduled, ResultViewed: &unviewed},
			{SessionID: "ss-true", Source: model.SessionSourceScheduled, ResultViewed: &viewed},
		},
	}
	engine := scheduledSessionEnv(true, svc, nil)

	w := scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-sessions", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var list struct {
		Sessions []map[string]any `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	require.Len(t, list.Sessions, 3)
	want := map[string]any{"ss-null": nil, "ss-false": false, "ss-true": true}
	for _, entry := range list.Sessions {
		id, _ := entry["session_id"].(string)
		value, present := entry["result_viewed"]
		require.True(t, present, "list entry %s must include result_viewed explicitly", id)
		assert.Equal(t, want[id], value, id)
	}
	assert.Empty(t, svc.viewed, "list reads never acknowledge")

	for _, tc := range []struct {
		sessionID string
		viewed    *bool
		want      any
	}{
		{"ss-null", nil, nil},
		{"ss-false", &unviewed, false},
		{"ss-true", &viewed, true},
	} {
		svc.detail = &service.ScheduledSessionDetail{
			Session: model.Session{SessionID: tc.sessionID, UserID: "user-1", ResultViewed: tc.viewed},
			Title:   "nightly",
		}
		w = scheduledTaskRequest(engine, http.MethodGet, "/api/v1/scheduled-sessions/"+tc.sessionID, "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var detail map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detail))
		value, present := detail["result_viewed"]
		require.True(t, present, "detail %s must include result_viewed explicitly", tc.sessionID)
		assert.Equal(t, tc.want, value, tc.sessionID)
	}
	assert.Empty(t, svc.viewed, "detail reads never acknowledge")
}

func TestScheduledSessionHandlerMarkViewed(t *testing.T) {
	svc := &fakeScheduledSessions{}
	engine := scheduledSessionEnv(true, svc, nil)

	w := scheduledTaskRequest(engine, http.MethodPut, "/api/v1/scheduled-sessions/ss-1/viewed", "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	assert.Empty(t, w.Body.String())
	require.Equal(t, []string{"ss-1"}, svc.viewed)

	w = scheduledTaskRequest(engine, http.MethodPut, "/api/v1/scheduled-sessions/ss-1/viewed", "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	require.Equal(t, []string{"ss-1", "ss-1"}, svc.viewed, "repeated acknowledgement is idempotent")

	for _, tc := range []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"not applicable", service.ErrScheduledSessionResultNotApplicable, http.StatusConflict, "RESULT_VIEW_NOT_APPLICABLE"},
		{"not found", service.ErrScheduledSessionNotFound, http.StatusNotFound, "NOT_FOUND"},
		{"internal", errors.New("boom"), http.StatusInternalServerError, "INTERNAL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc.viewedErr = tc.err
			w := scheduledTaskRequest(engine, http.MethodPut, "/api/v1/scheduled-sessions/ss-1/viewed", "")
			require.Equal(t, tc.status, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), `"code":"`+tc.code+`"`)
		})
	}

	unauth := scheduledSessionEnv(false, &fakeScheduledSessions{}, nil)
	w = scheduledTaskRequest(unauth, http.MethodPut, "/api/v1/scheduled-sessions/ss-1/viewed", "")
	require.Equal(t, http.StatusUnauthorized, w.Code)
}
