package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/tool"
	"github.com/lush/blowball/pkg/tool/webfetch"
)

func newCitingConfucius(cfg config.AgentConfig, client LLMClient, reg *tool.Registry, coordinator *spawnCoordinator, turn ModelOverride) (*Confucius, error) {
	return newConfucius(cfg, client, reg, coordinator, turn, true, true)
}

func citeSourcesRound(id, args string) fakeResponse {
	return fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{testDispatchCall(id, CiteSourcesTool, args)}}
}

const (
	citeArgsVerified = `{"content":"[returned evidence](https://example.com/final)"}`
	citeArgsMissing  = `{"content":"[not returned](https://example.com/final)"}`
	// citeArgsPlaceholders retains removed fields to verify contract rejection.
	citeArgsPlaceholders = `{"type":"internet","citations":[{"markdown":"[returned evidence](https://example.com/final)","tool_call_id":".","mcp_server":".","mcp_tool":"."}]}`
)

type fakeCitationReviewer struct {
	results []CitationReviewResult
	err     error
	calls   []CitationReviewRequest
	before  func()
}

func (f *fakeCitationReviewer) Review(_ context.Context, request CitationReviewRequest) (CitationReviewResult, error) {
	f.calls = append(f.calls, request)
	if f.before != nil {
		f.before()
	}
	if f.err != nil {
		return CitationReviewResult{}, f.err
	}
	if len(f.results) == 0 {
		return citationReviewPassAll(request), nil
	}
	result := f.results[0]
	f.results = f.results[1:]
	return result, nil
}

func citationReviewPassAll(request CitationReviewRequest) CitationReviewResult {
	approved := make([]string, 0, len(request.Links))
	for _, link := range request.Links {
		if link.Citation {
			approved = append(approved, link.ID)
		}
	}
	return CitationReviewResult{Pass: true, ApprovedLinkIDs: approved, Issues: []CitationReviewIssue{}}
}

func citationReviewFailAll(request CitationReviewRequest) CitationReviewResult {
	issues := make([]CitationReviewIssue, 0, len(request.Links))
	for _, link := range request.Links {
		if link.Citation {
			issues = append(issues, CitationReviewIssue{LinkID: link.ID, Kind: "unsupported_value", Reason: "source does not support this value"})
		}
	}
	if len(issues) == 0 {
		issues = append(issues, CitationReviewIssue{Excerpt: "draft", Kind: "missing_citation", Reason: "source coverage is missing"})
	}
	return CitationReviewResult{Pass: false, ApprovedLinkIDs: nil, Issues: issues}
}

func newCitationDispatchConfucius(reviewer citationDraftReviewer) *Confucius {
	return &Confucius{
		cfg:                config.AgentConfig{Name: "Confucius"},
		citeSourcesEnabled: true,
		citationReviewer:   reviewer,
		citationReviewCfg:  config.CitationReviewConfig{}.Resolve(),
		sources:            &sourceLedger{},
	}
}

func decodeCitationDraftResult(t *testing.T, raw string) citationDraftResult {
	t.Helper()
	var result citationDraftResult
	require.NoError(t, json.Unmarshal([]byte(raw), &result))
	return result
}

func TestBuildConfuciusToolsJSONCiteSourcesVisibility(t *testing.T) {
	enabled, err := buildConfuciusToolsJSONForSource(nil, nil, 0, true, true)
	require.NoError(t, err)
	assert.Contains(t, string(enabled), `"name":"cite_sources"`)
	assert.Contains(t, string(enabled), `"content"`)

	disabled, err := buildConfuciusToolsJSONForSource(nil, nil, 0, true, false)
	require.NoError(t, err)
	assert.NotContains(t, string(disabled), `"name":"cite_sources"`)

	scheduled, err := buildConfuciusToolsJSONForSource(nil, nil, 0, false, true)
	require.NoError(t, err)
	assert.NotContains(t, string(scheduled), `"name":"cite_sources"`)
}

func TestCiteSourcesSchemaFullContent(t *testing.T) {
	var schema struct {
		Properties           map[string]json.RawMessage `json:"properties"`
		Required             []string                   `json:"required"`
		AdditionalProperties bool                       `json:"additionalProperties"`
	}
	require.NoError(t, json.Unmarshal(citeSourcesArgsSchema, &schema))
	assert.Equal(t, []string{"content"}, schema.Required)
	assert.Contains(t, schema.Properties, "content")
	assert.NotContains(t, schema.Properties, "citations")
	assert.False(t, schema.AdditionalProperties)
	assert.Contains(t, CiteSourcesDescription, "COMPLETE Markdown answer draft")
	assert.Contains(t, CiteSourcesDescription, "five")
	assert.Contains(t, CiteSourcesDescription, "review model")
	assert.NotContains(t, CiteSourcesDescription, "verbatim")
	assert.NotContains(t, CiteSourcesDescription, "20 candidates")
}

