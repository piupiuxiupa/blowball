package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cursorpkg "github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/model"
)

func TestScheduledSessionSearch_ValidatesBeforeStore(t *testing.T) {
	validTitleCursor, err := cursorpkg.EncodeScheduledSessionSearch(cursorpkg.ScheduledSessionSearchCursor{
		Version:    cursorpkg.ScheduledSessionSearchCursorVersion,
		QueryHash:  cursorpkg.ScheduledSessionSearchQueryHash("query-a", "title", "task-1"),
		Scope:      "title",
		TaskID:     "task-1",
		UpdateTime: time.Unix(100, 123000000).UTC(),
		SessionID:  "session-1",
	})
	require.NoError(t, err)

	tests := []struct {
		name    string
		request model.ScheduledSessionSearchRequest
		wantErr error
	}{
		{name: "empty query", request: model.ScheduledSessionSearchRequest{Scope: "title"}, wantErr: model.ErrInvalidScheduledSearchQuery},
		{name: "short query", request: model.ScheduledSessionSearchRequest{Query: "x", Scope: "title"}, wantErr: model.ErrInvalidScheduledSearchQuery},
		{name: "missing scope", request: model.ScheduledSessionSearchRequest{Query: "report"}, wantErr: model.ErrInvalidScheduledSearchScope},
		{name: "all scope", request: model.ScheduledSessionSearchRequest{Query: "report", Scope: "all"}, wantErr: model.ErrInvalidScheduledSearchScope},
		{name: "upper scope", request: model.ScheduledSessionSearchRequest{Query: "report", Scope: "Title"}, wantErr: model.ErrInvalidScheduledSearchScope},
		{name: "invalid limit", request: model.ScheduledSessionSearchRequest{Query: "report", Scope: "content", Limit: 101}, wantErr: model.ErrInvalidScheduledSearchLimit},
		{name: "invalid cursor", request: model.ScheduledSessionSearchRequest{Query: "report", Scope: "title", Cursor: "bad"}, wantErr: cursorpkg.ErrInvalidScheduledSearchCursor},
		{name: "cursor cross scope", request: model.ScheduledSessionSearchRequest{Query: "query-a", Scope: "content", TaskID: "task-1", Cursor: validTitleCursor}, wantErr: cursorpkg.ErrInvalidScheduledSearchCursor},
		{name: "cursor cross task", request: model.ScheduledSessionSearchRequest{Query: "query-a", Scope: "title", TaskID: "task-2", Cursor: validTitleCursor}, wantErr: cursorpkg.ErrInvalidScheduledSearchCursor},
		{name: "cursor cross query", request: model.ScheduledSessionSearchRequest{Query: "query-b", Scope: "title", TaskID: "task-1", Cursor: validTitleCursor}, wantErr: cursorpkg.ErrInvalidScheduledSearchCursor},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, svc, redis := newScheduledFixture(t)
			_, err := svc.Search(t.Context(), "user-a", tt.request)
			assert.ErrorIs(t, err, tt.wantErr)
			assert.Zero(t, store.searchCalls, "validation must happen before storage")
			assert.Zero(t, redis.getCalls+redis.setCalls+redis.dualCalls, "search must not read Redis")
		})
	}
}

