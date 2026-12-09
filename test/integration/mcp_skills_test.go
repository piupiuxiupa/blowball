package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/handler"
	"github.com/lush/blowball/pkg/middleware"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/run"
	"github.com/lush/blowball/pkg/service"
	"github.com/lush/blowball/pkg/store/fs"
	redisstore "github.com/lush/blowball/pkg/store/redis"
	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool"
	"github.com/lush/blowball/pkg/tool/luban"
	"github.com/lush/blowball/pkg/tool/skill"
)

// scriptedLLM is a minimal agent.LLMClient that returns canned responses.
type scriptedLLM struct {
	mu        sync.Mutex
	responses []agent.LLMResponse
	calls     int
	lastReq   agent.LLMRequest
	requests  []agent.LLMRequest
}

func (s *scriptedLLM) StreamChat(ctx context.Context, req agent.LLMRequest, onToken func(string) error, onReasoning func(string) error) (agent.LLMResponse, error) {
	s.mu.Lock()
	if isFollowUpPass(req) {
		// The end-of-turn follow-up pass is not part of these positional
		// scripts: serve it without recording it or consuming a response.
		s.mu.Unlock()
		return agent.LLMResponse{FinishReason: "stop"}, nil
	}
	s.lastReq = req
	s.requests = append(s.requests, req)
	// The send-time title generation (title-generation-cadence) races the
	// turn's LLM calls through this shared client; serve it a canned response
	// WITHOUT consuming the positional queue so turn rounds stay aligned.
	if req.Model == scriptedTitleModel {
		s.mu.Unlock()
		return agent.LLMResponse{FinishReason: "stop", Content: "Scripted Title"}, nil
	}
	if s.calls >= len(s.responses) {
		s.mu.Unlock()
		return agent.LLMResponse{FinishReason: "stop", Content: "done"}, nil
	}
	r := s.responses[s.calls]
	s.calls++
	s.mu.Unlock()
	for _, t := range r.Content {
		_ = onToken(string(t))
	}
	return r, nil
}

func (s *scriptedLLM) confuciusRequest() agent.LLMRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range slices.Backward(s.requests) {
		if len(v.Messages) > 0 && v.Messages[0].Role == "system" {
			content := v.Messages[0].Content
			if contains(content, "you are confucius") {
				return v
			}
		}
	}
	return s.lastReq
}

func contains(s, substr string) bool {
	return strings.Contains(s, substr)
}

