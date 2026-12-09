package agent

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool"
	"github.com/lush/blowball/pkg/tool/mcp"
	"github.com/lush/blowball/pkg/tool/webfetch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildConfuciusToolsJSON_CiteSourcesVisibility(t *testing.T) {
	t.Parallel()

	registry := tool.NewRegistry()
	require.NoError(t, registry.Register(&tool.ToolSpec{
		Name:           webfetch.Name,
		ParametersJSON: json.RawMessage(`{"type":"object"}`),
		Execute:        func(_ context.Context, _ json.RawMessage) (any, error) { return nil, nil },
	}))

	rootRaw, err := buildConfuciusToolsJSON(registry, nil, 0)
	require.NoError(t, err)
	var rootTools openAIToolList
	require.NoError(t, json.Unmarshal(rootRaw, &rootTools))
	assert.Contains(t, openAIToolNames(rootTools), CiteSourcesTool)
	_, registered := registry.Get(CiteSourcesTool)
	assert.False(t, registered)

	scheduledRaw, err := buildConfuciusToolsJSONForSource(registry, nil, 0, false)
	require.NoError(t, err)
	var scheduledTools openAIToolList
	require.NoError(t, json.Unmarshal(scheduledRaw, &scheduledTools))
	assert.NotContains(t, openAIToolNames(scheduledTools), CiteSourcesTool)

	subagentRaw, err := buildSubAgentToolsJSON(registry, []string{webfetch.Name}, false, 0)
	require.NoError(t, err)
	var subagentTools openAIToolList
	require.NoError(t, json.Unmarshal(subagentRaw, &subagentTools))
	assert.Equal(t, []string{webfetch.Name}, openAIToolNames(subagentTools))
}

func TestCiteSourcesSchema_OneSourceWithAtomicValues(t *testing.T) {
	t.Parallel()

	var schema struct {
		AdditionalProperties bool                       `json:"additionalProperties"`
		Required             []string                   `json:"required"`
		Properties           map[string]json.RawMessage `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(citeSourcesArgsSchema, &schema))
	assert.False(t, schema.AdditionalProperties)
	assert.ElementsMatch(t, []string{"type", "values"}, schema.Required)
	assert.ElementsMatch(t,
		[]string{"type", "values", "tool_call_id", "mcp_server", "mcp_tool", "url"},
		slices.Sorted(maps.Keys(schema.Properties)),
	)

	var sourceType struct {
		Enum []string `json:"enum"`
	}
	require.NoError(t, json.Unmarshal(schema.Properties["type"], &sourceType))
	assert.Equal(t, []string{provenanceTypeMCP, provenanceTypeInternet}, sourceType.Enum)

	var values struct {
		MinItems int `json:"minItems"`
		MaxItems int `json:"maxItems"`
		Items    struct {
			Type      string `json:"type"`
			MinLength int    `json:"minLength"`
			MaxLength int    `json:"maxLength"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(schema.Properties["values"], &values))
	assert.Equal(t, 1, values.MinItems)
	assert.Equal(t, maxCitationValues, values.MaxItems)
	assert.Equal(t, "string", values.Items.Type)
	assert.Equal(t, 1, values.Items.MinLength)
	assert.Equal(t, maxCitationURLValueRunes, values.Items.MaxLength)
}

func openAIToolNames(tools openAIToolList) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Function.Name)
	}
	return names
}

