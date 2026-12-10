package integration

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/tool"
	"github.com/lush/blowball/pkg/tool/websearch"
)

func integrationChatChunk(delta map[string]any, finish string, usage map[string]any) string {
	choice := map[string]any{"index": 0, "delta": delta}
	if finish != "" {
		choice["finish_reason"] = finish
	}
	chunk := map[string]any{
		"id": "chat-integration", "object": "chat.completion.chunk", "created": 1700000000,
		"model": "gpt-test", "choices": []any{choice},
	}
	if usage != nil {
		chunk["usage"] = usage
	}
	raw, err := json.Marshal(chunk)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func writeIntegrationChat(w http.ResponseWriter, chunks ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, chunk := range chunks {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", chunk)
	}
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
}

func integrationMainUsage() map[string]any {
	return map[string]any{"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7}
}

func integrationResponsesTerminalWithUsage(status string, output []any, usage map[string]any) string {
	return integrationResponsesEvent("response."+status, map[string]any{
		"response": map[string]any{
			"id": "resp-integration", "status": status, "output": output, "usage": usage,
		},
	})
}

func integrationResponsesUsage(input, output, total int) map[string]any {
	return map[string]any{
		"input_tokens": input, "output_tokens": output, "total_tokens": total,
		"output_tokens_details": map[string]any{"reasoning_tokens": 0},
	}
}

func integrationToolName(definition map[string]any) string {
	if name, ok := definition["name"].(string); ok {
		return name
	}
	if function, ok := definition["function"].(map[string]any); ok {
		name, _ := function["name"].(string)
		return name
	}
	return ""
}

func TestIntegration_WebSearchSidecarWithChatAndResponsesMainModels(t *testing.T) {
	for _, protocol := range []string{modelcatalog.ProtocolChatCompletions, modelcatalog.ProtocolResponses} {
		t.Run(protocol, func(t *testing.T) {
			var mu sync.Mutex
			var mainRequests [][]byte
			var searchRequests [][]byte
			mainAttempts := 0

			searchGateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				mu.Lock()
				searchRequests = append(searchRequests, raw)
				mu.Unlock()
				writeIntegrationResponses(w, integrationResponsesTerminalWithUsage("completed", []any{
					map[string]any{
						"id": "msg-preface", "type": "message", "role": "assistant", "status": "completed",
						"content": []any{map[string]any{"type": "output_text", "text": "search preface"}},
					},
					map[string]any{
						"id": "ws-1", "type": "web_search_call", "status": "completed",
						"action": map[string]any{"type": "search", "query": "first actual query", "sources": []any{
							map[string]any{"type": "url", "url": "https://example.com/first"},
						}},
					},
					map[string]any{
						"id": "ws-2", "type": "web_search_call", "status": "completed",
						"action": map[string]any{"type": "search", "query": "second actual query", "sources": []any{}},
					},
					map[string]any{
						"id": "msg-final", "type": "message", "role": "assistant", "status": "completed",
						"content": []any{map[string]any{"type": "output_text", "text": "final synthesized answer"}},
					},
				}, integrationResponsesUsage(600, 400, 1000)))
			}))
			defer searchGateway.Close()

			mainGateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				var request struct {
					Model string           `json:"model"`
					Tools []map[string]any `json:"tools"`
				}
				require.NoError(t, json.Unmarshal(raw, &request))
				if request.Model == scriptedTitleModel {
					if protocol == modelcatalog.ProtocolChatCompletions {
						writeIntegrationChat(w,
							integrationChatChunk(map[string]any{"role": "assistant", "content": "Web Search Title"}, "", nil),
							integrationChatChunk(map[string]any{}, "stop", nil),
						)
					} else {
						writeIntegrationResponses(w,
							integrationResponsesEvent("response.output_text.delta", map[string]any{"item_id": "title", "delta": "Web Search Title"}),
							integrationResponsesTerminalWithUsage("completed", []any{}, nil),
						)
					}
					return
				}
				if len(request.Tools) == 1 && integrationToolName(request.Tools[0]) == agent.SuggestFollowUpsTool {
					if protocol == modelcatalog.ProtocolChatCompletions {
						writeIntegrationChat(w, integrationChatChunk(map[string]any{}, "stop", nil))
					} else {
						writeIntegrationResponses(w, integrationResponsesTerminalWithUsage("completed", []any{}, nil))
					}
					return
				}

				mu.Lock()
				mainRequests = append(mainRequests, raw)
				mainAttempts++
				attempt := mainAttempts
				mu.Unlock()
				if attempt == 1 {
					if protocol == modelcatalog.ProtocolChatCompletions {
						writeIntegrationChat(w,
							integrationChatChunk(map[string]any{
								"role": "assistant",
								"tool_calls": []any{map[string]any{
									"index": 0, "id": "call-web-search", "type": "function",
									"function": map[string]any{"name": websearch.Name, "arguments": `{"query":"  current events  "}`},
								}},
							}, "", nil),
							integrationChatChunk(map[string]any{}, "tool_calls", integrationMainUsage()),
						)
					} else {
						writeIntegrationResponses(w, integrationResponsesTerminalWithUsage("completed", []any{
							map[string]any{
								"id": "fc-web-search", "type": "function_call", "call_id": "call-web-search",
								"name": websearch.Name, "arguments": `{"query":"  current events  "}`,
							},
						}, integrationResponsesUsage(5, 2, 7)))
					}
					return
				}

				answer := "main accepted the search answer"
				if attempt >= 3 {
					answer = "history retained"
				}
				if protocol == modelcatalog.ProtocolChatCompletions {
					writeIntegrationChat(w,
						integrationChatChunk(map[string]any{"role": "assistant", "content": answer}, "", nil),
						integrationChatChunk(map[string]any{}, "stop", integrationMainUsage()),
					)
				} else {
					writeIntegrationResponses(w,
						integrationResponsesEvent("response.output_text.delta", map[string]any{"item_id": "answer", "delta": answer}),
						integrationResponsesTerminalWithUsage("completed", []any{}, integrationResponsesUsage(5, 2, 7)),
					)
				}
			}))
			defer mainGateway.Close()

			baseRegistry := tool.NewRegistry()
			searchClient := agent.NewResponsesClient(config.OpenAIConfig{BaseURL: searchGateway.URL + "/v1", APIKey: "search-key"})
			require.NoError(t, websearch.Register(baseRegistry, config.WebSearchConfig{Enabled: true, Model: "search-model"}, searchClient))
			mainConfig := config.OpenAIConfig{BaseURL: mainGateway.URL + "/v1", APIKey: "main-key"}
			var mainClient agent.LLMClient
			if protocol == modelcatalog.ProtocolChatCompletions {
				mainClient = agent.NewOpenAIClient(mainConfig)
			} else {
				mainClient = agent.NewResponsesClient(mainConfig)
			}
			env := newTestEnvWithRegistry(t, mainClient, baseRegistry, []string{websearch.Name})
			token := authToken(t, defaultUserID)

			response := env.postMessage(`{"content":"search current events"}`, token)
			require.Equal(t, http.StatusOK, response.Code, "body: %s", response.Body.String())
			assert.Contains(t, response.Body.String(), "main accepted the search answer")
			env.waitForPersistedTurn(t, defaultSessionID, 4)
			require.Eventually(t, func() bool {
				env.mysqlFake.mu.Lock()
				defer env.mysqlFake.mu.Unlock()
				return env.mysqlFake.titles[defaultSessionID].Title == "Web Search Title"
			}, 2*time.Second, 10*time.Millisecond)

			mu.Lock()
			firstMainRequests := append([][]byte(nil), mainRequests...)
			firstSearchRequests := append([][]byte(nil), searchRequests...)
			mu.Unlock()
			require.Len(t, firstMainRequests, 2, "first turn needs a tool-call request and a final-answer request: %s", firstMainRequests)
			require.Len(t, firstSearchRequests, 1, "search requests: %s", firstSearchRequests)
			firstMainRequest := firstMainRequests[0]
			searchRequest := firstSearchRequests[0]
			var firstMain map[string]any
			require.NoError(t, json.Unmarshal(firstMainRequest, &firstMain))
			definitions := firstMain["tools"].([]any)
			var webSearchDefinition map[string]any
			for _, raw := range definitions {
				definition := raw.(map[string]any)
				if integrationToolName(definition) == websearch.Name {
					webSearchDefinition = definition
				}
				assert.NotEqual(t, "web_search", definition["type"], "native search must stay out of the main request")
			}
			require.NotNil(t, webSearchDefinition)
			assert.Equal(t, "function", webSearchDefinition["type"])
			if protocol == modelcatalog.ProtocolResponses {
				assert.Equal(t, websearch.Name, webSearchDefinition["name"])
				assert.NotContains(t, webSearchDefinition, "function")
			} else {
				assert.Contains(t, webSearchDefinition, "function")
			}

			var sidecar map[string]any
			require.NoError(t, json.Unmarshal(searchRequest, &sidecar))
			assert.Equal(t, "search-model", sidecar["model"])
			assert.Equal(t, false, sidecar["store"])
			assert.Equal(t, float64(1), sidecar["max_tool_calls"])
			assert.NotContains(t, sidecar, "previous_response_id")
			sidecarInput := sidecar["input"].([]any)
			require.Len(t, sidecarInput, 1)
			queryContent := sidecarInput[0].(map[string]any)["content"].([]any)
			assert.Equal(t, "current events", queryContent[0].(map[string]any)["text"], "tool input must be trimmed before the sidecar")

			types, payloads := parseSSEBody(t, response.Body.String())
			for _, eventType := range types {
				assert.NotContains(t, eventType, "web_search_call")
				assert.NotContains(t, eventType, "response.")
			}
			var doneUsage map[string]any
			for i, eventType := range types {
				if eventType != "done" {
					continue
				}
				meta := payloads[i]["meta"].(map[string]any)
				doneUsage = meta["usage"].(map[string]any)
			}
			require.NotNil(t, doneUsage)
			assert.Equal(t, float64(14), doneUsage["total"].(map[string]any)["total_tokens"], "only the two main rounds contribute usage")
			assert.NotContains(t, doneUsage["by_agent"], websearch.Name)
			require.Eventually(t, func() bool {
				return len(env.mysqlFake.turnUsagesFor(defaultSessionID)) == 1
			}, 2*time.Second, 10*time.Millisecond)
			usageRows := env.mysqlFake.turnUsagesFor(defaultSessionID)
			require.Len(t, usageRows, 1)
			assert.Equal(t, 14, usageRows[0].TotalTokens)
			var persistedUsage map[string]any
			require.NoError(t, json.Unmarshal([]byte(usageRows[0].UsageJSON), &persistedUsage))
			assert.Equal(t, doneUsage, persistedUsage)
			assert.NotContains(t, persistedUsage["by_agent"], websearch.Name)

			response = env.postMessage(`{"content":"what did the search return"}`, token)
			require.Equal(t, http.StatusOK, response.Code, "body: %s", response.Body.String())
			assert.Contains(t, response.Body.String(), "history retained")
			env.waitForPersistedTurn(t, defaultSessionID, 6)

			mu.Lock()
			require.Len(t, mainRequests, 3)
			secondTurnRequest := append([]byte(nil), mainRequests[2]...)
			searchCallCount := len(searchRequests)
			mu.Unlock()
			assert.Equal(t, 1, searchCallCount)
			var secondTurn map[string]any
			require.NoError(t, json.Unmarshal(secondTurnRequest, &secondTurn))
			assert.NotContains(t, secondTurn, "previous_response_id")
			assertNotNativeSearchItems(t, secondTurn)
			if protocol == modelcatalog.ProtocolChatCompletions {
				assertChatWebSearchHistory(t, secondTurn)
			} else {
				assertResponsesWebSearchHistory(t, secondTurn)
			}
		})
	}
}

