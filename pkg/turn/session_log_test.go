package turn

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
)

type turnAuditSink struct {
	mu     sync.Mutex
	events []model.SessionLogEvent
}

func (s *turnAuditSink) Append(_ context.Context, event model.SessionLogEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, event)
	return nil
}

func (s *turnAuditSink) Events() []model.SessionLogEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.events)
}

func TestExecutorSessionAuditTurnLifecycle(t *testing.T) {
	executor, _, _ := newExecutorFormatEnv(t)
	sink := &turnAuditSink{}
	executor.sessionSink = sink

	started, err := executor.Start(t.Context(), &Request{
		SessionID: "session-1", UserID: "user-1", RunID: "trace-1",
		Content: "完整用户提问", OutputFormat: OutputFormat("markdown"), CiteSources: true,
		Selection: Selection{Model: "gpt-test", Effort: "high", MaxContextTokens: 200000, MaxCompletionTokens: 4096},
	})
	require.NoError(t, err)
	<-started.TurnDone
	result := <-started.ResultCh
	require.NoError(t, result.Err)

	events := sink.Events()
	require.Len(t, events, 3)
	assert.Equal(t, model.SessionLogEventTurnStarted, events[0].EventType)
	assert.Equal(t, model.SessionLogEventUserMessage, events[1].EventType)
	assert.Equal(t, "完整用户提问", events[1].Content)
	assert.Equal(t, model.SessionLogEventTurnFinished, events[2].EventType)
	assert.Equal(t, model.SessionLogStatusCompleted, events[2].RequestStatus)
	assert.Equal(t, "answer", events[2].Content)
	require.NotNil(t, events[2].ToolCallCount)
	assert.Zero(t, *events[2].ToolCallCount)
	require.NotNil(t, events[2].ToolSuccessCount)
	assert.Zero(t, *events[2].ToolSuccessCount)
	for i, event := range events {
		assert.Equal(t, uint64(i+1), event.EventSeq)
		assert.Equal(t, "user-1", event.UserID)
		assert.Equal(t, "session-1", event.SessionID)
		assert.Equal(t, "trace-1", event.TraceID)
	}
	var config map[string]any
	require.NoError(t, json.Unmarshal([]byte(events[0].ConfigJSON), &config))
	assert.Equal(t, "gpt-test", config["model"])
	assert.Equal(t, "high", config["reasoning_effort"])
	assert.Equal(t, float64(200000), config["max_context_tokens"])
	assert.Equal(t, float64(4096), config["max_completion_tokens"])
	assert.Equal(t, "markdown", config["output_format"])
	assert.Equal(t, true, config["cite_sources"])
}

func TestSessionTurnConfigJSON_ScheduledCiteSourcesDisabled(t *testing.T) {
	raw := sessionTurnConfigJSON(&Request{
		Source: model.SessionSourceScheduled, CiteSources: true,
	}, 128000, time.Hour)
	var config map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &config))
	assert.Equal(t, false, config["cite_sources"])
}

func TestExecutorSessionAuditUsagePresence(t *testing.T) {
	zero := int64(0)
	input, output, total := int64(11), int64(5), int64(16)
	complete, incomplete := true, false
	tests := []struct {
		name         string
		auditEvent   model.SessionLogEvent
		turnErr      error
		wantInput    *int64
		wantCache    *int64
		wantOutput   *int64
		wantTotal    *int64
		wantComplete bool
	}{
		{
			name:         "error without usage leaves every metric missing",
			auditEvent:   model.SessionLogEvent{EventType: model.SessionLogEventLLMError, UsageComplete: &incomplete},
			turnErr:      errors.New("provider failed"),
			wantComplete: false,
		},
		{
			name: "response without cache details leaves only cache missing",
			auditEvent: model.SessionLogEvent{
				EventType: model.SessionLogEventLLMResponse, InputTokens: &input,
				OutputTokens: &output, TotalTokens: &total, UsageComplete: &incomplete,
			},
			wantInput: &input, wantOutput: &output, wantTotal: &total, wantComplete: false,
		},
		{
			name: "reported zero values remain present",
			auditEvent: model.SessionLogEvent{
				EventType: model.SessionLogEventLLMResponse, InputTokens: &zero, CacheReadTokens: &zero,
				OutputTokens: &zero, TotalTokens: &zero, UsageComplete: &complete,
			},
			wantInput: &zero, wantCache: &zero, wantOutput: &zero, wantTotal: &zero, wantComplete: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executor, _, recorder := newExecutorFormatEnv(t)
			sink := &turnAuditSink{}
			executor.sessionSink = sink
			recorder.auditEvents = []model.SessionLogEvent{tt.auditEvent}
			recorder.turnErr = tt.turnErr

			started, err := executor.Start(t.Context(), &Request{
				SessionID: "session-1", UserID: "user-1", RunID: "trace-1", Content: "question",
			})
			require.NoError(t, err)
			<-started.TurnDone
			result := <-started.ResultCh
			if tt.turnErr != nil {
				require.Error(t, result.Err)
			} else {
				require.NoError(t, result.Err)
			}

			events := sink.Events()
			require.Len(t, events, 4)
			terminal := events[3]
			assert.Equal(t, model.SessionLogEventTurnFinished, terminal.EventType)
			assert.Equal(t, tt.wantInput, terminal.InputTokens)
			assert.Equal(t, tt.wantCache, terminal.CacheReadTokens)
			assert.Equal(t, tt.wantOutput, terminal.OutputTokens)
			assert.Equal(t, tt.wantTotal, terminal.TotalTokens)
			require.NotNil(t, terminal.UsageComplete)
			assert.Equal(t, tt.wantComplete, *terminal.UsageComplete)
		})
	}
}

func TestExecutorSessionAuditTerminalStatuses(t *testing.T) {
	tests := []struct {
		name       string
		turnErr    error
		waitCancel bool
		want       model.SessionLogRequestStatus
	}{
		{name: "failed", turnErr: errors.New("provider failed"), want: model.SessionLogStatusFailed},
		{name: "cancelled", turnErr: context.Canceled, want: model.SessionLogStatusCancelled},
		{name: "timeout", waitCancel: true, want: model.SessionLogStatusTimeout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executor, _, recorder := newExecutorFormatEnv(t)
			sink := &turnAuditSink{}
			executor.sessionSink = sink
			if tt.waitCancel {
				executor.SetMaxTurnDuration(20 * time.Millisecond)
				recorder.entered = make(chan struct{})
				recorder.release = make(chan struct{})
				go func() {
					<-recorder.entered
					<-recorder.turnCtx.Done()
					close(recorder.release)
				}()
				recorder.turnErr = context.DeadlineExceeded
			} else {
				recorder.turnErr = tt.turnErr
			}

			started, err := executor.Start(t.Context(), &Request{
				SessionID: "session-1", UserID: "user-1", RunID: "trace-1", Content: "question",
			})
			require.NoError(t, err)
			select {
			case <-started.TurnDone:
			case <-time.After(5 * time.Second):
				t.Fatal("turn did not finish")
			}
			<-started.ResultCh

			events := sink.Events()
			require.Len(t, events, 3)
			terminal := events[2]
			assert.Equal(t, model.SessionLogEventTurnFinished, terminal.EventType)
			assert.Equal(t, tt.want, terminal.RequestStatus)
		})
	}
}