func TestParseCiteSourcesArgs(t *testing.T) {
	t.Run("complete document", func(t *testing.T) {
		draft := "# Report\n\n[200亿](anchor_mcp:mcp__s__t)\n\n| value |\n| 42 |"
		got, err := parseCiteSourcesArgs(`{"content":`+strconvQuote(draft)+`}`, 4096)
		require.NoError(t, err)
		assert.Equal(t, draft, got)
	})

	for _, tt := range []struct {
		name string
		raw  string
	}{
		{name: "old candidates", raw: citeArgsPlaceholders},
		{name: "unknown field", raw: `{"content":"answer","extra":true}`},
		{name: "empty content", raw: `{"content":"  "}`},
		{name: "invalid JSON", raw: `{"content":`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseCiteSourcesArgs(tt.raw, 4096)
			require.Error(t, err)
		})
	}

	_, err := parseCiteSourcesArgs(`{"content":"12345"}`, 4)
	require.Error(t, err)
}

func TestDispatchCiteSourcesReviewerThenFormatAndAccept(t *testing.T) {
	var order []string
	reviewer := &fakeCitationReviewer{before: func() { order = append(order, "review") }}
	confucius := newCitationDispatchConfucius(reviewer)
	confucius.citationValidateDraft = func(index citationDraftIndex) citationFormatOutcome {
		order = append(order, "format")
		return validateCitationDraft(index)
	}
	draft := "收入 [200亿](anchor_mcp:mcp__unknown__remote_add)，无需逐字匹配。"
	result := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall("cite", CiteSourcesTool, `{"content":`+strconvQuote(draft)+`}`), &recordingHub{}, true)

	assert.False(t, result.isError)
	assert.Equal(t, "收入 [200亿](anchor_mcp:mcp__unknown__remote%5Fadd)，无需逐字匹配。", result.terminalContent)
	assert.Equal(t, []string{"review", "format"}, order)
	require.Len(t, reviewer.calls, 1)
	assert.Equal(t, draft, reviewer.calls[0].Draft)
	decoded := decodeCitationDraftResult(t, result.content)
	assert.Equal(t, "accepted", decoded.Status)
	assert.Equal(t, 1, decoded.Attempt)
	assert.Zero(t, decoded.Remaining)
}

func TestDispatchCiteSourcesAcceptsInformationalIssues(t *testing.T) {
	reviewer := &fakeCitationReviewer{results: []CitationReviewResult{{
		Pass:            true,
		ApprovedLinkIDs: []string{"link-1"},
		Issues: []CitationReviewIssue{{
			LinkID: "link-1", Kind: "calculation", Reason: "acceptable arithmetic, no error. (informational)", Severity: "info",
		}},
	}}}
	confucius := newCitationDispatchConfucius(reviewer)
	draft := "[200亿](anchor_mcp:mcp__GilData__FinGeneralQuery)"
	result := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall("cite", CiteSourcesTool, `{"content":`+strconvQuote(draft)+`}`), &recordingHub{}, true)

	assert.False(t, result.isError)
	assert.Equal(t, draft, result.terminalContent)
	decoded := decodeCitationDraftResult(t, result.content)
	assert.Equal(t, "accepted", decoded.Status)
	require.Len(t, decoded.Issues, 1)
	assert.Equal(t, "info", decoded.Issues[0].Severity)
}

func TestDispatchCiteSourcesInfoOnlyFailWithAllApprovedIsAccepted(t *testing.T) {
	reviewer := &fakeCitationReviewer{results: []CitationReviewResult{{
		Pass: false, ApprovedLinkIDs: []string{"link-1"},
		Issues: []CitationReviewIssue{{LinkID: "link-1", Kind: "semantic_mismatch", Reason: "non-blocking observation", Severity: "info"}},
	}}}
	confucius := newCitationDispatchConfucius(reviewer)
	draft := "[200亿](anchor_mcp:mcp__GilData__FinGeneralQuery)"
	result := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall("cite", CiteSourcesTool, `{"content":`+strconvQuote(draft)+`}`), &recordingHub{}, true)

	assert.False(t, result.isError)
	assert.Equal(t, draft, result.terminalContent)
	assert.Equal(t, "accepted", decodeCitationDraftResult(t, result.content).Status)
}

