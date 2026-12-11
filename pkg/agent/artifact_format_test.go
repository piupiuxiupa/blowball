package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool/webfetch"
)

type artifactValidatorResult struct {
	inspection ArtifactInspection
	err        error
}

type fakeArtifactValidator struct {
	results []artifactValidatorResult
	texts   []string
}

func (f *fakeArtifactValidator) ValidateArtifactFormat(_ context.Context, text string) (ArtifactInspection, error) {
	f.texts = append(f.texts, text)
	if len(f.results) == 0 {
		panic("fakeArtifactValidator: no results queued")
	}
	result := f.results[0]
	f.results = f.results[1:]
	return result.inspection, result.err
}

func newArtifactConfucius(t *testing.T, client LLMClient, maxRounds int) *Confucius {
	t.Helper()
	reg := pingTool(t)
	c, err := NewConfucius(config.AgentConfig{
		Name: "Confucius", SystemPrompt: "test", Tools: []string{"ping"}, MaxRounds: maxRounds,
	}, client, reg, testSpawnCoordinator(reg, nil), testTurn())
	require.NoError(t, err)
	return c
}

func artifactTurnContext(format string, validator ArtifactValidator) context.Context {
	ctx := context.Background()
	if format != "" && format != "auto" {
		ctx = WithArtifactOutputPreference(ctx, ArtifactOutputPreference{Format: format, Extension: "." + format})
	}
	if validator != nil {
		ctx = WithArtifactValidator(ctx, validator)
	}
	return ctx
}

func validArtifactInspection(format string) ArtifactInspection {
	return ArtifactInspection{
		ExpectedExtension: "." + format,
		DeclaredLinks:     1,
		DeclaredTargets:   []string{"reports/report." + format},
		Candidates: []ArtifactCandidate{{
			Path: "reports/report." + format, Size: 10, Mime: "application/octet-stream", Extension: "." + format,
		}},
		HasExpected: true,
	}
}

func mismatchArtifactInspection(format string) ArtifactInspection {
	return ArtifactInspection{
		ExpectedExtension: "." + format,
		DeclaredLinks:     1,
		DeclaredTargets:   []string{"reports/report.html"},
		Candidates: []ArtifactCandidate{{
			Path: "reports/report.html", Size: 10, Mime: "text/html", Extension: ".html",
		}},
	}
}

func TestConfucius_ArtifactValidationUsesRootAssistantEventText(t *testing.T) {
	const link = "[report](blowball://workspace/reports/report.docx)"
	client := newFake(
		toolCallResp("call-1"),
		fakeResponse{tokens: []string{link}, content: link, finishReason: "stop"},
	)
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{{inspection: validArtifactInspection("docx")}}}
	c := newArtifactConfucius(t, client, 5)

	events, _, _, _, err := runConfuciusAndCollectContext(t, c, []Message{{Role: "user", Content: "report"}}, artifactTurnContext("docx", validator))
	require.NoError(t, err)
	require.Equal(t, []string{"call\n\n" + link}, validator.texts)
	var streamed []stream.StreamEvent
	for _, event := range events {
		if event.Type != stream.EventDone {
			streamed = append(streamed, event)
		}
	}
	assert.Equal(t, validator.texts[0], rootTextForTest(streamed))
}

func rootTextForTest(events []stream.StreamEvent) string {
	var collector stream.AssistantTextCollector
	for _, event := range events {
		collector.Observe(event)
	}
	return collector.Text()
}

func TestConfucius_ArtifactFormatAcceptsEveryConcreteFormat(t *testing.T) {
	for _, format := range []string{"html", "docx", "pptx", "pdf", "xlsx", "md"} {
		t.Run(format, func(t *testing.T) {
			client := newFake(fakeResponse{tokens: []string{"linked"}, content: "linked", finishReason: "stop"})
			validator := &fakeArtifactValidator{results: []artifactValidatorResult{{inspection: validArtifactInspection(format)}}}
			c := newArtifactConfucius(t, client, 5)
			events, _, _, breakdown, err := runConfuciusAndCollectContext(t, c,
				[]Message{{Role: "user", Content: "report"}}, artifactTurnContext(format, validator))
			require.NoError(t, err)
			assert.Equal(t, 1, client.requestCount())
			assert.Equal(t, 1, len(validator.texts))
			assert.False(t, breakdown.ArtifactValidationSkipped)
			assert.False(t, hasAgentError(events, ArtifactFormatMismatchCode))
		})
	}
}

