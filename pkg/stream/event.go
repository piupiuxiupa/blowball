// Package stream provides StreamEvent primitives, a buffered event hub, and an
// SSE writer for streaming agent output to HTTP clients.
//
// Events flow from agents through a *Hub (a buffered channel) and are consumed
// by WriteSSE which serializes them to the SSE wire format. The hub decouples
// producer (agent goroutines) from consumer (the SSE handler).
package stream

import (
	"encoding/json"
	"maps"
)

// Event type values, emitted as StreamEvent.Type and used as the SSE event name.
const (
	EventAgentStart  = "agent_start"
	EventToken       = "token"
	EventReasoning   = "reasoning"
	EventToolCall    = "tool_call"
	EventToolResult  = "tool_result"
	EventPlanUpdated = "plan_updated"
	// EventClarification carries an accepted root clarification payload. It is
	// replayable but never persisted as a separate conversation message.
	EventClarification = "clarification"
	// EventFollowUps carries the latest accepted root follow-up suggestions.
	EventFollowUps  = "follow_ups"
	EventAgentEnd   = "agent_end"
	EventAgentError = "agent_error"
	EventDone       = "done"
	// EventArtifact announces one turn deliverable (turn-artifacts
	// capability): emitted at turn end just before done, one per artifact,
	// with Content carrying the JSON-marshaled ArtifactInfo. Unlike done,
	// artifact events are persisted, so historical messages can re-resolve
	// their deliverables' version_ids.
	EventArtifact = "artifact"
	// EventMessage is a sentinel used for user message rows persisted to the
	// messages table; it is never emitted as an SSE event.
	EventMessage = "message"
	// EventQueued announces that a message was admitted into the session's
	// message queue and is waiting for the running turn to finish
	// (session-message-queue). It is the FIRST event on a queued run's log —
	// written at enqueue time, before the pump starts the turn — so replay
	// and Last-Event-ID resume see the wait as part of the run. Like done it
	// never passes through a hub and is never persisted as a message row.
	EventQueued = "queued"
)

// Agent names. These mirror model.AgentConfucius/AgentChongzhi/AgentLiang but are
// declared locally to avoid an import cycle (model depends on packages that may
// eventually depend on stream). Keep these in sync with internal/model/message.go.
const (
	AgentConfucius = "Confucius"
	AgentChongzhi  = "Chongzhi"
	AgentLiang     = "Liang"
)

// Meta keys used by event constructors.
const (
	MetaArgs       = "args"
	MetaUsage      = "usage"
	MetaCode       = "error_code"
	MetaDetail     = "error_detail"
	MetaToolCallID = "tool_call_id"
	MetaRevision   = "revision"
	// MetaRetry marks a non-terminal agent_error that precedes another attempt.
	MetaRetry = "retry"
	// MetaExpectedExtension and MetaActualExtensions describe an artifact format
	// mismatch without changing the agent_error event type.
	MetaExpectedExtension = "expected_extension"
	MetaActualExtensions  = "actual_extensions"
	// MetaArtifactValidationSkipped is a top-level done.meta fail-open marker.
	MetaArtifactValidationSkipped = "artifact_validation_skipped"
	// MetaAwaitingClarification is a top-level done.meta terminal hint.
	MetaAwaitingClarification = "awaiting_clarification"
	// MetaArtifacts keys the done event's turn-artifact summary
	// ([]ArtifactInfo-shaped objects): a live-stream convenience copy of the
	// turn's artifact events. done is not persisted; the artifact events are
	// the durable record.
	MetaArtifacts = "artifacts"
	// MetaRunID is the Meta key carrying the owning run's id. The drainer
	// stamps it on every hub event; the queued event is appended directly by
	// the enqueue path and stamps it itself.
	MetaRunID = "run_id"
	// MetaQueuePosition carries a queued event's 1-based queue depth at
	// admission time (informational for frontends).
	MetaQueuePosition = "queue_position"
	// MetaInternal marks an event that stays in the run event log — round
	// persistence and transcript reconstruction read it there — but is never
	// written to a client stream. The root-only internal tools set it on their
	// tool_call/tool_result events: the calls are recorded, not shown.
	MetaInternal = "internal"
)

