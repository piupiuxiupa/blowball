package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool"
	"github.com/lush/blowball/pkg/tool/luban"
	"github.com/lush/blowball/pkg/tool/skill"
	"github.com/lush/blowball/pkg/tool/xizhi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

// newTestOrchestrator constructs an Orchestrator against a fake client and a
// minimal config. The Chongzhi agent built inside the factory has tools
// bound to a temporary workspace via xizhi.RegisterAll; we don't exercise
// them here, but the factory must not error.
func newTestOrchestrator(t *testing.T, client LLMClient) *Orchestrator {
	t.Helper()
	cfg := &config.Config{
		OpenAI: config.OpenAIConfig{APIKey: "test"},
		Agents: config.AgentsConfig{
			Confucius: config.AgentConfig{
				Name:         "Confucius",
				SystemPrompt: "you are confucius",
				Tools:        []string{},
			},
			Subagent: config.SubAgentConfig{
				AgentConfig: config.AgentConfig{
					Name:         "Chongzhi",
					SystemPrompt: "you are chongzhi",
					Tools:        []string{"xizhi_write_file", "xizhi_read_file", "xizhi_modify_file"},
				},
				MaxDepth:         1,
				MaxConcurrent:    4,
				MaxTotalPerTurn:  12,
				MaxSnapshotBytes: 1 << 20,
			},
		},
	}
	o, err := NewOrchestrator(client, cfg, nil, nil, skill.NewLoader("", nil), nil)
	require.NoError(t, err)
	return o
}

func TestOrchestrator_Build_RendersConfiguredSubagentBudget(t *testing.T) {
	defer goleak.VerifyNone(t)

	cfg := &config.Config{
		OpenAI: config.OpenAIConfig{APIKey: "test"},
		Agents: config.AgentsConfig{
			Confucius: config.AgentConfig{Name: "Confucius", SystemPrompt: "you are confucius"},
			Subagent: config.SubAgentConfig{
				AgentConfig:      config.AgentConfig{Name: "Subagent", SystemPrompt: "you are a subagent"},
				MaxDepth:         2,
				MaxConcurrent:    3,
				MaxTotalPerTurn:  7,
				MaxSnapshotBytes: 1 << 20,
			},
		},
	}
	o, err := NewOrchestrator(newFake(), cfg, nil, nil, skill.NewLoader("", nil), nil)
	require.NoError(t, err)

	root, closer, err := o.factory.Build(context.Background(), t.TempDir(), "user-1", ModelOverride{})
	require.NoError(t, err)
	defer closeTurn(closer)

	assert.Contains(t, root.SystemPrompt(), "At most 3 sub-agents may run concurrently")
	assert.Contains(t, root.SystemPrompt(), "At most 7 spawn_subagent dispatches")
	assert.Contains(t, root.SystemPrompt(), "at most 2 levels below Confucius")
}

