package model

import (
	"fmt"
	"time"
)

// SessionLogSchemaVersion is the canonical session audit event contract version.
const SessionLogSchemaVersion = 1

// SessionLogEventType identifies one semantic event in a session audit trail.
type SessionLogEventType string

const (
	SessionLogEventTurnStarted      SessionLogEventType = "turn_started"
	SessionLogEventTurnFinished     SessionLogEventType = "turn_finished"
	SessionLogEventUserMessage      SessionLogEventType = "user_message"
	SessionLogEventContextInjected  SessionLogEventType = "context_injected"
	SessionLogEventContextCompacted SessionLogEventType = "context_compacted"
	SessionLogEventLLMRequest       SessionLogEventType = "llm_request"
	SessionLogEventLLMResponse      SessionLogEventType = "llm_response"
	SessionLogEventLLMError         SessionLogEventType = "llm_error"
	SessionLogEventToolCall         SessionLogEventType = "tool_call"
	SessionLogEventToolResult       SessionLogEventType = "tool_result"
)

// SessionLogPurpose classifies main and internal LLM calls without changing
// their business persistence or client-event behavior.
type SessionLogPurpose string

const (
	SessionLogPurposeMain               SessionLogPurpose = "main"
	SessionLogPurposeRetry              SessionLogPurpose = "retry"
	SessionLogPurposeLengthContinuation SessionLogPurpose = "length_continuation"
	SessionLogPurposeRoundCapWrapUp     SessionLogPurpose = "round_cap_wrap_up"
	SessionLogPurposeCompaction         SessionLogPurpose = "compaction"
	SessionLogPurposeTitle              SessionLogPurpose = "title"
	SessionLogPurposeArtifactIntent     SessionLogPurpose = "artifact_intent"
	SessionLogPurposeFollowUps          SessionLogPurpose = "follow_ups"
	SessionLogPurposeWebfetchDigest     SessionLogPurpose = "webfetch_digest"
	SessionLogPurposeCitationReview     SessionLogPurpose = "citation_review"
	SessionLogPurposeUnspecified        SessionLogPurpose = "unspecified"
)

// SessionLogRequestStatus is the transport/execution status of a turn, LLM call,
// or tool invocation. FinishReason remains a separate provider-owned field.
type SessionLogRequestStatus string

const (
	SessionLogStatusCompleted SessionLogRequestStatus = "completed"
	SessionLogStatusFailed    SessionLogRequestStatus = "failed"
	SessionLogStatusCancelled SessionLogRequestStatus = "cancelled"
	SessionLogStatusTimeout   SessionLogRequestStatus = "timeout"
)

// SessionLogEvent is the backend-neutral session audit record. Pointer metrics
// preserve the difference between an observed zero and a provider omission.
// Full-text fields are never truncated by the audit contract.
type SessionLogEvent struct {
	SchemaVersion int                 `json:"schema_version"`
	EventID       string              `json:"event_id"`
	EventType     SessionLogEventType `json:"event_type"`
	EventTime     time.Time           `json:"event_time"`
	EventSeq      uint64              `json:"event_seq"`
	UserID        string              `json:"user_id"`
	SessionID     string              `json:"session_id"`
	TraceID       string              `json:"trace_id"`
	Source        SessionSource       `json:"source"`

	Agent       string            `json:"agent,omitempty"`
	AgentRunID  string            `json:"agent_run_id,omitempty"`
	ParentRunID string            `json:"parent_run_id,omitempty"`
	RoundNo     *int              `json:"round_no,omitempty"`
	StepNo      *int              `json:"step_no,omitempty"`
	CallSeq     *int64            `json:"call_seq,omitempty"`
	CallID      string            `json:"call_id,omitempty"`
	ToolCallID  string            `json:"tool_call_id,omitempty"`
	ToolName    string            `json:"tool_name,omitempty"`
	Purpose     SessionLogPurpose `json:"purpose,omitempty"`

	RequestStatus   SessionLogRequestStatus `json:"request_status,omitempty"`
	FinishReason    string                  `json:"finish_reason,omitempty"`
	HTTPStatus      *int                    `json:"http_status,omitempty"`
	Model           string                  `json:"model,omitempty"`
	Protocol        string                  `json:"protocol,omitempty"`
	ReasoningEffort string                  `json:"reasoning_effort,omitempty"`
	OutputFormat    string                  `json:"output_format,omitempty"`
	ConfigJSON      string                  `json:"config_json,omitempty"`

	StartTime       *time.Time `json:"start_time,omitempty"`
	FirstOutputTime *time.Time `json:"first_output_time,omitempty"`
	EndTime         *time.Time `json:"end_time,omitempty"`
	DurationMS      *int64     `json:"duration_ms,omitempty"`
	TTFTMS          *int64     `json:"ttft_ms,omitempty"`
	GenerationMS    *int64     `json:"generation_ms,omitempty"`
	TokensPerSecond *float64   `json:"tokens_per_second,omitempty"`

	InputTokens      *int64 `json:"input_tokens,omitempty"`
	CacheReadTokens  *int64 `json:"cache_read_tokens,omitempty"`
	OutputTokens     *int64 `json:"output_tokens,omitempty"`
	ReasoningTokens  *int64 `json:"reasoning_tokens,omitempty"`
	TotalTokens      *int64 `json:"total_tokens,omitempty"`
	ToolCallCount    *int   `json:"tool_call_count,omitempty"`
	ToolSuccessCount *int   `json:"tool_success_count,omitempty"`
	UsageComplete    *bool  `json:"usage_complete,omitempty"`

	Content       string `json:"content,omitempty"`
	RequestJSON   string `json:"request_json,omitempty"`
	ResponseJSON  string `json:"response_json,omitempty"`
	ToolInputJSON string `json:"tool_input_json,omitempty"`
	ToolOutput    string `json:"tool_output,omitempty"`
	PayloadJSON   string `json:"payload_json,omitempty"`
	ErrorMessage  string `json:"error_message,omitempty"`
}

// Validate rejects records that cannot be attributed or ordered. It does not
// inspect full-text payloads, so logging validation never alters their content.
func (e SessionLogEvent) Validate() error {
	if e.SchemaVersion != SessionLogSchemaVersion {
		return fmt.Errorf("session log: unsupported schema_version %d", e.SchemaVersion)
	}
	required := []struct {
		name  string
		value string
	}{
		{name: "event_id", value: e.EventID},
		{name: "event_type", value: string(e.EventType)},
		{name: "user_id", value: e.UserID},
		{name: "session_id", value: e.SessionID},
		{name: "trace_id", value: e.TraceID},
	}
	for _, field := range required {
		if field.value == "" {
			return fmt.Errorf("session log: %s must be non-empty", field.name)
		}
	}
	if e.EventTime.IsZero() {
		return fmt.Errorf("session log: event_time must be set")
	}
	if e.EventSeq == 0 {
		return fmt.Errorf("session log: event_seq must be positive")
	}
	if !e.Source.Valid() {
		return fmt.Errorf("session log: source %q is invalid", e.Source)
	}
	return nil
}
