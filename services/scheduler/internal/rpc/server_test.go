package rpc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	schedulerv1 "github.com/lush/blowball/api/gen/go/scheduler/v1"
	"github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/rpcx"
	"github.com/lush/blowball/services/scheduler/internal/store"
	"github.com/lush/blowball/services/scheduler/internal/task"
)

func TestActorIsRequired(t *testing.T) {
	_, err := actorOf(nil)
	require.Error(t, err)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))

	_, err = actorOf(nil)
	require.Error(t, err)
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code codes.Code
	}{
		{"validation", &task.ValidationError{Code: "INVALID_NAME", Message: "bad"}, codes.InvalidArgument},
		{"not found", task.ErrNotFound, codes.NotFound},
		{"revision conflict", task.ErrRevisionConflict, codes.FailedPrecondition},
		{"task unavailable", store.ErrTaskUnavailable, codes.FailedPrecondition},
		{"grant fenced", store.ErrGrantFenced, codes.FailedPrecondition},
		{"occurrence missing", store.ErrOccurrenceNotFound, codes.NotFound},
		{"grant missing", store.ErrGrantNotFound, codes.NotFound},
		{"domain passthrough", rpcx.Errorf(rpcx.CodeInvalidModel, "unknown model"), codes.InvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mapped := rpcErr(tc.err)
			require.Error(t, mapped)
			assert.Equal(t, tc.code, status.Code(mapped))
		})
	}
}

func TestHistoryFilterFromProto(t *testing.T) {
	local := time.Date(2026, time.January, 1, 8, 0, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	filter, err := historyFilterFromProto(timestamppb.New(local), nil, "update_time", 2, 3)
	require.NoError(t, err)
	assert.Equal(t, "update_time", filter.TimeField)
	assert.Equal(t, 2, filter.Limit)
	assert.Equal(t, 3, filter.Offset)
	require.NotNil(t, filter.StartTime)
	assert.Equal(t, "2026-01-01T00:00:00Z", filter.StartTime.Format(time.RFC3339))
	assert.Nil(t, filter.EndTime)

	legacy, err := historyFilterFromProto(nil, nil, "", 0, 0)
	require.NoError(t, err)
	assert.Empty(t, legacy.TimeField)
	assert.Zero(t, legacy.Limit)
	assert.Zero(t, legacy.Offset)

	for _, tc := range []struct {
		name  string
		start *timestamppb.Timestamp
		end   *timestamppb.Timestamp
	}{
		{name: "invalid timestamp", start: &timestamppb.Timestamp{Seconds: 253402300800}},
		{name: "equal bounds", start: timestamppb.New(local), end: timestamppb.New(local)},
		{name: "reversed bounds", start: timestamppb.New(local.Add(time.Hour)), end: timestamppb.New(local)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := historyFilterFromProto(tc.start, tc.end, "", 0, 0)
			require.Error(t, err)
			domain, ok := rpcx.AsError(err)
			require.True(t, ok)
			assert.Equal(t, rpcx.CodeInvalidTimeRange, domain.Code)
		})
	}
}

func TestErrorMappingDefaultIsUnavailable(t *testing.T) {
	assert.Equal(t, codes.Unavailable, status.Code(rpcErr(errors.New("db down"))))
}

func TestSearchRPCErrorMapping(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		grpcCode codes.Code
		domain   string
	}{
		{"invalid query", model.ErrInvalidScheduledSearchQuery, codes.InvalidArgument, rpcx.CodeInvalidSearchQuery},
		{"invalid limit", model.ErrInvalidScheduledSearchLimit, codes.InvalidArgument, rpcx.CodeInvalidSearchLimit},
		{"invalid cursor", cursor.ErrInvalidScheduledSearchCursor, codes.InvalidArgument, rpcx.CodeInvalidSearchCursor},
		{"unavailable", task.ErrSearchUnavailable, codes.Unavailable, rpcx.CodeSearchUnavailable},
		{"deadline", context.DeadlineExceeded, codes.Unavailable, rpcx.CodeSearchUnavailable},
		{"canceled", context.Canceled, codes.Unavailable, rpcx.CodeSearchUnavailable},
		{"generic storage", errors.New("db down"), codes.Internal, rpcx.CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mapped := searchRPCErr(tc.err)
			require.Error(t, mapped)
			assert.Equal(t, tc.grpcCode, status.Code(mapped))
			de, ok := rpcx.AsError(rpcx.FromStatus(mapped))
			require.True(t, ok)
			assert.Equal(t, tc.domain, de.Code)
		})
	}
	assert.NoError(t, searchRPCErr(nil))
}

