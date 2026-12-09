package stream

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEventConstructors verifies each helper constructor produces the correct
// Type/Agent/Content/Meta fields.
func TestEventConstructors(t *testing.T) {
	t.Run("TokenEvent", func(t *testing.T) {
		e := TokenEvent(AgentConfucius, "hello")
		assert.Equal(t, EventToken, e.Type)
		assert.Equal(t, AgentConfucius, e.Agent)
		assert.Equal(t, "hello", e.Content)
		assert.Nil(t, e.Meta)
	})

	t.Run("AgentStartEvent", func(t *testing.T) {
		e := AgentStartEvent(AgentChongzhi)
		assert.Equal(t, EventAgentStart, e.Type)
		assert.Equal(t, AgentChongzhi, e.Agent)
		assert.Empty(t, e.Content)
		assert.Nil(t, e.Meta)
	})

	t.Run("AgentEndEvent", func(t *testing.T) {
		e := AgentEndEvent(AgentLiang)
		assert.Equal(t, EventAgentEnd, e.Type)
		assert.Equal(t, AgentLiang, e.Agent)
		assert.Empty(t, e.Content)
		assert.Nil(t, e.Meta)
	})

	t.Run("AgentErrorEvent", func(t *testing.T) {
		e := AgentErrorEvent(AgentChongzhi, "boom", "E_TIMEOUT")
		assert.Equal(t, EventAgentError, e.Type)
		assert.Equal(t, AgentChongzhi, e.Agent)
		assert.Equal(t, "boom", e.Content)
		require.NotNil(t, e.Meta)
		assert.Equal(t, "E_TIMEOUT", e.Meta[MetaCode])
	})

	t.Run("ToolCallEvent", func(t *testing.T) {
		args := map[string]any{"path": "/a/b", "mode": "rw"}
		e := ToolCallEvent(AgentConfucius, "tc-1", "read_file", args)
		assert.Equal(t, EventToolCall, e.Type)
		assert.Equal(t, AgentConfucius, e.Agent)
		assert.Equal(t, "read_file", e.Content)
		require.NotNil(t, e.Meta)
		assert.Equal(t, "tc-1", e.Meta[MetaToolCallID])

		// args stored as json.RawMessage so it serializes inline as a nested object.
		raw, ok := e.Meta[MetaArgs].(json.RawMessage)
		require.True(t, ok, "args should be json.RawMessage, got %T", e.Meta[MetaArgs])
		var got map[string]any
		require.NoError(t, json.Unmarshal(raw, &got))
		assert.Equal(t, "/a/b", got["path"])
		assert.Equal(t, "rw", got["mode"])
	})

	t.Run("ToolCallEvent raw arguments preserve bytes", func(t *testing.T) {
		raw := json.RawMessage(`{ "nested": { "a": 1,  "b": [2, 3] }, "text": "x" }`)
		e := ToolCallEvent(AgentConfucius, "tc-raw", "mcp_call", raw)

		got, ok := e.Meta[MetaArgs].(json.RawMessage)
		require.True(t, ok, "raw args should stay json.RawMessage, got %T", e.Meta[MetaArgs])
		assert.Equal(t, string(raw), string(got),
			"provider-authored argument bytes must not be compacted before persistence")
	})

	t.Run("ToolCallEvent nil args", func(t *testing.T) {
		e := ToolCallEvent(AgentConfucius, "tc-nil", "noop", nil)
		require.NotNil(t, e.Meta)
		assert.Equal(t, "tc-nil", e.Meta[MetaToolCallID])
		_, present := e.Meta[MetaArgs]
		assert.False(t, present, "nil args must not populate Meta[args]")
	})

	t.Run("PlanUpdatedEvent", func(t *testing.T) {
		planJSON := `{"revision":3,"steps":[{"step":"verify","status":"completed"}]}`
		e := PlanUpdatedEvent(AgentConfucius, planJSON, 3)
		assert.Equal(t, EventPlanUpdated, e.Type)
		assert.Equal(t, AgentConfucius, e.Agent)
		assert.Equal(t, planJSON, e.Content)
		require.NotNil(t, e.Meta)
		assert.Equal(t, 3, e.Meta[MetaRevision])
		assert.NotContains(t, e.Meta, MetaParentToolCallID)
		assert.NotContains(t, e.Meta, MetaAgentInstanceID)
	})

	t.Run("ClarificationEvent", func(t *testing.T) {
		e := ClarificationEvent(AgentConfucius, "tc-clarify", "Which range?", []string{"7 days", "30 days"})
		assert.Equal(t, EventClarification, e.Type)
		assert.Equal(t, AgentConfucius, e.Agent)
		assert.Equal(t, `{"question":"Which range?","options":["7 days","30 days"]}`, e.Content)
		require.NotNil(t, e.Meta)
		assert.Equal(t, "tc-clarify", e.Meta[MetaToolCallID])
	})

	t.Run("FollowUpsEvent", func(t *testing.T) {
		e := FollowUpsEvent(AgentConfucius, []string{"Show details?", "Compare ranges?"})
		assert.Equal(t, EventFollowUps, e.Type)
		assert.Equal(t, AgentConfucius, e.Agent)
		assert.Equal(t, `{"questions":["Show details?","Compare ranges?"]}`, e.Content)
		assert.Nil(t, e.Meta)
	})

	t.Run("DoneEvent with usage", func(t *testing.T) {
		usage := map[string]any{
			"total_tokens": 1234,
			"agents": map[string]any{
				AgentConfucius: map[string]any{"prompt": 100, "completion": 200},
			},
		}
		e := DoneEvent(usage)
		assert.Equal(t, EventDone, e.Type)
		assert.Empty(t, e.Agent)
		require.NotNil(t, e.Meta)
		assert.Equal(t, usage, e.Meta[MetaUsage])
	})

	t.Run("DoneEvent nil usage", func(t *testing.T) {
		e := DoneEvent(nil)
		assert.Equal(t, EventDone, e.Type)
		require.NotNil(t, e.Meta)
		_, present := e.Meta[MetaUsage]
		assert.False(t, present)
	})
}