func TestConfucius_ArtifactFormatSkipsAutoClarificationErrorsAndCancellation(t *testing.T) {
	t.Run("auto", func(t *testing.T) {
		client := newFake(fakeResponse{content: "answer", finishReason: "stop"})
		validator := &fakeArtifactValidator{}
		c := newArtifactConfucius(t, client, 5)
		_, _, _, breakdown, err := runConfuciusAndCollectContext(t, c,
			[]Message{{Role: "user", Content: "question"}}, artifactTurnContext("auto", validator))
		require.NoError(t, err)
		assert.Empty(t, validator.texts)
		assert.False(t, breakdown.ArtifactValidationSkipped)
	})

	t.Run("clarification", func(t *testing.T) {
		client := newFake(fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{{
			ID: "clarify-1", Function: ToolCallFunction{Name: ClarificationTool, Arguments: `{"question":"Pick","options":["A","B"]}`},
		}}})
		validator := &fakeArtifactValidator{}
		c := newArtifactConfucius(t, client, 5)
		_, _, _, breakdown, err := runConfuciusAndCollectContext(t, c,
			[]Message{{Role: "user", Content: "ambiguous"}}, artifactTurnContext("docx", validator))
		require.NoError(t, err)
		assert.True(t, breakdown.AwaitingClarification)
		assert.Empty(t, validator.texts)
	})

	t.Run("llm error", func(t *testing.T) {
		client := newFake(fakeResponse{err: assert.AnError})
		validator := &fakeArtifactValidator{}
		c := newArtifactConfucius(t, client, 5)
		_, _, _, _, err := runConfuciusAndCollectContext(t, c,
			[]Message{{Role: "user", Content: "report"}}, artifactTurnContext("docx", validator))
		require.Error(t, err)
		assert.Empty(t, validator.texts)
	})

	t.Run("cancelled before run", func(t *testing.T) {
		client := newFake()
		validator := &fakeArtifactValidator{}
		c := newArtifactConfucius(t, client, 5)
		ctx, cancel := context.WithCancel(artifactTurnContext("docx", validator))
		cancel()
		_, _, _, _, err := runConfuciusAndCollectContext(t, c, []Message{{Role: "user", Content: "report"}}, ctx)
		assert.ErrorIs(t, err, context.Canceled)
		assert.Zero(t, client.requestCount())
		assert.Empty(t, validator.texts)
	})
}

func TestConfucius_ArtifactFormatMismatchInjectsOneToolEnabledCorrection(t *testing.T) {
	const wrong = "[draft](blowball://workspace/reports/report.html)"
	const corrected = "[report](blowball://workspace/reports/report.docx)"
	client := newFake(
		fakeResponse{tokens: []string{wrong}, content: wrong, finishReason: "stop", usage: Usage{TotalTokens: 3}},
		fakeResponse{tokens: []string{corrected}, content: corrected, finishReason: "stop", usage: Usage{TotalTokens: 4}},
	)
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{
		{inspection: mismatchArtifactInspection("docx")},
		{inspection: validArtifactInspection("docx")},
	}}
	c := newArtifactConfucius(t, client, 5)

	events, content, usage, breakdown, err := runConfuciusAndCollectContext(t, c,
		[]Message{{Role: "user", Content: "make a report"}}, artifactTurnContext("docx", validator))
	require.NoError(t, err)
	assert.Equal(t, corrected, content)
	assert.Equal(t, 2, client.requestCount(), "declared links must not invoke intent classification")
	assert.Equal(t, 7, usage.TotalTokens)
	assert.False(t, breakdown.ArtifactValidationSkipped)
	require.Len(t, validator.texts, 2)
	assert.Equal(t, wrong, validator.texts[0])
	assert.Equal(t, wrong+"\n\n"+corrected, validator.texts[1])

	correctionRequest := client.lastRequest()
	assert.NotNil(t, correctionRequest.Tools, "correction must retain tool access")
	last := correctionRequest.Messages[len(correctionRequest.Messages)-1]
	assert.Equal(t, "user", last.Role)
	assert.Empty(t, last.RuntimeStatus)
	assert.Contains(t, last.Content, ".docx")
	assert.Contains(t, last.Content, "report.html")
	assert.Contains(t, last.Content, "blowball://workspace/")
	assert.NotContains(t, correctionRequest.Messages[1].Content, "artifact format correction")

	var mismatchEvents []stream.StreamEvent
	for _, event := range events {
		if event.Type == stream.EventAgentError && event.Meta[stream.MetaCode] == ArtifactFormatMismatchCode {
			mismatchEvents = append(mismatchEvents, event)
		}
	}
	require.Len(t, mismatchEvents, 1)
	assert.Equal(t, true, mismatchEvents[0].Meta[stream.MetaRetry])
	assert.Equal(t, ".docx", mismatchEvents[0].Meta[stream.MetaExpectedExtension])
	assert.Equal(t, []string{".html"}, mismatchEvents[0].Meta[stream.MetaActualExtensions])
	assert.Equal(t, 1, countEventType(events, stream.EventAgentEnd))
}

