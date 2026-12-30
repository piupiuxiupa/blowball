package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/modelcatalog/modelcatalogtest"
)

func TestNewWebfetchPromptClient_ResolvesCatalogAndSendsPrompt(t *testing.T) {
	snapshot := webfetchTestSnapshot(t)
	client := newFake(fakeResponse{content: "digest output"})
	promptClient, err := NewWebfetchPromptClient(client, snapshot, "gpt-5")
	require.NoError(t, err)

	out, err := promptClient.Prompt(t.Context(), "digest system", "digest user", 321)
	require.NoError(t, err)
	assert.Equal(t, "digest output", out)

	req := client.lastRequest()
	assert.Equal(t, "gpt-5", req.Model)
	assert.Equal(t, 321, req.MaxCompletionTokens)
	assert.True(t, req.Thinking)
	assert.Equal(t, "none", req.ReasoningEffort)
	require.Len(t, req.Messages, 2)
	assert.Equal(t, "system", req.Messages[0].Role)
	assert.Equal(t, "digest system", req.Messages[0].Content)
	assert.Equal(t, "user", req.Messages[1].Role)
	assert.Equal(t, "digest user", req.Messages[1].Content)
}

func TestNewWebfetchPromptClient_RejectsUnknownModel(t *testing.T) {
	_, err := NewWebfetchPromptClient(newFake(), webfetchTestSnapshot(t), "missing")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing")
	assert.Contains(t, err.Error(), "model_catalog_entries")
}

func TestWebfetchPromptClient_DefaultEntryIsFixedAtConstruction(t *testing.T) {
	snapshot := webfetchTestSnapshot(t)
	client := newFake(fakeResponse{content: "default digest"})
	promptClient, err := NewWebfetchPromptClient(client, snapshot, "")
	require.NoError(t, err)

	// A constructed sidecar owns its entry value. Later external generations
	// (represented by mutating the source value) cannot retarget it.
	snapshot.DefaultModel = "mutated"
	snapshot.Entries[1].Name = "mutated"
	_, err = promptClient.Prompt(t.Context(), "system", "user", 100)
	require.NoError(t, err)
	assert.Equal(t, "glm-4.7", client.lastRequest().Model)
}

func TestWebfetchPromptClient_PromptUsesUserTokenClient(t *testing.T) {
	// user-llm-token: digestion runs inside the turn context, which carries
	// the user identity — so the digest call must resolve through the user's
	// credential, not the process-global one.
	snapshot := webfetchTestSnapshot(t)
	cfg := config.OpenAIConfig{APIKey: "global-key"}
	tokens := &fakeTokenStore{}
	tokens.set("user-1", "sk-digest-token")
	factory := &recordingFactory{fake: newFake(fakeResponse{content: "digested"})}
	resolver := NewClientResolver(newFake(fakeResponse{content: "from fallback"}), cfg, nil, tokens, modelcatalog.Snapshot{})
	resolver.SetClientFactory(factory.build)

	promptClient, err := NewWebfetchPromptClient(resolver, snapshot, "gpt-5")
	require.NoError(t, err)
	out, err := promptClient.Prompt(WithUserID(t.Context(), "user-1"), "digest system", "digest user", 100)
	require.NoError(t, err)
	assert.Equal(t, "digested", out)
	assert.Equal(t, []string{"sk-digest-token"}, factory.apiKeys())
}

func TestWebfetchPromptClient_PromptUsesCatalogModelConnection(t *testing.T) {
	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{{
		Name: "gpt-5", Display: "GPT 5", MaxContextTokens: 400000, MaxCompletionTokens: 16384, Thinking: true,
		ReasoningEfforts: modelcatalog.AllReasoningEfforts(),
		BaseURL:          "https://digest.models.test/v1", APIKey: "sk-digest-model",
	}}, modelcatalog.Settings{})
	tokens := &fakeTokenStore{}
	tokens.set("user-1", "sk-digest-token-must-not-be-used")
	factory := &recordingFactory{fake: newFake(fakeResponse{content: "digested"})}
	resolver := NewClientResolver(newFake(), config.OpenAIConfig{
		BaseURL: "https://global.digest.test/v1", APIKey: "sk-global-digest",
	}, nil, tokens, snapshot)
	resolver.SetClientFactory(factory.build)

	promptClient, err := NewWebfetchPromptClient(resolver, snapshot, "gpt-5")
	require.NoError(t, err)
	out, err := promptClient.Prompt(WithUserID(t.Context(), "user-1"), "digest system", "digest user", 100)
	require.NoError(t, err)
	assert.Equal(t, "digested", out)
	configs, _ := factory.resolved()
	require.Len(t, configs, 1)
	assert.Equal(t, "https://digest.models.test/v1", configs[0].BaseURL)
	assert.Equal(t, "sk-digest-model", configs[0].APIKey)
	assert.Zero(t, tokens.callCount())
}

func webfetchTestSnapshot(t *testing.T) modelcatalog.Snapshot {
	t.Helper()
	return modelcatalogtest.New(t, []modelcatalog.Entry{
		{Name: "gpt-5", Display: "GPT 5", MaxContextTokens: 400000, MaxCompletionTokens: 16384, Thinking: true, ReasoningEfforts: modelcatalog.AllReasoningEfforts()},
		{Name: "glm-4.7", Display: "GLM 4.7", MaxContextTokens: 200000, MaxCompletionTokens: 8192, Thinking: false},
	}, modelcatalog.Settings{DefaultModel: "glm-4.7"})
}

func TestNewWebfetchPromptClient_RejectsThinkingModelWithoutNoneSupport(t *testing.T) {
	high := "high"
	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{{
		Name: "high-only", Display: "High Only", MaxContextTokens: 400000, MaxCompletionTokens: 16384,
		Thinking: true, ReasoningEfforts: []string{"high"}, DefaultReasoningEffort: &high,
	}}, modelcatalog.Settings{})
	client := newFake()
	_, err := NewWebfetchPromptClient(client, snapshot, "high-only")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "high-only")
	assert.Contains(t, err.Error(), "does not support reasoning_effort")
	assert.Contains(t, err.Error(), `"none"`)
	assert.Zero(t, client.requestCount())
}
