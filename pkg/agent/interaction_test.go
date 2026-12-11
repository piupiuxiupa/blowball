package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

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
		accepted, _ := c.executeAndRecordToolCalls(context.Background(), []ToolCall{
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
		accepted, _ := c.executeAndRecordToolCalls(context.Background(), []ToolCall{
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

// answeredTurn is a scripted response that ends a turn with the streamed
// final answer "Answer" and no tool calls.
func answeredTurn() fakeResponse {
	return fakeResponse{tokens: []string{"Ans", "wer"}, content: "Answer", finishReason: "stop"}
}

// followUpCall builds one valid suggest_follow_ups call.
func followUpCall(id string) ToolCall {
	return testDispatchCall(id, SuggestFollowUpsTool, `{"questions":[" Next? ","Deeper?"]}`)
}

// followUpsEvent returns the content of the turn's follow_ups event, or "" when
// none was emitted.
func followUpsEvent(events []stream.StreamEvent) string {
	for _, event := range events {
		if event.Type == stream.EventFollowUps {
			return event.Content
		}
	}
	return ""
}

// followUpPassRequest returns the request of the turn's single follow-up pass.
func followUpPassRequest(t *testing.T, client *fakeLLMClient) LLMRequest {
	t.Helper()
	calls := client.followUpRequests()
	require.Len(t, calls, 1)
	return calls[0]
}

func TestConfucius_FollowUpPassRunsAfterFinalAnswer(t *testing.T) {
	client := newFake(answeredTurn()).withFollowUpResponses(fakeResponse{
		finishReason: "tool_calls",
		toolCalls:    []ToolCall{followUpCall("follow")},
		usage:        Usage{PromptTokens: 7, CompletionTokens: 3, TotalTokens: 10},
	})
	o := newTestOrchestrator(t, client)
	hub := stream.NewHub(0)
	defer hub.Close()

	err := o.Handle(context.Background(), t.TempDir(), "user-1", []Message{{Role: "user", Content: "work"}}, hub, nil, ModelOverride{})

	require.NoError(t, err)
	// The pass leaves no trace on the stream except the suggestions: no
	// tool_call/tool_result pair and no token of its own.
	events := drainInteractionEvents(hub)
	assert.Equal(t, []string{
		stream.EventAgentStart,
		stream.EventToken,
		stream.EventToken,
		stream.EventFollowUps,
		stream.EventAgentEnd,
		stream.EventDone,
	}, eventTypes(events))
	assert.Equal(t, `{"questions":["Next?","Deeper?"]}`, followUpsEvent(events))
	assert.Equal(t, "Answer", strings.ReplaceAll(eventsContent(events, stream.EventToken), "\n", ""),
		"the pass must not stream a token of its own")
	// The pass is a side request: its real spend is folded into the turn usage.
	done := events[len(events)-1]
	usage, ok := done.Meta[stream.MetaUsage].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, map[string]any{"prompt_tokens": 7, "completion_tokens": 3, "total_tokens": 10}, usage["total"])
}

func TestConfucius_FollowUpPassSendsTemporaryInstructionWithOnlyTheTool(t *testing.T) {
	client := newFake(answeredTurn()).withFollowUpResponses(fakeResponse{
		finishReason: "tool_calls", toolCalls: []ToolCall{followUpCall("follow")},
	})

	runInteractionTurn(t, client)

	main := client.request(0)
	pass := followUpPassRequest(t, client)
	assert.NotContains(t, string(main.Tools), SuggestFollowUpsTool, "the main loop must not offer the tool")
	var tools openAIToolList
	require.NoError(t, json.Unmarshal(pass.Tools, &tools))
	assert.Equal(t, []string{SuggestFollowUpsTool}, openAIToolNames(tools))
	assert.Equal(t, SuggestFollowUpsDescription, tools[0].Function.Description)

	require.Len(t, pass.Messages, len(main.Messages)+2, "the finished conversation plus two messages")
	assert.Equal(t, main.Messages, pass.Messages[:len(main.Messages)], "the pass reuses the conversation as it stood")
	answer := pass.Messages[len(pass.Messages)-2]
	assert.Equal(t, "assistant", answer.Role)
	assert.Equal(t, "Answer", answer.Content)
	instruction := pass.Messages[len(pass.Messages)-1]
	assert.Equal(t, "user", instruction.Role)
	assert.Equal(t, FollowUpsInstruction, instruction.Content)
	assert.Equal(t, main.Model, pass.Model)
	assert.Equal(t, main.MaxCompletionTokens, pass.MaxCompletionTokens)
	assert.Equal(t, main.Thinking, pass.Thinking)
	assert.Equal(t, main.ReasoningEffort, pass.ReasoningEffort)
}

func TestConfucius_FollowUpPassSeesAnswerWhenClientLeavesContentEmpty(t *testing.T) {
	// Tokens stream, but the endpoint leaves the response Content empty: the
	// turn's answer then lives only in the streamed accumulation.
	client := newFake(fakeResponse{tokens: []string{"Answer"}, finishReason: "stop"}).
		withFollowUpResponses(fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{followUpCall("follow")}})

	events := runInteractionTurn(t, client)

	pass := followUpPassRequest(t, client)
	assert.Equal(t, "Answer", pass.Messages[len(pass.Messages)-2].Content)
	assert.Equal(t, `{"questions":["Next?","Deeper?"]}`, followUpsEvent(events))
}

func TestConfucius_FollowUpPassWithoutValidCallEmitsNothing(t *testing.T) {
	tests := []struct {
		name     string
		response fakeResponse
	}{
		{
			name:     "model answers in text",
			response: fakeResponse{tokens: []string{"must not stream"}, content: "must not stream", finishReason: "stop"},
		},
		{
			name:     "call has invalid arguments",
			response: fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{testDispatchCall("follow", SuggestFollowUpsTool, `{"questions":[]}`)}},
		},
		{
			name:     "model calls another tool",
			response: fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{testDispatchCall("read", "xizhi_read_file", `{}`)}},
		},
		{
			name:     "request fails",
			response: fakeResponse{err: errors.New("boom")},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newFake(answeredTurn()).withFollowUpResponses(tt.response)

			events, content, _, _, err := runConfuciusAndCollect(t, newTestConfucius(t, client, nil), []Message{{Role: "user", Content: "work"}})

			require.NoError(t, err, "a fruitless pass must never fail the turn")
			assert.Equal(t, "Answer", content)
			assert.Empty(t, followUpsEvent(events))
			assert.Equal(t, []string{
				stream.EventAgentStart, stream.EventToken, stream.EventToken, stream.EventAgentEnd,
			}, eventTypes(events))
		})
	}
}

