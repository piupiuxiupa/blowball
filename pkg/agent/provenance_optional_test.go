package agent

import (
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
		assert.Zero(t, countMessageContent(request.Messages, citeSourcesWithdrawnInstruction))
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