// TestOrchestrator_Build_AllXizhiToolsInBaseRegistry is a regression test for
// the duplicate-registration crash when a new xizhi tool (e.g. xizhi_delete) is
// enabled. The base registry is populated at startup via xizhi.RegisterAll (see
// cmd/blowball/serve.go), so it already holds a copy of every enabled xizhi
// tool. buildAgentRegistry then re-registers xizhi tools against the per-user
// workspace root and MUST skip the base-registry copies via isXizhiTool. If a
// new xizhi tool is missing from isXizhiTool's switch, the skip fails and the
// second Register returns "already registered".
func TestOrchestrator_Build_AllXizhiToolsInBaseRegistry(t *testing.T) {
	defer goleak.VerifyNone(t)

	xizhiCfg := config.XizhiConfig{
		Read:      config.XizhiToolConfig{Enabled: true},
		Write:     config.XizhiToolConfig{Enabled: true},
		Modify:    config.XizhiToolConfig{Enabled: true},
		ListFiles: config.XizhiToolConfig{Enabled: true},
		Tree:      config.XizhiToolConfig{Enabled: true},
		Find:      config.XizhiToolConfig{Enabled: true},
		Delete:    config.XizhiToolConfig{Enabled: true},
	}
	// Mirror startup: the base registry is populated with ALL enabled xizhi tools.
	baseReg := tool.NewRegistry()
	xizhi.RegisterAll(baseReg, t.TempDir(), xizhiCfg, nil)

	client := newFake(fakeResponse{
		tokens:       []string{"done"},
		content:      "done",
		finishReason: "stop",
		usage:        Usage{PromptTokens: 10, CompletionTokens: 1, TotalTokens: 11},
	})
	cfg := &config.Config{
		OpenAI: config.OpenAIConfig{APIKey: "test"},
		Tools:  config.ToolsConfig{Xizhi: xizhiCfg},
		Agents: config.AgentsConfig{
			Confucius: config.AgentConfig{
				Name: "Confucius", SystemPrompt: "you are confucius"},
			Subagent: config.SubAgentConfig{
				AgentConfig: config.AgentConfig{
					Name: "Chongzhi", SystemPrompt: "you are chongzhi",
					Tools: []string{"xizhi_write_file", "xizhi_delete"},
				},
				MaxDepth:         1,
				MaxConcurrent:    4,
				MaxTotalPerTurn:  12,
				MaxSnapshotBytes: 1 << 20,
			},
		},
	}

	o, err := NewOrchestrator(client, cfg, baseReg, nil, skill.NewLoader("", nil), nil)
	require.NoError(t, err)

	hub := stream.NewHub(0)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	err = o.Handle(ctx, t.TempDir(), "user-1", []Message{{Role: "user", Content: "hi"}}, hub, nil, ModelOverride{})
	require.NoError(t, err)
	hub.Close()
}

func TestOrchestrator_Handle_FullFlow(t *testing.T) {
	defer goleak.VerifyNone(t)
	client := newFake(
		fakeResponse{
			tokens:       []string{"hello"},
			content:      "hello",
			finishReason: "stop",
			usage:        Usage{PromptTokens: 10, CompletionTokens: 1, TotalTokens: 11},
		},
	)
	o := newTestOrchestrator(t, client)

	hub := stream.NewHub(0)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	type res struct{ err error }
	resCh := make(chan res, 1)
	go func() {
		resCh <- res{err: o.Handle(ctx, t.TempDir(), "user-1", []Message{{Role: "user", Content: "hi"}}, hub, nil, ModelOverride{})}
	}()

	var events []stream.StreamEvent
consumer:
	for {
		select {
		case e := <-hub.Events():
			events = append(events, e)
		case r := <-resCh:
			require.NoError(t, r.err)
		drain:
			for {
				select {
				case e := <-hub.Events():
					events = append(events, e)
				default:
					break drain
				}
			}
			break consumer
		case <-time.After(3 * time.Second):
			t.Fatal("orchestrator did not finish")
		}
	}
	hub.Close()

	// Event sequence: agent_start (Confucius), token (Confucius), agent_end
	// (Confucius), done.
	types := eventTypes(events)
	assert.Equal(t, stream.EventAgentStart, types[0])
	assert.Equal(t, stream.EventDone, types[len(types)-1])

	// The done event must carry Meta.usage with token totals.
	var doneEvent *stream.StreamEvent
	for i := range events {
		if events[i].Type == stream.EventDone {
			doneEvent = &events[i]
		}
	}
	require.NotNil(t, doneEvent, "expected a done event")
	usage, ok := doneEvent.Meta[stream.MetaUsage].(map[string]any)
	require.True(t, ok, "done event Meta.usage must be map[string]any; got %T", doneEvent.Meta[stream.MetaUsage])
	// New authoritative shape (turn-cost-tracking spec): nested total/by_agent/meta.
	total, ok := usage["total"].(map[string]any)
	require.True(t, ok, "done event Meta.usage.total must be map[string]any; got %T", usage["total"])
	assert.Equal(t, 11, total["total_tokens"])
	assert.Equal(t, 10, total["prompt_tokens"])
	assert.Equal(t, 1, total["completion_tokens"])
	byAgent, ok := usage["by_agent"].(map[string]any)
	require.True(t, ok, "done event Meta.usage.by_agent must be map[string]any; got %T", usage["by_agent"])
	assert.Contains(t, byAgent, stream.AgentConfucius, "by_agent must include Confucius")
	meta, ok := usage["meta"].(map[string]any)
	require.True(t, ok, "done event Meta.usage.meta must be map[string]any; got %T", usage["meta"])
	assert.Equal(t, false, meta["parallel"])

	// Round 1 must have included Confucius's system prompt + user message.
	req := client.lastRequest()
	require.NotEmpty(t, req.Messages)
	assert.Equal(t, "system", req.Messages[0].Role)
	assert.Contains(t, req.Messages[0].Content, "confucius")
	assert.Equal(t, "user", req.Messages[1].Role)
	assert.Equal(t, "hi", req.Messages[1].Content)
	assert.Equal(t, "user", req.Messages[2].Role)
	assert.Contains(t, req.Messages[2].Content, "<current_status>")
}