func TestConfucius_ArtifactFormatCorrectionStillMismatchFails(t *testing.T) {
	client := newFake(
		fakeResponse{content: "wrong draft", finishReason: "stop"},
		fakeResponse{content: "still wrong", finishReason: "stop"},
	)
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{
		{inspection: mismatchArtifactInspection("docx")},
		{inspection: mismatchArtifactInspection("docx")},
	}}
	c := newArtifactConfucius(t, client, 5)

	events, content, _, _, err := runConfuciusAndCollectContext(t, c,
		[]Message{{Role: "user", Content: "report"}}, artifactTurnContext("docx", validator))
	require.Error(t, err)
	mismatch, ok := errors.AsType[*ArtifactFormatMismatchError](err)
	require.True(t, ok)
	assert.Equal(t, ".docx", mismatch.ExpectedExtension)
	assert.Equal(t, "still wrong", content)
	assert.Equal(t, 2, client.requestCount())

	var mismatches []stream.StreamEvent
	for _, event := range events {
		if event.Type == stream.EventAgentError && event.Meta[stream.MetaCode] == ArtifactFormatMismatchCode {
			mismatches = append(mismatches, event)
		}
	}
	require.Len(t, mismatches, 2)
	assert.Equal(t, true, mismatches[0].Meta[stream.MetaRetry])
	assert.NotContains(t, mismatches[1].Meta, stream.MetaRetry)
	assert.Equal(t, stream.EventAgentEnd, events[len(events)-1].Type)
}

func TestConfucius_ArtifactFormatMismatchWithoutRemainingRoundFailsImmediately(t *testing.T) {
	client := newFake(fakeResponse{content: "wrong", finishReason: "stop"})
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{{inspection: mismatchArtifactInspection("pdf")}}}
	c := newArtifactConfucius(t, client, 1)

	events, _, _, _, err := runConfuciusAndCollectContext(t, c,
		[]Message{{Role: "user", Content: "report"}}, artifactTurnContext("pdf", validator))
	require.Error(t, err)
	assert.Equal(t, 1, client.requestCount())
	var mismatches []stream.StreamEvent
	for _, event := range events {
		if event.Type == stream.EventAgentError && event.Meta[stream.MetaCode] == ArtifactFormatMismatchCode {
			mismatches = append(mismatches, event)
		}
	}
	require.Len(t, mismatches, 1)
	assert.NotContains(t, mismatches[0].Meta, stream.MetaRetry)
}

func TestConfucius_ArtifactCorrectionPrecedesCitationPublication(t *testing.T) {
	const wrong = "returned evidence\n[report](blowball://workspace/reports/report.html)"
	const corrected = "[returned evidence](https://example.com/final)\n[report](blowball://workspace/reports/report.docx)"

	for _, tc := range []struct {
		name       string
		streamOnly bool
	}{
		{name: "aggregated content"},
		{name: "stream only content", streamOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := newCiteSourcesRegistry(t)
			correctedResponse := fakeResponse{tokens: []string{corrected}, content: corrected, finishReason: "stop"}
			if tc.streamOnly {
				correctedResponse.content = ""
			}
			client := newFake(
				webfetchRound("web_1", "https://example.com/start"),
				citeSourcesRound("cite_ok", `{"content":`+strconvQuote(wrong)+`}`),
				correctedResponse,
			)
			validator := &fakeArtifactValidator{results: []artifactValidatorResult{
				{inspection: mismatchArtifactInspection("docx")},
				{inspection: validArtifactInspection("docx")},
			}}
			cfg := testConfuciusConfig()
			cfg.Tools = []string{webfetch.Name}
			cfg.MaxRounds = 4
			confucius, err := newCitingConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
			require.NoError(t, err)
			confucius.citationReviewer = &fakeCitationReviewer{}

			events, content, _, _, err := runConfuciusAndCollectContext(t, confucius,
				[]Message{{Role: "user", Content: "report"}}, artifactTurnContext("docx", validator))
			require.NoError(t, err)
			assert.Equal(t, corrected, content)
			assert.Equal(t, corrected+"\n", eventsContent(events, stream.EventToken))
			assert.Equal(t, 3, client.requestCount())
			assert.Len(t, validator.texts, 2)
			for _, event := range events {
				if event.Meta[stream.MetaCode] == ArtifactFormatMismatchCode {
					assert.Equal(t, true, event.Meta[stream.MetaRetry], "the only mismatch must be recoverable")
				}
			}
		})
	}
}

