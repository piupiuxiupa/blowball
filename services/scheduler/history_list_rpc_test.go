package scheduler_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	schedulerv1 "github.com/lush/blowball/api/gen/go/scheduler/v1"
	"github.com/lush/blowball/pkg/handler"
	"github.com/lush/blowball/pkg/middleware"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/rpcx"
	"github.com/lush/blowball/pkg/schedule"
	"github.com/lush/blowball/pkg/scheduledcontrol"
	schedulerpc "github.com/lush/blowball/services/scheduler/internal/rpc"
	"github.com/lush/blowball/services/scheduler/internal/task"
)

func TestHistoryListRPCAndAPI(t *testing.T) {
	schedStore, _ := setupIntegration(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	base := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

	for _, fixture := range []struct {
		id     string
		owner  string
		create time.Time
		update time.Time
	}{
		{id: "task-a", owner: "user-1", create: base, update: base.Add(4 * time.Hour)},
		{id: "task-b", owner: "user-1", create: base.Add(3 * time.Hour), update: base.Add(3 * time.Hour)},
		{id: "task-c", owner: "user-1", create: base.Add(2 * time.Hour), update: base.Add(2 * time.Hour)},
		{id: "task-other", owner: "user-2", create: base.Add(5 * time.Hour), update: base.Add(5 * time.Hour)},
	} {
		row := &model.ScheduledTask{TaskID: fixture.id, UserID: fixture.owner, Name: fixture.id, Prompt: "do it",
			SessionMode: model.ScheduledSessionNew, Enabled: true, Revision: 1}
		row.SetSchedule(schedule.Rule{Type: schedule.TypeCron, Expression: "* * * * *", Timezone: "UTC"})
		require.NoError(t, schedStore.CreateTask(ctx, row))
		_, err := schedStore.DB().ExecContext(ctx, `UPDATE scheduled_tasks SET create_time = ?, update_time = ? WHERE task_id = ?`, fixture.create, fixture.update, fixture.id)
		require.NoError(t, err)
	}
	for _, fixture := range []struct {
		id        string
		owner     string
		scheduled time.Time
	}{
		{id: "a", owner: "user-1", scheduled: base},
		{id: "b", owner: "user-1", scheduled: base.Add(time.Hour)},
		{id: "c", owner: "user-1", scheduled: base.Add(2 * time.Hour)},
		{id: "other", owner: "user-2", scheduled: base.Add(3 * time.Hour)},
	} {
		_, err := schedStore.DB().ExecContext(ctx, `INSERT INTO scheduled_task_runs
			(occurrence_id, task_id, user_id, revision, snapshot_json, scheduled_for, run_id, session_id, session_mode, status)
			VALUES (?, 'task-a', ?, 1, '{}', ?, ?, ?, 'new', 'succeeded')`,
			"occ-"+fixture.id, fixture.owner, fixture.scheduled, "run-"+fixture.id, "session-"+fixture.id)
		require.NoError(t, err)
	}

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	schedulerv1.RegisterSchedulerServiceServer(server, schedulerpc.NewServer(task.New(schedStore, nil, 5000), nil))
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		assert.NoError(t, listener.Close())
		<-serveDone
	})
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close()) })
	client := schedulerv1.NewSchedulerServiceClient(conn)

	legacy, err := client.ListTasks(ctx, &schedulerv1.ListTasksRequest{Actor: &schedulerv1.Actor{UserId: "user-1"}, Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, int64(3), legacy.GetCount())
	require.Len(t, legacy.GetTasks(), 1)
	assert.Equal(t, "task-b", legacy.GetTasks()[0].GetTaskId())

	filtered, err := client.ListTasks(ctx, &schedulerv1.ListTasksRequest{
		Actor: &schedulerv1.Actor{UserId: "user-1"}, Limit: 1,
		TimeField: "create_time", StartTime: timestamppb.New(base.Add(time.Hour)), EndTime: timestamppb.New(base.Add(4 * time.Hour)),
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), filtered.GetCount())
	require.Len(t, filtered.GetTasks(), 1)
	assert.Equal(t, "task-b", filtered.GetTasks()[0].GetTaskId())

	empty, err := client.ListTasks(ctx, &schedulerv1.ListTasksRequest{
		Actor: &schedulerv1.Actor{UserId: "user-1"}, Limit: 1, Offset: 2,
		TimeField: "create_time", StartTime: timestamppb.New(base.Add(time.Hour)), EndTime: timestamppb.New(base.Add(4 * time.Hour)),
	})
	require.NoError(t, err)
	assert.Empty(t, empty.GetTasks())
	assert.Equal(t, int64(2), empty.GetCount())

	legacyRuns, err := client.ListOccurrences(ctx, &schedulerv1.ListOccurrencesRequest{Actor: &schedulerv1.Actor{UserId: "user-1"}, TaskId: "task-a", Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, int64(3), legacyRuns.GetCount())
	require.Len(t, legacyRuns.GetOccurrences(), 1)
	assert.Equal(t, "occ-c", legacyRuns.GetOccurrences()[0].GetOccurrenceId())

	filteredRuns, err := client.ListOccurrences(ctx, &schedulerv1.ListOccurrencesRequest{
		Actor: &schedulerv1.Actor{UserId: "user-1"}, TaskId: "task-a", Limit: 2,
		StartTime: timestamppb.New(base), EndTime: timestamppb.New(base.Add(2 * time.Hour)),
	})
	require.NoError(t, err)
	assert.Equal(t, int64(2), filteredRuns.GetCount())
	require.Len(t, filteredRuns.GetOccurrences(), 2)
	assert.Equal(t, "occ-b", filteredRuns.GetOccurrences()[0].GetOccurrenceId())
	assert.Equal(t, "occ-a", filteredRuns.GetOccurrences()[1].GetOccurrenceId())

	_, err = client.ListTasks(ctx, &schedulerv1.ListTasksRequest{Actor: &schedulerv1.Actor{UserId: "user-1"}, TimeField: "scheduled_for"})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	invalidField, ok := rpcx.AsError(rpcx.FromStatus(err))
	require.True(t, ok)
	assert.Equal(t, rpcx.CodeInvalidTimeField, invalidField.Code)
	statusCode, code, _ := rpcx.HTTPStatus(rpcx.FromStatus(err))
	assert.Equal(t, http.StatusBadRequest, statusCode)
	assert.Equal(t, rpcx.CodeInvalidTimeField, code)

	_, err = client.ListOccurrences(ctx, &schedulerv1.ListOccurrencesRequest{
		Actor: &schedulerv1.Actor{UserId: "user-1"}, TaskId: "task-a", StartTime: &timestamppb.Timestamp{Seconds: 253402300800},
	})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	domain, ok := rpcx.AsError(rpcx.FromStatus(err))
	require.True(t, ok)
	assert.Equal(t, rpcx.CodeInvalidTimeRange, domain.Code)

	apiHandler := handler.NewScheduledTaskHandler(scheduledcontrol.NewSchedulerManagementClient(client), "model-default")
	engine := gin.New()
	engine.Use(func(c *gin.Context) { c.Set(middleware.UserIDKey, "user-1"); c.Next() })
	engine.GET("/api/v1/scheduled-tasks", apiHandler.List)
	engine.GET("/api/v1/scheduled-tasks/:task_id/runs", apiHandler.Runs)

	unauthenticated := gin.New()
	unauthenticated.Use(middleware.AuthMiddleware("history-list-test-secret"))
	unauthenticated.GET("/api/v1/scheduled-tasks", apiHandler.List)
	unauthenticated.GET("/api/v1/scheduled-tasks/:task_id/runs", apiHandler.Runs)
	for _, target := range []string{"/api/v1/scheduled-tasks", "/api/v1/scheduled-tasks/task-a/runs"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		w := httptest.NewRecorder()
		unauthenticated.ServeHTTP(w, req)
		require.Equal(t, http.StatusUnauthorized, w.Code, target)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/scheduled-tasks?time_field=update_time&start_time=2026-01-01T09:00:00%2B08:00&end_time=2026-01-01T12:00:00%2B08:00&limit=1", nil)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var taskBody struct {
		Tasks []struct {
			TaskID string `json:"task_id"`
		} `json:"tasks"`
		Count int64 `json:"count"`
		Limit int   `json:"limit"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &taskBody))
	require.Len(t, taskBody.Tasks, 1)
	assert.Equal(t, "task-b", taskBody.Tasks[0].TaskID)
	assert.Equal(t, int64(2), taskBody.Count)
	assert.Equal(t, 1, taskBody.Limit)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/scheduled-tasks/task-a/runs?start_time=2026-01-01T08:00:00%2B08:00&end_time=2026-01-01T10:00:00%2B08:00&limit=1&offset=2", nil)
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var runBody struct {
		Runs   []any `json:"runs"`
		Count  int64 `json:"count"`
		Offset int   `json:"offset"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &runBody))
	assert.NotNil(t, runBody.Runs)
	assert.Empty(t, runBody.Runs)
	assert.Equal(t, int64(2), runBody.Count)
	assert.Equal(t, 2, runBody.Offset)
}
