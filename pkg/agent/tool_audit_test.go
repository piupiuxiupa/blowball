package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/sessionlog"
	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool"
)

func newToolAuditRegistry(t *testing.T) *tool.Registry {
	t.Helper()
	registry := tool.NewRegistry()
	require.NoError(t, registry.Register(&tool.ToolSpec{
		Name: "echo",
		Execute: func(_ context.Context, args json.RawMessage) (any, error) {
			return map[string]any{"args": args, "full": strings.Repeat("完整结果", 10000)}, nil
		},
	}))
	require.NoError(t, registry.Register(&tool.ToolSpec{
		Name: "fail",
		Execute: func(context.Context, json.RawMessage) (any, error) {
			return nil, errors.New("full tool failure")
		},
	}))
	registry.SetTimeouts(map[string]time.Duration{"slow": 20 * time.Millisecond})
	require.NoError(t, registry.Register(&tool.ToolSpec{
		Name: "slow",
		Execute: func(ctx context.Context, _ json.RawMessage) (any, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}))
	return registry
}

func TestDispatchOneSessionAuditFullResult(t *testing.T) {
	registry := newToolAuditRegistry(t)
	c := &Confucius{toolRegistry: registry}
	ctx, sink := withSessionRecorder(t.Context())
	ctx = sessionlog.WithScope(ctx, sessionlog.Scope{Agent: "Confucius", AgentRunID: "root", RoundNo: 2, StepNo: 3})
	hub := stream.NewHub(16)
	defer hub.Close()
	args := `{"text":"hello"}`

	result := c.dispatchOne(ctx, ToolCall{ID: "call-1", Function: ToolCallFunction{Name: "echo", Arguments: args}}, hub, nil)
	assert.False(t, result.isError)

	events := sink.Events()
	require.Len(t, events, 2)
	call, outcome := events[0], events[1]
	assert.Equal(t, model.SessionLogEventToolCall, call.EventType)
	assert.Equal(t, "call-1", call.ToolCallID)
	assert.Equal(t, "echo", call.ToolName)
	assert.JSONEq(t, args, call.ToolInputJSON)
	require.NotNil(t, call.StartTime)
	assert.Equal(t, model.SessionLogEventToolResult, outcome.EventType)
	assert.Equal(t, model.SessionLogStatusCompleted, outcome.RequestStatus)
	assert.Contains(t, outcome.ToolOutput, strings.Repeat("完整结果", 10000))
	assert.Contains(t, outcome.ToolOutput, `"text":"hello"`)
	require.NotNil(t, outcome.DurationMS)
	require.NotNil(t, outcome.EndTime)
	require.NotNil(t, outcome.RoundNo)
	assert.Equal(t, 2, *outcome.RoundNo)
}

func TestDispatchOneSessionAuditErrorsAndTimeout(t *testing.T) {
	tests := []struct {
		name       string
		tool       string
		wantStatus model.SessionLogRequestStatus
		wantText   string
	}{
		{name: "unknown tool", tool: "missing", wantStatus: model.SessionLogStatusFailed, wantText: "unknown tool"},
		{name: "execution failure", tool: "fail", wantStatus: model.SessionLogStatusFailed, wantText: "full tool failure"},
		{name: "timeout", tool: "slow", wantStatus: model.SessionLogStatusTimeout, wantText: "deadline exceeded"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Confucius{toolRegistry: newToolAuditRegistry(t)}
			ctx, sink := withSessionRecorder(t.Context())
			hub := stream.NewHub(16)
			defer hub.Close()

			result := c.dispatchOne(ctx, ToolCall{ID: "call-1", Function: ToolCallFunction{Name: tt.tool, Arguments: "{}"}}, hub, nil)
			assert.True(t, result.isError)
			events := sink.Events()
			require.Len(t, events, 2)
			outcome := events[1]
			assert.Equal(t, tt.wantStatus, outcome.RequestStatus)
			assert.Contains(t, outcome.ToolOutput, tt.wantText)
			assert.Equal(t, outcome.ToolOutput, outcome.ErrorMessage)
		})
	}
}

func TestSubAgentDispatchOneSessionAuditUnknownTool(t *testing.T) {
	s := &SubAgent{spec: SubAgentSpec{InstanceID: "child-1", ParentInstanceID: "root"}, toolRegistry: tool.NewRegistry()}
	ctx, sink := withSessionRecorder(t.Context())
	ctx = sessionlog.WithScope(ctx, sessionlog.Scope{Agent: "researcher", AgentRunID: "child-1", ParentRunID: "root"})
	hub := stream.NewHub(16)
	defer hub.Close()

	result := s.dispatchOne(ctx, ToolCall{ID: "call-1", Function: ToolCallFunction{Name: UpdatePlanTool, Arguments: "{}"}}, hub)
	assert.True(t, result.isError)
	events := sink.Events()
	require.Len(t, events, 2)
	assert.Equal(t, "child-1", events[0].AgentRunID)
	assert.Equal(t, "root", events[0].ParentRunID)
	assert.Equal(t, model.SessionLogStatusFailed, events[1].RequestStatus)
	assert.Contains(t, events[1].ToolOutput, "restricted to Confucius")
}

func TestSubAgentDispatchOneSessionAuditRegistryTimeout(t *testing.T) {
	s := &SubAgent{spec: SubAgentSpec{InstanceID: "child-1", ParentInstanceID: "root"}, toolRegistry: newToolAuditRegistry(t)}
	ctx, sink := withSessionRecorder(t.Context())
	hub := stream.NewHub(16)
	defer hub.Close()

	result := s.dispatchOne(ctx, ToolCall{ID: "call-slow", Function: ToolCallFunction{Name: "slow", Arguments: "{}"}}, hub)
	assert.True(t, result.isError)
	events := sink.Events()
	require.Len(t, events, 2)
	assert.Equal(t, model.SessionLogEventToolResult, events[1].EventType)
	assert.Equal(t, model.SessionLogStatusTimeout, events[1].RequestStatus)
	assert.Contains(t, events[1].ToolOutput, "deadline exceeded")
}

func TestParallelDispatchSessionAuditKeepsCallIdentity(t *testing.T) {
	registry := tool.NewRegistry()
	var mu sync.Mutex
	started := make(map[string]time.Time)
	for _, name := range []string{"a", "b"} {
		require.NoError(t, registry.Register(&tool.ToolSpec{Name: name, Execute: func(context.Context, json.RawMessage) (any, error) {
			mu.Lock()
			started[name] = time.Now()
			mu.Unlock()
			time.Sleep(20 * time.Millisecond)
			return map[string]string{"tool": name}, nil
		}}))
	}
	c := &Confucius{toolRegistry: registry}
	ctx, sink := withSessionRecorder(t.Context())
	hub := stream.NewHub(32)
	defer hub.Close()
	calls := []ToolCall{
		{ID: "call-a", Function: ToolCallFunction{Name: "a", Arguments: `{"a":1}`}},
		{ID: "call-b", Function: ToolCallFunction{Name: "b", Arguments: `{"b":2}`}},
	}

	results := c.dispatchToolCalls(ctx, calls, hub, nil, 2)
	require.Len(t, results, 2)
	events := sink.Events()
	require.Len(t, events, 4)
	seen := make(map[string]bool)
	for _, event := range events {
		if event.EventType != model.SessionLogEventToolResult {
			continue
		}
		seen[event.ToolCallID] = true
		assert.Equal(t, model.SessionLogStatusCompleted, event.RequestStatus)
		assert.Contains(t, event.ToolOutput, event.ToolName)
	}
	assert.Equal(t, map[string]bool{"call-a": true, "call-b": true}, seen)
}
