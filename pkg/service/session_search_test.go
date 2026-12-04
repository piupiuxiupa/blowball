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

func TestSessionContentSearch_ValidatesBeforeStore(t *testing.T) {
	validCursor, err := cursorpkg.EncodeSessionSearch(cursorpkg.SessionSearchCursor{
		Version:    cursorpkg.SessionSearchCursorVersion,
		QueryHash:  cursorpkg.SessionSearchQueryHash("query-a"),
		UpdateTime: time.Unix(100, 123000000).UTC(),
		SessionID:  "session-1",
	})
	require.NoError(t, err)

	tests := []struct {
		name    string
		request model.SessionContentSearchRequest
		wantErr error
	}{
		{name: "empty query", request: model.SessionContentSearchRequest{}, wantErr: model.ErrInvalidSessionContentSearchQuery},
		{name: "short query", request: model.SessionContentSearchRequest{Query: "x"}, wantErr: model.ErrInvalidSessionContentSearchQuery},
		{name: "invalid limit", request: model.SessionContentSearchRequest{Query: "report", Limit: 101}, wantErr: model.ErrInvalidSessionContentSearchLimit},
		{name: "invalid cursor", request: model.SessionContentSearchRequest{Query: "report", Cursor: "not-a-cursor"}, wantErr: cursorpkg.ErrInvalidSessionSearchCursor},
		{name: "cursor query mismatch", request: model.SessionContentSearchRequest{Query: "query-b", Cursor: validCursor}, wantErr: cursorpkg.ErrInvalidSessionSearchCursor},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &fakeMySQLStore{}
			svc := NewSessionService(newDeps(m, &fakeRedisStore{}, &fakeFSStore{}))
			_, err := svc.SearchSessionContent(t.Context(), "user-a", tt.request)
			assert.ErrorIs(t, err, tt.wantErr)
			assert.Zero(t, m.searchSessionContentCalls, "validation must happen before storage")
		})
	}
}

func TestSessionContentSearch_SuccessNormalizesAndSetsDeadline(t *testing.T) {
	m := &fakeMySQLStore{
		searchSessionContentRows: []model.SessionContentSearchResult{{
			SessionID: "s-1",
			Title:     "Quarterly",
			Match:     model.SessionContentSearchMatch{MessageID: 7, Snippet: "report"},
		}},
		searchSessionContentNext: "next-token",
	}
	svc := NewSessionService(newDeps(m, &fakeRedisStore{}, &fakeFSStore{}))

	got, err := svc.SearchSessionContent(t.Context(), "user-a", model.SessionContentSearchRequest{Query: "  report  ", Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, 2, got.Limit)
	assert.Equal(t, "next-token", got.NextCursor)
	require.Len(t, got.Sessions, 1)
	assert.Equal(t, "s-1", got.Sessions[0].SessionID)
	assert.Equal(t, "user-a", m.searchSessionContentUserID)
	assert.Equal(t, "report", m.searchSessionContentParams.Query)
	assert.Equal(t, 2, m.searchSessionContentParams.Limit)
	assert.Equal(t, 1, m.searchSessionContentCalls)
	assert.Zero(t, m.getTitleCalls, "titles must ride the fixed search query, not N+1 reads")
	assert.Zero(t, m.getSessionByIDCalls, "search must not read session details per result")
	assert.True(t, m.searchSessionContentHasDeadline)
	assert.Positive(t, time.Until(m.searchSessionContentDeadline))
	assert.LessOrEqual(t, time.Until(m.searchSessionContentDeadline), 5*time.Second)
	assert.ErrorIs(t, m.searchSessionContentContext.Err(), context.Canceled, "defer cancel must release the timeout context")
}

func TestSessionContentSearch_EmptyResultHasStableResponse(t *testing.T) {
	svc := NewSessionService(newDeps(&fakeMySQLStore{}, &fakeRedisStore{}, &fakeFSStore{}))
	got, err := svc.SearchSessionContent(t.Context(), "nobody", model.SessionContentSearchRequest{Query: "报告"})
	require.NoError(t, err)
	assert.NotNil(t, got.Sessions)
	assert.Empty(t, got.Sessions)
	assert.Equal(t, 20, got.Limit)
	assert.Empty(t, got.NextCursor)
}

func TestSessionContentSearch_MapsTimeoutAndCancellation(t *testing.T) {
	tests := []struct {
		name     string
		cancel   bool
		storeErr error
	}{
		{name: "deadline exceeded", storeErr: context.DeadlineExceeded},
		{name: "canceled", storeErr: context.Canceled},
		{name: "parent canceled", cancel: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &fakeMySQLStore{searchSessionContentErr: tt.storeErr}
			svc := NewSessionService(newDeps(m, &fakeRedisStore{}, &fakeFSStore{}))
			ctx := t.Context()
			if tt.cancel {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			_, err := svc.SearchSessionContent(ctx, "user-a", model.SessionContentSearchRequest{Query: "report"})
			assert.ErrorIs(t, err, ErrSessionContentSearchUnavailable)
			assert.Equal(t, 1, m.searchSessionContentCalls)
		})
	}
}

func TestSessionContentSearch_OtherStoreErrorIsReturned(t *testing.T) {
	storeErr := errors.New("database unavailable")
	m := &fakeMySQLStore{searchSessionContentErr: storeErr}
	svc := NewSessionService(newDeps(m, &fakeRedisStore{}, &fakeFSStore{}))
	_, err := svc.SearchSessionContent(t.Context(), "user-a", model.SessionContentSearchRequest{Query: "report"})
	assert.ErrorIs(t, err, storeErr)
	assert.NotErrorIs(t, err, ErrSessionContentSearchUnavailable)
}
