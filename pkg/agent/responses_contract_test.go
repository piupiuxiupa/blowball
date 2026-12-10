package agent

import (
	"context"
	"encoding/json"
	"os"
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
