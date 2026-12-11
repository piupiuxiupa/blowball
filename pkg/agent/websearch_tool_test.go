package agent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/tool"
	"github.com/lush/blowball/pkg/tool/skill"
	"github.com/lush/blowball/pkg/tool/webfetch"
	"github.com/lush/blowball/pkg/tool/websearch"
)

type stubWebSearchClient struct {
	response websearch.SearchResponse
	err      error
	calls    int
}

func (s *stubWebSearchClient) Search(context.Context, string, string) (websearch.SearchResponse, error) {
	s.calls++
	if s.err != nil {
		return websearch.SearchResponse{}, s.err
	}
	return s.response, nil
}

func TestOrchestratorFactory_WebSearchRegistrationAndAuthorization(t *testing.T) {
	for _, tt := range []struct {
		name          string
		enabled       bool
		tools         []string
		wantAvailable bool
		wantErr       string
	}{
		{name: "enabled and authorized", enabled: true, tools: []string{websearch.Name}, wantAvailable: true},
		{name: "enabled but unauthorized", enabled: true, wantAvailable: false},
		{name: "disabled but referenced", enabled: false, tools: []string{websearch.Name}, wantErr: "unknown tools"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			baseRegistry := tool.NewRegistry()
			require.NoError(t, websearch.Register(baseRegistry, config.WebSearchConfig{
				Enabled: tt.enabled, Model: "search-model",
			}, &stubWebSearchClient{}))
			cfg := &config.Config{
				OpenAI: config.OpenAIConfig{APIKey: "test"},
				Agents: config.AgentsConfig{
					Confucius: config.AgentConfig{Name: "Confucius", SystemPrompt: "root", Tools: tt.tools},
					Subagent: config.SubAgentConfig{AgentConfig: config.AgentConfig{
						Name: "Subagent", SystemPrompt: "subagent", Tools: []string{},
					}},
				},
			}
			orchestrator, err := NewOrchestrator(newFake(), cfg, baseRegistry, nil, skill.NewLoader("", nil), nil)
			require.NoError(t, err)
			root, closer, err := orchestrator.factory.Build(t.Context(), t.TempDir(), "user-1", ModelOverride{})
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.ErrorContains(t, err, tt.wantErr)
				assert.Nil(t, root)
				closeTurn(closer)
				return
			}
			require.NoError(t, err)
			defer closeTurn(closer)
			confucius, ok := root.(*Confucius)
			require.True(t, ok)
			_, available := confucius.toolRegistry.Get(websearch.Name)
			assert.Equal(t, tt.wantAvailable, available)
			if tt.wantAvailable {
				assert.Contains(t, string(confucius.toolsJSON), `"name":"web_search"`)
				assert.Contains(t, string(confucius.toolsJSON), `"type":"function"`)
			} else {
				assert.NotContains(t, string(confucius.toolsJSON), `"name":"web_search"`)
			}
		})
	}
}

func TestWebSearchFailureEnvelopeParallelToolAndUsageIsolation(t *testing.T) {
	search := &stubWebSearchClient{err: errors.New("provider search failed")}
	registry := tool.NewRegistry()
	require.NoError(t, websearch.Register(registry, config.WebSearchConfig{Enabled: true, Model: "search-model"}, search))
	echoCalls := 0
	require.NoError(t, registry.Register(&tool.ToolSpec{
		Name:           "echo",
		ParametersJSON: json.RawMessage(`{"type":"object"}`),
		Execute: func(context.Context, json.RawMessage) (any, error) {
			echoCalls++
			return "ok", nil
		},
	}))
	confucius, err := NewConfucius(config.AgentConfig{
		Name: "Confucius", SystemPrompt: "test", Tools: []string{websearch.Name, "echo"},
	}, newFake(), registry, testSpawnCoordinator(registry, nil), testTurn())
	require.NoError(t, err)
	confucius.sources = &sourceLedger{}

	total := Usage{PromptTokens: 10, CompletionTokens: 2, TotalTokens: 12}
	byAgent := map[string]Usage{"Confucius": {PromptTokens: 10, CompletionTokens: 2, TotalTokens: 12}}
	wantTotal, wantByAgent := total, map[string]Usage{"Confucius": byAgent["Confucius"]}
	var round []Message
	awaiting, _ := confucius.executeAndRecordToolCalls(t.Context(), []ToolCall{
		testDispatchCall("search-1", websearch.Name, `{"query":"current events"}`),
		testDispatchCall("echo-1", "echo", `{}`),
	}, &recordingHub{}, newRetryBudget(0), newTurnMeta(), &total, byAgent, &round, 2)

	assert.False(t, awaiting)
	assert.Equal(t, 1, search.calls)
	assert.Equal(t, 1, echoCalls, "an independent parallel tool must still execute")
	require.Len(t, round, 2)
	assert.Equal(t, "search-1", round[0].ToolCallID)
	assert.JSONEq(t, `{"status":1,"error":"web_search: provider search failed"}`, round[0].Content)
	assert.Equal(t, "echo-1", round[1].ToolCallID)
	assert.JSONEq(t, `{"status":0,"result":"ok"}`, round[1].Content)
	assert.Equal(t, wantTotal, total, "registry search must not add sidecar usage")
	assert.Equal(t, wantByAgent, byAgent)
	assert.Empty(t, confucius.sources.records)
}

func TestWebSearchSourcesDoNotEnterCitationLedger(t *testing.T) {
	ledger := &sourceLedger{}
	searchResult := websearch.SearchResponse{
		Answer: "answer",
		Searches: []websearch.Search{{
			Query: "query", Sources: []string{"https://example.com/search-only"},
		}},
		SearchCount: 1,
	}
	ledger.capture(testDispatchCall("search-1", websearch.Name, `{"query":"query"}`), renderToolResult(searchResult, nil))
	assert.Empty(t, ledger.records)

	reviewer := &fakeCitationReviewer{results: []CitationReviewResult{{
		Pass: false, Issues: []CitationReviewIssue{{Excerpt: "answer", Kind: "missing_source", Reason: "web_search is not review evidence"}},
	}}}
	confucius := &Confucius{cfg: config.AgentConfig{Name: "Confucius"}, citeSourcesEnabled: true, citationReviewer: reviewer, sources: ledger}
	searchCitation := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall(
		"cite-search", CiteSourcesTool, `{"content":"[answer](https://example.com/search-only)"}`,
	), &recordingHub{}, true)
	assert.True(t, searchCitation.isError)
	assert.Contains(t, searchCitation.content, "web_search is not review evidence")

	ledger.capture(testDispatchCall("web-1", webfetch.Name, `{"url":"https://example.com"}`), renderToolResult(map[string]any{
		"url": "https://example.com/final", "body": "actual fetched evidence",
	}, nil))
	webCitation := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall(
		"cite-web", CiteSourcesTool, `{"content":"[actual fetched evidence](https://example.com/final)"}`,
	), &recordingHub{}, true)
	assert.False(t, webCitation.isError)
	assert.Equal(t, `[actual fetched evidence](https://example.com/final)`, webCitation.terminalContent)
}
