package agent

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/lush/blowball/pkg/config"
)

// TestResponsesGatewayContract is deliberately opt-in and uses an explicitly
// supplied gateway; it never reads a service config or silently picks defaults.
func TestResponsesGatewayContract(t *testing.T) {
	if os.Getenv("BLOWBALL_RESPONSES_CONTRACT") != "1" {
		t.Skip("set BLOWBALL_RESPONSES_CONTRACT=1 to run the real Responses gateway contract")
	}
	baseURL := os.Getenv("OPENAI_BASE_URL")
	apiKey := os.Getenv("OPENAI_API_KEY")
	if baseURL == "" || apiKey == "" {
		t.Fatal("set OPENAI_BASE_URL and OPENAI_API_KEY to the current gateway for this contract test")
	}
	client := NewResponsesClient(config.OpenAIConfig{
		BaseURL: baseURL, APIKey: apiKey, Protocol: "responses", StreamIdleTimeout: 30 * time.Second,
	})
	toolsJSON, err := json.Marshal([]any{map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        "contract_echo",
			"description": "Return the supplied input verbatim",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"input": map[string]any{"type": "string"},
				},
				"required": []string{"input"},
			},
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	messages := []Message{
		{Role: "system", Content: "You are a protocol contract test. Use the requested function exactly once."},
		{Role: "user", Content: `Call contract_echo with input "responses-ok". Do not answer before calling it.`},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	var reasoning string
	first, err := client.StreamChat(ctx, LLMRequest{
		Model: "deepseek-v4.1-flash-oai", Messages: messages, Tools: toolsJSON,
		Thinking: true, ReasoningEffort: "low", MaxCompletionTokens: 1024,
	}, nil, func(delta string) error {
		reasoning += delta
		return nil
	})
	if err != nil {
		t.Fatalf("first Responses call: %v", err)
	}
	if first.FinishReason != "tool_calls" || len(first.ToolCalls) != 1 {
		t.Fatalf("first call finish=%q tools=%d, want one tool call", first.FinishReason, len(first.ToolCalls))
	}
	call := first.ToolCalls[0]
	if call.Function.Name != "contract_echo" || !json.Valid([]byte(call.Function.Arguments)) {
		t.Fatalf("invalid function call: name=%q args valid=%t", call.Function.Name, json.Valid([]byte(call.Function.Arguments)))
	}
	if reasoning == "" {
		t.Fatal("first call returned no reasoning_text delta")
	}

	replay := append([]Message(nil), messages...)
	replay = append(replay,
		Message{Role: "assistant", Content: first.Content, ReasoningContent: first.ReasoningContent, ToolCalls: []ToolCall{call}},
		Message{Role: "tool", ToolCallID: call.ID, Name: call.Function.Name, Content: `{"output":"responses-ok"}`},
	)
	secondCtx, secondCancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer secondCancel()
	second, err := client.StreamChat(secondCtx, LLMRequest{
		Model: "deepseek-v4.1-flash-oai", Messages: replay, Tools: toolsJSON,
		Thinking: true, ReasoningEffort: "low", MaxCompletionTokens: 1024,
	}, nil, nil)
	if err != nil {
		t.Fatalf("stateless tool-result replay: %v", err)
	}
	if second.FinishReason != "stop" || second.Content == "" {
		t.Fatalf("replay finish=%q content empty=%t", second.FinishReason, second.Content == "")
	}
}

// TestResponsesWebSearchGatewayContract is an opt-in real-search release gate.
// max_tool_calls is recorded as a provider hint, never asserted as a hard cap.
func TestResponsesWebSearchGatewayContract(t *testing.T) {
	if os.Getenv("BLOWBALL_WEB_SEARCH_CONTRACT") != "1" {
		t.Skip("set BLOWBALL_WEB_SEARCH_CONTRACT=1 to run the real Responses web_search gateway contract")
	}
	baseURL := os.Getenv("OPENAI_BASE_URL")
	apiKey := os.Getenv("OPENAI_API_KEY")
	if baseURL == "" || apiKey == "" {
		t.Fatal("set OPENAI_BASE_URL and OPENAI_API_KEY to the current gateway for this contract test")
	}
	sink := &fakeCaptureSink{}
	client := NewResponsesClientWithSink(config.OpenAIConfig{
		BaseURL: baseURL, APIKey: apiKey, Protocol: "responses", StreamIdleTimeout: 30 * time.Second,
	}, sink)
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	response, err := client.Search(ctx, "deepseek-v4.1-flash-oai", "Find the official Go programming language release notes page and summarize the latest stable release.")
	if err != nil {
		t.Fatalf("Responses web_search call: %v", err)
	}
	if response.Answer == "" || response.SearchCount < 1 || len(response.Searches) != response.SearchCount {
		t.Fatalf("invalid normalized search result: answer empty=%t count=%d entries=%d", response.Answer == "", response.SearchCount, len(response.Searches))
	}
	sourceCount := 0
	for i, search := range response.Searches {
		if search.Query == "" {
			t.Fatalf("search %d has no actual provider query", i)
		}
		sourceCount += len(search.Sources)
	}
	if sourceCount == 0 {
		t.Fatal("real search returned no sources; check web_search_call.action.sources support")
	}

	records := sink.snapshot()
	if len(records) != 2 {
		t.Fatalf("raw capture rows=%d, want request and response", len(records))
	}
	for _, record := range records {
		if record.Agent != "web_search" || strings.Contains(record.Raw, apiKey) || strings.Contains(record.Raw, "Authorization") {
			t.Fatalf("unsafe or misattributed raw capture: agent=%q kind=%q", record.Agent, record.Kind)
		}
	}
	var request struct {
		Store        *bool            `json:"store"`
		MaxToolCalls int              `json:"max_tool_calls"`
		Tools        []map[string]any `json:"tools"`
	}
	if err := json.Unmarshal([]byte(records[0].Raw), &request); err != nil {
		t.Fatalf("decode captured search request: %v", err)
	}
	if request.Store == nil || *request.Store || request.MaxToolCalls != 1 || len(request.Tools) != 1 || request.Tools[0]["type"] != "web_search" {
		t.Fatalf("unexpected search request shape: store=%v max_tool_calls=%d tools=%v", request.Store, request.MaxToolCalls, request.Tools)
	}
	var terminal struct {
		SearchCount int `json:"search_count"`
		Usage       struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(records[1].Raw), &terminal); err != nil {
		t.Fatalf("decode captured search response: %v", err)
	}
	if terminal.SearchCount != response.SearchCount || terminal.Usage.TotalTokens <= 0 {
		t.Fatalf("capture mismatch: captured count=%d actual=%d usage=%d", terminal.SearchCount, response.SearchCount, terminal.Usage.TotalTokens)
	}
	t.Logf("real web_search passed: searches=%d sources=%d usage=%d max_tool_calls_ignored=%t",
		response.SearchCount, sourceCount, terminal.Usage.TotalTokens, response.SearchCount > request.MaxToolCalls)
}
