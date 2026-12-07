package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/lush/blowball/pkg/stream"
)

const (
	CiteSourcesTool        = "cite_sources"
	CiteSourcesDescription = "Verify and format references to content returned by MCP tools or webfetch EARLIER in the CURRENT turn. " +
		"Before the final answer, call this whenever the answer uses MCP or fetched-web content. Submit the exact text or value to link and its real source; " +
		"the source result must contain content verbatim. For MCP provide mcp_server and the exact mcp_tool name visible to you; for internet provide the fetched url. " +
		"Use optional tool_call_id when repeated calls make a source ambiguous. Do not cite historical turns, sub-agent-internal calls, or a source produced in the same assistant round. " +
		"In the final answer, insert each returned markdown value verbatim at the corresponding content position; never alter its link target or use a failed citation."
)

var citeSourcesArgsSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "citations": {
      "type": "array",
      "minItems": 1,
      "maxItems": 20,
      "items": {
        "type": "object",
        "properties": {
          "content": {
            "type": "string",
            "minLength": 1,
            "maxLength": 500,
            "description": "Exact non-empty text or value present in the source result and intended for the final answer."
          },
          "type": {
            "type": "string",
            "enum": ["mcp", "internet"]
          },
          "tool_call_id": {
            "type": "string",
            "minLength": 1,
            "description": "Optional exact current-turn tool call ID used to resolve repeated matching sources."
          },
          "mcp_server": {
            "type": "string",
            "minLength": 1,
            "description": "Required for type=mcp: actual MCP server name."
          },
          "mcp_tool": {
            "type": "string",
            "minLength": 1,
            "description": "Required for type=mcp: remote tool for mcp_call, or full registered name for operator MCP including any prefix."
          },
          "url": {
            "type": "string",
            "minLength": 1,
            "description": "Required for type=internet: absolute http(s) URL actually fetched earlier; either requested or final redirect URL is accepted."
          }
        },
        "required": ["content", "type"],
        "additionalProperties": false
      }
    }
  },
  "required": ["citations"],
  "additionalProperties": false
}`)

type citationArgs struct {
	Content    string  `json:"content"`
	Type       string  `json:"type"`
	ToolCallID *string `json:"tool_call_id"`
	MCPServer  *string `json:"mcp_server"`
	MCPTool    *string `json:"mcp_tool"`
	URL        *string `json:"url"`
}

type citationRequest struct {
	content    string
	kind       string
	toolCallID string
	mcpServer  string
	mcpTool    string
	url        string
}

func parseCiteSourcesArgs(raw string) ([]citationRequest, error) {
	var args struct {
		Citations []citationArgs `json:"citations"`
	}
	if err := decodeStrictInteractionArgs(raw, &args); err != nil {
		return nil, fmt.Errorf("cite_sources: %w", err)
	}
	if len(args.Citations) == 0 {
		return nil, errors.New("cite_sources: citations must contain at least one item")
	}
	if len(args.Citations) > 20 {
		return nil, errors.New("cite_sources: citations must contain at most 20 items")
	}

	requests := make([]citationRequest, 0, len(args.Citations))
	for i, item := range args.Citations {
		request, err := normalizeCitationRequest(item)
		if err != nil {
			return nil, fmt.Errorf("cite_sources: citation %d: %w", i+1, err)
		}
		requests = append(requests, request)
	}
	return requests, nil
}

func normalizeCitationRequest(item citationArgs) (citationRequest, error) {
	request := citationRequest{
		content: strings.TrimSpace(item.Content),
		kind:    strings.TrimSpace(item.Type),
	}
	if request.content == "" {
		return citationRequest{}, errors.New("content must not be empty")
	}
	if utf8.RuneCountInString(request.content) > 500 {
		return citationRequest{}, errors.New("content exceeds 500 characters")
	}
	if err := validateCitationLabelContent(request.content); err != nil {
		return citationRequest{}, err
	}
	if item.ToolCallID != nil {
		request.toolCallID = strings.TrimSpace(*item.ToolCallID)
		if request.toolCallID == "" {
			return citationRequest{}, errors.New("tool_call_id must not be empty when provided")
		}
	}

	switch request.kind {
	case provenanceTypeMCP:
		if item.URL != nil {
			return citationRequest{}, errors.New("url is forbidden for type mcp")
		}
		if item.MCPServer == nil || item.MCPTool == nil {
			return citationRequest{}, errors.New("mcp_server and mcp_tool are required for type mcp")
		}
		request.mcpServer = strings.TrimSpace(*item.MCPServer)
		request.mcpTool = strings.TrimSpace(*item.MCPTool)
		if request.mcpServer == "" || request.mcpTool == "" {
			return citationRequest{}, errors.New("mcp_server and mcp_tool must not be empty")
		}
	case provenanceTypeInternet:
		if item.MCPServer != nil || item.MCPTool != nil {
			return citationRequest{}, errors.New("mcp_server and mcp_tool are forbidden for type internet")
		}
		if item.URL == nil {
			return citationRequest{}, errors.New("url is required for type internet")
		}
		request.url = strings.TrimSpace(*item.URL)
		if err := validateInternetCitationURL(request.url); err != nil {
			return citationRequest{}, err
		}
	default:
		return citationRequest{}, fmt.Errorf("unsupported type %q", request.kind)
	}
	return request, nil
}

func validateCitationLabelContent(content string) error {
	normalized := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(content)
	for line := range strings.SplitSeq(normalized, "\n") {
		if strings.TrimSpace(line) == "" {
			return errors.New("content must not contain a blank line")
		}
	}
	return nil
}

func validateInternetCitationURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		// This is a model-facing boundary: do not echo the raw URL through
		// url.Error, which may contain userinfo credentials.
		return errors.New("invalid url")
	}
	if !parsed.IsAbs() || parsed.Host == "" ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") {
		return errors.New("url must be an absolute http(s) URL")
	}
	if parsed.User != nil {
		return errors.New("url must not contain userinfo")
	}
	return nil
}

func (l *sourceLedger) resolveAll(requests []citationRequest) ([]provenanceSourceRecord, error) {
	if l == nil {
		return nil, errors.New("cite_sources: no current-turn source ledger is available")
	}
	resolved := make([]provenanceSourceRecord, 0, len(requests))
	for i, request := range requests {
		record, err := l.resolve(request)
		if err != nil {
			return nil, fmt.Errorf("cite_sources: citation %d: %w", i+1, err)
		}
		resolved = append(resolved, record)
	}
	return resolved, nil
}

func (l *sourceLedger) resolve(request citationRequest) (provenanceSourceRecord, error) {
	if l == nil {
		return provenanceSourceRecord{}, errors.New("no matching current-turn source")
	}
	l.mu.RLock()
	defer l.mu.RUnlock()

	matches := make([]provenanceSourceRecord, 0, 1)
	for _, record := range l.records {
		if request.toolCallID != "" && record.toolCallID != request.toolCallID {
			continue
		}
		if !record.matchesIdentity(request) || !record.contains(request.content) {
			continue
		}
		matches = append(matches, record)
	}
	if len(matches) == 0 {
		return provenanceSourceRecord{}, errors.New("no matching current-turn source contains content")
	}
	if len(matches) > 1 {
		return provenanceSourceRecord{}, errors.New("multiple current-turn sources match; provide tool_call_id")
	}
	return matches[0], nil
}

func (r provenanceSourceRecord) matchesIdentity(request citationRequest) bool {
	if r.kind != request.kind {
		return false
	}
	switch request.kind {
	case provenanceTypeMCP:
		return r.mcpServer == request.mcpServer && r.mcpTool == request.mcpTool
	case provenanceTypeInternet:
		return r.requestedURL == request.url || r.finalURL == request.url
	default:
		return false
	}
}

func (r provenanceSourceRecord) contains(content string) bool {
	for _, text := range r.texts {
		if strings.Contains(text, content) {
			return true
		}
	}
	return false
}

type provenanceCitationResult struct {
	Content    string `json:"content"`
	Markdown   string `json:"markdown"`
	Verified   bool   `json:"verified"`
	ToolCallID string `json:"tool_call_id"`
}

func buildCiteSourcesResult(
	requests []citationRequest,
	records []provenanceSourceRecord,
) (string, error) {
	if len(requests) != len(records) {
		return "", errors.New("cite_sources: internal citation/result length mismatch")
	}
	citations := make([]provenanceCitationResult, 0, len(requests))
	for i, request := range requests {
		markdown, err := renderCitationMarkdown(request, records[i])
		if err != nil {
			return "", fmt.Errorf("cite_sources: citation %d: %w", i+1, err)
		}
		citations = append(citations, provenanceCitationResult{
			Content:    request.content,
			Markdown:   markdown,
			Verified:   true,
			ToolCallID: records[i].toolCallID,
		})
	}
	content, err := json.Marshal(struct {
		Citations []provenanceCitationResult `json:"citations"`
	}{Citations: citations})
	if err != nil {
		return "", fmt.Errorf("cite_sources: encode result: %w", err)
	}
	return string(content), nil
}

func renderCitationMarkdown(
	request citationRequest,
	record provenanceSourceRecord,
) (string, error) {
	if err := validateCitationLabelContent(request.content); err != nil {
		return "", err
	}
	var target string
	switch record.kind {
	case provenanceTypeMCP:
		target = "anchor_mcp:mcp__" + url.PathEscape(record.mcpServer) + "__" + url.PathEscape(record.mcpTool)
	case provenanceTypeInternet:
		if err := validateInternetCitationURL(record.finalURL); err != nil {
			return "", fmt.Errorf("invalid source final url: %w", err)
		}
		target = escapeMarkdownLinkTarget(record.finalURL)
	default:
		return "", fmt.Errorf("unsupported source type %q", record.kind)
	}
	return "[" + escapeMarkdownLinkLabel(request.content) + "](" + target + ")", nil
}

func escapeMarkdownLinkLabel(value string) string {
	return strings.NewReplacer(
		`\`, `\\`,
		"`", "\\`",
		"*", `\*`,
		"_", `\_`,
		"[", `\[`,
		"]", `\]`,
		"<", `\<`,
		">", `\>`,
		"|", `\|`,
		"&", `\&`,
		"~", `\~`,
		"!", `\!`,
	).Replace(value)
}

func escapeMarkdownLinkTarget(value string) string {
	return strings.NewReplacer(
		" ", "%20",
		"(", "%28",
		")", "%29",
		"\t", "%09",
		"\r", "%0D",
		"\n", "%0A",
	).Replace(value)
}

func (c *Confucius) dispatchCiteSourcesCall(
	ctx context.Context,
	call ToolCall,
	hub stream.EventHub,
) toolResult {
	requests, err := parseCiteSourcesArgs(call.Function.Arguments)
	if err == nil {
		var records []provenanceSourceRecord
		records, err = c.sources.resolveAll(requests)
		if err == nil {
			var content string
			content, err = buildCiteSourcesResult(requests, records)
			if err == nil {
				return c.emitPreDispatchResult(ctx, hub, call, toolResult{content: content})
			}
		}
	}
	return c.emitPreDispatchResult(ctx, hub, call, toolResult{content: err.Error(), isError: true})
}
