package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUserInteractionToolSchemas(t *testing.T) {
	tests := []struct {
		name       string
		schema     []byte
		properties []string
	}{
		{name: "clarification", schema: ClarificationSchema(), properties: []string{"question", "options"}},
		{name: "follow ups", schema: SuggestFollowUpsSchema(), properties: []string{"questions"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var schema struct {
				Properties           map[string]json.RawMessage `json:"properties"`
				Required             []string                   `json:"required"`
				AdditionalProperties *bool                      `json:"additionalProperties"`
			}
			require.NoError(t, json.Unmarshal(tt.schema, &schema))
			require.NotNil(t, schema.AdditionalProperties)
			assert.False(t, *schema.AdditionalProperties)
			assert.Equal(t, tt.properties, schema.Required)
			assert.Len(t, schema.Properties, len(tt.properties))
			for _, name := range tt.properties {
				assert.Contains(t, schema.Properties, name)
			}
		})
	}
}

func TestParseClarificationArgs_NormalizesAndEnforcesRuneLimits(t *testing.T) {
	question := strings.Repeat("界", 500)
	option := strings.Repeat("选", 200)
	got, err := parseClarificationArgs(`{"question":"  ` + question + `  ","options":[" A ","B","` + option + `"]}`)
	require.NoError(t, err)
	assert.Equal(t, clarificationArgs{Question: question, Options: []string{"A", "B", option}}, got)
}

func TestParseClarificationArgs_RejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{name: "unknown field", raw: `{"question":"Pick","options":["A","B"],"callback":"x"}`},
		{name: "trailing json", raw: `{"question":"Pick","options":["A","B"]} {}`},
		{name: "blank question", raw: `{"question":" \n ","options":["A","B"]}`},
		{name: "question too long", raw: `{"question":"` + strings.Repeat("界", 501) + `","options":["A","B"]}`},
		{name: "too few options", raw: `{"question":"Pick","options":["A"]}`},
		{name: "too many options", raw: `{"question":"Pick","options":["A","B","C","D","E"]}`},
		{name: "blank option", raw: `{"question":"Pick","options":["A","  "]}`},
		{name: "duplicate option after trim", raw: `{"question":"Pick","options":[" A ","A"]}`},
		{name: "option too long", raw: `{"question":"Pick","options":["A","` + strings.Repeat("选", 201) + `"]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseClarificationArgs(tt.raw)
			assert.Error(t, err)
		})
	}
}

func TestParseSuggestFollowUpsArgs_NormalizesAndEnforcesRuneLimits(t *testing.T) {
	question := strings.Repeat("问", 200)
	tests := []struct {
		name string
		raw  string
		want suggestFollowUpsArgs
	}{
		{name: "one question at rune limit", raw: `{"questions":["` + question + `"]}`, want: suggestFollowUpsArgs{Questions: []string{question}}},
		{name: "trim and deduplicate", raw: `{"questions":[" First ","Second","First"]}`, want: suggestFollowUpsArgs{Questions: []string{"First", "Second"}}},
		{name: "three questions", raw: `{"questions":["One","Two","Three"]}`, want: suggestFollowUpsArgs{Questions: []string{"One", "Two", "Three"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseSuggestFollowUpsArgs(tt.raw)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseSuggestFollowUpsArgs_RejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{name: "unknown field", raw: `{"questions":["Next"],"extra":true}`},
		{name: "trailing json", raw: `{"questions":["Next"]} null`},
		{name: "empty list", raw: `{"questions":[]}`},
		{name: "blank item", raw: `{"questions":["Next","  "]}`},
		{name: "too many distinct questions", raw: `{"questions":["One","Two","Three","Four"]}`},
		{name: "question too long", raw: `{"questions":["` + strings.Repeat("问", 201) + `"]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseSuggestFollowUpsArgs(tt.raw)
			assert.Error(t, err)
		})
	}
}

