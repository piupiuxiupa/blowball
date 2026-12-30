package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/modelcatalog/modelcatalogtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/config"
)

// fakeVisionLLM captures the LLMRequest handed to StreamChat so the vision
// adapter can be asserted without a network.
type fakeVisionLLM struct {
	gotReq   LLMRequest
	gotAgent string
	resp     LLMResponse
	err      error
}

func (f *fakeVisionLLM) StreamChat(ctx context.Context, req LLMRequest, _ func(string) error, _ func(string) error) (LLMResponse, error) {
	f.gotReq = req
	f.gotAgent = AgentNameFromContext(ctx)
	if f.err != nil {
		return LLMResponse{}, f.err
	}
	return f.resp, nil
}

func visionCatalog(t *testing.T, thinking bool) modelcatalog.Snapshot {
	t.Helper()
	return modelcatalogtest.New(t, []modelcatalog.Entry{{
		Name: "glm-4v-flash", Display: "GLM 4V Flash", MaxContextTokens: 1000, MaxCompletionTokens: 100, Thinking: thinking,
		ReasoningEfforts: func() []string {
			if thinking {
				return modelcatalog.AllReasoningEfforts()
			}
			return nil
		}(),
	}}, modelcatalog.Settings{})
}

func TestNewVisionClient_ResolvesCatalogEntry(t *testing.T) {
	vc, err := NewVisionClient(&fakeVisionLLM{}, visionCatalog(t, false), "glm-4v-flash", 1234)
	require.NoError(t, err)
	require.NotNil(t, vc)

	_, err = NewVisionClient(&fakeVisionLLM{}, visionCatalog(t, false), "missing", 1234)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing")
}

func TestVisionClient_DescribeBuildsSidecarRequest(t *testing.T) {
	llm := &fakeVisionLLM{resp: LLMResponse{Content: "a chart showing 42%"}}
	vc, err := NewVisionClient(llm, visionCatalog(t, false), "glm-4v-flash", 2048)
	require.NoError(t, err)

	img := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 1, 2}
	got, err := vc.Describe(context.Background(), "what does this chart show?", "", img, "image/png")
	require.NoError(t, err)
	assert.Equal(t, "a chart showing 42%", got)

	assert.Equal(t, "glm-4v-flash", llm.gotReq.Model)
	assert.Equal(t, 2048, llm.gotReq.MaxCompletionTokens)
	assert.False(t, llm.gotReq.Thinking)
	require.Len(t, llm.gotReq.Messages, 1)
	assert.Equal(t, "user", llm.gotReq.Messages[0].Role)
	assert.Equal(t, "what does this chart show?", llm.gotReq.Messages[0].Content)
	require.NotNil(t, llm.gotReq.vision)
	assert.Equal(t, "image/png", llm.gotReq.vision.MIMEType)
	assert.Equal(t, img, llm.gotReq.vision.Data)
	assert.Equal(t, "vision", llm.gotAgent, "raw-capture attribution must be the vision pseudo-agent")
}

func TestVisionClient_DescribeUsesCatalogModelConnection(t *testing.T) {
	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{{
		Name: "glm-4v-flash", Display: "GLM 4V Flash", MaxContextTokens: 1000, MaxCompletionTokens: 100,
		BaseURL: "https://vision.models.test/v1", APIKey: "sk-vision-model",
	}}, modelcatalog.Settings{})
	tokens := &fakeTokenStore{}
	tokens.set("user-1", "sk-vision-token-must-not-be-used")
	factory := &recordingFactory{fake: newFake(fakeResponse{content: "vision description"})}
	resolver := NewClientResolver(newFake(), config.OpenAIConfig{
		BaseURL: "https://global.vision.test/v1", APIKey: "sk-global-vision",
	}, nil, tokens, snapshot)
	resolver.SetClientFactory(factory.build)
	vc, err := NewVisionClient(resolver, snapshot, "glm-4v-flash", 64)
	require.NoError(t, err)

	got, err := vc.Describe(WithUserID(context.Background(), "user-1"), "question", "", []byte("image"), "image/png")
	require.NoError(t, err)
	assert.Equal(t, "vision description", got)
	configs, _ := factory.resolved()
	require.Len(t, configs, 1)
	assert.Equal(t, "https://vision.models.test/v1", configs[0].BaseURL)
	assert.Equal(t, "sk-vision-model", configs[0].APIKey)
	assert.Zero(t, tokens.callCount())
}