func TestDispatchCiteSourcesPassWithErrorIssueRetries(t *testing.T) {
	reviewer := &fakeCitationReviewer{results: []CitationReviewResult{{
		Pass: true, ApprovedLinkIDs: []string{"link-1"},
		Issues: []CitationReviewIssue{{LinkID: "link-1", Kind: "numeric_mismatch", Reason: "value is wrong", Severity: "error"}},
	}}}
	confucius := newCitationDispatchConfucius(reviewer)
	result := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall("cite", CiteSourcesTool, citeArgsVerified), &recordingHub{}, true)

	assert.True(t, result.isError)
	assert.Empty(t, result.terminalContent)
	decoded := decodeCitationDraftResult(t, result.content)
	assert.Equal(t, "retry", decoded.Status)
	assert.Equal(t, 4, decoded.Remaining)
}

func TestDispatchCiteSourcesMissingApprovalGetsRetryReason(t *testing.T) {
	reviewer := &fakeCitationReviewer{results: []CitationReviewResult{{Pass: true, ApprovedLinkIDs: nil, Issues: nil}}}
	confucius := newCitationDispatchConfucius(reviewer)
	result := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall("cite", CiteSourcesTool, citeArgsVerified), &recordingHub{}, true)

	assert.True(t, result.isError)
	assert.Empty(t, result.terminalContent)
	decoded := decodeCitationDraftResult(t, result.content)
	assert.Equal(t, "retry", decoded.Status)
	require.NotEmpty(t, decoded.Issues)
	assert.Equal(t, "incomplete_review", decoded.Issues[len(decoded.Issues)-1].Kind)
	assert.Equal(t, "error", decoded.Issues[len(decoded.Issues)-1].Severity)
}

func TestDispatchCiteSourcesInfoOnlyFailWithMissingApprovalRetries(t *testing.T) {
	reviewer := &fakeCitationReviewer{results: []CitationReviewResult{{
		Pass: false, ApprovedLinkIDs: nil,
		Issues: []CitationReviewIssue{{LinkID: "link-1", Kind: "calculation", Reason: "informational", Severity: "info"}},
	}}}
	confucius := newCitationDispatchConfucius(reviewer)
	result := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall("cite", CiteSourcesTool, citeArgsVerified), &recordingHub{}, true)

	assert.True(t, result.isError)
	assert.Empty(t, result.terminalContent)
	decoded := decodeCitationDraftResult(t, result.content)
	assert.Equal(t, "retry", decoded.Status)
	assert.Empty(t, decoded.ReviewError)
	assert.Equal(t, "incomplete_review", decoded.Issues[len(decoded.Issues)-1].Kind)
}

func TestDispatchCiteSourcesRetryIncludesReviewAndFormatIssues(t *testing.T) {
	reviewer := &fakeCitationReviewer{results: []CitationReviewResult{{
		Pass:            false,
		ApprovedLinkIDs: []string{"link-1"},
		Issues:          []CitationReviewIssue{{LinkID: "link-2", Kind: "wrong_source", Reason: "wrong source"}},
	}}}
	confucius := newCitationDispatchConfucius(reviewer)
	draft := "[good](anchor_mcp:mcp__s__good) and [broken](anchor_mcp:mcp__s__bad"
	result := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall("cite", CiteSourcesTool, `{"content":`+strconvQuote(draft)+`}`), &recordingHub{}, true)

	assert.True(t, result.isError)
	assert.Empty(t, result.terminalContent)
	decoded := decodeCitationDraftResult(t, result.content)
	assert.Equal(t, "retry", decoded.Status)
	assert.Equal(t, 1, decoded.Attempt)
	assert.Equal(t, 4, decoded.Remaining)
	assert.NotEmpty(t, decoded.Issues)
	assert.NotEmpty(t, decoded.Errors)
	assert.NotContains(t, result.content, "citations")
}

func TestDispatchCiteSourcesFifthDraftPublishesFormatOnly(t *testing.T) {
	reviewer := &fakeCitationReviewer{results: []CitationReviewResult{{
		Pass:            false,
		ApprovedLinkIDs: []string{"link-1"},
		Issues:          []CitationReviewIssue{{LinkID: "link-2", Kind: "unsupported_value", Reason: "wrong value", Severity: "error"}},
	}}}
	confucius := newCitationDispatchConfucius(reviewer)
	confucius.citationAttempts.Store(4)
	draft := "保留 734.11。[good](anchor_mcp:mcp__s__good) [bad](anchor_mcp:mcp__s__bad)"
	result := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall("cite", CiteSourcesTool, `{"content":`+strconvQuote(draft)+`}`), &recordingHub{}, true)

	assert.False(t, result.isError)
	assert.Contains(t, result.terminalContent, "[good](anchor_mcp:mcp__s__good)")
	assert.Contains(t, result.terminalContent, "[bad](anchor_mcp:mcp__s__bad)")
	assert.Contains(t, result.terminalContent, "734.11")
	assert.Equal(t, "format_only", decodeCitationDraftResult(t, result.content).Status)
}

