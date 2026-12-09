package agent

import (
	"context"
	"sync"

	"github.com/lush/blowball/pkg/stream"
)

// isInternalTool reports whether name is a root-only synthetic tool whose
// calls are recorded but never shown to the user. Their payloads reach clients
// through dedicated events (`clarification`, `follow_ups`); cite_sources has
// no user-facing surface at all.
func isInternalTool(name string) bool {
	switch name {
	case ClarificationTool, SuggestFollowUpsTool, CiteSourcesTool:
		return true
	default:
		return false
	}
}

// internalToolHub flags the root agent's internal-tool tool_call/tool_result
// events with stream.MetaInternal. The events still reach the run event log —
// round persistence and transcript reconstruction read the tool pairs there —
// while client-facing stream writers skip them. Sitting at the hub catches
// every emission path, including the truncated-argument and wrap-up
// scaffolds. tool_result events carry no tool name, so the hub remembers the
// ids of the calls it flagged. Events of other agents pass through untouched:
// a sub-agent forging an internal tool name gets an ordinary, visible
// unknown-tool failure.
type internalToolHub struct {
	stream.EventHub
	rootName string

	mu      sync.Mutex
	flagged map[string]struct{}
}

func newInternalToolHub(inner stream.EventHub, rootName string) *internalToolHub {
	return &internalToolHub{EventHub: inner, rootName: rootName, flagged: map[string]struct{}{}}
}

func (h *internalToolHub) Send(e stream.StreamEvent) bool {
	return h.EventHub.Send(h.flagInternal(e))
}

func (h *internalToolHub) SendCtx(ctx context.Context, e stream.StreamEvent) bool {
	return h.EventHub.SendCtx(ctx, h.flagInternal(e))
}

// flagInternal returns e flagged when it belongs to one of the root agent's
// internal-tool calls. It is safe for concurrent senders.
func (h *internalToolHub) flagInternal(e stream.StreamEvent) stream.StreamEvent {
	if e.Agent != h.rootName {
		return e
	}
	callID, _ := e.Meta[stream.MetaToolCallID].(string)
	h.mu.Lock()
	defer h.mu.Unlock()
	switch e.Type {
	case stream.EventToolCall:
		if !isInternalTool(e.Content) {
			return e
		}
		if callID != "" {
			h.flagged[callID] = struct{}{}
		}
	case stream.EventToolResult:
		if _, flagged := h.flagged[callID]; !flagged {
			return e
		}
	default:
		return e
	}
	return stream.MarkInternal(e)
}
