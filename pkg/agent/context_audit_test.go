package agent

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/stream"
)

func TestSystemPromptContextAudit(t *testing.T) {
	ctx, sink := withSessionRecorder(t.Context())
	messages := withSystemAudit(ctx, "完整 system prompt", []Message{{Role: "user", Content: "question"}})
	require.Len(t, messages, 2)

	events := sink.Events()
	require.Len(t, events, 1)
	event := events[0]
	assert.Equal(t, model.SessionLogEventContextInjected, event.EventType)
	assert.Equal(t, "完整 system prompt", event.Content)
	var payload struct {
		Source      string `json:"source"`
		Action      string `json:"action"`
		Content     string `json:"content"`
		TargetStart int    `json:"target_start"`
		TargetEnd   int    `json:"target_end"`
	}
	require.NoError(t, json.Unmarshal([]byte(event.PayloadJSON), &payload))
	assert.Equal(t, "system_prompt", payload.Source)
	assert.Equal(t, "prepend", payload.Action)
	assert.Equal(t, "完整 system prompt", payload.Content)
	assert.Zero(t, payload.TargetStart)
	assert.Zero(t, payload.TargetEnd)
}

func TestToolResultContextAudit(t *testing.T) {
	c := &Confucius{toolRegistry: newToolAuditRegistry(t)}
	ctx, sink := withSessionRecorder(t.Context())
	hub := stream.NewHub(16)
	defer hub.Close()
	calls := []ToolCall{{ID: "call-1", Function: ToolCallFunction{Name: "echo", Arguments: `{"text":"hello"}`}}}
	round := []Message{}
	total := Usage{}
	byAgent := map[string]Usage{}
	meta := newTurnMeta()

	c.executeAndRecordToolCalls(ctx, calls, hub, nil, meta, &total, byAgent, &round, 1)
	require.Len(t, round, 1)

	events := sink.Events()
	require.Len(t, events, 3)
	event := events[2]
	assert.Equal(t, model.SessionLogEventContextInjected, event.EventType)
	assert.Contains(t, event.Content, `"text":"hello"`)
	var payload map[string]any
	require.NoError(t, json.Unmarshal([]byte(event.PayloadJSON), &payload))
	assert.Equal(t, "tool_result", payload["source"])
	assert.Equal(t, "append", payload["action"])
	assert.Equal(t, float64(0), payload["target_start"])
	assert.Equal(t, float64(0), payload["target_end"])
	assert.Contains(t, payload["content"], "完整结果")
}

func TestLengthContinuationHiddenInstructionContextAudit(t *testing.T) {
	ctx, sink := withSessionRecorder(t.Context())
	hub := stream.NewHub(16)
	defer hub.Close()
	round := []Message{{Role: "user", Content: "question"}}
	resp := LLMResponse{Content: "partial", FinishReason: "length"}

	scaffoldLengthRound(ctx, hub, "Confucius", &round, resp, nil)
	require.Len(t, round, 3)

	events := sink.Events()
	require.NotEmpty(t, events)
	terminal := events[len(events)-1]
	assert.Equal(t, model.SessionLogEventContextInjected, terminal.EventType)
	assert.Equal(t, lengthContinueInstruction, terminal.Content)
	assert.Contains(t, terminal.PayloadJSON, "hidden_instruction")
	assert.Contains(t, terminal.PayloadJSON, "append")
}