func TestEmitDone_AwaitingClarificationIsAdditive(t *testing.T) {
	tests := []struct {
		name      string
		breakdown *TurnBreakdown
		err       error
		awaiting  bool
	}{
		{name: "ordinary success", breakdown: &TurnBreakdown{}},
		{name: "ordinary failure", breakdown: &TurnBreakdown{}, err: errors.New("boom")},
		{name: "missing breakdown"},
		{name: "awaiting clarification", breakdown: &TurnBreakdown{AwaitingClarification: true}, awaiting: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hub := stream.NewHub(1)
			defer hub.Close()
			emitDone(hub, context.Background(), doneUsage{breakdown: tt.breakdown, err: tt.err})
			event := <-hub.Events()
			usage, ok := event.Meta[stream.MetaUsage].(map[string]any)
			require.True(t, ok)
			meta, ok := usage["meta"].(map[string]any)
			require.True(t, ok)
			if tt.awaiting {
				assert.Equal(t, true, event.Meta["awaiting_clarification"])
			} else {
				assert.NotContains(t, event.Meta, "awaiting_clarification")
			}
			assert.NotContains(t, meta, "awaiting_clarification")
			assert.Equal(t, tt.err != nil, usage["error"] != nil)
		})
	}
}

func TestConfucius_ClarificationMustBeExclusive(t *testing.T) {
	t.Run("parallel write still executes", func(t *testing.T) {
		write := &fakeExecutor{name: "xizhi_write_file", result: "written"}
		reg := newSubAgentRegistryWithFake(t, write)
		c, err := NewConfucius(config.AgentConfig{
			Name: "Confucius", SystemPrompt: "test", Tools: []string{write.name},
		}, nil, reg, testSpawnCoordinator(reg, nil), testTurn())
		require.NoError(t, err)
		hub := &recordingHub{}
		var round []Message
		total := Usage{}
		byAgent := map[string]Usage{}
		accepted := c.executeAndRecordToolCalls(context.Background(), []ToolCall{
			testDispatchCall("clarify", ClarificationTool, `{"question":"Pick","options":["A","B"]}`),
			testDispatchCall("write", write.name, `{"path":"out.txt"}`),
		}, hub, newRetryBudget(0), newTurnMeta(), &total, byAgent, &round, 2)

		assert.False(t, accepted)
		assert.Equal(t, 1, write.callCount())
		require.Len(t, round, 2)
		assert.Contains(t, round[0].Content, "only tool call")
		assert.NotContains(t, eventTypes(hub.snapshot()), stream.EventClarification)
	})

	t.Run("multiple clarification calls are rejected", func(t *testing.T) {
		c := newTestConfucius(t, newFake(), nil)
		hub := &recordingHub{}
		var round []Message
		total := Usage{}
		byAgent := map[string]Usage{}
		accepted := c.executeAndRecordToolCalls(context.Background(), []ToolCall{
			testDispatchCall("clarify-1", ClarificationTool, `{"question":"First","options":["A","B"]}`),
			testDispatchCall("clarify-2", ClarificationTool, `{"question":"Second","options":["C","D"]}`),
		}, hub, newRetryBudget(0), newTurnMeta(), &total, byAgent, &round, 2)

		assert.False(t, accepted)
		require.Len(t, round, 2)
		assert.Contains(t, round[0].Content, "only tool call")
		assert.Contains(t, round[1].Content, "only tool call")
		assert.NotContains(t, eventTypes(hub.snapshot()), stream.EventClarification)
	})
}

func TestConfucius_ClarificationEndsTurnWithoutAnotherModelCall(t *testing.T) {
	client := newFake(
		fakeResponse{
			finishReason: "tool_calls",
			toolCalls: []ToolCall{testDispatchCall("clarify", ClarificationTool,
				`{"question":"  Which range?  ","options":[" 7 days ","30 days"]}`)},
			usage: Usage{PromptTokens: 5, CompletionTokens: 2, TotalTokens: 7},
		},
		fakeResponse{content: "must not be requested", finishReason: "stop"},
	)
	events := runInteractionTurn(t, client)

	assert.Equal(t, 1, client.requestCount())
	assert.Equal(t, []string{
		stream.EventAgentStart,
		stream.EventToolCall,
		stream.EventClarification,
		stream.EventToolResult,
		stream.EventAgentEnd,
		stream.EventDone,
	}, eventTypes(events))
	assert.Equal(t, `{"question":"Which range?","options":["7 days","30 days"]}`, events[2].Content)
	assert.Equal(t, "clarify", events[2].Meta[stream.MetaToolCallID])
	assert.Equal(t, `{"status":"awaiting_user","question":"Which range?","options":["7 days","30 days"]}`, events[3].Content)

	usage, ok := events[5].Meta[stream.MetaUsage].(map[string]any)
	require.True(t, ok)
	total, ok := usage["total"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, 7, total["total_tokens"])
	meta, ok := usage["meta"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, meta, "awaiting_clarification")
	assert.Equal(t, true, events[5].Meta["awaiting_clarification"])
	assert.NotContains(t, usage, "error")
}

