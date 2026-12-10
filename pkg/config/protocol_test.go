package config

import (
	"strings"
	"testing"

	"github.com/lush/blowball/pkg/modelcatalog"
)

func TestOpenAIProtocolDefaultAndValidation(t *testing.T) {
	tests := []struct {
		name     string
		value    string
		expected string
		wantErr  bool
	}{
		{name: "omitted defaults to chat completions", expected: modelcatalog.ProtocolChatCompletions},
		{name: "empty defaults to chat completions", value: `""`, expected: modelcatalog.ProtocolChatCompletions},
		{name: "whitespace defaults to chat completions", value: `"  "`, expected: modelcatalog.ProtocolChatCompletions},
		{name: "explicit chat completions", value: `" chat_completions "`, expected: modelcatalog.ProtocolChatCompletions},
		{name: "responses", value: "responses", expected: modelcatalog.ProtocolResponses},
		{name: "invalid protocol", value: "anthropic", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := minimalAgentYAML
			if tt.value != "" {
				body = strings.Replace(body, "openai:\n", "openai:\n  protocol: "+tt.value+"\n", 1)
			}
			cfg, err := Parse([]byte(body), "nacos:public/BLOWBALL/test.yaml", RoleAgent)
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "openai.protocol") {
					t.Fatalf("want openai.protocol error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.OpenAI.Protocol != tt.expected {
				t.Fatalf("openai.protocol = %q, want %q", cfg.OpenAI.Protocol, tt.expected)
			}
		})
	}
}

func TestLoadAPIRejectsOpenAIProtocol(t *testing.T) {
	body := strings.Replace(minimalAPIYAML, "openai:\n", "openai:\n  protocol: responses\n", 1)
	_, err := Load(writeTempYAML(t, body), RoleAPI)
	if err == nil || !strings.Contains(err.Error(), "openai.protocol is an agent-service") {
		t.Fatalf("want agent-only openai.protocol error, got %v", err)
	}
}
