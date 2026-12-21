package task

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/model"
)

func TestTaskSearch_ValidatesBeforeStore(t *testing.T) {
	validCursor, err := cursor.EncodeScheduledTaskSearch(cursor.ScheduledTaskSearchCursor{
		Version:    cursor.ScheduledTaskSearchCursorVersion,
		QueryHash:  cursor.ScheduledTaskSearchQueryHash("query-a"),
		UpdateTime: time.Unix(100, 123000000).UTC(),
		TaskID:     "task-1",
	})
	require.NoError(t, err)

	tests := []struct {
		name    string
		request model.ScheduledTaskSearchRequest
		wantErr error
	}{
		{name: "empty query", request: model.ScheduledTaskSearchRequest{}, wantErr: model.ErrInvalidScheduledSearchQuery},
		{name: "short query", request: model.ScheduledTaskSearchRequest{Query: "x"}, wantErr: model.ErrInvalidScheduledSearchQuery},
		{name: "invalid limit", request: model.ScheduledTaskSearchRequest{Query: "report", Limit: 101}, wantErr: model.ErrInvalidScheduledSearchLimit},
		{name: "invalid cursor", request: model.ScheduledTaskSearchRequest{Query: "report", Cursor: "bad"}, wantErr: cursor.ErrInvalidScheduledSearchCursor},
		{name: "cursor query mismatch", request: model.ScheduledTaskSearchRequest{Query: "query-b", Cursor: validCursor}, wantErr: cursor.ErrInvalidScheduledSearchCursor},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := newFakeStore()
			svc := New(store, nil, 0)
			_, err := svc.Search(t.Context(), "user-a", tt.request)
			assert.ErrorIs(t, err, tt.wantErr)
			assert.Zero(t, store.searchCalls, "validation must happen before storage")
		})
	}
}

func TestTaskSearch_SuccessNormalizesBindsCursorAndSetsDeadline(t *testing.T) {
	store := newFakeStore()
	store.searchRows = []model.ScheduledTask{{
		TaskID: "task-1", UserID: "user-a", Name: "季度报告", Prompt: "生成季度报告",
	}}
	store.searchNext = "next-token"
	svc := New(store, nil, 0)

	first, err := svc.Search(t.Context(), "user-a", model.ScheduledTaskSearchRequest{Query: "  季度报告  ", Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, 2, first.Limit)
	assert.Equal(t, "next-token", first.NextCursor)
	require.Len(t, first.Tasks, 1)
	assert.Equal(t, "task-1", first.Tasks[0].TaskID)
	assert.Equal(t, "user-a", store.searchUserID)
	assert.Equal(t, "季度报告", store.searchParams.Query)
	assert.Equal(t, 2, store.searchParams.Limit)
	assert.True(t, store.searchHasDeadline)
	assert.LessOrEqual(t, time.Until(store.searchDeadline), model.ScheduledSearchTimeout)
	assert.Positive(t, time.Until(store.searchDeadline))
	assert.ErrorIs(t, store.searchContext.Err(), context.Canceled, "defer cancel releases timeout context")

	cursorToken, err := cursor.EncodeScheduledTaskSearch(cursor.ScheduledTaskSearchCursor{
		Version:    cursor.ScheduledTaskSearchCursorVersion,
		QueryHash:  cursor.ScheduledTaskSearchQueryHash("季度报告"),
		UpdateTime: time.Date(2026, 1, 2, 3, 4, 5, 123000000, time.UTC),
		TaskID:     "task-1",
	})
	require.NoError(t, err)
	_, err = svc.Search(t.Context(), "user-a", model.ScheduledTaskSearchRequest{Query: "季度报告", Limit: 2, Cursor: cursorToken})
	require.NoError(t, err)
	assert.Equal(t, time.Date(2026, 1, 2, 3, 4, 5, 123000000, time.UTC), store.searchParams.AfterUpdateTime)
	assert.Equal(t, "task-1", store.searchParams.AfterTaskID)
}

func TestTaskSearch_EmptyResultHasStableSlice(t *testing.T) {
	store := newFakeStore()
	svc := New(store, nil, 0)
	got, err := svc.Search(t.Context(), "user-a", model.ScheduledTaskSearchRequest{Query: "报告"})
	require.NoError(t, err)
	assert.NotNil(t, got.Tasks)
	assert.Empty(t, got.Tasks)
	assert.Equal(t, 20, got.Limit)
	assert.Empty(t, got.NextCursor)
}

func TestTaskSearch_MapsTimeoutCancellationAndOtherErrors(t *testing.T) {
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
			store := newFakeStore()
			store.searchErr = tt.storeErr
			svc := New(store, nil, 0)
			ctx := t.Context()
			if tt.cancel {
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			}
			_, err := svc.Search(ctx, "user-a", model.ScheduledTaskSearchRequest{Query: "report"})
			assert.ErrorIs(t, err, ErrSearchUnavailable)
			assert.Equal(t, 1, store.searchCalls)
		})
	}

	storeErr := errors.New("database down")
	store := newFakeStore()
	store.searchErr = storeErr
	svc := New(store, nil, 0)
	_, err := svc.Search(t.Context(), "user-a", model.ScheduledTaskSearchRequest{Query: "report"})
	assert.ErrorIs(t, err, storeErr)
	assert.NotErrorIs(t, err, ErrSearchUnavailable)
}
func largeTask(index int, promptBytes int) model.ScheduledTask {
	return model.ScheduledTask{
		TaskID:     fmt.Sprintf("task-%03d", index),
		UserID:     "user-a",
		Name:       fmt.Sprintf("large-task-%03d", index),
		Prompt:     strings.Repeat("x", promptBytes),
		UpdateTime: time.Date(2026, 1, 2, 0, 0, index, 0, time.UTC),
	}
}

