package agent

import (
	"bytes"
	"context"
	"encoding/json"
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

func newCitingConfucius(cfg config.AgentConfig, client LLMClient, reg *tool.Registry, coordinator *spawnCoordinator, turn ModelOverride) (*Confucius, error) {
	return newConfucius(cfg, client, reg, coordinator, turn, true, true)
}

func TestBuildConfuciusToolsJSON_CiteSourcesVisibility(t *testing.T) {
	t.Parallel()

	registry := tool.NewRegistry()
	require.NoError(t, registry.Register(&tool.ToolSpec{
		Name:           webfetch.Name,
		ParametersJSON: json.RawMessage(`{"type":"object"}`),
		Execute:        func(_ context.Context, _ json.RawMessage) (any, error) { return nil, nil },
	}))

	rootRaw, err := buildConfuciusToolsJSONForSource(registry, nil, 0, true, true)
	require.NoError(t, err)
	var rootTools openAIToolList
	require.NoError(t, json.Unmarshal(rootRaw, &rootTools))
	assert.Contains(t, openAIToolNames(rootTools), CiteSourcesTool)
	_, registered := registry.Get(CiteSourcesTool)
	assert.False(t, registered)

	defaultRaw, err := buildConfuciusToolsJSON(registry, nil, 0)
	require.NoError(t, err)
	var defaultTools openAIToolList
	require.NoError(t, json.Unmarshal(defaultRaw, &defaultTools))
	assert.NotContains(t, openAIToolNames(defaultTools), CiteSourcesTool)
	assert.Contains(t, openAIToolNames(defaultTools), ClarificationTool)

	scheduledRaw, err := buildConfuciusToolsJSONForSource(registry, nil, 0, false, false)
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

func TestCiteSourcesSchema_CandidateMarkdownLinks(t *testing.T) {
	t.Parallel()

	var schema struct {
		AdditionalProperties bool                       `json:"additionalProperties"`
		Required             []string                   `json:"required"`
		Properties           map[string]json.RawMessage `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(citeSourcesArgsSchema, &schema))
	assert.False(t, schema.AdditionalProperties)
	assert.Equal(t, []string{"citations"}, schema.Required)
	assert.Len(t, schema.Properties, 1)

	var citations struct {
		Description string `json:"description"`
		MinItems    int    `json:"minItems"`
		MaxItems    int    `json:"maxItems"`
		Items       struct {
			AdditionalProperties bool                       `json:"additionalProperties"`
			Required             []string                   `json:"required"`
			Properties           map[string]json.RawMessage `json:"properties"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(schema.Properties["citations"], &citations))
	assert.Equal(t, 1, citations.MinItems)
	assert.Equal(t, maxCitationValues, citations.MaxItems)
	assert.Contains(t, citations.Description, "1-based input index")
	assert.False(t, citations.Items.AdditionalProperties)
	assert.Equal(t, []string{"markdown"}, citations.Items.Required)
	assert.Len(t, citations.Items.Properties, 2)
	assert.Contains(t, citations.Items.Properties, "markdown")
	assert.Contains(t, citations.Items.Properties, "tool_call_id")
}

func openAIToolNames(tools openAIToolList) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Function.Name)
	}
	return names
}

