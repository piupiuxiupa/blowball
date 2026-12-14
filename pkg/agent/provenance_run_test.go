package agent

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool/webfetch"
)

func newCitationRunConfucius(t *testing.T, client *fakeLLMClient, reviewer citationDraftReviewer) *Confucius {
	t.Helper()
	registry := newCiteSourcesRegistry(t)
	cfg := testConfuciusConfig()
	cfg.Tools = []string{webfetch.Name}
	confucius, err := newCitingConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
	require.NoError(t, err)
	confucius.citationReviewer = reviewer
	return confucius
}

func TestConfuciusCitationAcceptedDraftPublishesDirectly(t *testing.T) {
	draft := "[returned evidence](https://example.com/final)"
	client := newFake(fakeResponse{
		content: "unreviewed preamble", tokens: []string{"unreviewed preamble"}, finishReason: "tool_calls",
		toolCalls: []ToolCall{testDispatchCall("cite", CiteSourcesTool, `{"content":`+strconvQuote(draft)+`}`)},
	})
	confucius := newCitationRunConfucius(t, client, &fakeCitationReviewer{})

	events, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, draft, content)
	assert.Equal(t, draft+"\n", eventsContent(events, stream.EventToken))
	assert.NotContains(t, eventsContent(events, stream.EventToken), "unreviewed preamble")
	assert.Equal(t, 1, client.requestCount(), "an accepted draft must not be generated twice")
	assert.NotContains(t, eventTypes(events), stream.EventAgentError)
}

func TestConfuciusCitationRetryThenAccepted(t *testing.T) {
	badDraft := "[not returned](https://example.com/final)"
	goodDraft := "[returned evidence](https://example.com/final)"
	client := newFake(
		citeSourcesRound("cite-bad", `{"content":`+strconvQuote(badDraft)+`}`),
		citeSourcesRound("cite-good", `{"content":`+strconvQuote(goodDraft)+`}`),
	)
	reviewer := &fakeCitationReviewer{results: []CitationReviewResult{
		citationReviewFailAll(CitationReviewRequest{Links: []citationLink{{ID: "link-1", Citation: true}}}),
	}}
	confucius := newCitationRunConfucius(t, client, reviewer)

	events, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, goodDraft, content)
	assert.Equal(t, goodDraft+"\n", eventsContent(events, stream.EventToken))
	assert.Equal(t, 2, client.requestCount())
	assert.Len(t, reviewer.calls, 2)
}

func TestConfuciusCitationFifthFailurePublishesDegradedWithoutSixthCall(t *testing.T) {
	draft := "[not returned](https://example.com/final)"
	responses := make([]fakeResponse, 0, 5)
	reviewer := &fakeCitationReviewer{}
	for i := range 5 {
		responses = append(responses, citeSourcesRound("cite-"+string(rune('a'+i)), `{"content":`+strconvQuote(draft)+`}`))
		reviewer.results = append(reviewer.results, citationReviewFailAll(CitationReviewRequest{Links: []citationLink{{ID: "link-1", Citation: true}}}))
	}
	client := newFake(responses...)
	confucius := newCitationRunConfucius(t, client, reviewer)

	events, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, "not returned", content)
	assert.Equal(t, "not returned\n", eventsContent(events, stream.EventToken))
	assert.Equal(t, 5, client.requestCount())
	assert.Len(t, reviewer.calls, 5)
	assert.NotContains(t, eventTypes(events), stream.EventAgentError)
}

func TestConfuciusCitationReviewerFailureDegradesImmediately(t *testing.T) {
	draft := "[not returned](https://example.com/final)"
	client := newFake(citeSourcesRound("cite", `{"content":`+strconvQuote(draft)+`}`))
	confucius := newCitationRunConfucius(t, client, &fakeCitationReviewer{err: errors.New("review timeout")})

	events, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, "not returned", content)
	assert.Equal(t, "not returned\n", eventsContent(events, stream.EventToken))
	assert.Equal(t, 1, client.requestCount())
}

