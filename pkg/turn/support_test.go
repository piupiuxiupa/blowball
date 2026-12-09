package turn

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool/skill"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type usageLLM struct {
	usage agent.Usage
}

func (f usageLLM) StreamChat(_ context.Context, req agent.LLMRequest, onToken func(string) error, _ func(string) error) (agent.LLMResponse, error) {
	// The end-of-turn follow-up pass (the only request offering
	// suggest_follow_ups) offers no suggestions in this test.
	if strings.Contains(string(req.Tools), agent.SuggestFollowUpsTool) {
		return agent.LLMResponse{FinishReason: "stop"}, nil
	}
	if err := onToken("answer"); err != nil {
		return agent.LLMResponse{}, err
	}
	return agent.LLMResponse{Content: "answer", FinishReason: "stop", Usage: f.usage}, nil
}

func TestBuildTurnUsage_PreservesDoneContextBudget(t *testing.T) {
	for _, tc := range []struct {
		name  string
		usage agent.Usage
	}{
		{name: "provider context", usage: agent.Usage{PromptTokens: 10, CompletionTokens: 2, TotalTokens: 12, ReasoningTokens: 1}},
		{name: "missing provider context"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{
				Agents: config.AgentsConfig{
					Confucius: config.AgentConfig{Name: "Confucius", SystemPrompt: "answer the user"},
					Subagent:  config.SubAgentConfig{AgentConfig: config.AgentConfig{Name: "Subagent"}},
				},
			}
			o, err := agent.NewOrchestrator(usageLLM{usage: tc.usage}, cfg, nil, nil, skill.NewLoader("", nil), nil)
			require.NoError(t, err)
			hub := stream.NewHub(0)
			t.Cleanup(hub.Close)
			events, usage, err := NewOrchestratorAdapter(o).Handle(t.Context(), t.TempDir(), "user-1",
				[]agent.Message{{Role: "user", Content: "hi"}}, hub, TurnHooks{},
				agent.ModelOverride{Model: "gpt-test", MaxContextTokens: 200000, MaxCompletionTokens: 36000})
			require.NoError(t, err)
			for _, event := range events {
				assert.NotEqual(t, stream.EventDone, event.Type)
			}
			var doneUsage map[string]any
		drain:
			for {
				select {
				case event := <-hub.Events():
					if event.Type == stream.EventDone {
						doneUsage, _ = event.Meta[stream.MetaUsage].(map[string]any)
					}
				default:
					break drain
				}
			}
			require.NotNil(t, doneUsage)
			assert.Equal(t, doneUsage, usage)
			row, ok := BuildTurnUsage("session-1", "run-1", "user-1", "gpt-test", usage)
			require.True(t, ok)
			rawDone, err := json.Marshal(doneUsage)
			require.NoError(t, err)
			assert.JSONEq(t, string(rawDone), row.UsageJSON)
			assert.Equal(t, tc.usage.TotalTokens, row.TotalTokens)
			assert.Equal(t, tc.usage.PromptTokens+tc.usage.CompletionTokens, row.ContextTokens)
			meta, ok := usage["meta"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, 200000, meta["max_context_tokens"])
			assert.Equal(t, 159904, meta["input_budget_tokens"])
			if tc.usage.TotalTokens == 0 {
				assert.NotContains(t, meta, "context_tokens")
			}
		})
	}
}