func TestParseCiteSourcesArgs_CandidateMarkdown(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		raw  string
		want []citationRequest
	}{
		{
			name: "MCP links with explicit call ID",
			raw: `{"citations":[
				{"markdown":"[99.95%](anchor_mcp:mcp__gildata__query_service)","tool_call_id":" call_2 "},
				{"markdown":"[2024-06-30](anchor_mcp:mcp__gildata__query_service)","tool_call_id":" call_2 "}
			]}`,
			want: []citationRequest{
				{index: 1, content: "99.95%", kind: provenanceTypeMCP, toolCallID: "call_2", mcpServer: "gildata", mcpTool: "query_service"},
				{index: 2, content: "2024-06-30", kind: provenanceTypeMCP, toolCallID: "call_2", mcpServer: "gildata", mcpTool: "query_service"},
			},
		},
		{
			name: "internet link",
			raw:  `{"citations":[{"markdown":"[官方公告](https://example.com/notice)"}]}`,
			want: []citationRequest{
				{index: 1, content: "官方公告", kind: provenanceTypeInternet, url: "https://example.com/notice"},
			},
		},
		{
			name: "Markdown label and MCP target are decoded",
			raw:  `{"citations":[{"markdown":"[value \\| 99\\.95%](anchor_mcp:mcp__server%20name__tool%3F%28v1%29)"}]}`,
			want: []citationRequest{
				{index: 1, content: "value | 99.95%", kind: provenanceTypeMCP, mcpServer: "server name", mcpTool: "tool?(v1)"},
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

	tooMany := make([]citationCandidate, maxCitationValues+1)
	for i := range tooMany {
		tooMany[i].Markdown = "[x](anchor_mcp:mcp__s__t)"
	}
	tooManyJSON, err := json.Marshal(citeSourcesArgs{Citations: tooMany})
	require.NoError(t, err)

	tests := []struct {
		name string
		raw  string
		// wantError, when set, is the fix the error must spell out.
		wantError string
	}{
		{name: "missing citations", raw: `{}`},
		{name: "empty citations", raw: `{"citations":[]}`},
		{name: "too many citations", raw: string(tooManyJSON)},
		{name: "unknown top-level field", raw: `{"citations":[{"markdown":"[x](anchor_mcp:mcp__s__t)"}],"draft":"no"}`, wantError: "unknown field"},
		{name: "legacy values schema", raw: `{"type":"mcp","mcp_server":"s","mcp_tool":"t","values":["x"]}`, wantError: "unknown field"},
		{name: "legacy per-item source fields", raw: `{"citations":[{"content":"x","type":"mcp","mcp_server":"s","mcp_tool":"t"}]}`, wantError: "unknown field"},
		{name: "unknown candidate field", raw: `{"citations":[{"markdown":"[x](anchor_mcp:mcp__s__t)","label":"x"}]}`, wantError: "unknown field"},
		{name: "blank label", raw: `{"citations":[{"markdown":"[ ](anchor_mcp:mcp__s__t)"}]}`},
		{name: "label with paragraph break", raw: `{"citations":[{"markdown":"[First.\n\nSecond.](anchor_mcp:mcp__s__t)"}]}`},
		{name: "label with line break", raw: `{"citations":[{"markdown":"[First.\nSecond.](anchor_mcp:mcp__s__t)"}]}`},
		{name: "label is a sentence-length block", raw: `{"citations":[{"markdown":"[` + strings.Repeat("长", maxCitationValueRunes+1) + `](anchor_mcp:mcp__s__t)"}]}`},
		{name: "URL label too long", raw: `{"citations":[{"markdown":"[https://example.com/` + strings.Repeat("a", maxCitationURLValueRunes) + `](https://example.com)"}]}`},
		{name: "empty explicit call ID", raw: `{"citations":[{"markdown":"[x](anchor_mcp:mcp__s__t)","tool_call_id":" "}]}`},
		{name: "not a link", raw: `{"citations":[{"markdown":"x"}]}`},
		{name: "image instead of link", raw: `{"citations":[{"markdown":"![x](anchor_mcp:mcp__s__t)"}]}`},
		{name: "prose around link", raw: `{"citations":[{"markdown":"before [x](anchor_mcp:mcp__s__t)"}]}`},
		{name: "two links", raw: `{"citations":[{"markdown":"[x](anchor_mcp:mcp__s__t)[y](anchor_mcp:mcp__s__t)"}]}`},
		{name: "nested bracket", raw: `{"citations":[{"markdown":"[[x]](anchor_mcp:mcp__s__t)"}]}`},
		{name: "unclosed label", raw: `{"citations":[{"markdown":"[x(anchor_mcp:mcp__s__t)"}]}`},
		{name: "invalid label escape", raw: `{"citations":[{"markdown":"[x\\中](anchor_mcp:mcp__s__t)"}]}`},
		{name: "raw target whitespace", raw: `{"citations":[{"markdown":"[x](https://example.com/a b)"}]}`},
		{name: "raw target parenthesis", raw: `{"citations":[{"markdown":"[x](https://example.com/a(b))"}]}`},
		{name: "empty target", raw: `{"citations":[{"markdown":"[x]()"}]}`},
		{name: "MCP target missing separator", raw: `{"citations":[{"markdown":"[x](anchor_mcp:mcp__st)"}]}`},
		{name: "MCP target empty server", raw: `{"citations":[{"markdown":"[x](anchor_mcp:mcp____t)"}]}`},
		{name: "MCP target empty tool", raw: `{"citations":[{"markdown":"[x](anchor_mcp:mcp__s__)"}]}`},
		{name: "MCP target bad percent escape", raw: `{"citations":[{"markdown":"[x](anchor_mcp:mcp__s%zz__t)"}]}`},
		{name: "internet requires HTTP URL", raw: `{"citations":[{"markdown":"[x](ftp://example.com/file)"}]}`},
		{name: "internet requires host", raw: `{"citations":[{"markdown":"[x](https:///missing)"}]}`},
		{name: "trailing JSON", raw: `{"citations":[{"markdown":"[x](anchor_mcp:mcp__s__t)"}]} {}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			requests, err := parseCiteSourcesArgs(tt.raw)
			if err == nil && len(requests) == 1 {
				err = requests[0].err
			}
			assert.Error(t, err)
			if tt.wantError != "" {
				assert.ErrorContains(t, err, tt.wantError)
			}
		})
	}
}

func TestCiteSourcesDescription_LimitsRetries(t *testing.T) {
	t.Parallel()

	assert.Contains(t, CiteSourcesDescription, "retry once")
	assert.Contains(t, CiteSourcesDescription, "never repeat a failed call unchanged")
	assert.Contains(t, CiteSourcesDescription, "[exact source value](anchor_mcp:mcp__<server>__<tool>)")
	assert.Contains(t, CiteSourcesDescription, "successful citations plus errors")
	assert.Contains(t, CiteSourcesDescription, "write a COMPLETE answer yourself")
	assert.Contains(t, CiteSourcesDescription, "do not resubmit successful candidates")
}

func TestCiteSources_URLUserinfoNeverLeaks(t *testing.T) {
	t.Parallel()

	requests, err := parseCiteSourcesArgs(`{"citations":[{"markdown":"[evidence](https://alice:secret@example.com/a)"}]}`)
	require.NoError(t, err)
	require.Len(t, requests, 1)
	require.Error(t, requests[0].err)
	assert.NotContains(t, requests[0].err.Error(), "alice")
	assert.NotContains(t, requests[0].err.Error(), "secret")

	result, err := buildCiteSourcesResult(
		[]citationRequest{{index: 1, content: "evidence", kind: provenanceTypeInternet}},
		&sourceLedger{records: []provenanceSourceRecord{{
			toolCallID: "call_web",
			kind:       provenanceTypeInternet,
			finalURL:   "https://alice:secret@example.com/a",
		}}},
	)
	require.NoError(t, err)
	assert.Empty(t, result.Citations)
	require.Len(t, result.Errors, 1)
	content, err := json.Marshal(result)
	require.NoError(t, err)
	assert.NotContains(t, string(content), "alice")
	assert.NotContains(t, string(content), "secret")
}

func TestDispatchCiteSources_PartialSuccess(t *testing.T) {
	t.Parallel()

	confucius := &Confucius{citeSourcesEnabled: true, sources: &sourceLedger{records: []provenanceSourceRecord{
		{toolCallID: "call_first", kind: provenanceTypeMCP, mcpServer: "ExampleData", mcpTool: "ExampleQuery", texts: []string{"示例|2030-01-02|1234.56"}},
		{toolCallID: "call_second", kind: provenanceTypeMCP, mcpServer: "ExampleData", mcpTool: "ExampleQuery", texts: []string{"示例|2030-01-02|567.89"}},
	}}}
	result := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall("cite_mixed", CiteSourcesTool, `{"citations":[
		{"markdown":"[1234.56](anchor_mcp:mcp__ExampleData__ExampleQuery)"},
		{"markdown":"[2030-01-02](anchor_mcp:mcp__ExampleData__ExampleQuery)"},
		{"markdown":"[9999.99](anchor_mcp:mcp__ExampleData__ExampleQuery)"}
	]}`), &recordingHub{})
	assert.True(t, result.isError)

	var batch citationBatchResult
	require.NoError(t, json.Unmarshal([]byte(result.content), &batch))
	require.Len(t, batch.Citations, 1)
	assert.Equal(t, "1234.56", batch.Citations[0].Content)
	assert.Equal(t, "call_first", batch.Citations[0].ToolCallID)
	require.Len(t, batch.Errors, 2)
	assert.Equal(t, 2, batch.Errors[0].Index)
	assert.Contains(t, batch.Errors[0].Error, "multiple current-turn sources match")
	assert.Equal(t, 3, batch.Errors[1].Index)
	assert.Contains(t, batch.Errors[1].Error, "not with this exact spelling")
}

func TestDispatchCiteSources_AllCandidatesInvalid(t *testing.T) {
	t.Parallel()

	confucius := &Confucius{citeSourcesEnabled: true, sources: &sourceLedger{records: []provenanceSourceRecord{{
		toolCallID: "call_web", kind: provenanceTypeInternet, finalURL: "https://example.com/final", texts: []string{"returned evidence"},
	}}}}
	result := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall("cite_bad", CiteSourcesTool, citeArgsMissing), &recordingHub{})
	assert.True(t, result.isError)

	var batch citationBatchResult
	require.NoError(t, json.Unmarshal([]byte(result.content), &batch))
	assert.NotNil(t, batch.Citations)
	assert.Empty(t, batch.Citations)
	require.Len(t, batch.Errors, 1)
	assert.Equal(t, 1, batch.Errors[0].Index)
}

func TestDispatchCiteSources_TopLevelErrorRemainsAtomic(t *testing.T) {
	t.Parallel()

	confucius := &Confucius{citeSourcesEnabled: true}
	result := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall("cite_bad", CiteSourcesTool, `{"citations":[],"draft":"no"}`), &recordingHub{})
	assert.True(t, result.isError)
	assert.False(t, json.Valid([]byte(result.content)))
	assert.Contains(t, result.content, "unknown field")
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
			wantError: "no successful MCP call this turn used the link target server and tool",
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
			wantError: "no successful webfetch this turn used the link target url",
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

func TestBuildCiteSourcesResult_ItemFailureDoesNotDiscardSuccess(t *testing.T) {
	t.Parallel()

	ledger := &sourceLedger{records: []provenanceSourceRecord{{
		toolCallID: "call_web",
		kind:       provenanceTypeInternet,
		finalURL:   "https://example.com/final",
		texts:      []string{"valid evidence"},
	}}}
	result, err := buildCiteSourcesResult([]citationRequest{
		{index: 1, content: "valid evidence", kind: provenanceTypeInternet, url: "https://example.com/final"},
		{index: 2, content: "unfetched", kind: provenanceTypeInternet, url: "https://never.example.com"},
	}, ledger)
	require.NoError(t, err)
	require.Len(t, result.Citations, 1)
	assert.Equal(t, "valid evidence", result.Citations[0].Content)
	require.Len(t, result.Errors, 1)
	assert.Equal(t, 2, result.Errors[0].Index)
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
			want:    "[99.95%](anchor_mcp:mcp__gildata__query%5Fservice)",
		},
		{
			name:    "operator MCP keeps registered prefix",
			request: citationRequest{content: "42", kind: provenanceTypeMCP},
			record:  provenanceSourceRecord{kind: provenanceTypeMCP, mcpServer: "calc", mcpTool: "remote_add"},
			want:    "[42](anchor_mcp:mcp__calc__remote%5Fadd)",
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
		{content: "first", kind: provenanceTypeMCP, mcpServer: "s", mcpTool: "t"},
		{content: "second", kind: provenanceTypeInternet, url: "https://example.com"},
	}
	ledger := &sourceLedger{records: []provenanceSourceRecord{
		{toolCallID: "call_mcp", kind: provenanceTypeMCP, mcpServer: "s", mcpTool: "t", texts: []string{"first"}},
		{toolCallID: "call_web", kind: provenanceTypeInternet, finalURL: "https://example.com", texts: []string{"second"}},
	}}
	result, err := buildCiteSourcesResult(requests, ledger)
	require.NoError(t, err)

	require.Len(t, result.Citations, 2)
	assert.Empty(t, result.Errors)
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
		`{"citations":[{"markdown":"[99.95%](anchor_mcp:mcp__gildata__query)"},{"markdown":"[availability](anchor_mcp:mcp__gildata__query)"}]}`,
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
		`{"citations":[{"markdown":"[not returned](anchor_mcp:mcp__gildata__query)"}]}`,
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
	confucius, err := newCitingConfucius(config.AgentConfig{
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
		testDispatchCall("cite_early", CiteSourcesTool, `{"citations":[{"markdown":"[returned evidence](https://example.com/final)"}]}`),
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
		`{"citations":[{"markdown":"[returned evidence](https://example.com/final)"}]}`,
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
			citationArgs: `{"citations":[{"markdown":"[99.95%](anchor_mcp:mcp__gildata__query)"}]}`,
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
			citationArgs: `{"citations":[{"markdown":"[42](anchor_mcp:mcp__calc__remote_add)"}]}`,
			wantMarkdown: "[42](anchor_mcp:mcp__calc__remote%5Fadd)",
		},
		{
			name:     "webfetch redirect",
			toolName: webfetch.Name,
			toolArgs: `{"url":"https://example.com/start"}`,
			toolResult: map[string]any{
				"url":  "https://example.com/final",
				"body": "official evidence",
			},
			citationArgs: `{"citations":[{"markdown":"[official evidence](https://example.com/start)"}]}`,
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
			confucius, err := newCitingConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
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
	confucius, err := newCitingConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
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
				"citations":[{"markdown":"[old evidence](https://example.com)","tool_call_id":"old_source"}]
			}`),
		}},
		fakeResponse{content: "second", finishReason: "stop"},
	)
	cfg := testConfuciusConfig()
	cfg.Tools = []string{webfetch.Name}
	confucius, err := newCitingConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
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

func TestConfucius_CiteSourcesWithdrawalReusesVerifiedCitations(t *testing.T) {
	t.Parallel()

	registry := newCiteSourcesRegistry(t)
	client := newFake(
		webfetchRound("web_1", "https://example.com/start"),
		citeSourcesRound("cite_ok", citeArgsVerified),
		citeSourcesRound("cite_1", citeArgsMissing),
		citeSourcesRound("cite_2", citeArgsMissing),
		citeSourcesRound("cite_3", citeArgsMissing),
		fakeResponse{tokens: []string{"answer"}, content: "answer", finishReason: "stop"},
	)
	cfg := testConfuciusConfig()
	cfg.Tools = []string{webfetch.Name}
	confucius, err := newCitingConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
	require.NoError(t, err)

	_, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, "answer", content)
	assert.Equal(t, maxCiteSourcesFailRounds+3, client.requestCount())
	assert.Len(t, confucius.verifiedCitationSnapshot(), 1)

	messages := client.lastRequest().Messages
	instruction := confucius.citationWithdrawalInstruction()
	assert.Equal(t, instruction, messages[len(messages)-1].Content)
	assert.Contains(t, instruction, "COMPLETE answer")
	assert.Contains(t, instruction, `[returned evidence](https://example.com/final)`)
	assert.NotContains(t, instruction, "without new citation links")
}