func TestConfucius_ArtifactIntentFalseCompletesWithoutArtifact(t *testing.T) {
	client := newFake(
		fakeResponse{tokens: []string{"4"}, content: "4", finishReason: "stop", usage: Usage{PromptTokens: 10, CompletionTokens: 1, TotalTokens: 11}},
		fakeResponse{
			tokens: []string{`{"needs_artifact":false}`}, content: `{"needs_artifact":false}`, finishReason: "stop",
			usage: Usage{PromptTokens: 20, CompletionTokens: 1, TotalTokens: 21},
		},
	)
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{{inspection: ArtifactInspection{ExpectedExtension: ".pdf"}}}}
	c := newArtifactConfucius(t, client, 5)

	events, content, usage, breakdown, err := runConfuciusAndCollectContext(t, c,
		[]Message{{Role: "user", Content: "2+2?"}}, artifactTurnContext("pdf", validator))
	require.NoError(t, err)
	assert.Equal(t, "4", content)
	assert.Equal(t, 2, client.requestCount())
	assert.Equal(t, 32, usage.TotalTokens)
	assert.Equal(t, 32, breakdown.ByAgent["Confucius"].TotalTokens)
	assert.Equal(t, 11, breakdown.LastRoundContextTokens, "intent usage must not replace the main round's context size")
	assert.False(t, breakdown.ArtifactValidationSkipped)
	assert.Equal(t, 1, countEventType(events, stream.EventToken), "intent deltas must not reach the hub")

	intent := client.lastRequest()
	assert.Equal(t, "gpt-test", intent.Model)
	assert.Equal(t, 128, intent.MaxCompletionTokens)
	assert.Nil(t, intent.Tools)
	assert.JSONEq(t, `{"type":"json_schema","json_schema":{"name":"artifact_intent","strict":true,"schema":{"type":"object","properties":{"needs_artifact":{"type":"boolean"}},"required":["needs_artifact"],"additionalProperties":false}}}`, string(intent.ResponseFormat))
	require.Len(t, intent.Messages, 2)
	assert.Contains(t, intent.Messages[1].Content, "Document Output Strategy")
	assert.Contains(t, intent.Messages[1].Content, "short Q&A")
	assert.Contains(t, intent.Messages[1].Content, "2+2?")
	assert.Contains(t, intent.Messages[1].Content, "Current turn root assistant output:\n4")
}

func TestConfucius_ArtifactIntentTrueCorrectsWithoutReclassification(t *testing.T) {
	const link = "[report](blowball://workspace/report.docx)"
	client := newFake(
		fakeResponse{content: "report body only", finishReason: "stop", usage: Usage{TotalTokens: 4}},
		fakeResponse{content: `{"needs_artifact":true}`, finishReason: "stop", usage: Usage{TotalTokens: 2}},
		fakeResponse{content: link, finishReason: "stop", usage: Usage{TotalTokens: 5}},
	)
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{
		{inspection: ArtifactInspection{ExpectedExtension: ".docx"}},
		{inspection: validArtifactInspection("docx")},
	}}
	c := newArtifactConfucius(t, client, 5)

	_, _, usage, breakdown, err := runConfuciusAndCollectContext(t, c,
		[]Message{{Role: "user", Content: "write a quarterly report"}}, artifactTurnContext("docx", validator))
	require.NoError(t, err)
	assert.Equal(t, 3, client.requestCount())
	assert.Equal(t, 11, usage.TotalTokens)
	assert.False(t, breakdown.ArtifactValidationSkipped)
	intentCalls := 0
	for _, request := range client.calls {
		if request.MaxCompletionTokens == 128 {
			intentCalls++
		}
	}
	assert.Equal(t, 1, intentCalls)
	assert.Contains(t, client.lastRequest().Messages[len(client.lastRequest().Messages)-1].Content, ".docx")
}

