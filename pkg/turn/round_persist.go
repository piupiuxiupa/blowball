package turn

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/stream"
)

// RoundBatch is one round-boundary persistence unit (refactor-message-
// storage): the assistant final row, one tiny tool PLACEHOLDER row per call
// (the positional anchor in the messages stream), and the canonical
// tool_calls payload rows — all written in a single cross-table transaction.
type RoundBatch struct {
	Msgs  []model.Message
	Calls []model.ToolCall
}

// roundState accumulates one LLM round while walking the merged event
// stream: the assistant's content/reasoning, the round's tool calls (results
// filled in as they arrive), and each call's merged-stream ordinal (the
// placeholder row's msg_index).
type roundState struct {
	firstOrd  int // merged-stream ordinal of the round's first event
	content   strings.Builder
	reasoning strings.Builder
	calls     []model.ToolCall
	callOrd   map[string]int
	errOrd    []int // merged ordinals of agent_error markers inside the round
	errMsg    []string
	errStatus []string
}

func newRoundState(firstOrd int) *roundState {
	return &roundState{firstOrd: firstOrd, callOrd: map[string]int{}}
}

// RoundRenderOptions selects what the renderer closes.
type RoundRenderOptions struct {
	// terminal closes the final round even without a following-round token
	// (turn end, or the compaction hook flushing at a round boundary).
	Terminal bool
	// interrupted marks the LAST emitted assistant row as truncated
	// (cancel / provider-error path).
	Interrupted bool
}