func TestConfucius_CitationAdoptionCorrection(t *testing.T) {
	t.Parallel()

	const linked = "[returned evidence](https://example.com/final)"
	for _, tc := range []struct {
		name string
		resp fakeResponse
	}{
		{name: "aggregated content", resp: fakeResponse{tokens: []string{"returned evidence"}, content: "returned evidence", reasoningTokens: []string{"draft reasoning"}, reasoningContent: "draft reasoning", finishReason: "stop"}},
		{name: "stream only content", resp: fakeResponse{tokens: []string{"returned evidence"}, reasoningTokens: []string{"draft reasoning"}, reasoningContent: "draft reasoning", finishReason: "stop"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			registry := newCiteSourcesRegistry(t)
			client := newFake(
				webfetchRound("web_1", "https://example.com/start"),
				citeSourcesRound("cite_ok", citeArgsVerified),
				tc.resp,
				fakeResponse{tokens: []string{linked}, content: linked, reasoningTokens: []string{"revised reasoning"}, reasoningContent: "revised reasoning", finishReason: "stop"},
			)
			cfg := testConfuciusConfig()
			cfg.Tools = []string{webfetch.Name}
			confucius, err := newCitingConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
			require.NoError(t, err)

			events, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
			require.NoError(t, err)
			assert.Equal(t, linked, content)
			assert.Equal(t, linked+"\n", eventsContent(events, stream.EventToken), "rejected draft tokens must never enter the stream")
			assert.Equal(t, "revised reasoning\n", eventsContent(events, stream.EventReasoning))
			assert.Equal(t, 4, client.requestCount())
			messages := client.lastRequest().Messages
			correction := messages[len(messages)-1].Content
			assert.Contains(t, correction, "Missed verified citations")
			assert.Contains(t, correction, linked)
			assert.Contains(t, correction, "without omitting any requested data")
		})
	}
}