func TestConfucius_FollowUpPassSkippedWithoutNaturalFinalAnswer(t *testing.T) {
	tests := []struct {
		name        string
		interactive bool
		maxRounds   int
		responses   []fakeResponse
		wantCalls   int
	}{
		{
			name:        "clarification",
			interactive: true,
			maxRounds:   5,
			responses: []fakeResponse{{finishReason: "tool_calls", toolCalls: []ToolCall{
				testDispatchCall("clarify", ClarificationTool, `{"question":"Pick","options":["A","B"]}`),
			}}},
			wantCalls: 1,
		},
		{
			name:        "turn fails",
			interactive: true,
			maxRounds:   5,
			responses:   []fakeResponse{{err: errors.New("boom")}},
			wantCalls:   1,
		},
		{
			name:        "model returns nothing",
			interactive: true,
			maxRounds:   5,
			responses:   []fakeResponse{{finishReason: "stop"}},
			wantCalls:   1,
		},
		{
			name:        "round cap wrap-up",
			interactive: true,
			maxRounds:   1,
			responses: []fakeResponse{
				{finishReason: "tool_calls", toolCalls: []ToolCall{testDispatchCall("read", "xizhi_read_file", `{}`)}},
				{content: "wrapped", finishReason: "stop"},
			},
			wantCalls: 2,
		},
		{name: "scheduled root", interactive: false, maxRounds: 5, responses: []fakeResponse{answeredTurn()}, wantCalls: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newFake(tt.responses...)
			reg := tool.NewRegistry()
			c, err := newConfucius(config.AgentConfig{
				Name: "Confucius", SystemPrompt: "test", Tools: []string{}, MaxRounds: tt.maxRounds,
			}, client, reg, testSpawnCoordinator(reg, nil), testTurn(), tt.interactive, false)
			require.NoError(t, err)

			events, _, _, _, _ := runConfuciusAndCollect(t, c, []Message{{Role: "user", Content: "work"}})

			assert.Equal(t, tt.wantCalls, client.requestCount())
			assert.Empty(t, client.followUpRequests())
			assert.Empty(t, followUpsEvent(events))
		})
	}
}

func TestConfucius_FollowUpPassRunsAfterFormatCorrection(t *testing.T) {
	const wrong = "[draft](blowball://workspace/reports/report.html)"
	const corrected = "[report](blowball://workspace/reports/report.docx)"
	client := newFake(
		fakeResponse{tokens: []string{wrong}, content: wrong, finishReason: "stop"},
		fakeResponse{tokens: []string{corrected}, content: corrected, finishReason: "stop"},
	).withFollowUpResponses(fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{followUpCall("follow")}})
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{
		{inspection: mismatchArtifactInspection("docx")},
		{inspection: validArtifactInspection("docx")},
	}}
	c := newArtifactConfucius(t, client, 5)

	events, content, _, breakdown, err := runConfuciusAndCollectContext(t, c,
		[]Message{{Role: "user", Content: "make a report"}}, artifactTurnContext("docx", validator))

	require.NoError(t, err)
	assert.Equal(t, corrected, content)
	assert.Equal(t, 2, client.requestCount(), "the pass must not interrupt the correction loop")
	assert.Equal(t, `{"questions":["Next?","Deeper?"]}`, followUpsEvent(events))
	assert.False(t, breakdown.AwaitingClarification)
	pass := followUpPassRequest(t, client)
	assert.Equal(t, corrected, pass.Messages[len(pass.Messages)-2].Content)
	assert.Equal(t, stream.EventAgentEnd, events[len(events)-1].Type)
}

