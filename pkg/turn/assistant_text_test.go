package turn

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lush/blowball/pkg/stream"
)

func TestAssistantTextCollector_MatchesMergedTopLevelAssistantText(t *testing.T) {
	subToken := stream.TokenEvent("Subagent", "not root text")
	subToken.Meta = map[string]any{
		stream.MetaParentToolCallID: "spawn-1",
		stream.MetaAgentInstanceID:  "instance-1",
	}
	for _, tc := range []struct {
		name   string
		events []stream.StreamEvent
	}{
		{name: "tool preamble", events: []stream.StreamEvent{
			stream.AgentStartEvent(stream.AgentConfucius),
			stream.TokenEvent(stream.AgentConfucius, "I will "),
			stream.TokenEvent(stream.AgentConfucius, "inspect"),
			stream.ToolCallEvent(stream.AgentConfucius, "call-1", "read", nil),
			stream.ToolResultEvent(stream.AgentConfucius, "call-1", "contents"),
			stream.TokenEvent(stream.AgentConfucius, "done"),
		}},
		{name: "parallel tools", events: []stream.StreamEvent{
			stream.TokenEvent(stream.AgentConfucius, "working"),
			stream.ToolCallEvent(stream.AgentConfucius, "call-1", "read", nil),
			stream.ToolCallEvent(stream.AgentConfucius, "call-2", "write", nil),
			stream.ToolResultEvent(stream.AgentConfucius, "call-2", "written"),
			stream.ToolResultEvent(stream.AgentConfucius, "call-1", "read"),
			stream.TokenEvent(stream.AgentConfucius, "finished"),
		}},
		{name: "length continuation", events: []stream.StreamEvent{
			stream.TokenEvent(stream.AgentConfucius, "first "),
			stream.TokenEvent(stream.AgentConfucius, "part"),
			stream.TokenEvent(stream.AgentConfucius, " continued"),
		}},
		{name: "round cap wrap up", events: []stream.StreamEvent{
			stream.ToolCallEvent(stream.AgentConfucius, "call-1", "read", nil),
			stream.ToolResultEvent(stream.AgentConfucius, "call-1", "contents"),
			stream.TokenEvent(stream.AgentConfucius, "wrap"),
			stream.TokenEvent(stream.AgentConfucius, " up"),
		}},
		{name: "multi round correction", events: []stream.StreamEvent{
			stream.TokenEvent(stream.AgentConfucius, "wrong draft"),
			stream.AgentErrorEvent(stream.AgentConfucius, "mismatch", "artifact_format_mismatch"),
			stream.TokenEvent(stream.AgentConfucius, "corrected"),
			stream.TokenEvent(stream.AgentConfucius, " reply"),
		}},
		{name: "reasoning splits token runs", events: []stream.StreamEvent{
			stream.TokenEvent(stream.AgentConfucius, "before"),
			stream.ReasoningEvent(stream.AgentConfucius, "thinking"),
			stream.TokenEvent(stream.AgentConfucius, "after"),
		}},
		{name: "subagent excluded and breaks root run", events: []stream.StreamEvent{
			stream.TokenEvent(stream.AgentConfucius, "before"),
			subToken,
			stream.TokenEvent(stream.AgentConfucius, "after"),
		}},
		{name: "different top level agents do not merge", events: []stream.StreamEvent{
			stream.TokenEvent("RootA", "a"),
			stream.TokenEvent("RootB", "b"),
		}},
		{name: "empty runs omitted", events: []stream.StreamEvent{
			stream.TokenEvent(stream.AgentConfucius, ""),
			stream.ReasoningEvent(stream.AgentConfucius, "thinking"),
			stream.TokenEvent(stream.AgentConfucius, "content"),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var collector stream.AssistantTextCollector
			for _, event := range tc.events {
				collector.Observe(event)
			}
			assert.Equal(t, TopLevelAssistantText(MergeEvents(tc.events)), collector.Text())
		})
	}
}