func TestTaskSearch_TrimsOversizedPageAndRebindsCursor(t *testing.T) {
	store := newFakeStore()
	for i := 0; i < 100; i++ {
		store.searchRows = append(store.searchRows, largeTask(i, 44*1024))
	}
	store.searchNext = "store-cursor"
	svc := New(store, nil, 0)

	got, err := svc.Search(t.Context(), "user-a", model.ScheduledTaskSearchRequest{Query: " 季度报告 ", Limit: 100})
	require.NoError(t, err)
	require.NotEmpty(t, got.Tasks)
	assert.Less(t, len(got.Tasks), 100, "page must be shortened to stay within the response budget")
	total := 0
	for _, task := range got.Tasks {
		total += model.ScheduledTaskSearchWireBytes(task)
	}
	assert.LessOrEqual(t, total, model.MaxScheduledTaskSearchResponseBytes)
	assert.NotEmpty(t, got.NextCursor)
	assert.NotEqual(t, "store-cursor", got.NextCursor, "cursor must be rebound to the last returned task")

	decoded, err := cursor.DecodeScheduledTaskSearch(got.NextCursor, "季度报告")
	require.NoError(t, err)
	last := got.Tasks[len(got.Tasks)-1]
	assert.Equal(t, last.TaskID, decoded.TaskID)
	assert.True(t, last.UpdateTime.Equal(decoded.UpdateTime))
}

func TestTaskSearch_SingleMaxPromptFitsResponseBudget(t *testing.T) {
	store := newFakeStore()
	store.searchRows = []model.ScheduledTask{largeTask(0, 1<<20)}
	svc := New(store, nil, 0)
	got, err := svc.Search(t.Context(), "user-a", model.ScheduledTaskSearchRequest{Query: "report", Limit: 100})
	require.NoError(t, err)
	require.Len(t, got.Tasks, 1, "at least one task must always be returned")
	assert.Empty(t, got.NextCursor)
}

func TestTaskSearch_WithinBudgetKeepsStoreCursor(t *testing.T) {
	store := newFakeStore()
	store.searchRows = []model.ScheduledTask{largeTask(0, 1024), largeTask(1, 1024)}
	store.searchNext = "store-cursor"
	svc := New(store, nil, 0)
	got, err := svc.Search(t.Context(), "user-a", model.ScheduledTaskSearchRequest{Query: "report", Limit: 100})
	require.NoError(t, err)
	require.Len(t, got.Tasks, 2)
	assert.Equal(t, "store-cursor", got.NextCursor)
}