func TestScheduledSessionSearch_SuccessNormalizesBindsCursorAndSetsDeadline(t *testing.T) {
	store, svc, redis := newScheduledFixture(t)
	store.searchRows = []model.ScheduledSessionSearchResult{{
		SessionID: "ss-1", TaskID: "task-1", OccurrenceID: "occ-1", RunID: "run-1",
		Title: "quarterly", Match: model.NewScheduledSessionTitleMatch("quarterly"),
	}}
	store.searchNext = "next-token"

	got, err := svc.Search(t.Context(), "user-a", model.ScheduledSessionSearchRequest{
		Query: "  report  ", Scope: "title", TaskID: "  task-1  ", Limit: 2,
	})
	require.NoError(t, err)
	assert.Equal(t, 2, got.Limit)
	assert.Equal(t, "next-token", got.NextCursor)
	require.Len(t, got.Sessions, 1)
	assert.Equal(t, "ss-1", got.Sessions[0].SessionID)
	assert.Equal(t, "user-a", store.searchUserID)
	assert.Equal(t, "report", store.searchParams.Query)
	assert.Equal(t, model.ScheduledSessionSearchScope("title"), store.searchParams.Scope)
	assert.Equal(t, "task-1", store.searchParams.TaskID)
	assert.Equal(t, 2, store.searchParams.Limit)
	assert.True(t, store.searchHasDeadline)
	assert.LessOrEqual(t, time.Until(store.searchDeadline), model.ScheduledSearchTimeout)
	assert.Positive(t, time.Until(store.searchDeadline))
	assert.ErrorIs(t, store.searchContext.Err(), context.Canceled, "defer cancel releases timeout context")
	assert.Zero(t, redis.getCalls+redis.setCalls+redis.dualCalls, "search must not read Redis")

	token, err := cursorpkg.EncodeScheduledSessionSearch(cursorpkg.ScheduledSessionSearchCursor{
		Version:    cursorpkg.ScheduledSessionSearchCursorVersion,
		QueryHash:  cursorpkg.ScheduledSessionSearchQueryHash("report", "content", ""),
		Scope:      "content",
		TaskID:     "",
		UpdateTime: time.Date(2026, 1, 2, 3, 4, 5, 123000000, time.UTC),
		SessionID:  "ss-2",
	})
	require.NoError(t, err)
	_, err = svc.Search(t.Context(), "user-a", model.ScheduledSessionSearchRequest{
		Query: "report", Scope: "content", Limit: 2, Cursor: token,
	})
	require.NoError(t, err)
	assert.Equal(t, time.Date(2026, 1, 2, 3, 4, 5, 123000000, time.UTC), store.searchParams.AfterUpdateTime)
	assert.Equal(t, "ss-2", store.searchParams.AfterSessionID)
	assert.Empty(t, store.searchParams.TaskID, "empty task filter means global owner search")
}

func TestScheduledSessionSearch_EmptyResultHasStableSlice(t *testing.T) {
	_, svc, _ := newScheduledFixture(t)
	got, err := svc.Search(t.Context(), "nobody", model.ScheduledSessionSearchRequest{
		Query: "报告", Scope: "content", TaskID: "other-task",
	})
	require.NoError(t, err)
	assert.NotNil(t, got.Sessions)
	assert.Empty(t, got.Sessions)
	assert.Equal(t, 20, got.Limit)
	assert.Empty(t, got.NextCursor)
}

func TestScheduledSessionSearch_MapsTimeoutAndCancellation(t *testing.T) {
	for _, tt := range []struct {
		name     string
		cancel   bool
		storeErr error
	}{
		{name: "deadline exceeded", storeErr: context.DeadlineExceeded},
		{name: "canceled", storeErr: context.Canceled},
		{name: "parent canceled", cancel: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store, svc, _ := newScheduledFixture(t)
			store.searchErr = tt.storeErr
			ctx := t.Context()
			if tt.cancel {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			_, err := svc.Search(ctx, "user-a", model.ScheduledSessionSearchRequest{Query: "report", Scope: "title"})
			assert.ErrorIs(t, err, model.ErrScheduledSearchUnavailable)
			assert.Equal(t, 1, store.searchCalls)
		})
	}

	storeErr := errors.New("database unavailable")
	store, svc, _ := newScheduledFixture(t)
	store.searchErr = storeErr
	_, err := svc.Search(t.Context(), "user-a", model.ScheduledSessionSearchRequest{Query: "report", Scope: "title"})
	assert.ErrorIs(t, err, storeErr)
	assert.NotErrorIs(t, err, model.ErrScheduledSearchUnavailable)
}