package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"github.com/lush/blowball/pkg/tool/mcp"
	"github.com/lush/blowball/pkg/tool/webfetch"
)

// provenanceSourceCatalog is an immutable snapshot of operator MCP tool
// ownership. The map is never exposed or mutated after construction.
type provenanceSourceCatalog struct {
	serverByTool map[string]string
}

func newProvenanceSourceCatalog(serverTools map[string][]string) provenanceSourceCatalog {
	catalog := provenanceSourceCatalog{serverByTool: make(map[string]string)}
	for server, tools := range serverTools {
		for _, name := range tools {
			catalog.serverByTool[name] = server
		}
	}
	return catalog
}

func (c provenanceSourceCatalog) serverForTool(name string) (string, bool) {
	server, ok := c.serverByTool[name]
	return server, ok
}

type provenanceSourceCatalogContextKey struct{}

func withProvenanceSourceCatalog(ctx context.Context, catalog provenanceSourceCatalog) context.Context {
	return context.WithValue(ctx, provenanceSourceCatalogContextKey{}, catalog)
}

func provenanceSourceCatalogFromContext(ctx context.Context) provenanceSourceCatalog {
	catalog, _ := ctx.Value(provenanceSourceCatalogContextKey{}).(provenanceSourceCatalog)
	return catalog
}

const (
	provenanceTypeMCP      = "mcp"
	provenanceTypeInternet = "internet"
)

// provenanceSourceRecord contains only data already returned to the model. The
// text slices are immutable after capture and are never shared across Runs.
type provenanceSourceRecord struct {
	toolCallID   string
	kind         string
	mcpServer    string
	mcpTool      string
	requestedURL string
	finalURL     string
	texts        []string
}

// sourceLedger is safe for concurrent registry dispatch. Its zero value is an
// empty ledger with no operator MCP catalog.
type sourceLedger struct {
	mu      sync.RWMutex
	catalog provenanceSourceCatalog
	records []provenanceSourceRecord
}

func (l *sourceLedger) capture(call ToolCall, rendered string) {
	if l == nil || call.ID == "" {
		return
	}
	record, ok := newProvenanceSourceRecord(call, rendered, l.catalog)
	if !ok {
		return
	}
	l.mu.Lock()
	l.records = append(l.records, record)
	l.mu.Unlock()
}

func newProvenanceSourceRecord(
	call ToolCall,
	rendered string,
	catalog provenanceSourceCatalog,
) (provenanceSourceRecord, bool) {
	var envelope struct {
		Status *int            `json:"status"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal([]byte(rendered), &envelope); err != nil ||
		envelope.Status == nil || *envelope.Status != 0 || len(envelope.Result) == 0 {
		return provenanceSourceRecord{}, false
	}

	if _, ok := catalog.serverForTool(call.Function.Name); ok {
		return newOperatorMCPSourceRecord(call, envelope.Result, catalog)
	}
	switch call.Function.Name {
	case mcp.ToolCall:
		return newUserMCPSourceRecord(call, envelope.Result)
	case webfetch.Name:
		return newWebfetchSourceRecord(call, envelope.Result)
	default:
		return provenanceSourceRecord{}, false
	}
}

func newUserMCPSourceRecord(call ToolCall, rawResult json.RawMessage) (provenanceSourceRecord, bool) {
	var args struct {
		Server string `json:"server"`
		Tool   string `json:"tool"`
	}
	if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
		return provenanceSourceRecord{}, false
	}
	server := strings.TrimSpace(args.Server)
	toolName := strings.TrimSpace(args.Tool)
	if server == "" || toolName == "" {
		return provenanceSourceRecord{}, false
	}
	return provenanceSourceRecord{
		toolCallID: call.ID,
		kind:       provenanceTypeMCP,
		mcpServer:  server,
		mcpTool:    toolName,
		texts:      mcpProvenanceTexts(rawResult),
	}, true
}

func newOperatorMCPSourceRecord(
	call ToolCall,
	rawResult json.RawMessage,
	catalog provenanceSourceCatalog,
) (provenanceSourceRecord, bool) {
	server, ok := catalog.serverForTool(call.Function.Name)
	if !ok {
		return provenanceSourceRecord{}, false
	}
	return provenanceSourceRecord{
		toolCallID: call.ID,
		kind:       provenanceTypeMCP,
		mcpServer:  server,
		mcpTool:    call.Function.Name,
		texts:      mcpProvenanceTexts(rawResult),
	}, true
}

func mcpProvenanceTexts(rawResult json.RawMessage) []string {
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Spilled   bool   `json:"spilled"`
		Truncated bool   `json:"truncated"`
		Preview   string `json:"preview"`
	}
	if err := json.Unmarshal(rawResult, &result); err != nil {
		return nil
	}
	if len(result.Content) > 0 {
		texts := make([]string, 0, len(result.Content))
		for _, item := range result.Content {
			if item.Type == "text" {
				texts = append(texts, item.Text)
			}
		}
		return texts
	}
	if result.Spilled || result.Truncated {
		return []string{result.Preview}
	}
	return nil
}

func newWebfetchSourceRecord(call ToolCall, rawResult json.RawMessage) (provenanceSourceRecord, bool) {
	var args struct {
		URL string `json:"url"`
	}
	var result struct {
		URL  string `json:"url"`
		Body string `json:"body"`
	}
	if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
		return provenanceSourceRecord{}, false
	}
	if err := json.Unmarshal(rawResult, &result); err != nil {
		return provenanceSourceRecord{}, false
	}
	finalURL := strings.TrimSpace(result.URL)
	if finalURL == "" {
		return provenanceSourceRecord{}, false
	}
	return provenanceSourceRecord{
		toolCallID:   call.ID,
		kind:         provenanceTypeInternet,
		requestedURL: strings.TrimSpace(args.URL),
		finalURL:     finalURL,
		texts:        []string{result.Body},
	}, true
}