func TestVisionClient_EffortAxis(t *testing.T) {
	t.Run("thinking entry defaults to literal none", func(t *testing.T) {
		llm := &fakeVisionLLM{resp: LLMResponse{Content: "ok"}}
		vc, err := NewVisionClient(llm, visionCatalog(t, true), "glm-4v-flash", 64)
		require.NoError(t, err)

		_, err = vc.Describe(context.Background(), "q", "", []byte("x"), "image/png")
		require.NoError(t, err)
		assert.True(t, llm.gotReq.Thinking)
		assert.Equal(t, "none", llm.gotReq.ReasoningEffort)
	})

	t.Run("agent-chosen high effort rides the request", func(t *testing.T) {
		llm := &fakeVisionLLM{resp: LLMResponse{Content: "ok"}}
		vc, err := NewVisionClient(llm, visionCatalog(t, true), "glm-4v-flash", 64)
		require.NoError(t, err)

		_, err = vc.Describe(context.Background(), "q", "high", []byte("x"), "image/png")
		require.NoError(t, err)
		assert.True(t, llm.gotReq.Thinking)
		assert.Equal(t, "high", llm.gotReq.ReasoningEffort)
	})

	t.Run("non-thinking model rejects non-none effort", func(t *testing.T) {
		llm := &fakeVisionLLM{resp: LLMResponse{Content: "ok"}}
		vc, err := NewVisionClient(llm, visionCatalog(t, false), "glm-4v-flash", 64)
		require.NoError(t, err)

		_, err = vc.Describe(context.Background(), "q", "high", []byte("x"), "image/png")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "does not support reasoning")
	})

	t.Run("non-thinking model accepts none", func(t *testing.T) {
		llm := &fakeVisionLLM{resp: LLMResponse{Content: "ok"}}
		vc, err := NewVisionClient(llm, visionCatalog(t, false), "glm-4v-flash", 64)
		require.NoError(t, err)

		_, err = vc.Describe(context.Background(), "q", "none", []byte("x"), "image/png")
		require.NoError(t, err)
		assert.False(t, llm.gotReq.Thinking)
	})
}

func TestVisionClient_DescribeSurfacesModelError(t *testing.T) {
	llm := &fakeVisionLLM{err: assert.AnError}
	vc, err := NewVisionClient(llm, visionCatalog(t, false), "glm-4v-flash", 64)
	require.NoError(t, err)

	_, err = vc.Describe(context.Background(), "q", "", []byte("x"), "image/png")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "vision model call")
}

// TestOpenAIClient_VisionRequestRendersImageParts pins the wire shape of the
// vision side channel: the user message becomes a content-parts array with the
// question as a text part followed by the image as a base64 data-URL part.
func TestOpenAIClient_VisionRequestRendersImageParts(t *testing.T) {
	img := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 9}
	body := captureRequestBody(t, LLMRequest{
		Model:               "glm-4v-flash",
		Messages:            []Message{{Role: "user", Content: "what is the error stack?"}},
		MaxCompletionTokens: 512,
		vision:              &visionImage{MIMEType: "image/png", Data: img},
	})

	var parsed struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &parsed))
	require.Len(t, parsed.Messages, 1)
	assert.Equal(t, "user", parsed.Messages[0].Role)

	var parts []map[string]any
	require.NoError(t, json.Unmarshal(parsed.Messages[0].Content, &parts), "vision user content must be a parts array, got %s", parsed.Messages[0].Content)
	require.Len(t, parts, 2)
	assert.Equal(t, "text", parts[0]["type"])
	assert.Equal(t, "what is the error stack?", parts[0]["text"])
	assert.Equal(t, "image_url", parts[1]["type"])
	imageURL, _ := parts[1]["image_url"].(map[string]any)
	require.NotNil(t, imageURL)
	assert.Equal(t, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(img), imageURL["url"])
	assert.Contains(t, body, `"max_completion_tokens":512`)
	assert.Contains(t, body, `"max_tokens":512`, "non-thinking vision entries keep both quota spellings")
}

func TestVisionClient_EffortMustBeSupportedByModel(t *testing.T) {
	high := "high"
	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{{
		Name: "high-only", Display: "High Only", MaxContextTokens: 1000, MaxCompletionTokens: 100,
		Thinking: true, ReasoningEfforts: []string{"high"}, DefaultReasoningEffort: &high,
	}}, modelcatalog.Settings{})

	t.Run("omitted effort defaults to unsupported none and fails before calling", func(t *testing.T) {
		llm := &fakeVisionLLM{resp: LLMResponse{Content: "ok"}}
		vc, err := NewVisionClient(llm, snapshot, "high-only", 64)
		require.NoError(t, err)
		_, err = vc.Describe(context.Background(), "q", "", []byte("x"), "image/png")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "does not support reasoning_effort")
		assert.Contains(t, err.Error(), `"none"`)
		assert.Empty(t, llm.gotReq.Model)
	})

	t.Run("explicit supported effort is sent", func(t *testing.T) {
		llm := &fakeVisionLLM{resp: LLMResponse{Content: "ok"}}
		vc, err := NewVisionClient(llm, snapshot, "high-only", 64)
		require.NoError(t, err)
		_, err = vc.Describe(context.Background(), "q", "high", []byte("x"), "image/png")
		require.NoError(t, err)
		assert.True(t, llm.gotReq.Thinking)
		assert.Equal(t, "high", llm.gotReq.ReasoningEffort)
	})

	t.Run("explicit unsupported effort fails before calling", func(t *testing.T) {
		llm := &fakeVisionLLM{resp: LLMResponse{Content: "ok"}}
		vc, err := NewVisionClient(llm, snapshot, "high-only", 64)
		require.NoError(t, err)
		_, err = vc.Describe(context.Background(), "q", "medium", []byte("x"), "image/png")
		require.Error(t, err)
		assert.Contains(t, err.Error(), `"medium"`)
		assert.Empty(t, llm.gotReq.Model)
	})
}