func TestOrchestrator_DoneContextBudget(t *testing.T) {
	for _, tc := range []struct {
		name        string
		override    ModelOverride
		usage       Usage
		err         error
		wantWindow  int
		wantBudget  int
		wantContext int
	}{
		{
			name: "resolved turn budget",
			override: ModelOverride{Model: "gpt-test", MaxContextTokens: 200000,
				MaxCompletionTokens: 36000},
			usage:      Usage{PromptTokens: 10, CompletionTokens: 2, TotalTokens: 12, ReasoningTokens: 1},
			wantWindow: 200000, wantBudget: 159904, wantContext: 12,
		},
		{
			name: "different turn budget",
			override: ModelOverride{Model: "gpt-test", MaxContextTokens: 128000,
				MaxCompletionTokens: 512},
			usage:      Usage{PromptTokens: 10, CompletionTokens: 2, TotalTokens: 12},
			wantWindow: 128000, wantBudget: 123392, wantContext: 12,
		},
		{
			name: "provider did not report context",
			override: ModelOverride{Model: "gpt-test", MaxContextTokens: 200000,
				MaxCompletionTokens: 36000},
			wantWindow: 200000, wantBudget: 159904,
		},
		{
			name: "failed turn without provider context",
			override: ModelOverride{Model: "gpt-test", MaxContextTokens: 200000,
				MaxCompletionTokens: 36000},
			err: errors.New("provider failed"), wantWindow: 200000, wantBudget: 159904,
		},
		{
			name:     "disabled budget",
			override: ModelOverride{Model: "gpt-test", MaxCompletionTokens: 512},
			usage:    Usage{PromptTokens: 10, CompletionTokens: 2, TotalTokens: 12}, wantContext: 12,
		},
		{
			name:     "non-positive window",
			override: ModelOverride{Model: "gpt-test", MaxContextTokens: -1, MaxCompletionTokens: 512},
			usage:    Usage{PromptTokens: 10, CompletionTokens: 2, TotalTokens: 12}, wantContext: 12,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, entry := range []string{"Handle", "HandleWithSeams"} {
				t.Run(entry, func(t *testing.T) {
					client := newFake(fakeResponse{content: "answer", finishReason: "stop", usage: tc.usage, err: tc.err})
					o := newTestOrchestrator(t, client)
					hub := stream.NewHub(0)
					t.Cleanup(hub.Close)
					messages := []Message{{Role: "user", Content: "hi"}}
					var err error
					if entry == "Handle" {
						err = o.Handle(t.Context(), t.TempDir(), "user-1", messages, hub, nil, tc.override)
					} else {
						err = o.HandleWithSeams(t.Context(), t.TempDir(), "user-1", messages, hub, nil, nil, nil, tc.override)
					}
					if tc.err != nil {
						require.ErrorIs(t, err, tc.err)
					} else {
						require.NoError(t, err)
					}

					var usage map[string]any
				drain:
					for {
						select {
						case event := <-hub.Events():
							if event.Type == stream.EventDone {
								usage, _ = event.Meta[stream.MetaUsage].(map[string]any)
							}
						default:
							break drain
						}
					}
					require.NotNil(t, usage)
					total, ok := usage["total"].(map[string]any)
					require.True(t, ok)
					assert.Equal(t, tc.usage.PromptTokens, total["prompt_tokens"])
					assert.Equal(t, tc.usage.CompletionTokens, total["completion_tokens"])
					assert.Equal(t, tc.usage.TotalTokens, total["total_tokens"])
					byAgent, ok := usage["by_agent"].(map[string]any)
					require.True(t, ok)
					if tc.err == nil {
						assert.Equal(t, total, byAgent[stream.AgentConfucius])
					} else {
						assert.Empty(t, byAgent)
					}
					meta, ok := usage["meta"].(map[string]any)
					require.True(t, ok)
					assert.Equal(t, false, meta["parallel"])
					if tc.wantWindow > 0 {
						assert.Equal(t, tc.wantWindow, meta["max_context_tokens"])
					} else {
						assert.NotContains(t, meta, "max_context_tokens")
					}
					if tc.wantBudget > 0 {
						assert.Equal(t, tc.wantBudget, meta["input_budget_tokens"])
					} else {
						assert.NotContains(t, meta, "input_budget_tokens")
					}
					if tc.wantContext > 0 {
						assert.Equal(t, tc.wantContext, meta["context_tokens"])
					} else {
						assert.NotContains(t, meta, "context_tokens")
					}
				})
			}
		})
	}
}