func TestConfucius_CitationAdoptionCorrectionIsBounded(t *testing.T) {
	t.Parallel()

	registry := newCiteSourcesRegistry(t)
	plain := fakeResponse{tokens: []string{"returned evidence"}, content: "returned evidence", finishReason: "stop"}
	client := newFake(
		webfetchRound("web_1", "https://example.com/start"),
		citeSourcesRound("cite_ok", citeArgsVerified),
		plain,
		plain,
	)
	cfg := testConfuciusConfig()
	cfg.Tools = []string{webfetch.Name}
	confucius, err := newCitingConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
	require.NoError(t, err)

	_, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, "returned evidence", content)
	assert.Equal(t, 4, client.requestCount(), "one correction and no further retry")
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
	citeArgsVerified = `{"citations":[{"markdown":"[returned evidence](https://example.com/final)"}]}`
	citeArgsMissing  = `{"citations":[{"markdown":"[not returned](https://example.com/final)"}]}`
	// citeArgsPlaceholders retains the old top-level type and fills the candidate
	// with irrelevant placeholder fields — the shape a weak model keeps re-sending.
	citeArgsPlaceholders = `{"type":"internet","citations":[{"markdown":"[returned evidence](https://example.com/final)","tool_call_id":".","mcp_server":".","mcp_tool":"."}]}`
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
	confucius, err := newCitingConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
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
	assert.Equal(t, confucius.citationWithdrawalInstruction(), messages[len(messages)-1].Content)
	for i := maxCiteSourcesFailRounds + 1; i < client.requestCount(); i++ {
		assert.Equal(t, 1, countMessageContent(client.request(i).Messages, confucius.citationWithdrawalInstruction()), "request %d", i)
	}
	for _, event := range events {
		assert.NotContains(t, event.Content, confucius.citationWithdrawalInstruction())
	}

	results := eventsContent(events, stream.EventToolResult)
	assert.Equal(t, maxCiteSourcesFailRounds, strings.Count(results, "unknown field"))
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
	confucius, err := newCitingConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), turn)
	require.NoError(t, err)

	_, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, "answer", content)
	require.Equal(t, maxCiteSourcesFailRounds+2, client.requestCount(), "source, three failures, one continuation")

	continuation := client.lastRequest()
	assert.NotContains(t, string(continuation.Tools), CiteSourcesTool)
	assert.Contains(t, string(continuation.Tools), ClarificationTool)
	assert.Contains(t, string(continuation.Tools), webfetch.Name)
	assert.Equal(t, 1, countMessageContent(continuation.Messages, confucius.citationWithdrawalInstruction()))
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
			confucius, err := newCitingConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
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
			assert.Equal(t, wantNotices, countMessageContent(client.lastRequest().Messages, confucius.citationWithdrawalInstruction()))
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
	confucius, err := newCitingConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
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
		assert.Zero(t, countMessageContent(client.request(i).Messages, confucius.citationWithdrawalInstruction()), "request %d", i)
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
	confucius, err := newCitingConfucius(cfg, client, registry, testSpawnCoordinator(registry, nil), testTurn())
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
	assert.Equal(t, 1, countMessageContent(compactionLive, confucius.citationWithdrawalInstruction()),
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
		testSpawnCoordinator(tool.NewRegistry(), nil), testTurn(), false, false)
	require.NoError(t, err)

	_, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "question"}})
	require.NoError(t, err)
	assert.Equal(t, "answer", content)
	assert.False(t, confucius.citeSourcesWithdrawn)
	for i := range client.requestCount() {
		assert.Zero(t, countMessageContent(client.request(i).Messages, confucius.citationWithdrawalInstruction()), "request %d", i)
	}
}