// Citation retry results must not displace the original request seen by the
// artifact intent classifier.
func TestConfucius_ArtifactIntentUsesOriginalRequestAfterCitationRetries(t *testing.T) {
	t.Parallel()

	registry := newCiteSourcesRegistry(t)
	client := newFake(
		webfetchRound("web_1", "https://example.com/start"),
		citeSourcesRound("c1", citeArgsMissing), citeSourcesRound("c2", citeArgsMissing), citeSourcesRound("c3", citeArgsMissing),
		fakeResponse{tokens: []string{"plain answer"}, content: "plain answer", finishReason: "stop"},
		fakeResponse{content: `{"needs_artifact":false}`, finishReason: "stop"},
	)
	cfg := testConfuciusConfig()
	cfg.Tools = []string{webfetch.Name}
	confucius, err := newCitingConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
	require.NoError(t, err)
	confucius.citationReviewer = &fakeCitationReviewer{results: []CitationReviewResult{
		citationReviewFailAll(CitationReviewRequest{Links: []citationLink{{ID: "link-1", Citation: true}}}),
		citationReviewFailAll(CitationReviewRequest{Links: []citationLink{{ID: "link-1", Citation: true}}}),
		citationReviewFailAll(CitationReviewRequest{Links: []citationLink{{ID: "link-1", Citation: true}}}),
	}}
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{{inspection: ArtifactInspection{ExpectedExtension: ".docx"}}}}

	_, content, _, _, err := runConfuciusAndCollectContext(t, confucius,
		[]Message{{Role: "user", Content: "write a quarterly report"}}, artifactTurnContext("docx", validator))
	require.NoError(t, err)
	assert.Equal(t, "plain answer", content)

	intent := client.lastRequest()
	assert.Equal(t, artifactIntentCompletionTokens, intent.MaxCompletionTokens)
	assert.Contains(t, intent.Messages[1].Content, "Current user/live request:\nwrite a quarterly report")
	assert.NotContains(t, intent.Messages[1].Content, "citation review unavailable")
}

func TestConfucius_ArtifactIntentAndCorrectionUseModelConnection(t *testing.T) {
	const link = "[report](blowball://workspace/report.docx)"
	factory := &recordingFactory{fake: newFake(
		fakeResponse{content: "report body only", finishReason: "stop"},
		fakeResponse{content: `{"needs_artifact":true}`, finishReason: "stop"},
		fakeResponse{content: link, finishReason: "stop"},
	)}
	snapshot, err := modelcatalog.NewSnapshot([]modelcatalog.Entry{{
		Name: "gpt-test", Display: "GPT Test", MaxContextTokens: 10000, MaxCompletionTokens: 1000,
		BaseURL: "https://artifact.models.test/v1", APIKey: "sk-artifact-model",
	}}, modelcatalog.Settings{})
	require.NoError(t, err)
	tokens := &fakeTokenStore{err: errors.New("token store must not be read")}
	resolver := NewClientResolver(newFake(), config.OpenAIConfig{
		BaseURL: "https://global.artifact.test/v1", APIKey: "sk-global-artifact",
	}, nil, tokens, snapshot)
	resolver.SetClientFactory(factory.build)
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{
		{inspection: ArtifactInspection{ExpectedExtension: ".docx"}},
		{inspection: validArtifactInspection("docx")},
	}}
	c := newArtifactConfucius(t, resolver, 5)
	ctx := WithUserID(artifactTurnContext("docx", validator), "user-1")

	_, _, _, _, err = runConfuciusAndCollectContext(t, c, []Message{{Role: "user", Content: "write a report"}}, ctx)
	require.NoError(t, err)
	configs, _ := factory.resolved()
	require.Len(t, configs, 4, "initial reply + needs_artifact + correction + follow-up pass")
	for _, cfg := range configs {
		assert.Equal(t, "https://artifact.models.test/v1", cfg.BaseURL)
		assert.Equal(t, "sk-artifact-model", cfg.APIKey)
	}
	assert.Zero(t, tokens.callCount())
}

func TestConfucius_ArtifactIntentFailuresFailOpen(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response fakeResponse
	}{
		{name: "unknown field", response: fakeResponse{content: `{"needs_artifact":false,"extra":true}`, finishReason: "stop"}},
		{name: "invalid json", response: fakeResponse{content: `{`, finishReason: "stop"}},
		{name: "missing boolean", response: fakeResponse{content: `{}`, finishReason: "stop"}},
		{name: "wrong type", response: fakeResponse{content: `{"needs_artifact":"false"}`, finishReason: "stop"}},
		{name: "empty response", response: fakeResponse{finishReason: "stop"}},
		{name: "call error", response: fakeResponse{err: assert.AnError}},
		{name: "timeout", response: fakeResponse{err: context.DeadlineExceeded}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newFake(
				fakeResponse{content: "ordinary answer", finishReason: "stop"},
				tc.response,
			)
			validator := &fakeArtifactValidator{results: []artifactValidatorResult{{inspection: ArtifactInspection{ExpectedExtension: ".docx"}}}}
			c := newArtifactConfucius(t, client, 5)
			events, content, _, breakdown, err := runConfuciusAndCollectContext(t, c,
				[]Message{{Role: "user", Content: "question"}}, artifactTurnContext("docx", validator))
			require.NoError(t, err)
			assert.Equal(t, "ordinary answer", content)
			assert.True(t, breakdown.ArtifactValidationSkipped)
			assert.Equal(t, 2, client.requestCount())
			assert.False(t, hasAgentError(events, ArtifactFormatMismatchCode))
		})
	}
}