type searchStoreStub struct {
	rows       []model.ScheduledTask
	next       string
	err        error
	searchUser string
	params     model.ScheduledTaskSearchParams
	searchHits int
}

func (s *searchStoreStub) CreateTask(context.Context, *model.ScheduledTask) error { return nil }
func (s *searchStoreStub) GetTask(context.Context, string, string) (*model.ScheduledTask, error) {
	return nil, nil
}
func (s *searchStoreStub) ListTasks(context.Context, string, model.HistoryListFilter) ([]model.ScheduledTask, int64, error) {
	return nil, 0, nil
}
func (s *searchStoreStub) SearchTasks(_ context.Context, userID string, params model.ScheduledTaskSearchParams) ([]model.ScheduledTask, string, error) {
	s.searchHits++
	s.searchUser = userID
	s.params = params
	if s.err != nil {
		return nil, "", s.err
	}
	return s.rows, s.next, nil
}
func (s *searchStoreStub) UpdateTask(context.Context, *model.ScheduledTask, int64) (int64, error) {
	return 0, nil
}
func (s *searchStoreStub) DeleteTask(context.Context, string, string, time.Time) (bool, error) {
	return false, nil
}
func (s *searchStoreStub) ListOccurrences(context.Context, string, string, model.HistoryListFilter) ([]model.ScheduledTaskRun, int64, error) {
	return nil, 0, nil
}
func (s *searchStoreStub) GetOccurrence(context.Context, string) (*model.ScheduledTaskRun, error) {
	return nil, nil
}
func (s *searchStoreStub) ResourceReferences(context.Context, string, uint64) (bool, error) {
	return false, nil
}