// TestStreamEvent_JSONShape pins the JSON shape that handlers/frontends depend
// on so a future refactor cannot silently rename fields.
func TestStreamEvent_JSONShape(t *testing.T) {
	e := StreamEvent{
		Type:    EventToken,
		Agent:   AgentConfucius,
		Content: "hi",
		Meta:    map[string]any{"k": "v"},
	}
	b, err := json.Marshal(e)
	require.NoError(t, err)

	var got map[string]any
	require.NoError(t, json.Unmarshal(b, &got))
	assert.Equal(t, EventToken, got["type"])
	assert.Equal(t, AgentConfucius, got["agent"])
	assert.Equal(t, "hi", got["content"])
	assert.Equal(t, "v", got["meta"].(map[string]any)["k"])
}

// TestStreamEvent_OmitEmptyMeta ensures events with nil Meta do not serialize a
// "meta": null field — keeping payloads compact for the high-frequency token case.
func TestStreamEvent_OmitEmptyMeta(t *testing.T) {
	e := TokenEvent(AgentConfucius, "x")
	b, err := json.Marshal(e)
	require.NoError(t, err)

	var got map[string]any
	require.NoError(t, json.Unmarshal(b, &got))
	_, present := got["meta"]
	assert.False(t, present, "nil meta should be omitted from JSON")
}

// TestInternalEventFlag verifies the internal-event flag helpers: MarkInternal
// sets MetaInternal without mutating a caller-shared Meta map, IsInternal reads
// it back only from flagged events, and the flag survives the JSON round trip a
// resumed run event log delivers.
func TestInternalEventFlag(t *testing.T) {
	t.Run("mark copies a populated meta", func(t *testing.T) {
		shared := map[string]any{MetaToolCallID: "c1"}
		marked := MarkInternal(StreamEvent{Type: EventToolCall, Meta: shared})
		assert.True(t, IsInternal(marked))
		assert.Equal(t, true, marked.Meta[MetaInternal])
		assert.NotContains(t, shared, MetaInternal, "the caller's map must not be mutated")
	})

	t.Run("unflagged events are not internal", func(t *testing.T) {
		assert.False(t, IsInternal(TokenEvent(AgentConfucius, "x")))
		assert.False(t, IsInternal(ToolResultEvent(AgentConfucius, "c1", "recorded")))
	})

	t.Run("flag survives the event log round trip", func(t *testing.T) {
		raw, err := json.Marshal(MarkInternal(ToolResultEvent(AgentConfucius, "c1", "recorded")))
		require.NoError(t, err)
		var replayed StreamEvent
		require.NoError(t, json.Unmarshal(raw, &replayed))
		assert.True(t, IsInternal(replayed))
	})
}