func TestConfucius_ClarificationStopsLengthContinuation(t *testing.T) {
	client := newFake(
		fakeResponse{finishReason: "length", toolCalls: []ToolCall{
			testDispatchCall("clarify", ClarificationTool, `{"question":"Pick","options":["A","B"]}`),
		}},
		fakeResponse{tokens: []string{"must not stream"}, content: "must not be requested", finishReason: "stop"},
	)
	turn := testTurn()
	turn.LengthContinue = modelcatalog.LengthContinue{ExpandStep: 100, MaxRetries: 1}
	reg := tool.NewRegistry()
	c, err := NewConfucius(testConfuciusConfig(), client, reg, testSpawnCoordinator(reg, nil), turn)
	require.NoError(t, err)

	events, _, _, breakdown, err := runConfuciusAndCollect(t, c, []Message{{Role: "user", Content: "work"}})
	require.NoError(t, err)
	assert.Equal(t, 1, client.requestCount())
	assert.True(t, breakdown.AwaitingClarification)
	assert.NotContains(t, eventTypes(events), stream.EventToken)
	assert.Contains(t, eventTypes(events), stream.EventClarification)
}

func TestConfucius_NonExclusiveClarificationDoesNotStopLengthContinuation(t *testing.T) {
	client := newFake(
		fakeResponse{finishReason: "length", toolCalls: []ToolCall{
			testDispatchCall("clarify", ClarificationTool, `{"question":"Pick","options":["A","B"]}`),
			testDispatchCall("truncated", "xizhi_write_file", `{"path":"report.txt"`),
		}},
		fakeResponse{content: "done", finishReason: "stop"},
	)
	turn := testTurn()
	turn.LengthContinue = modelcatalog.LengthContinue{ExpandStep: 100, MaxRetries: 1}
	reg := tool.NewRegistry()
	c, err := NewConfucius(testConfuciusConfig(), client, reg, testSpawnCoordinator(reg, nil), turn)
	require.NoError(t, err)

	events, content, _, breakdown, err := runConfuciusAndCollect(t, c, []Message{{Role: "user", Content: "work"}})
	require.NoError(t, err)
	assert.Equal(t, "done", content)
	assert.Equal(t, 2, client.requestCount(), "a rejected clarification must not consume the continuation")
	assert.False(t, breakdown.AwaitingClarification)
	assert.NotContains(t, eventTypes(events), stream.EventClarification)
	assert.Contains(t, eventsContent(events, stream.EventToolResult), "only tool call")
}

func TestConfucius_FollowUpsLatestValidCallWins(t *testing.T) {
	client := newFake(
		fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{
			testDispatchCall("follow-1", SuggestFollowUpsTool, `{"questions":[" First ","Second"]}`),
			testDispatchCall("follow-2", SuggestFollowUpsTool, `{"questions":["Latest","Next"]}`),
		}},
		fakeResponse{tokens: []string{"Ans", "wer"}, content: "Answer", finishReason: "stop"},
	)
	events := runInteractionTurn(t, client)

	assert.Equal(t, []string{
		stream.EventAgentStart,
		stream.EventToolCall,
		stream.EventToolCall,
		stream.EventToolResult,
		stream.EventToolResult,
		stream.EventToken,
		stream.EventToken,
		stream.EventFollowUps,
		stream.EventAgentEnd,
		stream.EventDone,
	}, eventTypes(events))
	assert.Equal(t, `{"status":"recorded","questions":["First","Second"]}`, events[3].Content)
	assert.Equal(t, `{"status":"recorded","questions":["Latest","Next"]}`, events[4].Content)
	assert.Equal(t, `{"questions":["Latest","Next"]}`, events[7].Content)
	assert.Equal(t, "Answer", events[5].Content+events[6].Content)
}

// followUpCall builds one valid suggest_follow_ups call.
func followUpCall(id string) ToolCall {
	return testDispatchCall(id, SuggestFollowUpsTool, `{"questions":["Next?"]}`)
}