func TestOrchestrator_DoneContextBudgetLastRound(t *testing.T) {
	client := newFake(
		fakeResponse{
			finishReason: "tool_calls",
			toolCalls: []ToolCall{{ID: "plan-1", Function: ToolCallFunction{
				Name: UpdatePlanTool, Arguments: `{"steps":[{"step":"answer","status":"in_progress"}]}`,
			}}},
			usage: Usage{PromptTokens: 50000, CompletionTokens: 5000, TotalTokens: 55000},
		},
		fakeResponse{content: "answer", finishReason: "stop",
			usage: Usage{PromptTokens: 88000, CompletionTokens: 2000, TotalTokens: 90000}},
	)
	o := newTestOrchestrator(t, client)
	hub := stream.NewHub(0)
	t.Cleanup(hub.Close)
	require.NoError(t, o.Handle(t.Context(), t.TempDir(), "user-1", []Message{{Role: "user", Content: "hi"}},
		hub, nil, ModelOverride{Model: "gpt-test", MaxContextTokens: 200000, MaxCompletionTokens: 36000}))

	var usage map[string]any
drain:
	for {
		select {
		case event := <-hub.Events():
			if event.Type == stream.EventDone {
				usage, _ = event.Meta[stream.MetaUsage].(map[string]any)
			}
		default:
			break drain
		}
	}
	require.NotNil(t, usage)
	total, ok := usage["total"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, 145000, total["total_tokens"])
	meta, ok := usage["meta"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, 90000, meta["context_tokens"], "context is the last round, not cumulative spend")
	assert.Equal(t, 200000, meta["max_context_tokens"])
	assert.Equal(t, 159904, meta["input_budget_tokens"])
}

