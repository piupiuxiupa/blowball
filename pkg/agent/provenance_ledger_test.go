package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/lush/blowball/pkg/tool"
	"github.com/lush/blowball/pkg/tool/mcp"
	"github.com/lush/blowball/pkg/tool/webfetch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProvenanceSourceCatalog(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		serverTools map[string][]string
		tool        string
		wantServer  string
		wantOK      bool
	}{
		{name: "nil catalog", tool: "remote_add"},
		{name: "empty catalog", serverTools: map[string][]string{}, tool: "remote_add"},
		{
			name:        "registered tool keeps prefix",
			serverTools: map[string][]string{"calc": {"remote_add"}},
			tool:        "remote_add",
			wantServer:  "calc",
			wantOK:      true,
		},
		{
			name: "wildcard expansion uses registered names",
			serverTools: map[string][]string{
				"calc": {"remote_add", "remote_subtract"},
				"docs": {"search"},
			},
			tool:       "search",
			wantServer: "docs",
			wantOK:     true,
		},
		{
			name:        "unregistered remote name is not inferred",
			serverTools: map[string][]string{"calc": {"remote_add"}},
			tool:        "add",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			catalog := newProvenanceSourceCatalog(tt.serverTools)
			server, ok := catalog.serverForTool(tt.tool)
			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.wantServer, server)
		})
	}
}

func TestProvenanceSourceCatalog_ContextAndSnapshot(t *testing.T) {
	t.Parallel()

	serverTools := map[string][]string{"calc": {"remote_add"}}
	catalog := newProvenanceSourceCatalog(serverTools)
	serverTools["calc"][0] = "mutated"

	ctx := withProvenanceSourceCatalog(t.Context(), catalog)
	fromContext := provenanceSourceCatalogFromContext(ctx)
	server, ok := fromContext.serverForTool("remote_add")
	require.True(t, ok)
	assert.Equal(t, "calc", server)

	_, ok = fromContext.serverForTool("mutated")
	assert.False(t, ok)
}

func TestSourceLedger_CaptureUserMCP(t *testing.T) {
	t.Parallel()

	ledger := &sourceLedger{}
	rendered := renderToolResult(json.RawMessage(`{
		"content": [
			{"type":"text","text":"availability 99.95%"},
			{"type":"text","text":"quoted \"value\"\nnext line"},
			{"type":"image","text":"not searchable"}
		]
	}`), nil)
	ledger.capture(ToolCall{
		ID: "call_mcp",
		Function: ToolCallFunction{
			Name:      mcp.ToolCall,
			Arguments: `{"server":"gildata","tool":"query_service","args":{}}`,
		},
	}, rendered)

	require.Len(t, ledger.records, 1)
	record := ledger.records[0]
	assert.Equal(t, "call_mcp", record.toolCallID)
	assert.Equal(t, provenanceTypeMCP, record.kind)
	assert.Equal(t, "gildata", record.mcpServer)
	assert.Equal(t, "query_service", record.mcpTool)
	assert.Equal(t, []string{"availability 99.95%", "quoted \"value\"\nnext line"}, record.texts)
}

func TestSourceLedger_CaptureOperatorMCP(t *testing.T) {
	t.Parallel()

	catalog := newProvenanceSourceCatalog(map[string][]string{"calc": {"remote_add"}})
	ledger := &sourceLedger{catalog: catalog}
	rendered := renderToolResult(json.RawMessage(`{
		"content":[{"type":"text","text":"sum is 42"}]
	}`), nil)
	ledger.capture(ToolCall{
		ID:       "call_operator",
		Function: ToolCallFunction{Name: "remote_add", Arguments: `{"a":40,"b":2}`},
	}, rendered)

	require.Len(t, ledger.records, 1)
	record := ledger.records[0]
	assert.Equal(t, "calc", record.mcpServer)
	assert.Equal(t, "remote_add", record.mcpTool)
	assert.Equal(t, []string{"sum is 42"}, record.texts)
}

func TestSourceLedger_MCPSpillUsesPreviewOnly(t *testing.T) {
	t.Parallel()

	ledger := &sourceLedger{}
	rendered := renderToolResult(json.RawMessage(`{
		"spilled":true,
		"path":"tmp/mcp-outputs/gildata/result.txt",
		"preview":"visible evidence 42"
	}`), nil)
	ledger.capture(ToolCall{
		ID: "call_spill",
		Function: ToolCallFunction{
			Name:      mcp.ToolCall,
			Arguments: `{"server":"gildata","tool":"query"}`,
		},
	}, rendered)

	require.Len(t, ledger.records, 1)
	assert.Equal(t, []string{"visible evidence 42"}, ledger.records[0].texts)
	assert.NotContains(t, ledger.records[0].texts, "tmp/mcp-outputs")
}

func TestSourceLedger_CaptureWebfetch(t *testing.T) {
	t.Parallel()

	ledger := &sourceLedger{}
	rendered := renderToolResult(json.RawMessage(`{
		"url":"https://example.com/final",
		"body":"official availability 99.95%",
		"processing_mode":"single_shot",
		"truncated":true
	}`), nil)
	ledger.capture(ToolCall{
		ID: "call_web",
		Function: ToolCallFunction{
			Name:      webfetch.Name,
			Arguments: `{"url":"https://example.com/start"}`,
		},
	}, rendered)

	require.Len(t, ledger.records, 1)
	record := ledger.records[0]
	assert.Equal(t, provenanceTypeInternet, record.kind)
	assert.Equal(t, "https://example.com/start", record.requestedURL)
	assert.Equal(t, "https://example.com/final", record.finalURL)
	assert.Equal(t, []string{"official availability 99.95%"}, record.texts)
}