// followUpsEvent returns the content of the turn's single follow_ups event, or
// "" when none was emitted.
func followUpsEvent(events []stream.StreamEvent) string {
	for _, event := range events {
		if event.Type == stream.EventFollowUps {
			return event.Content
		}
	}
	return ""
}

func TestConfucius_FinalFollowUpCallEndsTurnWithoutAnotherModelCall(t *testing.T) {
	client := newFake(
		fakeResponse{
			tokens:       []string{"Ans", "wer"},
			content:      "Answer",
			finishReason: "tool_calls",
			toolCalls:    []ToolCall{testDispatchCall("follow", SuggestFollowUpsTool, `{"questions":[" Next? ","Deeper?"]}`)},
		},
	)
	c := newTestConfucius(t, client, nil)

	events, content, _, breakdown, err := runConfuciusAndCollect(t, c, []Message{{Role: "user", Content: "work"}})

	require.NoError(t, err)
	assert.Equal(t, "Answer", content)
	assert.Equal(t, 1, client.requestCount(), "the closing call must not be followed by another model request")
	assert.False(t, breakdown.AwaitingClarification)
	assert.Equal(t, []string{
		stream.EventAgentStart,
		stream.EventToken,
		stream.EventToken,
		stream.EventToolCall,
		stream.EventToolResult,
		stream.EventFollowUps,
		stream.EventAgentEnd,
	}, eventTypes(events))
	assert.Contains(t, eventsContent(events, stream.EventToolResult), `"status":"recorded"`)
	assert.Equal(t, `{"questions":["Next?","Deeper?"]}`, followUpsEvent(events))
}

func TestConfucius_FollowUpCallsThatDoNotEndTurn(t *testing.T) {
	tests := []struct {
		name  string
		first fakeResponse
	}{
		{
			name:  "beside another tool",
			first: fakeResponse{content: "partial", finishReason: "tool_calls", toolCalls: []ToolCall{followUpCall("follow"), testDispatchCall("read", "ping", `{}`)}},
		},
		{
			name:  "without answer text",
			first: fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{followUpCall("follow")}},
		},
		{
			name:  "with filler-only content",
			first: fakeResponse{content: "...", finishReason: "tool_calls", toolCalls: []ToolCall{followUpCall("follow")}},
		},
		{
			name:  "with invalid arguments",
			first: fakeResponse{content: "Answer", finishReason: "tool_calls", toolCalls: []ToolCall{testDispatchCall("follow", SuggestFollowUpsTool, `{"questions":[]}`)}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newFake(tt.first, fakeResponse{content: "done", finishReason: "stop"})

			events, content, _, _, err := runConfuciusAndCollect(t, newTestConfucius(t, client, nil), []Message{{Role: "user", Content: "work"}})

			require.NoError(t, err)
			assert.Equal(t, 2, client.requestCount(), "only the closing call shape may end the turn")
			assert.Equal(t, "done", content)
			if tt.name == "with invalid arguments" {
				assert.Empty(t, followUpsEvent(events))
				return
			}
			assert.Equal(t, `{"questions":["Next?"]}`, followUpsEvent(events))
		})
	}
}

func TestConfucius_FinalFollowUpCallSkipsRoundCapWrapUp(t *testing.T) {
	client := newFake(fakeResponse{
		content: "Answer", finishReason: "tool_calls", toolCalls: []ToolCall{followUpCall("follow")},
	})
	reg := tool.NewRegistry()
	c, err := NewConfucius(config.AgentConfig{
		Name: "Confucius", SystemPrompt: "test", Tools: []string{}, MaxRounds: 1,
	}, client, reg, testSpawnCoordinator(reg, nil), testTurn())
	require.NoError(t, err)

	events, content, _, breakdown, err := runConfuciusAndCollect(t, c, []Message{{Role: "user", Content: "work"}})

	require.NoError(t, err)
	assert.Equal(t, "Answer", content)
	assert.Equal(t, 1, client.requestCount(), "no wrap-up round may follow the closing call")
	assert.False(t, breakdown.RoundCapped)
	assert.Equal(t, `{"questions":["Next?"]}`, followUpsEvent(events))
	assert.Equal(t, 1, countEventType(events, stream.EventAgentEnd))
}