// MarkInternal returns e with MetaInternal set, copying a populated Meta before
// mutation so a caller-shared map is never modified in place.
func MarkInternal(e StreamEvent) StreamEvent {
	if e.Meta == nil {
		e.Meta = map[string]any{MetaInternal: true}
		return e
	}
	meta := make(map[string]any, len(e.Meta)+1)
	maps.Copy(meta, e.Meta)
	meta[MetaInternal] = true
	e.Meta = meta
	return e
}

// IsInternal reports whether e is flagged MetaInternal and must be skipped by
// client-facing stream writers. The flag travels inside the event, so a
// Last-Event-ID resume that begins between a call and its result still
// recognises the result.
func IsInternal(e StreamEvent) bool {
	internal, _ := e.Meta[MetaInternal].(bool)
	return internal
}

// StreamEvent is the unit of data exchanged between agents and the SSE consumer.
// Agents emit events into a *Hub; WriteSSE serializes them as
// "event: <Type>\ndata: <json>\n\n".
type StreamEvent struct {
	Type    string         `json:"type"`
	Agent   string         `json:"agent"`
	Content string         `json:"content"`
	Meta    map[string]any `json:"meta,omitempty"`
}

// QueuedEvent builds the queue-admission announcement (the first event on a
// queued run's log). runID is stamped into Meta here because the event is
// appended to the run log directly by the enqueue path, not through the
// drainer; position is the entry's 1-based queue depth at admission.
func QueuedEvent(runID string, position int) StreamEvent {
	e := StreamEvent{Type: EventQueued, Meta: map[string]any{MetaRunID: runID}}
	if position > 0 {
		e.Meta[MetaQueuePosition] = position
	}
	return e
}

// TokenEvent builds a token streaming event for a single content chunk.
func TokenEvent(agent, content string) StreamEvent {
	return StreamEvent{Type: EventToken, Agent: agent, Content: content}
}

// ReasoningEvent builds a reasoning streaming event for a single reasoning chunk.
func ReasoningEvent(agent, content string) StreamEvent {
	return StreamEvent{Type: EventReasoning, Agent: agent, Content: content}
}

// AgentStartEvent marks the start of an agent's execution. Frontends use this to
// switch UI focus to the named agent.
func AgentStartEvent(agent string) StreamEvent {
	return StreamEvent{Type: EventAgentStart, Agent: agent}
}

// AgentEndEvent marks successful completion of an agent's execution.
func AgentEndEvent(agent string) StreamEvent {
	return StreamEvent{Type: EventAgentEnd, Agent: agent}
}

// AgentErrorEvent reports an agent failure. `code` is a short machine-readable
// error code (placed in Meta[MetaCode]); `message` is the human-readable detail
// carried in Content.
func AgentErrorEvent(agent, message, code string) StreamEvent {
	return StreamEvent{
		Type:    EventAgentError,
		Agent:   agent,
		Content: message,
		Meta:    map[string]any{MetaCode: code},
	}
}

// ToolCallEvent reports that an agent invoked a tool. `toolCallID` correlates
// the call with its result event(s); `args` is marshaled to Meta["args"]; an
// input that is already json.RawMessage is retained verbatim so provider
// argument bytes survive persistence. If marshaling fails the raw value is
// stored under Meta["args_raw"] and the marshal error under Meta["args_error"].
func ToolCallEvent(agent, toolCallID, toolName string, args any) StreamEvent {
	e := StreamEvent{
		Type:    EventToolCall,
		Agent:   agent,
		Content: toolName,
		Meta:    map[string]any{MetaToolCallID: toolCallID},
	}
	if args != nil {
		if raw, ok := args.(json.RawMessage); ok {
			if raw != nil {
				e.Meta[MetaArgs] = raw
			}
			return e
		}
		b, err := json.Marshal(args)
		if err != nil {
			e.Meta[MetaArgs+"_error"] = err.Error()
			e.Meta[MetaArgs+"_raw"] = args
			return e
		}
		// Store as json.RawMessage so it serializes inline rather than as a
		// base64 string, preserving nested object structure for the frontend.
		e.Meta[MetaArgs] = json.RawMessage(b)
	}
	return e
}