func TestConfucius_FollowUpPassTimeoutDoesNotFailTurn(t *testing.T) {
	oldTimeout := followUpsTimeout
	followUpsTimeout = 20 * time.Millisecond
	t.Cleanup(func() { followUpsTimeout = oldTimeout })

	client := &hangingFollowUpClient{fake: newFake(answeredTurn())}

	events, content, _, _, err := runConfuciusAndCollect(t, newTestConfucius(t, client, nil), []Message{{Role: "user", Content: "work"}})

	require.NoError(t, err, "a slow pass must not fail or hold the finished turn")
	assert.Equal(t, "Answer", content)
	assert.Empty(t, followUpsEvent(events))
	assert.Equal(t, stream.EventAgentEnd, events[len(events)-1].Type)
}

func TestConfucius_FollowUpPassCancellationFailsTurn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	// The pass is the turn's second model request: cancelling during it must
	// still surface as a cancelled turn, not as a completed one.
	client := &cancelOnSecondCallClient{fake: newFake(answeredTurn()), cancel: cancel}
	c := newTestConfucius(t, client, nil)

	events, _, _, _, err := runConfuciusAndCollectContext(t, c, []Message{{Role: "user", Content: "work"}}, ctx)

	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, followUpsEvent(events))
	assert.NotContains(t, eventTypes(events), stream.EventAgentEnd)
}

// A real streaming client can finish SSE and return a nil error while its
// cleanup observes a concurrent parent cancellation. The successful response
// must not be accepted after that cancellation.
func TestConfucius_FollowUpPassSuccessfulResponseHonorsParentCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	client := &cancelAfterSuccessfulFollowUpClient{
		fake: newFake().withFollowUpResponses(fakeResponse{
			finishReason: "tool_calls", toolCalls: []ToolCall{followUpCall("follow")},
		}),
		cancel: cancel,
	}
	c := newTestConfucius(t, client, nil)
	var total Usage
	byAgent := map[string]Usage{}

	err := c.collectFollowUps(ctx, []Message{{Role: "user", Content: "work"}}, "Answer", &total, byAgent)

	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, c.followUps, "a cancelled turn must not accept suggestions")
}

// cancelAfterSuccessfulFollowUpClient models the real client's successful
// return racing with parent cancellation during response cleanup.
type cancelAfterSuccessfulFollowUpClient struct {
	fake   *fakeLLMClient
	cancel context.CancelFunc
}

func (c *cancelAfterSuccessfulFollowUpClient) StreamChat(ctx context.Context, req LLMRequest, onToken func(string) error, onReasoning func(string) error) (LLMResponse, error) {
	resp, err := c.fake.StreamChat(ctx, req, onToken, onReasoning)
	if isFollowUpPass(req) {
		c.cancel()
	}
	return resp, err
}

// hangingFollowUpClient answers the main loop from the scripted responses and
// parks the follow-up pass until its context expires.
type hangingFollowUpClient struct {
	fake *fakeLLMClient
}

func (c *hangingFollowUpClient) StreamChat(ctx context.Context, req LLMRequest, onToken func(string) error, onReasoning func(string) error) (LLMResponse, error) {
	if isFollowUpPass(req) {
		<-ctx.Done()
		return LLMResponse{}, ctx.Err()
	}
	return c.fake.StreamChat(ctx, req, onToken, onReasoning)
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
			// suggest_follow_ups is never offered to the main loop; only the
			// end-of-turn pass carries it.
			assert.NotContains(t, tools, SuggestFollowUpsTool)
			if scheduled {
				assert.NotContains(t, tools, ClarificationTool)
				assert.Nil(t, root.(*Confucius).followUpsTools)
				return
			}
			assert.Contains(t, tools, ClarificationTool)
			assert.Contains(t, string(root.(*Confucius).followUpsTools), SuggestFollowUpsTool)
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
		c, err := newConfucius(testConfuciusConfig(), client, reg, testSpawnCoordinator(reg, nil), testTurn(), false, false)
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

// cancelOnSecondCallClient cancels the turn context on its second model
// request and fails that request, modelling a cancel that lands mid-request.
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
