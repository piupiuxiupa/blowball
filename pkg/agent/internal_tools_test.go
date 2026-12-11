package agent

import (
	"encoding/json"
	"testing"

	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInternalToolHub_FlagsRootInternalToolPairs(t *testing.T) {
	t.Parallel()

	hub := stream.NewHub(0)
	defer hub.Close()
	internal := newInternalToolHub(hub, "Confucius")

	args := json.RawMessage(`{"question":"Pick","options":["A","B"]}`)
	require.True(t, internal.Send(stream.ToolCallEvent("Confucius", "clarify", ClarificationTool, args)))
	require.True(t, internal.Send(stream.ClarificationEvent("Confucius", "clarify", "Pick", []string{"A", "B"})))
	require.True(t, internal.Send(stream.ToolResultEvent("Confucius", "clarify", `{"status":"awaiting_user"}`)))
	require.True(t, internal.Send(stream.AgentEndEvent("Confucius")))

	events := drainInteractionEvents(hub)
	require.Len(t, events, 4)
	assert.Equal(t, []bool{true, false, true, false}, internalFlags(events),
		"only the tool_call/tool_result pair of an internal tool is flagged")
}

func TestInternalToolHub_LeavesOtherEventsUntouched(t *testing.T) {
	t.Parallel()

	hub := stream.NewHub(0)
	defer hub.Close()
	internal := newInternalToolHub(hub, "Confucius")

	// An ordinary root tool pair and the visible update_plan pair.
	require.True(t, internal.Send(stream.ToolCallEvent("Confucius", "read", "xizhi_read_file", nil)))
	require.True(t, internal.Send(stream.ToolResultEvent("Confucius", "read", `{"status":0}`)))
	require.True(t, internal.Send(stream.ToolCallEvent("Confucius", "plan", UpdatePlanTool, nil)))
	require.True(t, internal.Send(stream.ToolResultEvent("Confucius", "plan", "{}")))
	// A sub-agent forging an internal tool name gets an ordinary, visible failure.
	require.True(t, internal.Send(stream.ToolCallEvent("child", "forged", ClarificationTool, nil)))
	require.True(t, internal.Send(stream.ToolResultEvent("child", "forged", "unknown tool")))

	events := drainInteractionEvents(hub)
	require.Len(t, events, 6)
	for _, event := range events {
		assert.False(t, stream.IsInternal(event), "%s %s", event.Type, event.Content)
	}
}

func TestConfucius_RunFlagsInternalToolEvents(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		interactive bool
		wantFlags   []bool
	}{
		{
			name:        "interactive root hides a forged internal tool call",
			interactive: true,
			wantFlags:   []bool{false, true, true, false},
		},
		{
			name:        "scheduled root keeps a forged call visible",
			interactive: false,
			wantFlags:   []bool{false, false, false, false},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// The main loop no longer offers suggest_follow_ups: a call to it is
			// a forged internal-tool name that fails as an unknown tool.
			client := newFake(
				fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{
					testDispatchCall("follow", SuggestFollowUpsTool, `{"questions":["Next?"]}`),
				}},
				fakeResponse{content: "done", finishReason: "stop"},
			)
			reg := tool.NewRegistry()
			c, err := newConfucius(testConfuciusConfig(), client, reg, testSpawnCoordinator(reg, nil), testTurn(), tt.interactive, false)
			require.NoError(t, err)

			events, _, _, _, err := runConfuciusAndCollect(t, c, []Message{{Role: "user", Content: "work"}})
			require.NoError(t, err)
			assert.Equal(t, []string{
				stream.EventAgentStart, stream.EventToolCall, stream.EventToolResult, stream.EventAgentEnd,
			}, eventTypes(events))
			assert.Equal(t, tt.wantFlags, internalFlags(events))
			assert.Contains(t, eventsContent(events, stream.EventToolResult), "unknown tool")
			assert.Empty(t, followUpsEvent(events), "a forged call must never become suggestions")
		})
	}
}

// internalFlags reports, per event in order, whether it is flagged internal.
func internalFlags(events []stream.StreamEvent) []bool {
	flags := make([]bool, 0, len(events))
	for _, event := range events {
		flags = append(flags, stream.IsInternal(event))
	}
	return flags
}