func TestConfucius_ArtifactValidatorUnavailableFailsOpen(t *testing.T) {
	client := newFake(fakeResponse{content: "linked answer", finishReason: "stop"})
	c := newArtifactConfucius(t, client, 5)
	_, _, _, breakdown, err := runConfuciusAndCollectContext(t, c,
		[]Message{{Role: "user", Content: "question"}}, artifactTurnContext("docx", nil))
	require.NoError(t, err)
	assert.True(t, breakdown.ArtifactValidationSkipped)
	assert.Equal(t, 1, client.requestCount())
}

type cancelIntentClient struct {
	fake   *fakeLLMClient
	cancel context.CancelFunc
}

func (c *cancelIntentClient) StreamChat(ctx context.Context, req LLMRequest, onToken func(string) error, onReasoning func(string) error) (LLMResponse, error) {
	if req.MaxCompletionTokens == 128 {
		c.cancel()
		return LLMResponse{}, ctx.Err()
	}
	return c.fake.StreamChat(ctx, req, onToken, onReasoning)
}

func TestConfucius_ArtifactIntentCancellationDoesNotFailOpen(t *testing.T) {
	fake := newFake(fakeResponse{content: "answer", finishReason: "stop"})
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{{inspection: ArtifactInspection{ExpectedExtension: ".docx"}}}}
	ctx, cancel := context.WithCancel(artifactTurnContext("docx", validator))
	defer cancel()
	client := &cancelIntentClient{fake: fake, cancel: cancel}
	c := newArtifactConfucius(t, client, 5)

	_, _, _, breakdown, err := runConfuciusAndCollectContext(t, c, []Message{{Role: "user", Content: "report"}}, ctx)
	assert.ErrorIs(t, err, context.Canceled)
	assert.False(t, breakdown.ArtifactValidationSkipped)
}

func TestConfucius_ArtifactValidationAfterWrapUp(t *testing.T) {
	t.Run("intent false succeeds", func(t *testing.T) {
		client := newFake(
			toolCallResp("call-1"),
			fakeResponse{content: "ordinary wrap up", finishReason: "stop", usage: Usage{PromptTokens: 8, CompletionTokens: 2, TotalTokens: 10}},
			fakeResponse{content: `{"needs_artifact":false}`, finishReason: "stop"},
		)
		validator := &fakeArtifactValidator{results: []artifactValidatorResult{{inspection: ArtifactInspection{ExpectedExtension: ".docx"}}}}
		c := newArtifactConfucius(t, client, 1)
		_, content, _, _, err := runConfuciusAndCollectContext(t, c,
			[]Message{{Role: "user", Content: "question"}}, artifactTurnContext("docx", validator))
		require.NoError(t, err)
		assert.Equal(t, "ordinary wrap up", content)
		assert.Equal(t, 3, client.requestCount())
		assert.Nil(t, client.calls[1].Tools)
		assert.Nil(t, client.calls[2].Tools)
	})

	t.Run("required artifact fails without extra correction round", func(t *testing.T) {
		client := newFake(
			toolCallResp("call-1"),
			fakeResponse{content: "missing document", finishReason: "stop"},
			fakeResponse{content: `{"needs_artifact":true}`, finishReason: "stop"},
		)
		validator := &fakeArtifactValidator{results: []artifactValidatorResult{{inspection: ArtifactInspection{ExpectedExtension: ".docx"}}}}
		c := newArtifactConfucius(t, client, 1)
		events, _, _, _, err := runConfuciusAndCollectContext(t, c,
			[]Message{{Role: "user", Content: "write report"}}, artifactTurnContext("docx", validator))
		require.Error(t, err)
		assert.Equal(t, 3, client.requestCount())
		assert.True(t, hasAgentError(events, ArtifactFormatMismatchCode))
	})
}

func TestConfucius_ArtifactValidationIncludesLengthContinuationOutput(t *testing.T) {
	const link = "[report](blowball://workspace/report.md)"
	client := newFake(
		fakeResponse{tokens: []string{"before "}, content: "before ", finishReason: "length"},
		fakeResponse{tokens: []string{link}, content: link, finishReason: "stop"},
	)
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{{inspection: validArtifactInspection("md")}}}
	c := newArtifactConfucius(t, client, 5)
	c.turn.LengthContinue = modelcatalog.LengthContinue{ExpandStep: 100, MaxRetries: 1}
	_, _, _, _, err := runConfuciusAndCollectContext(t, c,
		[]Message{{Role: "user", Content: "report"}}, artifactTurnContext("md", validator))
	require.NoError(t, err)
	assert.Equal(t, []string{"before " + link}, validator.texts)
}