func TestConfuciusCitationTerminalStopsLengthContinuation(t *testing.T) {
	draft := "[returned evidence](https://example.com/final)"
	client := newFake(
		fakeResponse{finishReason: "length", toolCalls: []ToolCall{
			testDispatchCall("cite", CiteSourcesTool, `{"content":`+strconvQuote(draft)+`}`),
		}},
		fakeResponse{err: errors.New("continuation must not be requested")},
	)
	confucius := newCitationRunConfucius(t, client, &fakeCitationReviewer{})
	confucius.turn.LengthContinue = enabledPolicy(100, 1)

	events, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, draft, content)
	assert.Equal(t, draft+"\n", eventsContent(events, stream.EventToken))
	assert.Equal(t, 1, client.requestCount())
}

func TestConfuciusCitationTruncatedCallDoesNotReleasePreamble(t *testing.T) {
	draft := "[returned evidence](https://example.com/final)"
	client := newFake(
		fakeResponse{
			content: "unreviewed preamble", tokens: []string{"unreviewed preamble"}, finishReason: "length",
			toolCalls: []ToolCall{testDispatchCall("truncated", CiteSourcesTool, `{"content":`)},
		},
		citeSourcesRound("accepted", `{"content":`+strconvQuote(draft)+`}`),
	)
	confucius := newCitationRunConfucius(t, client, &fakeCitationReviewer{})
	confucius.turn.LengthContinue = enabledPolicy(100, 1)

	events, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, draft, content)
	assert.Equal(t, draft+"\n", eventsContent(events, stream.EventToken))
	assert.NotContains(t, eventsContent(events, stream.EventToken), "unreviewed preamble")
	assert.Equal(t, 2, client.requestCount())

	controlEvents := 0
	for _, event := range events {
		callID, _ := event.Meta[stream.MetaToolCallID].(string)
		if callID != "truncated" {
			continue
		}
		assert.True(t, stream.IsInternal(event))
		controlEvents++
	}
	assert.Equal(t, 2, controlEvents, "the truncated internal tool pair must remain in the run event stream")
}

func TestConfuciusCitationRetryStatusDoesNotReleasePreamble(t *testing.T) {
	draft := "[returned evidence](https://example.com/final)"
	client := newFake(
		fakeResponse{content: "unreviewed preamble", tokens: []string{"unreviewed preamble"}, err: errors.New("timeout")},
		citeSourcesRound("accepted", `{"content":`+strconvQuote(draft)+`}`),
	)
	confucius := newCitationRunConfucius(t, client, &fakeCitationReviewer{})
	confucius.cfg.Retry = fastRetryPolicy(2)

	events, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, draft, content)
	assert.Equal(t, draft+"\n", eventsContent(events, stream.EventToken))
	assert.NotContains(t, eventsContent(events, stream.EventToken), "unreviewed preamble")

	retries := 0
	for _, event := range events {
		if event.Type == stream.EventAgentError && event.Meta[stream.MetaRetry] == true {
			retries++
		}
	}
	assert.Equal(t, 1, retries, "the retry status event must still be emitted")
}

func TestConfuciusCitationNaturalAnswerWithoutToolIsUnchanged(t *testing.T) {
	client := newFake(fakeResponse{tokens: []string{"ordinary answer"}, content: "ordinary answer", finishReason: "stop"})
	confucius := newCitationRunConfucius(t, client, nil)

	_, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, "ordinary answer", content)
	assert.Zero(t, confucius.citationAttempts.Load())
}

func TestConfuciusCitationAttemptBudgetResetsPerRun(t *testing.T) {
	draft := "[returned evidence](https://example.com/final)"
	client := newFake(
		citeSourcesRound("cite-1", `{"content":`+strconvQuote(draft)+`}`),
		citeSourcesRound("cite-2", `{"content":`+strconvQuote(draft)+`}`),
	)
	confucius := newCitationRunConfucius(t, client, &fakeCitationReviewer{})
	messages := []Message{{Role: "user", Content: "question"}}

	_, _, _, _, err := runConfuciusAndCollect(t, confucius, messages)
	require.NoError(t, err)
	assert.EqualValues(t, 1, confucius.citationAttempts.Load())
	_, _, _, _, err = runConfuciusAndCollect(t, confucius, messages)
	require.NoError(t, err)
	assert.EqualValues(t, 1, confucius.citationAttempts.Load())
}