func TestParseCiteSourcesArgs_Normalizes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  string
		want []citationRequest
	}{
		{
			name: "user MCP",
			raw: `{
				"type":" mcp ",
				"mcp_server":" gildata ",
				"mcp_tool":" query_service ",
				"tool_call_id":" call_2 ",
				"values":[" 99.95% ","2024-06-30"]
			}`,
			want: []citationRequest{
				{content: "99.95%", kind: provenanceTypeMCP, toolCallID: "call_2", mcpServer: "gildata", mcpTool: "query_service"},
				{content: "2024-06-30", kind: provenanceTypeMCP, toolCallID: "call_2", mcpServer: "gildata", mcpTool: "query_service"},
			},
		},
		{
			name: "internet",
			raw: `{
				"type":"internet",
				"url":" https://example.com/notice ",
				"values":["官方公告"]
			}`,
			want: []citationRequest{
				{content: "官方公告", kind: provenanceTypeInternet, url: "https://example.com/notice"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseCiteSourcesArgs(tt.raw)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestParseCiteSourcesArgs_RejectsInvalidInput(t *testing.T) {
	t.Parallel()

	values := func(items ...string) string {
		encoded, err := json.Marshal(items)
		require.NoError(t, err)
		return string(encoded)
	}
	tooMany := make([]string, maxCitationValues+1)
	for i := range tooMany {
		tooMany[i] = "x"
	}

	tests := []struct {
		name string
		raw  string
	}{
		{name: "missing values", raw: `{"type":"mcp","mcp_server":"s","mcp_tool":"t"}`},
		{name: "empty values", raw: `{"type":"mcp","mcp_server":"s","mcp_tool":"t","values":[]}`},
		{name: "too many values", raw: `{"type":"mcp","mcp_server":"s","mcp_tool":"t","values":` + values(tooMany...) + `}`},
		{name: "unknown top-level field", raw: `{"type":"mcp","mcp_server":"s","mcp_tool":"t","values":["x"],"draft":"no"}`},
		{name: "legacy per-item citations array", raw: `{"citations":[{"content":"x","type":"mcp","mcp_server":"s","mcp_tool":"t"}]}`},
		{name: "blank value", raw: `{"type":"mcp","mcp_server":"s","mcp_tool":"t","values":[" "]}`},
		{name: "value with paragraph break", raw: `{"type":"mcp","mcp_server":"s","mcp_tool":"t","values":["First.\n\nSecond."]}`},
		{name: "value with line break", raw: `{"type":"mcp","mcp_server":"s","mcp_tool":"t","values":["First.\nSecond."]}`},
		{name: "value is a sentence-length block", raw: `{"type":"mcp","mcp_server":"s","mcp_tool":"t","values":["` + strings.Repeat("长", maxCitationValueRunes+1) + `"]}`},
		{name: "URL value too long", raw: `{"type":"internet","url":"https://example.com","values":["https://example.com/` + strings.Repeat("a", maxCitationURLValueRunes) + `"]}`},
		{name: "unknown type", raw: `{"type":"file","values":["x"]}`},
		{name: "empty explicit call ID", raw: `{"type":"mcp","mcp_server":"s","mcp_tool":"t","tool_call_id":" ","values":["x"]}`},
		{name: "MCP missing server", raw: `{"type":"mcp","mcp_tool":"t","values":["x"]}`},
		{name: "MCP missing tool", raw: `{"type":"mcp","mcp_server":"s","values":["x"]}`},
		{name: "MCP forbids URL even when empty", raw: `{"type":"mcp","mcp_server":"s","mcp_tool":"t","url":"","values":["x"]}`},
		{name: "internet missing URL", raw: `{"type":"internet","values":["x"]}`},
		{name: "internet requires absolute HTTP URL", raw: `{"type":"internet","url":"ftp://example.com/file","values":["x"]}`},
		{name: "internet requires host", raw: `{"type":"internet","url":"https:///missing","values":["x"]}`},
		{name: "internet rejects userinfo", raw: `{"type":"internet","url":"https://alice:secret@example.com/a","values":["x"]}`},
		{name: "internet forbids MCP fields", raw: `{"type":"internet","url":"https://example.com","mcp_server":"","values":["x"]}`},
		{name: "trailing JSON", raw: `{"type":"mcp","mcp_server":"s","mcp_tool":"t","values":["x"]} {}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseCiteSourcesArgs(tt.raw)
			assert.Error(t, err)
		})
	}
}

func TestCiteSources_URLUserinfoNeverLeaks(t *testing.T) {
	t.Parallel()

	_, err := parseCiteSourcesArgs(`{
		"type":"internet",
		"url":"https://alice:secret@example.com/a",
		"values":["evidence"]
	}`)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "alice")
	assert.NotContains(t, err.Error(), "secret")

	content, err := buildCiteSourcesResult(
		[]citationRequest{{content: "evidence", kind: provenanceTypeInternet}},
		[]provenanceSourceRecord{{
			toolCallID: "call_web",
			kind:       provenanceTypeInternet,
			finalURL:   "https://alice:secret@example.com/a",
		}},
	)
	require.Error(t, err)
	assert.Empty(t, content)
	assert.NotContains(t, err.Error(), "alice")
	assert.NotContains(t, err.Error(), "secret")
}

func TestSourceLedger_ResolveSource(t *testing.T) {
	t.Parallel()

	mcpRecord := func(id, text string) provenanceSourceRecord {
		return provenanceSourceRecord{
			toolCallID: id,
			kind:       provenanceTypeMCP,
			mcpServer:  "gildata",
			mcpTool:    "query",
			texts:      []string{text},
		}
	}
	webRecord := provenanceSourceRecord{
		toolCallID:   "call_web",
		kind:         provenanceTypeInternet,
		requestedURL: "https://example.com/start",
		finalURL:     "https://example.com/final",
		texts:        []string{"official evidence"},
	}

	tests := []struct {
		name       string
		records    []provenanceSourceRecord
		request    citationRequest
		wantCallID string
		wantError  string
	}{
		{
			name:       "content uniquely selects repeated tool",
			records:    []provenanceSourceRecord{mcpRecord("call_1", "availability 99.9%"), mcpRecord("call_2", "availability 99.95%")},
			request:    citationRequest{content: "99.95%", kind: provenanceTypeMCP, mcpServer: "gildata", mcpTool: "query"},
			wantCallID: "call_2",
		},
		{
			name:      "repeated content is ambiguous",
			records:   []provenanceSourceRecord{mcpRecord("call_1", "same"), mcpRecord("call_2", "same")},
			request:   citationRequest{content: "same", kind: provenanceTypeMCP, mcpServer: "gildata", mcpTool: "query"},
			wantError: "tool_call_id",
		},
		{
			name:       "explicit ID resolves ambiguity",
			records:    []provenanceSourceRecord{mcpRecord("call_1", "same"), mcpRecord("call_2", "same")},
			request:    citationRequest{content: "same", kind: provenanceTypeMCP, mcpServer: "gildata", mcpTool: "query", toolCallID: "call_2"},
			wantCallID: "call_2",
		},
		{
			name:      "explicit ID cannot borrow another source identity",
			records:   []provenanceSourceRecord{mcpRecord("call_1", "same")},
			request:   citationRequest{content: "same", kind: provenanceTypeMCP, mcpServer: "other", mcpTool: "query", toolCallID: "call_1"},
			wantError: "no matching current-turn source",
		},
		{
			name:      "source must contain exact content",
			records:   []provenanceSourceRecord{mcpRecord("call_1", "YoY growth reached 0.12")},
			request:   citationRequest{content: "营收同比增长 12%", kind: provenanceTypeMCP, mcpServer: "gildata", mcpTool: "query"},
			wantError: "no matching current-turn source",
		},
		{
			name:      "content cannot span MCP items",
			records:   []provenanceSourceRecord{{toolCallID: "call_1", kind: provenanceTypeMCP, mcpServer: "gildata", mcpTool: "query", texts: []string{"foo", "bar"}}},
			request:   citationRequest{content: "foobar", kind: provenanceTypeMCP, mcpServer: "gildata", mcpTool: "query"},
			wantError: "no matching current-turn source",
		},
		{
			name:       "internet accepts requested URL",
			records:    []provenanceSourceRecord{webRecord},
			request:    citationRequest{content: "official evidence", kind: provenanceTypeInternet, url: "https://example.com/start"},
			wantCallID: "call_web",
		},
		{
			name:       "internet accepts final URL",
			records:    []provenanceSourceRecord{webRecord},
			request:    citationRequest{content: "official evidence", kind: provenanceTypeInternet, url: "https://example.com/final"},
			wantCallID: "call_web",
		},
		{
			name:      "empty ledger rejects old source",
			request:   citationRequest{content: "same", kind: provenanceTypeMCP, mcpServer: "gildata", mcpTool: "query", toolCallID: "call_old"},
			wantError: "no matching current-turn source",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ledger := &sourceLedger{records: tt.records}
			record, err := ledger.resolve(tt.request)
			if tt.wantError != "" {
				assert.ErrorContains(t, err, tt.wantError)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantCallID, record.toolCallID)
		})
	}
}

func TestSourceLedger_ResolveAllIsAtomic(t *testing.T) {
	t.Parallel()

	ledger := &sourceLedger{records: []provenanceSourceRecord{{
		toolCallID: "call_web",
		kind:       provenanceTypeInternet,
		finalURL:   "https://example.com/final",
		texts:      []string{"valid evidence"},
	}}}
	results, err := ledger.resolveAll([]citationRequest{
		{content: "valid evidence", kind: provenanceTypeInternet, url: "https://example.com/final"},
		{content: "unfetched", kind: provenanceTypeInternet, url: "https://never.example.com"},
	})
	assert.Error(t, err)
	assert.Nil(t, results)
}

func TestRenderCitationMarkdown(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		request citationRequest
		record  provenanceSourceRecord
		want    string
		wantErr bool
	}{
		{
			name:    "user MCP",
			request: citationRequest{content: "99.95%", kind: provenanceTypeMCP},
			record:  provenanceSourceRecord{kind: provenanceTypeMCP, mcpServer: "gildata", mcpTool: "query_service"},
			want:    "[99.95%](anchor_mcp:mcp__gildata__query_service)",
		},
		{
			name:    "operator MCP keeps registered prefix",
			request: citationRequest{content: "42", kind: provenanceTypeMCP},
			record:  provenanceSourceRecord{kind: provenanceTypeMCP, mcpServer: "calc", mcpTool: "remote_add"},
			want:    "[42](anchor_mcp:mcp__calc__remote_add)",
		},
		{
			name:    "internet uses final URL",
			request: citationRequest{content: "official notice", kind: provenanceTypeInternet},
			record:  provenanceSourceRecord{kind: provenanceTypeInternet, finalURL: "https://example.com/final"},
			want:    "[official notice](https://example.com/final)",
		},
		{
			name:    "Markdown label and URL separators are escaped",
			request: citationRequest{content: `value [x] \ path`, kind: provenanceTypeInternet},
			record:  provenanceSourceRecord{kind: provenanceTypeInternet, finalURL: "https://example.com/a (draft)"},
			want:    `[value \[x\] \\ path](https://example.com/a%20%28draft%29)`,
		},
		{
			name:    "MCP target components are escaped independently",
			request: citationRequest{content: "value", kind: provenanceTypeMCP},
			record:  provenanceSourceRecord{kind: provenanceTypeMCP, mcpServer: "server name", mcpTool: "tool?(v1)"},
			want:    "[value](anchor_mcp:mcp__server%20name__tool%3F%28v1%29)",
		},
		{
			name:    "label escapes autolink and inline Markdown",
			request: citationRequest{content: "See <https://other.example> *now* & ~~old~~", kind: provenanceTypeInternet},
			record:  provenanceSourceRecord{kind: provenanceTypeInternet, finalURL: "https://example.com/source"},
			want:    `[See \<https://other.example\> \*now\* \& \~\~old\~\~](https://example.com/source)`,
		},
		{
			name:    "paragraph break is rejected",
			request: citationRequest{content: "First paragraph.\n\nSecond paragraph.", kind: provenanceTypeInternet},
			record:  provenanceSourceRecord{kind: provenanceTypeInternet, finalURL: "https://example.com/source"},
			wantErr: true,
		},
		{
			name:    "whitespace-only paragraph break is rejected",
			request: citationRequest{content: "First paragraph.\r\n \t\r\nSecond paragraph.", kind: provenanceTypeInternet},
			record:  provenanceSourceRecord{kind: provenanceTypeInternet, finalURL: "https://example.com/source"},
			wantErr: true,
		},
		{
			name:    "single line break is rejected",
			request: citationRequest{content: "First line.\nSecond line.", kind: provenanceTypeInternet},
			record:  provenanceSourceRecord{kind: provenanceTypeInternet, finalURL: "https://example.com/source"},
			wantErr: true,
		},
		{
			name:    "value at the atomic ceiling is accepted",
			request: citationRequest{content: strings.Repeat("长", maxCitationValueRunes), kind: provenanceTypeInternet},
			record:  provenanceSourceRecord{kind: provenanceTypeInternet, finalURL: "https://example.com/source"},
			want:    "[" + strings.Repeat("长", maxCitationValueRunes) + "](https://example.com/source)",
		},
		{
			name:    "value past the atomic ceiling is rejected",
			request: citationRequest{content: strings.Repeat("长", maxCitationValueRunes+1), kind: provenanceTypeInternet},
			record:  provenanceSourceRecord{kind: provenanceTypeInternet, finalURL: "https://example.com/source"},
			wantErr: true,
		},
		{
			name:    "URL value may run to the URL ceiling",
			request: citationRequest{content: "https://example.com/" + strings.Repeat("a", maxCitationValueRunes), kind: provenanceTypeInternet},
			record:  provenanceSourceRecord{kind: provenanceTypeInternet, finalURL: "https://example.com/source"},
			want:    "[https://example.com/" + strings.Repeat("a", maxCitationValueRunes) + "](https://example.com/source)",
		},
		{
			name:    "internet rejects non HTTP final URL",
			request: citationRequest{content: "value", kind: provenanceTypeInternet},
			record:  provenanceSourceRecord{kind: provenanceTypeInternet, finalURL: "file:///tmp/evidence"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := renderCitationMarkdown(tt.request, tt.record)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestBuildCiteSourcesResult_PreservesOrderAndIdentity(t *testing.T) {
	t.Parallel()

	requests := []citationRequest{
		{content: "first", kind: provenanceTypeMCP},
		{content: "second", kind: provenanceTypeInternet},
	}
	records := []provenanceSourceRecord{
		{toolCallID: "call_mcp", kind: provenanceTypeMCP, mcpServer: "s", mcpTool: "t"},
		{toolCallID: "call_web", kind: provenanceTypeInternet, finalURL: "https://example.com"},
	}
	content, err := buildCiteSourcesResult(requests, records)
	require.NoError(t, err)

	var result struct {
		Citations []provenanceCitationResult `json:"citations"`
	}
	require.NoError(t, json.Unmarshal([]byte(content), &result))
	require.Len(t, result.Citations, 2)
	assert.Equal(t, provenanceCitationResult{
		Content: "first", Markdown: "[first](anchor_mcp:mcp__s__t)", Verified: true, ToolCallID: "call_mcp",
	}, result.Citations[0])
	assert.Equal(t, provenanceCitationResult{
		Content: "second", Markdown: "[second](https://example.com)", Verified: true, ToolCallID: "call_web",
	}, result.Citations[1])
}

func TestConfucius_DispatchCiteSourcesCall(t *testing.T) {
	t.Parallel()

	confucius := newTestConfucius(t, nil, nil)
	confucius.sources = &sourceLedger{records: []provenanceSourceRecord{{
		toolCallID: "call_mcp",
		kind:       provenanceTypeMCP,
		mcpServer:  "gildata",
		mcpTool:    "query",
		texts:      []string{"availability 99.95%"},
	}}}
	hub := &recordingHub{}
	result := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall(
		"cite_1",
		CiteSourcesTool,
		`{"type":"mcp","mcp_server":"gildata","mcp_tool":"query","values":["99.95%","availability"]}`,
	), hub)

	require.False(t, result.isError)
	assert.True(t, result.resultEventSent)
	// Every value of the call is rendered separately, in input order, against
	// the one source the call names.
	assert.JSONEq(t, `{
		"citations":[
			{
				"content":"99.95%",
				"markdown":"[99.95%](anchor_mcp:mcp__gildata__query)",
				"verified":true,
				"tool_call_id":"call_mcp"
			},
			{
				"content":"availability",
				"markdown":"[availability](anchor_mcp:mcp__gildata__query)",
				"verified":true,
				"tool_call_id":"call_mcp"
			}
		]
	}`, result.content)
	events := hub.snapshot()
	require.Len(t, events, 1)
	assert.Equal(t, stream.EventToolResult, events[0].Type)

	badResult := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall(
		"cite_bad",
		CiteSourcesTool,
		`{"type":"mcp","mcp_server":"gildata","mcp_tool":"query","values":["not returned"]}`,
	), hub)
	assert.True(t, badResult.isError)
	assert.Contains(t, badResult.content, "no matching current-turn source")
	for _, event := range hub.snapshot() {
		assert.NotEqual(t, stream.EventAgentError, event.Type)
	}
}

func TestConfucius_CiteSourcesCannotUseSameRoundSource(t *testing.T) {
	t.Parallel()

	calls := 0
	registry := tool.NewRegistry()
	require.NoError(t, registry.Register(&tool.ToolSpec{
		Name: webfetch.Name,
		Execute: func(context.Context, json.RawMessage) (any, error) {
			calls++
			return map[string]any{
				"url":  "https://example.com/final",
				"body": "returned evidence",
			}, nil
		},
	}))
	confucius, err := NewConfucius(config.AgentConfig{
		Name: "Confucius", SystemPrompt: "test", Tools: []string{webfetch.Name},
	}, nil, registry, testSpawnCoordinator(registry, nil), testTurn())
	require.NoError(t, err)
	confucius.sources = &sourceLedger{}
	confucius.followUps = []string{"unchanged"}

	hub := &recordingHub{}
	var round []Message
	total := Usage{}
	byAgent := map[string]Usage{}
	awaiting := confucius.executeAndRecordToolCalls(t.Context(), []ToolCall{
		testDispatchCall("cite_early", CiteSourcesTool, `{
			"type":"internet","url":"https://example.com/final","values":["returned evidence"]
		}`),
		testDispatchCall("web_1", webfetch.Name, `{"url":"https://example.com/start"}`),
	}, hub, newRetryBudget(0), newTurnMeta(), &total, byAgent, &round, 2)

	assert.False(t, awaiting)
	assert.Equal(t, 1, calls)
	require.Len(t, round, 2)
	assert.Equal(t, "cite_early", round[0].ToolCallID)
	assert.Contains(t, round[0].Content, "no matching current-turn source")
	assert.Equal(t, "web_1", round[1].ToolCallID)
	assert.Contains(t, round[1].Content, `"status":0`)
	assert.Equal(t, []string{"unchanged"}, confucius.followUps)
	require.Len(t, confucius.sources.records, 1)

	retryHub := &recordingHub{}
	retry := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall(
		"cite_retry",
		CiteSourcesTool,
		`{"type":"internet","url":"https://example.com/final","values":["returned evidence"]}`,
	), retryHub)
	assert.False(t, retry.isError)
	assert.Contains(t, retry.content, `[returned evidence](https://example.com/final)`)
}

func TestConfucius_ResultProvenanceEndToEnd(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		toolName     string
		toolArgs     string
		toolResult   map[string]any
		serverTools  map[string][]string
		citationArgs string
		wantMarkdown string
	}{
		{
			name:     "user MCP",
			toolName: mcp.ToolCall,
			toolArgs: `{"server":"gildata","tool":"query","args":{}}`,
			toolResult: map[string]any{
				"content": []map[string]any{{"type": "text", "text": "availability 99.95%"}},
			},
			citationArgs: `{"type":"mcp","mcp_server":"gildata","mcp_tool":"query","values":["99.95%"]}`,
			wantMarkdown: "[99.95%](anchor_mcp:mcp__gildata__query)",
		},
		{
			name:        "operator MCP uses injected ownership",
			toolName:    "remote_add",
			toolArgs:    `{"a":40,"b":2}`,
			serverTools: map[string][]string{"calc": {"remote_add"}},
			toolResult: map[string]any{
				"content": []map[string]any{{"type": "text", "text": "sum is 42"}},
			},
			citationArgs: `{"type":"mcp","mcp_server":"calc","mcp_tool":"remote_add","values":["42"]}`,
			wantMarkdown: "[42](anchor_mcp:mcp__calc__remote_add)",
		},
		{
			name:     "webfetch redirect",
			toolName: webfetch.Name,
			toolArgs: `{"url":"https://example.com/start"}`,
			toolResult: map[string]any{
				"url":  "https://example.com/final",
				"body": "official evidence",
			},
			citationArgs: `{"type":"internet","url":"https://example.com/start","values":["official evidence"]}`,
			wantMarkdown: "[official evidence](https://example.com/final)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			executions := 0
			registry := tool.NewRegistry()
			require.NoError(t, registry.Register(&tool.ToolSpec{
				Name: tt.toolName,
				Execute: func(context.Context, json.RawMessage) (any, error) {
					executions++
					return tt.toolResult, nil
				},
			}))
			answer := "Answer: " + tt.wantMarkdown
			client := newFake(
				fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{
					testDispatchCall("source_1", tt.toolName, tt.toolArgs),
				}},
				fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{
					testDispatchCall("cite_1", CiteSourcesTool, tt.citationArgs),
				}},
				fakeResponse{tokens: []string{answer}, content: answer, finishReason: "stop"},
			)
			cfg := testConfuciusConfig()
			cfg.Tools = []string{tt.toolName}
			confucius, err := NewConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
			require.NoError(t, err)

			ctx := withProvenanceSourceCatalog(t.Context(), newProvenanceSourceCatalog(tt.serverTools))
			events, content, _, _, err := runConfuciusAndCollectContext(t, confucius, []Message{{Role: "user", Content: "question"}}, ctx)
			require.NoError(t, err)
			assert.Equal(t, answer, content)
			assert.Equal(t, 1, executions, "citation verification must not re-execute the source")
			assert.Equal(t, []string{
				stream.EventAgentStart,
				stream.EventToolCall,
				stream.EventToolResult,
				stream.EventToolCall,
				stream.EventToolResult,
				stream.EventToken,
				stream.EventAgentEnd,
			}, eventTypes(events))
			assert.NotContains(t, eventTypes(events), stream.EventAgentError)
			assert.Contains(t, events[4].Content, tt.wantMarkdown)
			assert.Contains(t, events[4].Content, `"tool_call_id":"source_1"`)

			last := client.lastRequest()
			var citationToolMessage *Message
			for i := range last.Messages {
				if last.Messages[i].Role == "tool" && last.Messages[i].ToolCallID == "cite_1" {
					citationToolMessage = &last.Messages[i]
				}
			}
			require.NotNil(t, citationToolMessage)
			assert.Contains(t, citationToolMessage.Content, tt.wantMarkdown)
		})
	}
}

func TestConfucius_SourceUseWithoutCitationDoesNotRewriteAnswer(t *testing.T) {
	t.Parallel()

	registry := tool.NewRegistry()
	require.NoError(t, registry.Register(&tool.ToolSpec{
		Name: webfetch.Name,
		Execute: func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{"url": "https://example.com", "body": "plain evidence"}, nil
		},
	}))
	client := newFake(
		fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{
			testDispatchCall("web_1", webfetch.Name, `{"url":"https://example.com"}`),
		}},
		fakeResponse{tokens: []string{"plain answer"}, content: "plain answer", finishReason: "stop"},
	)
	cfg := testConfuciusConfig()
	cfg.Tools = []string{webfetch.Name}
	confucius, err := NewConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
	require.NoError(t, err)

	events, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, "plain answer", content)
	assert.NotContains(t, eventsContent(events, stream.EventToken), "事实依据")
	assert.NotContains(t, eventsContent(events, stream.EventToolCall), CiteSourcesTool)
}