func TestOrchestrator_ExternalMCPTool(t *testing.T) {
	defer goleak.VerifyNone(t)

	var toolCalled bool
	baseReg := tool.NewRegistry()
	require.NoError(t, baseReg.Register(
		&tool.ToolSpec{
			Name:           "external_greet",
			Description:    "external greeting tool",
			ParametersJSON: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}},"required":["name"]}`),
			Execute: func(ctx context.Context, args json.RawMessage) (any, error) {
				toolCalled = true
				return "hello from external", nil
			},
		}))

	client := newFake(
		fakeResponse{
			tokens:       []string{"call"},
			content:      "",
			finishReason: "tool_calls",
			toolCalls: []ToolCall{{
				ID: "tc_1",
				Function: ToolCallFunction{
					Name:      "external_greet",
					Arguments: `{"name":"world"}`,
				},
			}},
			usage: Usage{PromptTokens: 10, CompletionTokens: 1, TotalTokens: 11},
		},
		fakeResponse{
			tokens:       []string{"done"},
			content:      "done",
			finishReason: "stop",
			usage:        Usage{PromptTokens: 5, CompletionTokens: 1, TotalTokens: 6},
		},
	)

	cfg := &config.Config{
		OpenAI: config.OpenAIConfig{APIKey: "test"},
		Agents: config.AgentsConfig{
			Confucius: config.AgentConfig{
				Name:         "Confucius",
				SystemPrompt: "you are confucius",
				Tools:        []string{"external_greet"},
			},
			Subagent: config.SubAgentConfig{
				AgentConfig: config.AgentConfig{
					Name:         "Chongzhi",
					SystemPrompt: "you are chongzhi",
					Tools:        []string{"xizhi_write_file"},
				},
				MaxDepth:         1,
				MaxConcurrent:    4,
				MaxTotalPerTurn:  12,
				MaxSnapshotBytes: 1 << 20,
			},
		},
	}
	o, err := NewOrchestrator(client, cfg, baseReg, nil, skill.NewLoader("", nil), nil)
	require.NoError(t, err)

	hub := stream.NewHub(0)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	err = o.Handle(ctx, t.TempDir(), "user-1", []Message{{Role: "user", Content: "hi"}}, hub, nil, ModelOverride{})
	require.NoError(t, err)
	hub.Close()

	require.True(t, toolCalled, "external MCP proxy tool should have been called")
}

func TestOrchestrator_MCPToolFiltering(t *testing.T) {
	defer goleak.VerifyNone(t)

	baseReg := tool.NewRegistry()
	require.NoError(t, baseReg.Register(&tool.ToolSpec{
		Name:        "remote_search",
		Description: "search the web",
		Execute:     func(ctx context.Context, args json.RawMessage) (any, error) { return "", nil },
	}))
	require.NoError(t, baseReg.Register(&tool.ToolSpec{
		Name:        "remote_fetch",
		Description: "fetch a url",
		Execute:     func(ctx context.Context, args json.RawMessage) (any, error) { return "", nil },
	}))

	client := newFake(fakeResponse{
		tokens:       []string{"done"},
		content:      "done",
		finishReason: "stop",
		usage:        Usage{PromptTokens: 10, CompletionTokens: 1, TotalTokens: 11},
	})

	cfg := &config.Config{
		OpenAI: config.OpenAIConfig{APIKey: "test"},
		Agents: config.AgentsConfig{
			Confucius: config.AgentConfig{
				Name:         "Confucius",
				SystemPrompt: "you are confucius",
				MCP: config.AgentMCPConfig{
					Servers: []config.AgentMCPServerConfig{{
						Name:  "remote",
						Tools: []string{"remote_search"},
					}},
				},
			},
			Subagent: config.SubAgentConfig{
				AgentConfig: config.AgentConfig{
					Name:         "Chongzhi",
					SystemPrompt: "you are chongzhi",
					Tools:        []string{"xizhi_write_file"},
				},
				MaxDepth:         1,
				MaxConcurrent:    4,
				MaxTotalPerTurn:  12,
				MaxSnapshotBytes: 1 << 20,
			},
		},
	}
	serverTools := map[string][]string{"remote": {"remote_search", "remote_fetch"}}
	o, err := NewOrchestrator(client, cfg, baseReg, serverTools, skill.NewLoader("", nil), nil)
	require.NoError(t, err)

	hub := stream.NewHub(0)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	err = o.Handle(ctx, t.TempDir(), "user-1", []Message{{Role: "user", Content: "hi"}}, hub, nil, ModelOverride{})
	require.NoError(t, err)
	hub.Close()

	req := client.lastRequest()
	require.NotNil(t, req.Tools)
	var tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	require.NoError(t, json.Unmarshal(req.Tools, &tools))
	names := make(map[string]bool, len(tools))
	for _, t2 := range tools {
		names[t2.Function.Name] = true
	}
	assert.True(t, names["remote_search"], "allowed tool must be present")
	assert.False(t, names["remote_fetch"], "disallowed tool must be absent")
	assert.False(t, names["remote_fetch"], "disallowed tool must be absent")

	// System prompt should mention allowed MCP tool but not the disallowed one.
	prompt := req.Messages[0].Content
	assert.Contains(t, prompt, "remote_search")
	assert.NotContains(t, prompt, "remote_fetch")
}

// TestOrchestrator_CiteSourcesNamesOperatorMCPServers: operator MCP tools
// reach the model under their registered name alone, and that name is not
// the server cite_sources matches on (2026-12-09: a model cited
// FinGeneralQuery with mcp_server "FinGeneralQuery" five times). The tool
// description therefore names the server of every operator tool the agent
// holds, and only those.
func TestOrchestrator_CiteSourcesNamesOperatorMCPServers(t *testing.T) {
	defer goleak.VerifyNone(t)

	baseReg := tool.NewRegistry()
	for _, name := range []string{"remote_search", "remote_fetch"} {
		require.NoError(t, baseReg.Register(&tool.ToolSpec{
			Name:        name,
			Description: "a remote tool",
			Execute:     func(context.Context, json.RawMessage) (any, error) { return "", nil },
		}))
	}
	client := newFake(fakeResponse{
		tokens:       []string{"done"},
		content:      "done",
		finishReason: "stop",
		usage:        Usage{PromptTokens: 10, CompletionTokens: 1, TotalTokens: 11},
	})
	cfg := &config.Config{
		OpenAI: config.OpenAIConfig{APIKey: "test"},
		Agents: config.AgentsConfig{
			Confucius: config.AgentConfig{
				Name:         "Confucius",
				SystemPrompt: "you are confucius",
				MCP: config.AgentMCPConfig{
					Servers: []config.AgentMCPServerConfig{{
						Name:  "remote",
						Tools: []string{"remote_search"},
					}},
				},
			},
			Subagent: config.SubAgentConfig{
				AgentConfig: config.AgentConfig{
					Name:         "Chongzhi",
					SystemPrompt: "you are chongzhi",
					Tools:        []string{"xizhi_write_file"},
				},
				MaxDepth:         1,
				MaxConcurrent:    4,
				MaxTotalPerTurn:  12,
				MaxSnapshotBytes: 1 << 20,
			},
		},
	}
	serverTools := map[string][]string{"remote": {"remote_search", "remote_fetch"}}
	o, err := NewOrchestrator(client, cfg, baseReg, serverTools, skill.NewLoader("", nil), nil)
	require.NoError(t, err)

	hub := stream.NewHub(0)
	ctx, cancel := context.WithTimeout(WithCiteSources(t.Context(), true), 4*time.Second)
	defer cancel()

	require.NoError(t, o.Handle(ctx, t.TempDir(), "user-1", []Message{{Role: "user", Content: "hi"}}, hub, nil, ModelOverride{}))
	hub.Close()

	var tools openAIToolList
	require.NoError(t, json.Unmarshal(client.lastRequest().Tools, &tools))
	cite := slices.IndexFunc(tools, func(entry openAITool) bool { return entry.Function.Name == CiteSourcesTool })
	require.GreaterOrEqual(t, cite, 0, "the interactive root is offered cite_sources")
	assert.Equal(t, CiteSourcesDescription+
		` MCP tools registered directly in your tools, with the mcp_server to use for each: remote_search → "remote".`,
		tools[cite].Function.Description)
	search := slices.IndexFunc(tools, func(entry openAITool) bool { return entry.Function.Name == "remote_search" })
	require.GreaterOrEqual(t, search, 0)
	assert.Equal(t, "a remote tool", tools[search].Function.Description, "the operator tool's own description stays untouched")
	assert.Contains(t, client.lastRequest().Messages[0].Content, "## Source Citations")
}

func TestOrchestrator_CiteSourcesDefaultDisabled(t *testing.T) {
	defer goleak.VerifyNone(t)

	client := newFake(fakeResponse{content: "done", finishReason: "stop"})
	o := newTestOrchestrator(t, client)
	hub := stream.NewHub(0)
	require.NoError(t, o.Handle(t.Context(), t.TempDir(), "user-1", []Message{{Role: "user", Content: "hi"}}, hub, nil, ModelOverride{}))
	hub.Close()

	request := client.lastRequest()
	assert.NotContains(t, string(request.Tools), CiteSourcesTool)
	assert.Contains(t, string(request.Tools), ClarificationTool)
	assert.NotContains(t, request.Messages[0].Content, "## Source Citations")
}

func TestOrchestrator_SubagentPromptExcludesCiteSources(t *testing.T) {
	factory := newTestOrchestrator(t, newFake()).factory.(*orchestratorFactory)
	rendered, err := factory.renderSystemPrompt(
		WithCiteSources(t.Context(), true),
		config.AgentConfig{Name: "child", SystemPrompt: "you are a child"},
		nil, t.TempDir(), "user-1", nil, nil,
	)
	require.NoError(t, err)
	assert.NotContains(t, rendered, "## Source Citations")
	assert.NotContains(t, rendered, "cite_sources")
}

func TestOrchestrator_SystemPromptIncludesSkills(t *testing.T) {
	defer goleak.VerifyNone(t)

	skillDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(skillDir, "coding-style"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "coding-style", "SKILL.md"), []byte("---\nname: coding-style\ndescription: Global coding conventions\n---\n# Coding Style\n"), 0o644))

	client := newFake(fakeResponse{
		tokens:       []string{"done"},
		content:      "done",
		finishReason: "stop",
		usage:        Usage{PromptTokens: 10, CompletionTokens: 1, TotalTokens: 11},
	})

	cfg := &config.Config{
		OpenAI: config.OpenAIConfig{APIKey: "test"},
		Agents: config.AgentsConfig{
			Confucius: config.AgentConfig{
				Name:         "Confucius",
				SystemPrompt: "you are confucius",
				Skills:       []string{"coding-style"},
			},
			Subagent: config.SubAgentConfig{
				AgentConfig: config.AgentConfig{
					Name:         "Chongzhi",
					SystemPrompt: "you are chongzhi",
				},
				MaxDepth:         1,
				MaxConcurrent:    4,
				MaxTotalPerTurn:  12,
				MaxSnapshotBytes: 1 << 20,
			},
		},
	}
	baseReg := tool.NewRegistry()
	loader := skill.NewLoader(skillDir, func(userID string) string {
		return filepath.Join(t.TempDir(), userID, "skills")
	})
	require.NoError(t, luban.RegisterAll(baseReg, luban.NewTools(loader, func(userID string) string {
		return filepath.Join(t.TempDir(), userID, "skills")
	})))
	o, err := NewOrchestrator(client, cfg, baseReg, nil, loader, nil)
	require.NoError(t, err)

	hub := stream.NewHub(0)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	err = o.Handle(ctx, t.TempDir(), "user-1", []Message{{Role: "user", Content: "hi"}}, hub, nil, ModelOverride{})
	require.NoError(t, err)
	hub.Close()

	req := client.lastRequest()
	prompt := req.Messages[0].Content
	assert.Contains(t, prompt, "coding-style")
	assert.Contains(t, prompt, "Global coding conventions")
	assert.Contains(t, prompt, "luban_list_skills")
	assert.Contains(t, prompt, "luban_read_skill")
	assert.False(t, regexp.MustCompile(`\bread_skill\b`).MatchString(prompt), "prompt should not reference the legacy read_skill tool")
}

func TestOrchestrator_SystemPromptExcludesUserSkills(t *testing.T) {
	defer goleak.VerifyNone(t)

	globalDir := t.TempDir()
	userDir := t.TempDir()
	userDirFn := func(userID string) string {
		return filepath.Join(userDir, userID, "skills")
	}
	require.NoError(t, os.MkdirAll(filepath.Join(globalDir, "coding-style"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(globalDir, "coding-style", "SKILL.md"), []byte("---\nname: coding-style\ndescription: Global coding conventions\n---\n# Coding Style\n"), 0o644))

	// User has an override of the same skill; the system prompt should still
	// show the global version because only global skills are injected.
	require.NoError(t, os.MkdirAll(filepath.Join(userDirFn("user-1"), "coding-style"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(userDirFn("user-1"), "coding-style", "SKILL.md"), []byte("---\nname: coding-style\ndescription: User override\n---\n# User Coding Style\n"), 0o644))

	client := newFake(fakeResponse{
		tokens:       []string{"done"},
		content:      "done",
		finishReason: "stop",
		usage:        Usage{PromptTokens: 10, CompletionTokens: 1, TotalTokens: 11},
	})

	cfg := &config.Config{
		OpenAI: config.OpenAIConfig{APIKey: "test"},
		Agents: config.AgentsConfig{
			Confucius: config.AgentConfig{
				Name:         "Confucius",
				SystemPrompt: "you are confucius",
				Skills:       []string{"coding-style"},
			},
			Subagent: config.SubAgentConfig{
				AgentConfig: config.AgentConfig{
					Name:         "Chongzhi",
					SystemPrompt: "you are chongzhi",
				},
				MaxDepth:         1,
				MaxConcurrent:    4,
				MaxTotalPerTurn:  12,
				MaxSnapshotBytes: 1 << 20,
			},
		},
	}
	baseReg := tool.NewRegistry()
	loader := skill.NewLoader(globalDir, userDirFn)
	require.NoError(t, luban.RegisterAll(baseReg, luban.NewTools(loader, userDirFn)))
	o, err := NewOrchestrator(client, cfg, baseReg, nil, loader, nil)
	require.NoError(t, err)

	hub := stream.NewHub(0)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	err = o.Handle(ctx, t.TempDir(), "user-1", []Message{{Role: "user", Content: "hi"}}, hub, nil, ModelOverride{})
	require.NoError(t, err)
	hub.Close()

	req := client.lastRequest()
	prompt := req.Messages[0].Content
	assert.Contains(t, prompt, "coding-style")
	assert.Contains(t, prompt, "Global coding conventions")
	assert.NotContains(t, prompt, "User override")
}

// TestOrchestrator_ConfuciusPromptIncludesDispatchDiscipline verifies the
// dynamic-subagent dispatch discipline survives system-prompt rendering.
func TestOrchestrator_ConfuciusPromptIncludesDispatchDiscipline(t *testing.T) {
	defer goleak.VerifyNone(t)
	client := newFake(fakeResponse{
		tokens:       []string{"done"},
		content:      "done",
		finishReason: "stop",
		usage:        Usage{PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2},
	})
	cfg := &config.Config{
		OpenAI: config.OpenAIConfig{APIKey: "test"},
		Agents: config.AgentsConfig{
			Confucius: config.AgentConfig{
				Name:         "Confucius",
				SystemPrompt: "you are confucius\n\nDispatch Discipline\n- A sub-agent sees only the task prompt you send it.\n- Emit independent spawn_subagent calls together in one assistant turn.\n- Small, bounded, unambiguous tasks are often faster to complete yourself.\n- Keep write sets disjoint when dispatching parallel sub-agents.\n- A result marked `status: capped` is continued with a fresh spawn_subagent call carrying the needed context.",
			},
			Subagent: config.SubAgentConfig{
				AgentConfig:      config.AgentConfig{Name: "Chongzhi", SystemPrompt: "you are chongzhi"},
				MaxDepth:         1,
				MaxConcurrent:    4,
				MaxTotalPerTurn:  12,
				MaxSnapshotBytes: 1 << 20,
			},
		},
	}
	o, err := NewOrchestrator(client, cfg, nil, nil, skill.NewLoader("", nil), nil)
	require.NoError(t, err)

	hub := stream.NewHub(0)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	require.NoError(t, o.Handle(ctx, t.TempDir(), "user-1", []Message{{Role: "user", Content: "hi"}}, hub, nil, ModelOverride{}))
	hub.Close()

	prompt := client.lastRequest().Messages[0].Content
	assert.Contains(t, prompt, "Dispatch Discipline")
	assert.Contains(t, prompt, "sees only the task prompt")
	assert.Contains(t, prompt, "one assistant turn")
	assert.Contains(t, prompt, "write sets disjoint")
	assert.Contains(t, prompt, "fresh spawn_subagent call")
	assert.NotContains(t, prompt, "resume_agent_id")
}