func assertWebSearchToolResult(t *testing.T, content string) {
	t.Helper()
	var envelope struct {
		Status int                      `json:"status"`
		Result websearch.SearchResponse `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(content), &envelope))
	assert.Zero(t, envelope.Status)
	assert.Equal(t, "final synthesized answer", envelope.Result.Answer)
	assert.Equal(t, 2, envelope.Result.SearchCount, "two actual calls survive despite max_tool_calls:1")
	require.Len(t, envelope.Result.Searches, 2)
	assert.Equal(t, "first actual query", envelope.Result.Searches[0].Query)
	assert.Equal(t, []string{"https://example.com/first"}, envelope.Result.Searches[0].Sources)
	assert.Equal(t, "second actual query", envelope.Result.Searches[1].Query)
	assert.NotNil(t, envelope.Result.Searches[1].Sources)
	assert.Empty(t, envelope.Result.Searches[1].Sources)
}

func assertChatWebSearchHistory(t *testing.T, request map[string]any) {
	t.Helper()
	messages := request["messages"].([]any)
	var foundCall, foundResult bool
	for _, raw := range messages {
		message := raw.(map[string]any)
		if message["role"] == "assistant" {
			calls, _ := message["tool_calls"].([]any)
			for _, rawCall := range calls {
				call := rawCall.(map[string]any)
				if call["id"] == "call-web-search" {
					foundCall = true
					assert.Equal(t, websearch.Name, call["function"].(map[string]any)["name"])
				}
			}
		}
		if message["role"] == "tool" && message["tool_call_id"] == "call-web-search" {
			foundResult = true
			assertWebSearchToolResult(t, message["content"].(string))
		}
	}
	assert.True(t, foundCall, "rebuilt Chat history must contain the ordinary assistant tool call")
	assert.True(t, foundResult, "rebuilt Chat history must contain the ordinary tool result")
}

func assertResponsesWebSearchHistory(t *testing.T, request map[string]any) {
	t.Helper()
	input := request["input"].([]any)
	var foundCall, foundResult bool
	for _, raw := range input {
		item := raw.(map[string]any)
		if item["call_id"] != "call-web-search" {
			continue
		}
		switch item["type"] {
		case "function_call":
			foundCall = true
			assert.Equal(t, websearch.Name, item["name"])
		case "function_call_output":
			foundResult = true
			assertWebSearchToolResult(t, item["output"].(string))
		}
	}
	assert.True(t, foundCall, "rebuilt Responses history must contain a function_call")
	assert.True(t, foundResult, "rebuilt Responses history must contain a function_call_output")
}

func assertNotNativeSearchItems(t *testing.T, request map[string]any) {
	t.Helper()
	raw, err := json.Marshal(request)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"type":"web_search_call"`)
}
