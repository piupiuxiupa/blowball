package model

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionLogEventJSONRoundTrip(t *testing.T) {
	must := require.New(t)
	is := assert.New(t)

	start := time.Date(2026, time.December, 10, 8, 0, 0, 0, time.UTC)
	first := start.Add(time.Second)
	end := start.Add(5 * time.Second)
	round, step := 2, 7
	callSeq := int64(3)
	httpStatus := 200
	durationMS, ttftMS, generationMS := int64(5000), int64(1000), int64(4000)
	throughput := 200.0
	inputTokens, cachedTokens := int64(1000), int64(0)
	outputTokens, reasoningTokens, totalTokens := int64(800), int64(100), int64(1800)
	toolCalls, toolSuccesses := 2, 1
	usageComplete := false
	event := SessionLogEvent{
		SchemaVersion:    SessionLogSchemaVersion,
		EventID:          "9b4a3c7e-83b1-4a7d-9d4f-2f72f0c83f0b",
		EventType:        SessionLogEventLLMResponse,
		EventTime:        end,
		EventSeq:         42,
		UserID:           "user-1",
		SessionID:        "session-1",
		TraceID:          "trace-1",
		Source:           SessionSourceInteractive,
		Agent:            "Confucius",
		AgentRunID:       "root",
		ParentRunID:      "parent-1",
		RoundNo:          &round,
		StepNo:           &step,
		CallSeq:          &callSeq,
		CallID:           "call-1",
		ToolCallID:       "tool-1",
		ToolName:         "xizhi_read_file",
		Purpose:          SessionLogPurposeMain,
		RequestStatus:    SessionLogStatusCompleted,
		FinishReason:     "tool_calls",
		HTTPStatus:       &httpStatus,
		Model:            "gpt-5",
		Protocol:         "chat_completions",
		ReasoningEffort:  "high",
		OutputFormat:     "markdown",
		ConfigJSON:       `{"max_completion_tokens":16384}`,
		StartTime:        &start,
		FirstOutputTime:  &first,
		EndTime:          &end,
		DurationMS:       &durationMS,
		TTFTMS:           &ttftMS,
		GenerationMS:     &generationMS,
		TokensPerSecond:  &throughput,
		InputTokens:      &inputTokens,
		CacheReadTokens:  &cachedTokens,
		OutputTokens:     &outputTokens,
		ReasoningTokens:  &reasoningTokens,
		TotalTokens:      &totalTokens,
		ToolCallCount:    &toolCalls,
		ToolSuccessCount: &toolSuccesses,
		UsageComplete:    &usageComplete,
		Content:          "完整回答",
		RequestJSON:      `{"messages":[]}`,
		ResponseJSON:     `{"choices":[]}`,
		ToolInputJSON:    `{"path":"a.txt"}`,
		ToolOutput:       "完整工具结果",
		PayloadJSON:      `{"source":"memory_recall"}`,
		ErrorMessage:     "",
	}

	raw, err := json.Marshal(event)
	must.NoError(err)
	is.Contains(string(raw), `"cache_read_tokens":0`)
	is.Contains(string(raw), `"usage_complete":false`)

	var decoded SessionLogEvent
	must.NoError(json.Unmarshal(raw, &decoded))
	is.Equal(event, decoded)
	must.NoError(decoded.Validate())
}

func TestSessionLogEventValidateRequiredFields(t *testing.T) {
	valid := SessionLogEvent{
		SchemaVersion: SessionLogSchemaVersion,
		EventID:       "event-1",
		EventType:     SessionLogEventTurnStarted,
		EventTime:     time.Date(2026, time.December, 10, 8, 0, 0, 0, time.UTC),
		EventSeq:      1,
		UserID:        "user-1",
		SessionID:     "session-1",
		TraceID:       "trace-1",
		Source:        SessionSourceInteractive,
	}
	tests := []struct {
		name    string
		mutate  func(*SessionLogEvent)
		wantErr string
	}{
		{name: "schema version", mutate: func(e *SessionLogEvent) { e.SchemaVersion = 0 }, wantErr: "schema_version"},
		{name: "event id", mutate: func(e *SessionLogEvent) { e.EventID = "" }, wantErr: "event_id"},
		{name: "event type", mutate: func(e *SessionLogEvent) { e.EventType = "" }, wantErr: "event_type"},
		{name: "event time", mutate: func(e *SessionLogEvent) { e.EventTime = time.Time{} }, wantErr: "event_time"},
		{name: "event sequence", mutate: func(e *SessionLogEvent) { e.EventSeq = 0 }, wantErr: "event_seq"},
		{name: "user id", mutate: func(e *SessionLogEvent) { e.UserID = "" }, wantErr: "user_id"},
		{name: "session id", mutate: func(e *SessionLogEvent) { e.SessionID = "" }, wantErr: "session_id"},
		{name: "trace id", mutate: func(e *SessionLogEvent) { e.TraceID = "" }, wantErr: "trace_id"},
		{name: "source", mutate: func(e *SessionLogEvent) { e.Source = "" }, wantErr: "source"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			event := valid
			tt.mutate(&event)
			err := event.Validate()
			assert.ErrorContains(t, err, tt.wantErr)
		})
	}
}
