package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool"
	"github.com/lush/blowball/pkg/tool/mcp"
	"github.com/lush/blowball/pkg/tool/webfetch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yuin/goldmark"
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

// TestCiteSourcesSchema_MCPServerIsNotTheToolName: operator MCP tools reach
// the model under one name only, so a model that is not told otherwise uses
// that name for mcp_server as well (2026-12-09, session 01a2596c).
func TestCiteSourcesSchema_MCPServerIsNotTheToolName(t *testing.T) {
	t.Parallel()

	var schema struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(citeSourcesArgsSchema, &schema))
	assert.Contains(t, schema.Properties["mcp_server"].Description, "not the tool name")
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
		// wantError, when set, is the fix the error must spell out.
		wantError string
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
		{name: "MCP forbids URL even when empty", raw: `{"type":"mcp","mcp_server":"s","mcp_tool":"t","url":"","values":["x"]}`,
			wantError: "omit it and send only type, mcp_server, mcp_tool and values"},
		{name: "internet missing URL", raw: `{"type":"internet","values":["x"]}`},
		{name: "internet requires absolute HTTP URL", raw: `{"type":"internet","url":"ftp://example.com/file","values":["x"]}`},
		{name: "internet requires host", raw: `{"type":"internet","url":"https:///missing","values":["x"]}`},
		{name: "internet rejects userinfo", raw: `{"type":"internet","url":"https://alice:secret@example.com/a","values":["x"]}`},
		{name: "internet forbids MCP fields", raw: `{"type":"internet","url":"https://example.com","mcp_server":"","values":["x"]}`,
			wantError: "omit both and send only type, url and values"},
		{name: "internet forbids placeholder MCP fields", raw: `{"type":"internet","url":"https://example.com","values":["x"],"mcp_server":".","mcp_tool":"."}`,
			wantError: "omit both and send only type, url and values"},
		{name: "trailing JSON", raw: `{"type":"mcp","mcp_server":"s","mcp_tool":"t","values":["x"]} {}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseCiteSourcesArgs(tt.raw)
			assert.Error(t, err)
			if tt.wantError != "" {
				assert.ErrorContains(t, err, tt.wantError)
			}
		})
	}
}

func TestCiteSourcesDescription_LimitsRetries(t *testing.T) {
	t.Parallel()

	assert.Contains(t, CiteSourcesDescription, "retry that source once")
	assert.Contains(t, CiteSourcesDescription, "never repeat a failed call unchanged")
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
			wantError: "provide tool_call_id set to one of: call_1, call_2",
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
			wantError: "no successful MCP call this turn used this mcp_server and mcp_tool",
		},
		{
			name:      "source must contain exact content",
			records:   []provenanceSourceRecord{mcpRecord("call_1", "YoY growth reached 0.12")},
			request:   citationRequest{content: "营收同比增长 12%", kind: provenanceTypeMCP, mcpServer: "gildata", mcpTool: "query"},
			wantError: "not with this exact spelling",
		},
		{
			name:      "content cannot span MCP items",
			records:   []provenanceSourceRecord{{toolCallID: "call_1", kind: provenanceTypeMCP, mcpServer: "gildata", mcpTool: "query", texts: []string{"foo", "bar"}}},
			request:   citationRequest{content: "foobar", kind: provenanceTypeMCP, mcpServer: "gildata", mcpTool: "query"},
			wantError: "not with this exact spelling",
		},
		{
			name:      "unfetched url is an identity miss",
			records:   []provenanceSourceRecord{webRecord},
			request:   citationRequest{content: "official evidence", kind: provenanceTypeInternet, url: "https://never.example.com/"},
			wantError: "no successful webfetch this turn used this url",
		},
		{
			name:      "placeholder id is reported, not blamed on the value",
			records:   []provenanceSourceRecord{webRecord},
			request:   citationRequest{content: "official evidence", kind: provenanceTypeInternet, url: "https://example.com/start", toolCallID: "."},
			wantError: "tool_call_id matches no source call this turn; omit it",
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
			wantError: "tool_call_id matches no source call this turn",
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

func TestRenderCitationMarkdown_BackslashSurvivesCommonMark(t *testing.T) {
	t.Parallel()

	markdown, err := renderCitationMarkdown(
		citationRequest{content: "evidence", kind: provenanceTypeInternet},
		provenanceSourceRecord{
			kind:     provenanceTypeInternet,
			finalURL: `https://example.com/search?q=\*literal&keep=%2A`,
		},
	)
	require.NoError(t, err)
	assert.Equal(t, `[evidence](https://example.com/search?q=%5C*literal&keep=%2A)`, markdown)

	var rendered bytes.Buffer
	require.NoError(t, goldmark.New().Convert([]byte(markdown), &rendered))
	assert.Contains(t, rendered.String(),
		`href="https://example.com/search?q=%5C*literal&amp;keep=%2A"`,
		"the rendered link must retain the backslash encoding and existing percent escapes")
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