// buildRoundFinalBatch renders final rows for merged[from:] plus the user row
// when from == 0 and it was not send-time persisted.
//
// A round closes when the next round's first token/reasoning event arrives —
// by then all of its tool results have landed (the agent loop awaits
// parallel results before the next LLM call) — or when a tool call follows a
// completed result (a tool-first response opening the next round). opts.
// terminal closes the trailing round unconditionally. Each closed round emits:
// one assistant
// final row (event_type=message, carries merged content/reasoning), then one
// PLACEHOLDER row per tool call (event_type=tool_call, carries only
// tool_call_id + name; its msg_index position anchors the interaction in the
// stream). The second return value is the merged ordinal consumed; the
// caller advances the shared cursor only on persist success, and the
// deterministic client_msg_id {trace}:{ordinal} collapses any redelivery.
func (p PersistInfo) BuildRoundFinalBatch(
	merged []stream.StreamEvent,
	from int,
	userPersisted bool,
	now time.Time,
	opts RoundRenderOptions,
) (RoundBatch, int) {
	var batch RoundBatch
	consumed := from

	if from > len(merged) {
		from = len(merged)
	}
	if from == 0 && !userPersisted {
		batch.Msgs = append(batch.Msgs, UserMessage(p.SessionID, p.TraceID, p.UserContent, p.UserMsgTime, p.UserAttachments...))
	}

	// spawnInstances maps a spawn tool_call id to the sub-agent instance it
	// dispatched (harvested from the skipped sub-agent events' Meta). The
	// parent tool_result only arrives after the sub run completes, so the
	// mapping is always populated before the round closes and emits.
	spawnInstances := map[string]string{}

	// emit appends r's rows unless the round predates the cursor (already
	// persisted by an earlier render).
	emit := func(r *roundState, last bool) {
		if r == nil || r.firstOrd < from {
			return
		}
		status := ""
		if opts.Interrupted && last {
			status = model.MessageStatusInterrupted
		}
		batch.Msgs = append(batch.Msgs, model.Message{
			SessionID:        p.SessionID,
			MsgTime:          now,
			Agent:            model.AgentConfucius,
			MsgIndex:         r.firstOrd,
			Role:             model.RoleAssistant,
			EventType:        model.EventTypeMessage,
			Status:           status,
			Content:          r.content.String(),
			ReasoningContent: r.reasoning.String(),
			TraceID:          p.TraceID,
			ClientMsgID:      deterministicClientMsgID(p.TraceID, r.firstOrd),
		})
		for i, c := range r.calls {
			// A tool-first round opens on the same ordinal as its first call;
			// derive placeholder ordinals from the round so the final row and
			// every placeholder keep unique deterministic client_msg_ids.
			ord := r.firstOrd + 1 + i
			if ord < from {
				continue // placeholder already persisted by an earlier render
			}
			batch.Msgs = append(batch.Msgs, model.Message{
				SessionID:   p.SessionID,
				MsgTime:     now,
				Agent:       model.AgentConfucius,
				MsgIndex:    ord,
				Role:        model.RoleAssistant,
				EventType:   model.EventTypeToolCall,
				Content:     c.Name,
				TraceID:     p.TraceID,
				ClientMsgID: deterministicClientMsgID(p.TraceID, ord),
				ToolCallID:  c.ToolCallID,
				// A spawn placeholder carries the dispatched instance id:
				// the frontend's lazy-load link into the sub-agent
				// transcript APIs. Empty on ordinary tool calls.
				AgentInstanceID: spawnInstances[c.ToolCallID],
			})
		}
		// agent_error markers ride the round's batch (retry markers, spawn
		// rejections, in-round failures) — the durable error trace.
		for j, ord := range r.errOrd {
			if ord < from {
				continue
			}
			batch.Msgs = append(batch.Msgs, model.Message{
				SessionID:   p.SessionID,
				MsgTime:     now,
				Agent:       model.AgentConfucius,
				MsgIndex:    ord,
				Role:        "",
				EventType:   model.EventTypeAgentError,
				Status:      r.errStatus[j],
				Content:     r.errMsg[j],
				TraceID:     p.TraceID,
				ClientMsgID: deterministicClientMsgID(p.TraceID, ord),
			})
		}
		batch.Calls = append(batch.Calls, r.calls...)
	}

	// Walk the whole stream so ordinals are render-independent; emit is
	// gated on firstOrd >= from.
	var cur *roundState
	afterResult := false
	var artifactRows []model.Message

	for i := range merged {
		e := merged[i]
		if inst := agentInstanceIDFromEvent(e); inst != "" {
			if run := runIDFromEvent(e); run != "" {
				spawnInstances[run] = inst
			}
			continue // sub-agent split: never persisted to messages/tool_calls
		}

		switch e.Type {
		case stream.EventToken, stream.EventReasoning:
			if cur != nil && afterResult {
				// Round boundary: everything before this ordinal belongs to
				// the now-complete round.
				emit(cur, false)
				consumed = i
				cur = nil
				afterResult = false
			}
			if cur == nil {
				cur = newRoundState(i)
			}
			if e.Type == stream.EventToken {
				cur.content.WriteString(e.Content)
			} else {
				cur.reasoning.WriteString(e.Content)
			}

		case stream.EventToolCall:
			if cur != nil && afterResult {
				// Tool-first round boundary. All calls in one response are
				// emitted before any result, so a call seen after a result
				// cannot belong to the completed response.
				emit(cur, false)
				consumed = i
				cur = nil
				afterResult = false
			}
			if cur == nil {
				// Defensive: a call with no preceding narration still owns a
				// round (models may open with tool_calls directly).
				cur = newRoundState(i)
			}
			id, _ := e.Meta[stream.MetaToolCallID].(string)
			args := "{}"
			if raw, ok := e.Meta[stream.MetaArgs]; ok && raw != nil {
				args = string(marshalEventJSON(raw))
			}
			cur.callOrd[id] = len(cur.calls)
			cur.calls = append(cur.calls, model.ToolCall{
				SessionID:  p.SessionID,
				TurnID:     p.TraceID,
				ToolCallID: id,
				Name:       e.Content,
				Arguments:  args,
				Status:     model.ToolCallStatusPending,
			})

		case stream.EventToolResult:
			id, _ := e.Meta[stream.MetaToolCallID].(string)
			if cur != nil {
				if idx, ok := cur.callOrd[id]; ok {
					cur.calls[idx].Result = e.Content
					cur.calls[idx].Status = model.ToolCallStatusCompleted
				}
			}
			afterResult = true

		case stream.EventAgentError:
			if cur == nil {
				// Marker outside any round (turn-start failure): emit
				// directly and advance the cursor past it.
				if i < from {
					continue
				}
				batch.Msgs = append(batch.Msgs, model.Message{
					SessionID:   p.SessionID,
					MsgTime:     now,
					Agent:       model.AgentConfucius,
					MsgIndex:    i,
					Role:        "",
					EventType:   model.EventTypeAgentError,
					Status:      persistedAgentErrorStatus(e),
					Content:     e.Content,
					TraceID:     p.TraceID,
					ClientMsgID: deterministicClientMsgID(p.TraceID, i),
				})
				if i+1 > consumed {
					consumed = i + 1
				}
				continue
			}
			// Marker inside an open round: lands with the round's batch
			// (round close or terminal render).
			cur.errOrd = append(cur.errOrd, i)
			cur.errMsg = append(cur.errMsg, e.Content)
			code, _ := e.Meta[stream.MetaCode].(string)
			retry, _ := e.Meta[stream.MetaRetry].(bool)
			cur.errStatus = append(cur.errStatus, persistedAgentErrorStatus(e))
			if code == agent.ArtifactFormatMismatchCode && retry {
				// A recoverable format mismatch ends the natural response BEFORE the
				// synthetic correction round. Closing here keeps the first draft, its
				// error marker, correction tool pair, and corrected reply in distinct
				// deterministic rounds without persisting the hidden user instruction.
				emit(cur, false)
				consumed = i + 1
				cur = nil
				afterResult = false
			}

		case stream.EventArtifact:
			if !opts.Terminal || i < from {
				continue // terminal metadata is claimed only by the terminal render
			}
			artifactRows = append(artifactRows, model.Message{
				SessionID:   p.SessionID,
				MsgTime:     now,
				MsgIndex:    i,
				Role:        "",
				EventType:   model.EventTypeArtifact,
				Content:     e.Content,
				TraceID:     p.TraceID,
				ClientMsgID: deterministicClientMsgID(p.TraceID, i),
			})
		}
	}

	if opts.Terminal {
		if cur != nil {
			emit(cur, true)
		}
		batch.Msgs = append(batch.Msgs, artifactRows...)
		// Terminal renders (compaction flush, turn end) close everything.
		consumed = len(merged)
	}

	return batch, consumed
}

func persistedAgentErrorStatus(e stream.StreamEvent) string {
	code, _ := e.Meta[stream.MetaCode].(string)
	retry, _ := e.Meta[stream.MetaRetry].(bool)
	if code == agent.ArtifactFormatMismatchCode && retry {
		return model.MessageStatusArtifactFormatRetry
	}
	return ""
}

// marshalEventJSON renders a Meta value (json.RawMessage, []byte, string, or
// map) as compact JSON bytes for storage.
func marshalEventJSON(v any) []byte {
	switch t := v.(type) {
	case []byte:
		return t
	case json.RawMessage:
		return t
	case string:
		return []byte(strconv.Quote(t))
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return []byte("{}")
		}
		return b
	}
}