func TestConfucius_ArtifactIntentRawCaptureAndUsage(t *testing.T) {
	var serverCalls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls++
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		content := "4"
		usage := `"prompt_tokens":10,"completion_tokens":1,"total_tokens":11`
		if serverCalls == 2 {
			content = `{"needs_artifact":false}`
			usage = `"prompt_tokens":20,"completion_tokens":1,"total_tokens":21`
		}
		body := fmt.Sprintf("data: {\"id\":\"call-%d\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-test\",\"choices\":[{\"index\":0,\"delta\":{\"content\":%q},\"finish_reason\":\"stop\"}],\"usage\":{%s}}\n\ndata: [DONE]\n\n", serverCalls, content, usage)
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	sink := &fakeCaptureSink{}
	client := newCapturingClient(sink, server.URL)
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{{inspection: ArtifactInspection{ExpectedExtension: ".pdf"}}}}
	c := newArtifactConfucius(t, client, 5)

	_, _, usage, breakdown, err := runConfuciusAndCollectContext(t, c,
		[]Message{{Role: "user", Content: "2+2?"}}, artifactTurnContext("pdf", validator))
	require.NoError(t, err)
	// 11 (main) + 21 (intent) + 11 (follow-up pass): the pass is real spend.
	assert.Equal(t, 43, usage.TotalTokens)
	assert.Equal(t, 43, breakdown.ByAgent["Confucius"].TotalTokens)
	assert.Equal(t, 11, breakdown.LastRoundContextTokens, "the pass is a side request, not a round")
	records := sink.snapshot()
	assert.Len(t, records, 6, "main, intent and follow-up calls each produce request/response raw capture rows")
	for _, record := range records {
		assert.Equal(t, "Confucius", record.Agent)
		assert.Equal(t, "gpt-test", record.Model)
	}
}

func TestConfucius_ArtifactCorrectionKeepsRequestBudget(t *testing.T) {
	client := newFake(fakeResponse{content: "wrong", finishReason: "stop"})
	inspection := mismatchArtifactInspection("docx")
	inspection.DeclaredTargets = []string{strings.Repeat("x", 100000)}
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{{inspection: inspection}}}
	c := newArtifactConfucius(t, client, 5)
	c.turn.MaxContextTokens = 20000
	c.turn.MaxCompletionTokens = 100

	events, _, _, _, err := runConfuciusAndCollectContext(t, c,
		[]Message{{Role: "user", Content: "report"}}, artifactTurnContext("docx", validator))
	require.Error(t, err)
	_, ok := errors.AsType[*RequestTooLargeError](err)
	assert.True(t, ok, "the correction request must remain subject to the original input budget")
	assert.Equal(t, 1, client.requestCount())
	assert.True(t, hasAgentError(events, "context_budget_exceeded"))
}

func TestConfucius_ArtifactCorrectionKeepsRetryBudget(t *testing.T) {
	client := newFake(
		fakeResponse{content: "wrong", finishReason: "stop"},
		fakeResponse{err: errors.New("429 rate limit"), usage: Usage{TotalTokens: 10}},
	)
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{{inspection: mismatchArtifactInspection("docx")}}}
	c := newArtifactConfucius(t, client, 5)
	c.cfg.Retry = config.AgentRetryConfig{
		Enabled: true, MaxAttempts: 3, BudgetTokens: 1, InitialBackoff: time.Millisecond,
	}

	_, _, _, _, err := runConfuciusAndCollectContext(t, c,
		[]Message{{Role: "user", Content: "report"}}, artifactTurnContext("docx", validator))
	require.Error(t, err)
	assert.Equal(t, 2, client.requestCount(), "the correction must not reset or bypass the exhausted retry budget")
}

func TestConfucius_ArtifactCorrectionKeepsCompactionHook(t *testing.T) {
	const link = "[report](blowball://workspace/report.docx)"
	client := newFake(
		fakeResponse{content: "wrong", finishReason: "stop"},
		toolCallResp("correction-tool"),
		fakeResponse{content: link, finishReason: "stop"},
	)
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{
		{inspection: mismatchArtifactInspection("docx")},
		{inspection: validArtifactInspection("docx")},
	}}
	c := newArtifactConfucius(t, client, 5)
	hookCalls := 0
	c.roundHook = func(context.Context, Usage) []Message {
		hookCalls++
		return nil
	}

	_, _, _, _, err := runConfuciusAndCollectContext(t, c,
		[]Message{{Role: "user", Content: "report"}}, artifactTurnContext("docx", validator))
	require.NoError(t, err)
	assert.Equal(t, 1, hookCalls, "tool rounds created by correction still pass through compaction")
	assert.Equal(t, 3, client.requestCount())
}