// citeSourcesRound scripts an assistant round whose only tool call is
// cite_sources with the given arguments.
func citeSourcesRound(id, args string) fakeResponse {
	return fakeResponse{finishReason: "tool_calls", toolCalls: []ToolCall{
		testDispatchCall(id, CiteSourcesTool, args),
	}}
}

// webfetchRound scripts an assistant round that fetches one page; the fake
// source below answers every fetch with the same final URL and body.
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

const (
	citeArgsVerified = `{"type":"internet","url":"https://example.com/final","values":["returned evidence"]}`
	citeArgsMissing  = `{"type":"internet","url":"https://example.com/final","values":["not returned"]}`
	// citeArgsPlaceholders fills every schema field, with "." standing in for
	// the ones type=internet forbids — the shape a weak model keeps re-sending.
	citeArgsPlaceholders = `{"type":"internet","url":"https://example.com/final","values":["returned evidence"],"mcp_server":".","mcp_tool":".","tool_call_id":"."}`
)

// countMessageContent counts how many of messages carry exactly content.
func countMessageContent(messages []Message, content string) int {
	count := 0
	for _, message := range messages {
		if message.Content == content {
			count++
		}
	}
	return count
}

// TestConfucius_CiteSourcesWithdrawnAfterConsecutiveFailedRounds: a model
// that keeps re-sending a failing cite_sources call gets at most
// maxCiteSourcesFailRounds rounds. The tool then leaves tools[], the round
// ends with one hidden instruction, and a later call is refused without
// validation, so the loop can no longer run to max_rounds.
func TestConfucius_CiteSourcesWithdrawnAfterConsecutiveFailedRounds(t *testing.T) {
	t.Parallel()

	registry := newCiteSourcesRegistry(t)
	client := newFake(
		webfetchRound("web_1", "https://example.com/start"),
		citeSourcesRound("cite_1", citeArgsPlaceholders), citeSourcesRound("cite_2", citeArgsPlaceholders),
		citeSourcesRound("cite_3", citeArgsPlaceholders),
		// A model that ignores the withdrawal, with arguments that would verify.
		citeSourcesRound("cite_4", citeArgsVerified),
		fakeResponse{tokens: []string{"answer"}, content: "answer", finishReason: "stop"},
	)
	cfg := testConfuciusConfig()
	cfg.Tools = []string{webfetch.Name}
	confucius, err := NewConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
	require.NoError(t, err)

	events, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, "answer", content)
	assert.NotContains(t, eventTypes(events), stream.EventAgentError)
	assert.Equal(t, maxCiteSourcesFailRounds+3, client.requestCount(), "fetch, failing rounds, withdrawn call, answer")

	// Requests up to the round that spends the budget offered the tool; every
	// later one drops it and nothing else.
	for i := range client.requestCount() {
		tools := string(client.request(i).Tools)
		if i <= maxCiteSourcesFailRounds {
			assert.Contains(t, tools, CiteSourcesTool, "request %d", i)
			continue
		}
		assert.NotContains(t, tools, CiteSourcesTool, "request %d", i)
		assert.Contains(t, tools, ClarificationTool, "request %d", i)
		assert.Contains(t, tools, webfetch.Name, "request %d", i)
	}

	// The withdrawn round is explained exactly once per request, as the
	// message right after the round's status; it never becomes an event.
	messages := client.request(maxCiteSourcesFailRounds + 1).Messages
	assert.Equal(t, RuntimeStatusToolBudget, messages[len(messages)-2].RuntimeStatus)
	assert.Equal(t, citeSourcesWithdrawnInstruction, messages[len(messages)-1].Content)
	for i := maxCiteSourcesFailRounds + 1; i < client.requestCount(); i++ {
		assert.Equal(t, 1, countMessageContent(client.request(i).Messages, citeSourcesWithdrawnInstruction), "request %d", i)
	}
	for _, event := range events {
		assert.NotContains(t, event.Content, citeSourcesWithdrawnInstruction)
	}

	results := eventsContent(events, stream.EventToolResult)
	assert.Equal(t, maxCiteSourcesFailRounds, strings.Count(results, "forbidden for type internet"))
	assert.Equal(t, 1, strings.Count(results, citeSourcesWithdrawnResult), "valid arguments do not verify a withdrawn tool")
	assert.NotContains(t, results, `"verified":true`)
}