func TestConfucius_CiteSourcesRejectsPreviousRunCallID(t *testing.T) {
	t.Parallel()

	registry := tool.NewRegistry()
	require.NoError(t, registry.Register(&tool.ToolSpec{
		Name: webfetch.Name,
		Execute: func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{"url": "https://example.com", "body": "old evidence"}, nil
		},
	}))
	client := newFake(
		fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{
			testDispatchCall("old_source", webfetch.Name, `{"url":"https://example.com"}`),
		}},
		fakeResponse{content: "first", finishReason: "stop"},
		fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{
			testDispatchCall("cite_old", CiteSourcesTool, `{
				"type":"internet",
				"url":"https://example.com",
				"tool_call_id":"old_source",
				"values":["old evidence"]
			}`),
		}},
		fakeResponse{content: "second", finishReason: "stop"},
	)
	cfg := testConfuciusConfig()
	cfg.Tools = []string{webfetch.Name}
	confucius, err := NewConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
	require.NoError(t, err)

	_, first, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "first question"}})
	require.NoError(t, err)
	assert.Equal(t, "first", first)
	require.Len(t, confucius.sources.records, 1)

	events, second, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "second question"}})
	require.NoError(t, err)
	assert.Equal(t, "second", second)
	assert.Contains(t, eventsContent(events, stream.EventToolResult), "no matching current-turn source")
	assert.NotContains(t, eventsContent(events, stream.EventToolResult), `"verified":true`)
	assert.Empty(t, confucius.sources.records)
}
