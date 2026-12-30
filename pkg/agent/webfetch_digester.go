package agent

import (
	"context"
	"fmt"
	"slices"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/sessionlog"
	"github.com/lush/blowball/pkg/tool/webfetch"
)

// webfetchPromptClient adapts webfetch's narrow digest prompt interface to the
// shared production LLM client. Keeping this adapter in agent prevents the tool
// package from importing agent and creating a dependency cycle.
type webfetchPromptClient struct {
	llm   LLMClient
	entry modelcatalog.Entry
}

// NewWebfetchPromptClient resolves model in the process startup snapshot and
// returns the prompt client used by webfetch.NewDigester.
func NewWebfetchPromptClient(llm LLMClient, snapshot modelcatalog.Snapshot, model string) (webfetch.PromptClient, error) {
	name := model
	if name == "" {
		name = snapshot.DefaultModel
	}
	entry, ok := snapshot.FindEntry(name)
	if !ok {
		return nil, fmt.Errorf("agent: webfetch digest model %q not found in model_catalog_entries startup snapshot", name)
	}
	if entry.Thinking && !slices.Contains(entry.ReasoningEfforts, "none") {
		return nil, fmt.Errorf("agent: webfetch digest model %q does not support reasoning_effort %q required by the fixed non-reasoning digest call", entry.Name, "none")
	}
	return webfetchPromptClient{llm: llm, entry: entry}, nil
}

// Prompt executes a non-streaming-style chat completion through the shared
// streaming client. Digest calls always request the non-reasoning effort family
// when a thinking model is selected, keeping this side channel inexpensive.
func (c webfetchPromptClient) Prompt(ctx context.Context, system, user string, maxOutputTokens int) (string, error) {
	if c.llm == nil {
		return "", fmt.Errorf("agent: webfetch digest llm client is nil")
	}
	ctx = sessionlog.WithPurpose(WithAgentName(ctx, "webfetch_digest"), model.SessionLogPurposeWebfetchDigest)
	req := LLMRequest{
		Model: c.entry.Name,
		Messages: []Message{
			{Role: "system", Content: system},
			{Role: "user", Content: user},
		},
		MaxCompletionTokens: maxOutputTokens,
	}
	if c.entry.Thinking {
		req.Thinking = true
		req.ReasoningEffort = "none"
	}
	resp, err := c.llm.StreamChat(ctx, req, nil, nil)
	if err != nil {
		return "", fmt.Errorf("agent: webfetch digest model call: %w", err)
	}
	return resp.Content, nil
}