// TestConfucius_CiteSourcesWithdrawalRefreshesLengthContinuation covers the
// third failure arriving in an intermediate finish_reason=length response:
// the continuation request is built after that dispatch and must observe the
// withdrawal rather than retaining the request's original tools snapshot.
func TestConfucius_CiteSourcesWithdrawalRefreshesLengthContinuation(t *testing.T) {
	t.Parallel()

	thirdFailure := citeSourcesRound("c3", citeArgsMissing)
	thirdFailure.finishReason = "length"
	client := newFake(
		webfetchRound("web_1", "https://example.com/start"),
		citeSourcesRound("c1", citeArgsMissing),
		citeSourcesRound("c2", citeArgsMissing),
		thirdFailure,
		fakeResponse{content: "answer", finishReason: "stop"},
	)
	registry := newCiteSourcesRegistry(t)
	cfg := testConfuciusConfig()
	cfg.Tools = []string{webfetch.Name}
	turn := testTurn()
	turn.LengthContinue = modelcatalog.LengthContinue{ExpandStep: 100, MaxRetries: 1}
	confucius, err := NewConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), turn)
	require.NoError(t, err)

	_, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, "answer", content)
	require.Equal(t, maxCiteSourcesFailRounds+2, client.requestCount(), "source, three failures, one continuation")

	continuation := client.lastRequest()
	assert.NotContains(t, string(continuation.Tools), CiteSourcesTool)
	assert.Contains(t, string(continuation.Tools), ClarificationTool)
	assert.Contains(t, string(continuation.Tools), webfetch.Name)
	assert.Equal(t, 1, countMessageContent(continuation.Messages, citeSourcesWithdrawnInstruction))
}

// TestConfucius_CiteSourcesFailureStreak: the budget counts consecutive
// assistant rounds with a failed cite_sources call. A round whose calls all
// succeeded resets the streak, success beside failure does not, and a round
// without the tool leaves it as it was.
func TestConfucius_CiteSourcesFailureStreak(t *testing.T) {
	t.Parallel()

	answer := fakeResponse{content: "answer", finishReason: "stop"}
	round := func(calls ...ToolCall) fakeResponse {
		return fakeResponse{finishReason: "tool_calls", toolCalls: calls}
	}
	verified := func(id string) ToolCall {
		return testDispatchCall(id, CiteSourcesTool, citeArgsVerified)
	}
	missing := func(id string) ToolCall {
		return testDispatchCall(id, CiteSourcesTool, citeArgsMissing)
	}

	tests := []struct {
		name      string
		rounds    []fakeResponse
		withdrawn bool
	}{
		{
			name:      "three failing rounds in a row",
			rounds:    []fakeResponse{round(missing("c1")), round(missing("c2")), round(missing("c3"))},
			withdrawn: true,
		},
		{
			name:      "a round without failures resets the streak",
			rounds:    []fakeResponse{round(missing("c1")), round(missing("c2")), round(verified("c3")), round(missing("c4")), round(missing("c5"))},
			withdrawn: false,
		},
		{
			name:      "success beside a failure still counts as failing",
			rounds:    []fakeResponse{round(verified("c1"), missing("b1")), round(verified("c2"), missing("b2")), round(verified("c3"), missing("b3"))},
			withdrawn: true,
		},
		{
			name:      "a round without the tool leaves the streak",
			rounds:    []fakeResponse{round(missing("c1")), round(missing("c2")), webfetchRound("web_2", "https://example.com/start"), round(missing("c3"))},
			withdrawn: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			script := append([]fakeResponse{webfetchRound("web_1", "https://example.com/start")}, tt.rounds...)
			client := newFake(append(script, answer)...)
			registry := newCiteSourcesRegistry(t)
			cfg := testConfuciusConfig()
			cfg.Tools = []string{webfetch.Name}
			confucius, err := NewConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
			require.NoError(t, err)

			_, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
			require.NoError(t, err)
			assert.Equal(t, "answer", content)
			assert.Equal(t, tt.withdrawn, confucius.citeSourcesWithdrawn)
			assert.Equal(t, !tt.withdrawn,
				strings.Contains(string(client.lastRequest().Tools), CiteSourcesTool),
				"the last request offers the tool exactly when it was not withdrawn")
			wantNotices := 0
			if tt.withdrawn {
				wantNotices = 1
			}
			assert.Equal(t, wantNotices, countMessageContent(client.lastRequest().Messages, citeSourcesWithdrawnInstruction))
		})
	}
}