func TestConfucius_FinalFollowUpCallStillRunsFormatGate(t *testing.T) {
	const wrong = "[draft](blowball://workspace/reports/report.html)"
	const corrected = "[report](blowball://workspace/reports/report.docx)"
	client := newFake(
		fakeResponse{tokens: []string{wrong}, content: wrong, finishReason: "tool_calls", toolCalls: []ToolCall{followUpCall("follow-1")}},
		fakeResponse{tokens: []string{corrected}, content: corrected, finishReason: "tool_calls", toolCalls: []ToolCall{followUpCall("follow-2")}},
	)
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{
		{inspection: mismatchArtifactInspection("docx")},
		{inspection: validArtifactInspection("docx")},
	}}
	c := newArtifactConfucius(t, client, 5)

	events, content, _, breakdown, err := runConfuciusAndCollectContext(t, c,
		[]Message{{Role: "user", Content: "make a report"}}, artifactTurnContext("docx", validator))

	require.NoError(t, err)
	assert.Equal(t, corrected, content)
	assert.Equal(t, 2, client.requestCount(), "a required format correction must still reach the model")
	assert.False(t, breakdown.AwaitingClarification)
	assert.Equal(t, `{"questions":["Next?"]}`, followUpsEvent(events))
	assert.Equal(t, stream.EventAgentEnd, events[len(events)-1].Type)
}

func TestConfucius_InvalidFollowUpsDoNotEmitEvent(t *testing.T) {
	client := newFake(
		fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{
			testDispatchCall("follow", SuggestFollowUpsTool, `{"questions":[]}`),
		}},
		fakeResponse{content: "Answer", finishReason: "stop"},
	)
	events := runInteractionTurn(t, client)

	assert.NotContains(t, eventTypes(events), stream.EventFollowUps)
	var results []stream.StreamEvent
	for _, event := range events {
		if event.Type == stream.EventToolResult {
			results = append(results, event)
		}
	}
	require.Len(t, results, 1)
	assert.Contains(t, results[0].Content, "at least one question")
}

func TestConfucius_FollowUpsSuppressedOnClarification(t *testing.T) {
	client := newFake(
		fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{
			testDispatchCall("follow", SuggestFollowUpsTool, `{"questions":["Next"]}`),
		}},
		fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{
			testDispatchCall("clarify", ClarificationTool, `{"question":"Pick","options":["A","B"]}`),
		}},
		fakeResponse{content: "must not be requested", finishReason: "stop"},
	)
	events := runInteractionTurn(t, client)

	assert.NotContains(t, eventTypes(events), stream.EventFollowUps)
	assert.Contains(t, eventsContent(events, stream.EventToolResult), `"status":"recorded"`)
	done := events[len(events)-1]
	usage, ok := done.Meta[stream.MetaUsage].(map[string]any)
	require.True(t, ok)
	meta, ok := usage["meta"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, meta, "awaiting_clarification")
	assert.Equal(t, true, done.Meta["awaiting_clarification"])
}

func TestConfucius_FollowUpsSuppressedOnError(t *testing.T) {
	client := newFake(
		fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{
			testDispatchCall("follow", SuggestFollowUpsTool, `{"questions":["Next"]}`),
		}},
		fakeResponse{err: errors.New("boom")},
	)
	c := newTestConfucius(t, client, nil)
	events, _, _, _, err := runConfuciusAndCollect(t, c, []Message{{Role: "user", Content: "work"}})
	require.Error(t, err)
	assert.NotContains(t, eventTypes(events), stream.EventFollowUps)
	assert.Contains(t, eventsContent(events, stream.EventToolResult), `"status":"recorded"`)
}

func TestConfucius_FollowUpsSuppressedOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	client := &cancelOnSecondCallClient{
		fake: newFake(fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{
			testDispatchCall("follow", SuggestFollowUpsTool, `{"questions":["Next"]}`),
		}}),
		cancel: cancel,
	}
	c := newTestConfucius(t, client, nil)
	events, _, _, _, err := runConfuciusAndCollectContext(t, c, []Message{{Role: "user", Content: "work"}}, ctx)
	require.ErrorIs(t, err, context.Canceled)
	assert.NotContains(t, eventTypes(events), stream.EventFollowUps)
	assert.Contains(t, eventsContent(events, stream.EventToolResult), `"status":"recorded"`)
}

