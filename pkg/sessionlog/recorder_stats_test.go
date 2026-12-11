package sessionlog

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lush/blowball/pkg/model"
)

func TestRecorderAggregatesTurnStats(t *testing.T) {
	sink := &captureSink{}
	recorder := NewRecorder(testIdentity(), sink)
	input1, output1, total1, cached1 := int64(10), int64(5), int64(15), int64(2)
	input2, output2, total2 := int64(20), int64(7), int64(27)
	complete := true
	incomplete := false

	root := WithScope(t.Context(), Scope{Agent: "Confucius", AgentRunID: "root", RoundNo: 1, StepNo: 1})
	recorder.Record(root, model.SessionLogEvent{
		EventType: model.SessionLogEventLLMResponse, InputTokens: &input1, OutputTokens: &output1,
		TotalTokens: &total1, CacheReadTokens: &cached1, UsageComplete: &complete,
	})
	recorder.Record(root, model.SessionLogEvent{EventType: model.SessionLogEventToolCall})
	recorder.Record(root, model.SessionLogEvent{EventType: model.SessionLogEventToolResult, RequestStatus: model.SessionLogStatusCompleted})

	root = WithScope(root, Scope{Agent: "Confucius", AgentRunID: "root", RoundNo: 2, StepNo: 3})
	recorder.Record(root, model.SessionLogEvent{
		EventType: model.SessionLogEventLLMResponse, InputTokens: &input2, OutputTokens: &output2,
		TotalTokens: &total2, UsageComplete: &incomplete,
	})

	child := WithScope(t.Context(), Scope{Agent: "researcher", AgentRunID: "run-2", ParentRunID: "root", RoundNo: 1, StepNo: 1})
	recorder.Record(child, model.SessionLogEvent{EventType: model.SessionLogEventToolCall})
	recorder.Record(child, model.SessionLogEvent{EventType: model.SessionLogEventToolResult, RequestStatus: model.SessionLogStatusFailed})

	stats := recorder.Stats()
	assert.Equal(t, 3, stats.RoundCount)
	assert.Equal(t, 4, stats.StepCount)
	assert.Equal(t, 2, stats.ToolCallCount)
	assert.Equal(t, 1, stats.ToolSuccessCount)
	assert.Equal(t, int64(30), stats.InputTokens)
	assert.Equal(t, int64(12), stats.OutputTokens)
	assert.Equal(t, int64(42), stats.TotalTokens)
	assert.Equal(t, int64(2), stats.CacheReadTokens)
	assert.True(t, stats.UsageSeen)
	assert.False(t, stats.UsageComplete)
}