func TestSourceLedger_RejectsFailureAndUnknownResults(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		rendered string
	}{
		{name: "tool error", rendered: renderToolResult(nil, errors.New("remote failed"))},
		{name: "render error", rendered: renderToolResult(make(chan struct{}), nil)},
		{name: "malformed envelope", rendered: `{"result":{"body":"missing status"}}`},
		{name: "malformed source", rendered: `{"status":0,"result":"not an object"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ledger := &sourceLedger{}
			ledger.capture(ToolCall{
				ID: "call_bad",
				Function: ToolCallFunction{
					Name:      webfetch.Name,
					Arguments: `{"url":"https://example.com"}`,
				},
			}, tt.rendered)
			assert.Empty(t, ledger.records)
		})
	}
}

func TestConfucius_DispatchRegistryToolCapturesSource(t *testing.T) {
	t.Parallel()

	registry := tool.NewRegistry()
	require.NoError(t, registry.Register(&tool.ToolSpec{
		Name: webfetch.Name,
		Execute: func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{
				"url":  "https://example.com/final",
				"body": "returned evidence",
			}, nil
		},
	}))
	confucius := &Confucius{toolRegistry: registry, sources: &sourceLedger{}}
	result := confucius.dispatchRegistryTool(t.Context(), ToolCall{
		ID: "call_web",
		Function: ToolCallFunction{
			Name:      webfetch.Name,
			Arguments: `{"url":"https://example.com/start"}`,
		},
	}, nil)

	assert.False(t, result.isError)
	require.Len(t, confucius.sources.records, 1)
	assert.Equal(t, "call_web", confucius.sources.records[0].toolCallID)
	assert.Equal(t, "https://example.com/final", confucius.sources.records[0].finalURL)
}

func TestSourceLedger_ConcurrentCapture(t *testing.T) {
	t.Parallel()

	ledger := &sourceLedger{}
	const count = 32
	var wg sync.WaitGroup
	for i := range count {
		wg.Go(func() {
			body := fmt.Sprintf(`{"content":[{"type":"text","text":"value %d"}]}`, i)
			ledger.capture(ToolCall{
				ID: fmt.Sprintf("call_%d", i),
				Function: ToolCallFunction{
					Name:      mcp.ToolCall,
					Arguments: `{"server":"gildata","tool":"query"}`,
				},
			}, renderToolResult(json.RawMessage(body), nil))
		})
	}
	wg.Wait()
	assert.Len(t, ledger.records, count)
}

func TestConfucius_RunResetsSourceLedger(t *testing.T) {
	client := newFake(fakeResponse{
		tokens:       []string{"done"},
		content:      "done",
		finishReason: "stop",
	})
	confucius := newTestConfucius(t, client, nil)
	confucius.sources = &sourceLedger{records: []provenanceSourceRecord{{toolCallID: "old"}}}

	_, content, _, _, err := runConfuciusAndCollect(t, confucius, []Message{{Role: "user", Content: "hello"}})
	require.NoError(t, err)
	assert.Equal(t, "done", content)
	assert.Empty(t, confucius.sources.records)
}

func TestSourceLedger_OperatorMCPCanUseBuiltInToolName(t *testing.T) {
	t.Parallel()

	catalog := newProvenanceSourceCatalog(map[string][]string{"docs": {webfetch.Name}})
	ledger := &sourceLedger{catalog: catalog}
	rendered := renderToolResult(json.RawMessage(`{
		"content":[{"type":"text","text":"MCP evidence 42"}]
	}`), nil)
	ledger.capture(ToolCall{
		ID:       "call_operator_webfetch",
		Function: ToolCallFunction{Name: webfetch.Name, Arguments: `{}`},
	}, rendered)

	require.Len(t, ledger.records, 1)
	record := ledger.records[0]
	assert.Equal(t, provenanceTypeMCP, record.kind)
	assert.Equal(t, "docs", record.mcpServer)
	assert.Equal(t, webfetch.Name, record.mcpTool)

	evidence, err := ledger.reviewEvidence(4096)
	require.NoError(t, err)
	require.Len(t, evidence, 1)
	assert.Equal(t, "docs", evidence[0].MCPServer)
	assert.Equal(t, webfetch.Name, evidence[0].MCPTool)
	assert.Equal(t, []string{"MCP evidence 42"}, evidence[0].Texts)
}

func TestSourceLedgerReviewEvidenceByteLimitOptional(t *testing.T) {
	ledger := &sourceLedger{records: []provenanceSourceRecord{{
		toolCallID: "call-large", kind: provenanceTypeMCP, mcpServer: "GilData", mcpTool: "FinGeneralQuery",
		texts: []string{strings.Repeat("x", 512<<10+1)},
	}}}

	got, err := ledger.reviewEvidence(0)
	require.NoError(t, err)
	require.Len(t, got, 1)

	_, err = ledger.reviewEvidence(1024)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exceeds 1024 bytes")
}