// TestIntegration_AgentMCPToolVisibility verifies that an agent with MCP
// configuration receives only the allowed tools in its system prompt and OpenAI
// tools list.
func TestIntegration_AgentMCPToolVisibility(t *testing.T) {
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

	llm := &scriptedLLM{
		responses: []agent.LLMResponse{{
			FinishReason: "stop",
			Content:      "done",
			Usage:        agent.Usage{TotalTokens: 1},
		}},
	}

	cfg := &config.Config{
		OpenAI: config.OpenAIConfig{APIKey: "test"},
		JWT:    config.JWTConfig{Secret: integrationTestSecret, Expire: "1h"},
		Agents: config.AgentsConfig{
			Confucius: config.AgentConfig{
				Name:         stream.AgentConfucius,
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
					Name:         stream.AgentChongzhi,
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

	srv, mysqlFake, redisSvc := setupMCPIntegrationServer(t, llm, cfg, baseReg, map[string][]string{"remote": {"remote_search", "remote_fetch"}}, nil)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/sess-mcp/messages", jsonBody(t, map[string]string{"content": "hi"}))
	req.Header.Set("Authorization", "Bearer "+authToken(t, defaultUserID))
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	// Wait for the dual write, then drain the write-behind queue into the
	// fake MySQL tier.
	waitForQueuedTurn(t, redisSvc, mysqlFake, "sess-mcp", 2)

	require.NotNil(t, llm.confuciusRequest().Tools)
	var tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	require.NoError(t, json.Unmarshal(llm.confuciusRequest().Tools, &tools))
	names := make(map[string]bool, len(tools))
	for _, t2 := range tools {
		names[t2.Function.Name] = true
	}
	assert.True(t, names["remote_search"])
	assert.False(t, names["remote_fetch"])

	prompt := llm.confuciusRequest().Messages[0].Content
	assert.Contains(t, prompt, "remote_search")
	assert.NotContains(t, prompt, "remote_fetch")
}

// TestIntegration_AgentSkillCatalog verifies that an agent with skills receives
// a skill catalog in its system prompt and can invoke luban_read_skill.
func TestIntegration_AgentSkillCatalog(t *testing.T) {
	skillDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(skillDir, "coding-style"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "coding-style", "SKILL.md"), []byte("---\nname: coding-style\ndescription: Coding conventions\n---\n# Style\n"), 0o644))

	baseReg := tool.NewRegistry()
	loader := skill.NewLoader(skillDir, func(userID string) string {
		return filepath.Join(t.TempDir(), userID, "skills")
	})
	require.NoError(t, luban.RegisterAll(baseReg, luban.NewTools(loader, func(userID string) string {
		return filepath.Join(t.TempDir(), userID, "skills")
	})))

	llm := &scriptedLLM{
		responses: []agent.LLMResponse{{
			FinishReason: "tool_calls",
			ToolCalls: []agent.ToolCall{{
				ID:       "tc_1",
				Function: agent.ToolCallFunction{Name: "luban_read_skill", Arguments: `{"name":"coding-style"}`},
			}},
			Usage: agent.Usage{TotalTokens: 1},
		}, {
			FinishReason: "stop",
			Content:      "done",
			Usage:        agent.Usage{TotalTokens: 1},
		}},
	}

	cfg := &config.Config{
		OpenAI: config.OpenAIConfig{APIKey: "test"},
		JWT:    config.JWTConfig{Secret: integrationTestSecret, Expire: "1h"},
		Agents: config.AgentsConfig{
			Confucius: config.AgentConfig{
				Name:         stream.AgentConfucius,
				SystemPrompt: "you are confucius",
				Skills:       []string{"coding-style"},
				Tools:        []string{"luban_list_skills", "luban_read_skill", "luban_install_skill"},
			},
			Subagent: config.SubAgentConfig{
				AgentConfig: config.AgentConfig{
					Name:         stream.AgentChongzhi,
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

	srv, mysqlFake, redisSvc := setupMCPIntegrationServer(t, llm, cfg, baseReg, nil, loader)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/sess-skills/messages", jsonBody(t, map[string]string{"content": "hi"}))
	req.Header.Set("Authorization", "Bearer "+authToken(t, defaultUserID))
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	// Wait for the dual write, then drain the write-behind queue into the
	// fake MySQL tier.
	waitForQueuedTurn(t, redisSvc, mysqlFake, "sess-skills", 3)

	prompt := llm.confuciusRequest().Messages[0].Content
	assert.Contains(t, prompt, "coding-style")
	assert.Contains(t, prompt, "Coding conventions")
	assert.Contains(t, prompt, "luban_read_skill")
	assert.NotContains(t, prompt, "call read_skill")

	// Second LLM round carries the luban_read_skill result.
	req2 := llm.confuciusRequest()
	require.GreaterOrEqual(t, len(req2.Messages), 3)
	lastTool := req2.Messages[len(req2.Messages)-2]
	assert.Equal(t, "tool", lastTool.Role)
	assert.Contains(t, lastTool.Content, "# Style")
	assert.Equal(t, agent.RuntimeStatusToolBudget, req2.Messages[len(req2.Messages)-1].RuntimeStatus)
}

func setupMCPIntegrationServer(t *testing.T, llm agent.LLMClient, cfg *config.Config, baseReg *tool.Registry, serverTools map[string][]string, loader *skill.Loader) (*gin.Engine, *memoryMySQL, *redisstore.Store) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	dataDir := t.TempDir()
	fsSvc, err := fs.New(dataDir)
	require.NoError(t, err)

	mr := miniredis.RunT(t)
	redisSvc, err := redisstore.New(mr.Addr(), "", 0, time.Hour)
	require.NoError(t, err)
	t.Cleanup(func() { _ = redisSvc.Close() })

	mysqlFake := newMemoryMySQL()
	require.NoError(t, mysqlFake.CreateSession(context.Background(), model.Session{SessionID: "sess-mcp", UserID: defaultUserID, TraceID: "trace-mcp"}))
	require.NoError(t, mysqlFake.CreateSession(context.Background(), model.Session{SessionID: "sess-skills", UserID: defaultUserID, TraceID: "trace-skills"}))

	deps := service.SessionDeps{
		MySQL: mysqlFake,
		Redis: redisSvc,
		FS:    fsSvc,
		// Drain hook retired with the ingest queue (refactor-message-storage).
	}
	sessSvc := service.NewSessionService(deps)
	msgSvc := service.NewMessageService(deps, sessSvc.SaveMessage)
	titleSvc := service.NewTitleService(llm, mysqlFake, "title-model")

	orch, err := agent.NewOrchestrator(llm, cfg, baseReg, serverTools, loader, nil, mysqlFake)
	require.NoError(t, err)

	sessH := handler.NewSessionHandler(sessSvc, titleSvc, redisSvc.RunStore())
	runMgr := run.NewManager(redisSvc.RunStore(), run.NewRegistry())
	turnRunH := handler.NewTurnRunHandler(runMgr)
	streamH := handler.NewMessageStreamHandler(sessSvc, msgSvc, titleSvc, nil, nil, handler.NewOrchestratorAdapter(orch), dataDir, runMgr, handler.NewModelSelectionConfig(testCatalogSnapshot(t), cfg.OpenAI.AnyOutputSchema || cfg.Agents.HasOutputSchema()), 0)
	wsH := handler.NewWorkspaceHandler(fsSvc, 1<<20, handler.OnlyOfficeSettings{})
	mcpH := handler.NewMCPHandler(baseReg, serverTools, fsSvc.UserWorkspace, nil)
	skillH := handler.NewSkillHandler(fsSvc, nil)
	modelsH := handler.NewModelListHandler(testCatalogSnapshot(t))

	r := gin.New()
	r.Use(middleware.TraceMiddleware())
	registerAllRoutes(r, handler.RouteDeps{
		AuthMW:                 middleware.AuthMiddleware(integrationTestSecret),
		QueryTokenAuthMW:       middleware.QueryTokenAuthMiddleware(integrationTestSecret),
		Login:                  func(*gin.Context) {},
		SessionList:            sessH.ListSessions,
		SessionCreate:          sessH.CreateSession,
		SessionMessages:        sessH.GetSessionMessages,
		SubAgentRuns:           handler.NewSubAgentHandler(service.NewSubAgentService(mysqlFake)).ListRuns,
		SubAgentRunDetail:      handler.NewSubAgentHandler(service.NewSubAgentService(mysqlFake)).GetRun,
		SendMessage:            streamH.SendMessage,
		TurnCancel:             turnRunH.CancelTurn,
		TurnEvents:             turnRunH.TurnEvents,
		SessionDelete:          sessH.DeleteSession,
		SessionUpdateTitle:     sessH.UpdateTitle,
		WorkspaceList:          wsH.List,
		WorkspaceUpload:        wsH.Upload,
		WorkspaceDownload:      wsH.Download,
		WorkspaceTokenDownload: wsH.TokenDownload,
		WorkspaceContent:       wsH.Content,
		WorkspaceDelete:        wsH.Delete,
		WorkspaceRename:        wsH.Rename,
		MCPTools:               mcpH.Tools,
		SkillsList:             skillH.List,
		ModelsList:             modelsH.List,
	})
	return r, mysqlFake, redisSvc
}

func jsonBody(t *testing.T, v any) *strings.Reader {
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return strings.NewReader(string(b))
}
