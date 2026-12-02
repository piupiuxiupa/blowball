package rpc

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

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