func TestConfucius_ArtifactCorrectionSurvivesOverflowCompaction(t *testing.T) {
	const link = "[report](blowball://workspace/report.docx)"
	const correctionMarker = "The previous reply did not deliver the required primary artifact"
	client := newFake(
		fakeResponse{content: "wrong", finishReason: "stop"},
		fakeResponse{err: ErrContextOverflow},
		fakeResponse{content: link, finishReason: "stop"},
	)
	validator := &fakeArtifactValidator{results: []artifactValidatorResult{
		{inspection: mismatchArtifactInspection("docx")},
		{inspection: validArtifactInspection("docx")},
	}}
	c := newArtifactConfucius(t, client, 5)
	c.turn.MaxContextTokens = 20000
	c.turn.MaxCompletionTokens = 100
	var compactionLive []Message
	c.roundHook = func(hookCtx context.Context, _ Usage) []Message {
		compactionLive = LiveMessagesFromContext(hookCtx)
		return []Message{{Role: "user", Content: "report"}}
	}

	_, _, _, _, err := runConfuciusAndCollectContext(t, c,
		[]Message{{Role: "user", Content: "report"}}, artifactTurnContext("docx", validator))
	require.NoError(t, err)
	require.Equal(t, 3, client.requestCount())

	liveCorrections := 0
	for _, message := range compactionLive {
		if strings.Contains(message.Content, correctionMarker) {
			liveCorrections++
		}
	}
	assert.Equal(t, 1, liveCorrections, "compaction candidates must reserve and restore the hidden correction")

	request := client.lastRequest()
	messages := request.Messages
	require.NotEmpty(t, messages)
	corrections := 0
	statuses := 0
	var status Message
	for _, message := range messages {
		if strings.Contains(message.Content, correctionMarker) {
			corrections++
			assert.Equal(t, "user", message.Role)
			assert.Empty(t, message.RuntimeStatus)
		}
		if message.RuntimeStatus == RuntimeStatusCurrent {
			statuses++
			status = message
		}
	}
	assert.Equal(t, 1, corrections, "overflow recovery must restore the hidden correction exactly once")
	require.Equal(t, 1, statuses)

	actual := EstimateRenderedRequest("", request.Messages, request.Tools).Tokens
	remaining := runtimeStatusIntField(t, status.Content, "estimated_remaining_tokens")
	inputBudget := NewRequestBudget(c.turn.MaxContextTokens, c.turn.MaxCompletionTokens).InputTokens
	assert.LessOrEqual(t, remaining, max(inputBudget-actual, 0),
		"current_status must account for the restored correction in the complete request")
}

func TestEmitDone_ArtifactValidationSkippedIsAdditive(t *testing.T) {
	for _, skipped := range []bool{false, true} {
		t.Run(fmt.Sprintf("skipped_%t", skipped), func(t *testing.T) {
			hub := stream.NewHub(1)
			breakdown := &TurnBreakdown{ArtifactValidationSkipped: skipped}
			emitDone(hub, context.Background(), doneUsage{breakdown: breakdown})
			hub.Close()
			events := drainBufferedEvents(hub)
			require.Len(t, events, 1)
			done := events[0]
			assert.Equal(t, skipped, done.Meta[stream.MetaArtifactValidationSkipped] == true)
			usage := done.Meta[stream.MetaUsage].(map[string]any)
			assert.NotContains(t, usage["meta"], stream.MetaArtifactValidationSkipped)
		})
	}
}

func countEventType(events []stream.StreamEvent, typ string) int {
	count := 0
	for _, event := range events {
		if event.Type == typ {
			count++
		}
	}
	return count
}

func TestArtifactFormatCorrectionInstructionIncludesInvalidAndValidCandidates(t *testing.T) {
	instruction := artifactFormatCorrectionInstruction(".docx", ArtifactInspection{
		DeclaredTargets: []string{"missing.docx", "../outside.docx"},
		Candidates:      []ArtifactCandidate{{Path: "draft.html", Extension: ".html"}},
	})
	for _, want := range []string{".docx", "missing.docx", "../outside.docx", "draft.html", ".html", "non-empty", "blowball://workspace/"} {
		assert.Contains(t, instruction, want)
	}
}