func TestDispatchCiteSourcesFifthDraftIgnoresApprovalAndErrorLocations(t *testing.T) {
	for _, tt := range []struct {
		name  string
		issue CitationReviewIssue
	}{
		{
			name:  "link ID",
			issue: CitationReviewIssue{LinkID: "link-1", Kind: "numeric_mismatch", Reason: "value is wrong", Severity: "error"},
		},
		{
			name:  "unique excerpt",
			issue: CitationReviewIssue{Excerpt: "201", Kind: "numeric_mismatch", Reason: "value is wrong", Severity: "error"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reviewer := &fakeCitationReviewer{results: []CitationReviewResult{{
				Pass:            false,
				ApprovedLinkIDs: []string{"link-1", "link-2"},
				Issues:          []CitationReviewIssue{tt.issue},
			}}}
			confucius := newCitationDispatchConfucius(reviewer)
			confucius.citationAttempts.Store(4)
			draft := "[201](https://example.com/value) and [good](https://example.com/good)"
			result := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall("cite", CiteSourcesTool, `{"content":`+strconvQuote(draft)+`}`), &recordingHub{}, true)

			assert.False(t, result.isError)
			assert.Equal(t, draft, result.terminalContent)
			assert.Equal(t, "format_only", decodeCitationDraftResult(t, result.content).Status)
		})
	}
}

func TestDispatchCiteSourcesReviewUnavailablePublishesFormatOnlyImmediately(t *testing.T) {
	for _, tt := range []struct {
		name   string
		reason string
	}{
		{name: "review failure", reason: "upstream unavailable"},
		{name: "context overflow", reason: "estimated 900000 tokens, budget 800000"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			confucius := newCitationDispatchConfucius(&fakeCitationReviewer{err: errors.New(tt.reason)})
			draft := "[200亿](anchor_mcp:mcp__s__t) 和 734.11"
			result := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall("cite", CiteSourcesTool, `{"content":`+strconvQuote(draft)+`}`), &recordingHub{}, true)

			assert.False(t, result.isError)
			assert.Equal(t, draft, result.terminalContent)
			decoded := decodeCitationDraftResult(t, result.content)
			assert.Equal(t, "format_only", decoded.Status)
			assert.Equal(t, 1, decoded.Attempt)
			assert.NotEmpty(t, decoded.ReviewError)
		})
	}
}

func TestDispatchCiteSourcesContractErrorsDoNotConsumeBudget(t *testing.T) {
	reviewer := &fakeCitationReviewer{}
	confucius := newCitationDispatchConfucius(reviewer)

	mixed := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall("cite", CiteSourcesTool, citeArgsVerified), &recordingHub{}, false)
	assert.True(t, mixed.isError)
	assert.Contains(t, mixed.content, "only tool call")

	old := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall("cite-old", CiteSourcesTool, citeArgsPlaceholders), &recordingHub{}, true)
	assert.True(t, old.isError)
	assert.Zero(t, confucius.citationAttempts.Load())
	assert.Empty(t, reviewer.calls)
}

func TestCitationAttemptCounterConcurrent(t *testing.T) {
	confucius := newCitationDispatchConfucius(nil)
	const count = 20
	seen := make(chan int, count)
	var wg sync.WaitGroup
	for range count {
		wg.Go(func() { seen <- confucius.nextCitationAttempt() })
	}
	wg.Wait()
	close(seen)
	values := make(map[int]bool, count)
	for value := range seen {
		values[value] = true
	}
	for i := 1; i <= count; i++ {
		assert.True(t, values[i], "missing attempt %d", i)
	}
}

func strconvQuote(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func openAIToolNames(tools openAIToolList) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Function.Name)
	}
	return names
}

// webfetchRound scripts an assistant round that fetches one page.
func webfetchRound(id, url string) fakeResponse {
	return fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{
		testDispatchCall(id, webfetch.Name, `{"url":"`+url+`"}`),
	}}
}

func newCiteSourcesRegistry(t *testing.T) *tool.Registry {
	t.Helper()
	registry := tool.NewRegistry()
	require.NoError(t, registry.Register(&tool.ToolSpec{
		Name: webfetch.Name,
		Execute: func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{"url": "https://example.com/final", "body": "returned evidence"}, nil
		},
	}))
	return registry
}
