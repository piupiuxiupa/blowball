package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfucius_CiteSourcesDisabledByDefault(t *testing.T) {
	t.Parallel()

	client := newFake(
		citeSourcesRound("c1", citeArgsVerified),
		citeSourcesRound("c2", citeArgsVerified),
		citeSourcesRound("c3", citeArgsVerified),
		fakeResponse{content: "answer", finishReason: "stop"},
	)
	confucius, err := NewConfucius(testConfuciusConfig(), client, tool.NewRegistry(), testSpawnCoordinator(tool.NewRegistry(), nil), testTurn())
	require.NoError(t, err)

	events, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, "answer", content)
	assert.Nil(t, confucius.sources)
	assert.Zero(t, confucius.citeFailRounds)
	assert.False(t, confucius.citeSourcesWithdrawn)
	assert.Equal(t, 3, strings.Count(eventsContent(events, stream.EventToolResult), citeSourcesDisabledResult))
	for i := range client.requestCount() {
		request := client.request(i)
		assert.NotContains(t, string(request.Tools), CiteSourcesTool)
		assert.Contains(t, string(request.Tools), ClarificationTool)
		assert.Zero(t, countMessageContent(request.Messages, confucius.citationWithdrawalInstruction()))
	}
}

func TestCiteSourcesEnabledContext_ScheduledTurnFailsClosed(t *testing.T) {
	t.Parallel()

	ctx := WithCiteSources(t.Context(), true)
	assert.True(t, citeSourcesEnabled(ctx))
	assert.False(t, citeSourcesEnabled(WithScheduledTurn(ctx)))
}

func TestCiteSourcesIncidentRegression(t *testing.T) {
	t.Parallel()

	// All values and source identities are synthetic; only the failure shapes
	// mirror the incidents. No runtime database content is copied.
	ledger := &sourceLedger{records: []provenanceSourceRecord{
		{
			toolCallID: "call_first", kind: provenanceTypeMCP, mcpServer: "ExampleData", mcpTool: "ExampleQuery",
			texts: []string{"示例|2030-01-02|1234.56|亿元"},
		},
		{
			toolCallID: "call_second", kind: provenanceTypeMCP, mcpServer: "ExampleData", mcpTool: "ExampleQuery",
			texts: []string{"示例|2030-01-02|567.89|亿元"},
		},
		{
			toolCallID: "call_original", kind: provenanceTypeMCP, mcpServer: "ExampleData", mcpTool: "ExampleQuery",
			texts: []string{"示例|合成指标|12345678901.23|元"},
		},
	}}

	unique, err := parseCiteSourcesArgs(`{"citations":[{"markdown":"[1234.56](anchor_mcp:mcp__ExampleData__ExampleQuery)"}]}`)
	require.NoError(t, err)
	record, err := ledger.resolve(unique[0])
	require.NoError(t, err)
	assert.Equal(t, "call_first", record.toolCallID)

	ambiguous, err := parseCiteSourcesArgs(`{"citations":[{"markdown":"[2030-01-02](anchor_mcp:mcp__ExampleData__ExampleQuery)"}]}`)
	require.NoError(t, err)
	_, err = ledger.resolve(ambiguous[0])
	assert.ErrorContains(t, err, "provide tool_call_id set to one of: call_first, call_second")

	converted, err := parseCiteSourcesArgs(`{"citations":[{"markdown":"[123.46 亿元](anchor_mcp:mcp__ExampleData__ExampleQuery)"}]}`)
	require.NoError(t, err)
	_, err = ledger.resolve(converted[0])
	assert.ErrorContains(t, err, "not with this exact spelling")
}

func TestCiteSources_InternetTargetParenthesesRoundTrip(t *testing.T) {
	t.Parallel()

	const finalURL = "https://example.com/report(2026)"
	ledger := &sourceLedger{records: []provenanceSourceRecord{{
		toolCallID: "call_web", kind: provenanceTypeInternet,
		requestedURL: finalURL, finalURL: finalURL,
		texts: []string{"synthetic report evidence"},
	}}}
	callID := "call_web"
	raw, err := json.Marshal(citeSourcesArgs{Citations: []citationCandidate{{
		Markdown:   "[synthetic report evidence](https://example.com/report%282026%29)",
		ToolCallID: &callID,
	}}})
	require.NoError(t, err)
	requests, err := parseCiteSourcesArgs(string(raw))
	require.NoError(t, err)
	record, err := ledger.resolve(requests[0])
	require.NoError(t, err)
	assert.Equal(t, callID, record.toolCallID)

	result, err := buildCiteSourcesResult(requests, &sourceLedger{records: []provenanceSourceRecord{record}})
	require.NoError(t, err)
	require.Len(t, result.Citations, 1)
	assert.Equal(t, `[synthetic report evidence](https://example.com/report%282026%29)`, result.Citations[0].Markdown)
}

func TestCiteSources_MCPUnderscoresRoundTrip(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		server     string
		tool       string
		wantTarget string
	}{
		{name: "double underscore in server", server: "data__prod", tool: "lookup", wantTarget: "data%5F%5Fprod__lookup"},
		{name: "trailing underscore in server", server: "data_", tool: "lookup", wantTarget: "data%5F__lookup"},
		{name: "double underscore in tool", server: "data", tool: "remote__add", wantTarget: "data__remote%5F%5Fadd"},
		{name: "leading underscores", server: "_data", tool: "_lookup", wantTarget: "%5Fdata__%5Flookup"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			record := provenanceSourceRecord{
				toolCallID: "call_mcp", kind: provenanceTypeMCP,
				mcpServer: tc.server, mcpTool: tc.tool, texts: []string{"value 42"},
			}
			markdown, err := renderCitationMarkdown(citationRequest{content: "42", kind: provenanceTypeMCP}, record)
			require.NoError(t, err)
			wantMarkdown := "[42](anchor_mcp:mcp__" + tc.wantTarget + ")"
			assert.Equal(t, wantMarkdown, markdown)

			raw, err := json.Marshal(citeSourcesArgs{Citations: []citationCandidate{{Markdown: markdown}}})
			require.NoError(t, err)
			requests, err := parseCiteSourcesArgs(string(raw))
			require.NoError(t, err)
			require.Len(t, requests, 1)
			assert.Equal(t, tc.server, requests[0].mcpServer)
			assert.Equal(t, tc.tool, requests[0].mcpTool)
			ledger := &sourceLedger{records: []provenanceSourceRecord{record}}
			resolved, err := ledger.resolve(requests[0])
			require.NoError(t, err)
			assert.Equal(t, "call_mcp", resolved.toolCallID)
		})
	}
}

func TestCiteSources_RejectsAmbiguousUnencodedMCPTarget(t *testing.T) {
	t.Parallel()

	for _, target := range []string{
		"anchor_mcp:mcp__data__prod__lookup",
		"anchor_mcp:mcp__data___lookup",
		"anchor_mcp:mcp__data__remote__add",
	} {
		_, err := parseCitationMarkdown("[42](" + target + ")")
		assert.ErrorContains(t, err, "percent-encode every underscore")
	}
}