func TestServerSearchTasksContract(t *testing.T) {
	stub := &searchStoreStub{
		rows: []model.ScheduledTask{{
			TaskID: "task-1", UserID: "user-a", Name: "季度报告", Prompt: "生成季度报告",
			Enabled: true, Revision: 2,
		}},
		next: "next-cursor",
	}
	srv := NewServer(task.New(stub, nil, 0), nil)

	_, err := srv.SearchTasks(t.Context(), &schedulerv1.SearchTasksRequest{Q: "季度报告"})
	require.Error(t, err)
	assert.Equal(t, codes.Unauthenticated, status.Code(err))

	for _, tc := range []struct {
		name    string
		req     *schedulerv1.SearchTasksRequest
		grpc    codes.Code
		domain  string
		noStore bool
	}{
		{name: "missing q", req: &schedulerv1.SearchTasksRequest{Actor: &schedulerv1.Actor{UserId: "user-a"}}, grpc: codes.InvalidArgument, domain: rpcx.CodeInvalidSearchQuery, noStore: true},
		{name: "invalid limit", req: &schedulerv1.SearchTasksRequest{Actor: &schedulerv1.Actor{UserId: "user-a"}, Q: "季度报告", Limit: 101}, grpc: codes.InvalidArgument, domain: rpcx.CodeInvalidSearchLimit, noStore: true},
		{name: "invalid cursor", req: &schedulerv1.SearchTasksRequest{Actor: &schedulerv1.Actor{UserId: "user-a"}, Q: "季度报告", Cursor: "bad"}, grpc: codes.InvalidArgument, domain: rpcx.CodeInvalidSearchCursor, noStore: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := stub.searchHits
			_, err := srv.SearchTasks(t.Context(), tc.req)
			require.Error(t, err)
			assert.Equal(t, tc.grpc, status.Code(err))
			de, ok := rpcx.AsError(rpcx.FromStatus(err))
			require.True(t, ok)
			assert.Equal(t, tc.domain, de.Code)
			assert.Equal(t, before, stub.searchHits, "validation happens before the store")
		})
	}

	resp, err := srv.SearchTasks(t.Context(), &schedulerv1.SearchTasksRequest{
		Actor: &schedulerv1.Actor{UserId: "user-a"}, Q: " 季度报告 ", Limit: 2,
	})
	require.NoError(t, err)
	assert.Equal(t, "user-a", stub.searchUser)
	assert.Equal(t, "季度报告", stub.params.Query)
	assert.Equal(t, 2, stub.params.Limit)
	assert.Equal(t, int32(2), resp.GetLimit(), "effective limit is echoed")
	assert.Equal(t, "next-cursor", resp.GetNextCursor())
	require.Len(t, resp.GetTasks(), 1)
	assert.Equal(t, "task-1", resp.GetTasks()[0].GetTaskId())
	assert.Equal(t, "季度报告", resp.GetTasks()[0].GetConfig().GetName())

	stub.err = context.DeadlineExceeded
	_, err = srv.SearchTasks(t.Context(), &schedulerv1.SearchTasksRequest{
		Actor: &schedulerv1.Actor{UserId: "user-a"}, Q: "季度报告",
	})
	require.Error(t, err)
	assert.Equal(t, codes.Unavailable, status.Code(err))
	de, _ := rpcx.AsError(rpcx.FromStatus(err))
	assert.Equal(t, rpcx.CodeSearchUnavailable, de.Code)

	stub.err = errors.New("store failed")
	_, err = srv.SearchTasks(t.Context(), &schedulerv1.SearchTasksRequest{
		Actor: &schedulerv1.Actor{UserId: "user-a"}, Q: "季度报告",
	})
	require.Error(t, err)
	assert.Equal(t, codes.Internal, status.Code(err))
}

func TestServerSearchTasksBoundedResponseFitsDefaultGRPCLimit(t *testing.T) {
	const defaultGRPCReceiveLimit = 4 << 20
	tasks := make([]model.ScheduledTask, 0, 100)
	for i := 0; i < 100; i++ {
		tasks = append(tasks, model.ScheduledTask{
			TaskID:     fmt.Sprintf("task-%03d", i),
			UserID:     "user-a",
			Name:       fmt.Sprintf("large-%03d", i),
			Prompt:     strings.Repeat("p", 44*1024),
			UpdateTime: time.Date(2026, 1, 2, 0, 0, i, 0, time.UTC),
			Enabled:    true,
			Revision:   1,
		})
	}
	stub := &searchStoreStub{rows: tasks}
	srv := NewServer(task.New(stub, nil, 0), nil)

	resp, err := srv.SearchTasks(t.Context(), &schedulerv1.SearchTasksRequest{
		Actor: &schedulerv1.Actor{UserId: "user-a"}, Q: "季度报告", Limit: 100,
	})
	require.NoError(t, err)
	assert.NotEmpty(t, resp.GetTasks())
	assert.Less(t, len(resp.GetTasks()), 100, "page must be bounded before crossing the RPC message limit")
	assert.NotEmpty(t, resp.GetNextCursor())
	assert.LessOrEqual(t, proto.Size(resp), defaultGRPCReceiveLimit, "serialized response must fit the default gRPC receive limit")

	single := &searchStoreStub{rows: []model.ScheduledTask{{
		TaskID: "task-max", UserID: "user-a", Name: "max", Prompt: strings.Repeat("p", 1<<20),
		UpdateTime: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), Enabled: true, Revision: 1,
	}}}
	resp, err = NewServer(task.New(single, nil, 0), nil).SearchTasks(t.Context(), &schedulerv1.SearchTasksRequest{
		Actor: &schedulerv1.Actor{UserId: "user-a"}, Q: "季度报告", Limit: 100,
	})
	require.NoError(t, err)
	require.Len(t, resp.GetTasks(), 1)
	assert.LessOrEqual(t, proto.Size(resp), defaultGRPCReceiveLimit)
}