// TestConfucius_CiteSourcesWithdrawalIsPerRun: a withdrawal lasts one Run.
// The next Run offers the tool again with a fresh streak and a fresh ledger,
// and neither the withdrawn state nor the hidden instruction leaks into it.
func TestConfucius_CiteSourcesWithdrawalIsPerRun(t *testing.T) {
	t.Parallel()

	client := newFake(
		// First Run: the budget is spent.
		webfetchRound("web_1", "https://example.com/start"),
		citeSourcesRound("c1", citeArgsMissing), citeSourcesRound("c2", citeArgsMissing), citeSourcesRound("c3", citeArgsMissing),
		fakeResponse{content: "first", finishReason: "stop"},
		// Second Run: one call, verified on the first attempt.
		webfetchRound("web_2", "https://example.com/start"),
		citeSourcesRound("c4", citeArgsVerified),
		fakeResponse{content: "second", finishReason: "stop"},
	)
	registry := newCiteSourcesRegistry(t)
	cfg := testConfuciusConfig()
	cfg.Tools = []string{webfetch.Name}
	confucius, err := NewConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
	require.NoError(t, err)

	_, first, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "first question"}})
	require.NoError(t, err)
	assert.Equal(t, "first", first)
	assert.True(t, confucius.citeSourcesWithdrawn)
	firstRunRequests := client.requestCount()

	events, second, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "second question"}})
	require.NoError(t, err)
	assert.Equal(t, "second", second)
	assert.False(t, confucius.citeSourcesWithdrawn)
	assert.Contains(t, eventsContent(events, stream.EventToolResult), `"verified":true`)
	for i := firstRunRequests; i < client.requestCount(); i++ {
		assert.Contains(t, string(client.request(i).Tools), CiteSourcesTool, "request %d", i)
		assert.Zero(t, countMessageContent(client.request(i).Messages, citeSourcesWithdrawnInstruction), "request %d", i)
	}
}

// TestConfucius_CiteSourcesWithdrawalSurvivesOverflowCompaction: compaction
// rebuilds the round from durable rows, and the hidden instruction has no
// row, so it travels in the live overlay handed to the compaction hook. The
// withdrawal itself outlives the rewrite: later requests still omit the tool.
func TestConfucius_CiteSourcesWithdrawalSurvivesOverflowCompaction(t *testing.T) {
	t.Parallel()

	registry := newCiteSourcesRegistry(t)
	client := newFake(
		webfetchRound("web_1", "https://example.com/start"),
		citeSourcesRound("c1", citeArgsMissing), citeSourcesRound("c2", citeArgsMissing), citeSourcesRound("c3", citeArgsMissing),
		fakeResponse{err: ErrContextOverflow},
		fakeResponse{content: "answer", finishReason: "stop"},
	)
	cfg := testConfuciusConfig()
	cfg.Tools = []string{webfetch.Name}
	confucius, err := NewConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
	require.NoError(t, err)
	confucius.turn.MaxContextTokens = 20000
	confucius.turn.MaxCompletionTokens = 100
	var compactionLive []Message
	confucius.roundHook = func(hookCtx context.Context, _ Usage) []Message {
		compactionLive = LiveMessagesFromContext(hookCtx)
		return []Message{{Role: "user", Content: "question"}}
	}

	_, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, "answer", content)
	assert.Equal(t, maxCiteSourcesFailRounds+3, client.requestCount())
	assert.Equal(t, 1, countMessageContent(compactionLive, citeSourcesWithdrawnInstruction),
		"compaction must receive the hidden instruction in its live overlay")
	assert.NotContains(t, string(client.lastRequest().Tools), CiteSourcesTool, "the withdrawal outlives the rewritten round")
}

// TestConfucius_ForgedCiteSourcesNeverWithdrawsInScheduledTurns: a turn that
// never offered the tool has no budget to spend. Forged calls keep failing
// as unknown tools and never bring the hidden instruction into the context.
func TestConfucius_ForgedCiteSourcesNeverWithdrawsInScheduledTurns(t *testing.T) {
	t.Parallel()

	client := newFake(
		citeSourcesRound("c1", citeArgsMissing), citeSourcesRound("c2", citeArgsMissing), citeSourcesRound("c3", citeArgsMissing),
		fakeResponse{content: "answer", finishReason: "stop"},
	)
	confucius, err := newConfucius(testConfuciusConfig(), client, tool.NewRegistry(),
		testSpawnCoordinator(tool.NewRegistry(), nil), testTurn(), false)
	require.NoError(t, err)

	_, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, "answer", content)
	assert.False(t, confucius.citeSourcesWithdrawn)
	for i := range client.requestCount() {
		assert.Zero(t, countMessageContent(client.request(i).Messages, citeSourcesWithdrawnInstruction), "request %d", i)
	}
}