// ToolResultEvent reports the outcome of a tool invocation. `toolCallID`
// matches the ID emitted by the preceding ToolCallEvent; `output` is the
// tool's serialized result (or error text) carried in Content.
func ToolResultEvent(agent, toolCallID, output string) StreamEvent {
	return StreamEvent{
		Type:    EventToolResult,
		Agent:   agent,
		Content: output,
		Meta:    map[string]any{MetaToolCallID: toolCallID},
	}
}

// PlanUpdatedEvent reports a host-accepted semantic plan snapshot. Content is
// the complete canonical JSON so event persistence retains the plan even though
// arbitrary Meta keys are not persisted as part of message content.
func PlanUpdatedEvent(agent, planJSON string, revision int) StreamEvent {
	return StreamEvent{
		Type:    EventPlanUpdated,
		Agent:   agent,
		Content: planJSON,
		Meta:    map[string]any{MetaRevision: revision},
	}
}

// ClarificationEvent builds the canonical accepted-question event. The payload
// is duplicated in the normalized tool result for durable history reconstruction.
func ClarificationEvent(agent, toolCallID, question string, options []string) StreamEvent {
	content, err := json.Marshal(struct {
		Question string   `json:"question"`
		Options  []string `json:"options"`
	}{Question: question, Options: options})
	if err != nil {
		content = []byte("{}")
	}
	return StreamEvent{
		Type:    EventClarification,
		Agent:   agent,
		Content: string(content),
		Meta:    map[string]any{MetaToolCallID: toolCallID},
	}
}

// FollowUpsEvent builds the canonical final-turn suggestions event.
func FollowUpsEvent(agent string, questions []string) StreamEvent {
	content, err := json.Marshal(struct {
		Questions []string `json:"questions"`
	}{Questions: questions})
	if err != nil {
		content = []byte("{}")
	}
	return StreamEvent{Type: EventFollowUps, Agent: agent, Content: string(content)}
}

// DoneEvent signals the end of the stream. `usage` (e.g. total token counts and
// per-agent breakdowns) is placed under Meta["usage"].
func DoneEvent(usage map[string]any) StreamEvent {
	e := StreamEvent{Type: EventDone, Meta: map[string]any{}}
	if usage != nil {
		e.Meta[MetaUsage] = usage
	}
	return e
}

// ArtifactInfo is the wire shape of one turn artifact (turn-artifacts
// capability). VersionID is empty when the file was announced but not
// snapshotted (over the size cap or a snapshot failure): the frontend then
// opens the current file instead of a pinned version.
type ArtifactInfo struct {
	Path      string `json:"path"`
	VersionID string `json:"version_id,omitempty"`
	Size      int64  `json:"size"`
	Mime      string `json:"mime"`
	Op        string `json:"op"` // create | update
}

// ArtifactEvent builds one turn-end artifact announcement. The agent field is
// left to the caller: top-level turns emit with an empty agent (matching the
// done event), since artifacts are attributed to the turn, not to one agent.
func ArtifactEvent(agent string, a ArtifactInfo) StreamEvent {
	b, err := json.Marshal(a)
	if err != nil {
		// ArtifactInfo is all plain JSON-marshalable fields; this cannot
		// fail, but never let a marshal bug kill a turn.
		return StreamEvent{Type: EventArtifact, Agent: agent, Content: "{}"}
	}
	return StreamEvent{Type: EventArtifact, Agent: agent, Content: string(b)}
}