func TestOrchestratorFactory_UserInteractionVisibility(t *testing.T) {
	for _, scheduled := range []bool{false, true} {
		name := "interactive"
		if scheduled {
			name = "scheduled"
		}
		t.Run(name, func(t *testing.T) {
			o := newTestOrchestrator(t, newFake())
			ctx := context.Background()
			if scheduled {
				ctx = WithScheduledTurn(ctx)
			}
			root, closer, err := o.factory.Build(ctx, t.TempDir(), "user-1", ModelOverride{})
			require.NoError(t, err)
			defer closeTurn(closer)
			tools := string(root.(*Confucius).toolsJSON)
			if scheduled {
				assert.NotContains(t, tools, ClarificationTool)
				assert.NotContains(t, tools, SuggestFollowUpsTool)
				return
			}
			assert.Contains(t, tools, ClarificationTool)
			assert.Contains(t, tools, SuggestFollowUpsTool)
		})
	}
}

func TestUserInteractionTools_ForgedCallsOutsideInteractiveRoot(t *testing.T) {
	t.Run("scheduled root", func(t *testing.T) {
		client := newFake(
			fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{
				testDispatchCall("clarify", ClarificationTool, `{"question":"Pick","options":["A","B"]}`),
			}},
			fakeResponse{content: "done", finishReason: "stop"},
		)
		reg := tool.NewRegistry()
		c, err := newConfucius(testConfuciusConfig(), client, reg, testSpawnCoordinator(reg, nil), testTurn(), false)
		require.NoError(t, err)
		events, content, _, breakdown, err := runConfuciusAndCollect(t, c, []Message{{Role: "user", Content: "work"}})
		require.NoError(t, err)
		assert.Equal(t, "done", content)
		assert.False(t, breakdown.AwaitingClarification)
		assert.NotContains(t, eventTypes(events), stream.EventClarification)
		assert.NotContains(t, eventTypes(events), stream.EventFollowUps)
	})

	t.Run("dynamic subagent", func(t *testing.T) {
		client := newFake(
			fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{
				testDispatchCall("follow", SuggestFollowUpsTool, `{"questions":["Next"]}`),
			}},
			fakeResponse{content: "done", finishReason: "stop"},
		)
		sub, err := NewSubAgent(SubAgentSpec{
			Name: "child", SystemPrompt: "work", ToolRegistry: tool.NewRegistry(), Turn: testTurn(),
		}, client)
		require.NoError(t, err)
		events, content, _, err := runSubAgentAndCollect(t, sub, []Message{{Role: "user", Content: "work"}})
		require.NoError(t, err)
		assert.Equal(t, "done", content)
		assert.NotContains(t, eventTypes(events), stream.EventClarification)
		assert.NotContains(t, eventTypes(events), stream.EventFollowUps)
		assert.NotContains(t, eventsContent(events, stream.EventToolResult), `"status":"recorded"`)
	})
}

type cancelOnSecondCallClient struct {
	fake   *fakeLLMClient
	cancel context.CancelFunc
	calls  int
}

func (c *cancelOnSecondCallClient) StreamChat(ctx context.Context, req LLMRequest, onToken func(string) error, onReasoning func(string) error) (LLMResponse, error) {
	c.calls++
	if c.calls == 2 {
		c.cancel()
		return LLMResponse{}, context.Canceled
	}
	return c.fake.StreamChat(ctx, req, onToken, onReasoning)
}

func runInteractionTurn(t *testing.T, client LLMClient) []stream.StreamEvent {
	t.Helper()
	o := newTestOrchestrator(t, client)
	hub := stream.NewHub(0)
	defer hub.Close()
	err := o.Handle(context.Background(), t.TempDir(), "user-1", []Message{{Role: "user", Content: "work"}}, hub, nil, ModelOverride{})
	require.NoError(t, err)
	return drainInteractionEvents(hub)
}

func drainInteractionEvents(hub *stream.Hub) []stream.StreamEvent {
	events := []stream.StreamEvent{}
	for {
		select {
		case event := <-hub.Events():
			events = append(events, event)
		default:
			return events
		}
	}
}

func eventsContent(events []stream.StreamEvent, eventType string) string {
	var content strings.Builder
	for _, event := range events {
		if event.Type == eventType {
			content.WriteString(event.Content)
			content.WriteByte('\n')
		}
	}
	return content.String()
}
