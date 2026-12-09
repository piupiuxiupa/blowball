package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/stream"
	"go.uber.org/zap"
)

const (
	CiteSourcesTool        = "cite_sources"
	CiteSourcesDescription = "Verify and format citations for content returned by MCP tools or webfetch EARLIER in the CURRENT turn. " +
		"Before the final answer, call this whenever the answer uses MCP or fetched-web content. " +
		"Each call covers ONE source: give its identity and list in values only the atomic values the answer cites from it " +
		"(a number, date, name, term, or URL, at most 80 characters, spelled exactly as the source spells it). " +
		"Never submit a sentence or paragraph; call once per source, as many times as needed. " +
		"For MCP provide mcp_server and the exact mcp_tool name visible to you; for internet provide the fetched url. " +
		"Use optional tool_call_id when repeated calls make a source ambiguous. Do not cite historical turns, sub-agent-internal calls, or a source produced in the same assistant round. " +
		"In the final answer, insert each returned markdown value verbatim at the corresponding position; never alter its link target or use a failed citation. " +
		"If a call fails, fix the reported problem and retry that source once; if it fails again, continue without that citation and never repeat a failed call unchanged."

	// maxCitationValues bounds the atomic values one cite_sources call may
	// submit for its single source.
	maxCitationValues = 20
	// maxCitationValueRunes is the label budget for one atomic citation value:
	// it admits long formal indicator and entity names, never a sentence.
	maxCitationValueRunes = 80
	// maxCitationURLValueRunes is the label budget for a value that is itself a
	// URL — atomic at any length, so it keeps the legacy content ceiling.
	maxCitationURLValueRunes = 500

	// maxCiteSourcesFailRounds is the number of consecutive assistant rounds
	// with a failed cite_sources call a turn tolerates before withdrawing the
	// tool. It bounds what a model that keeps re-sending a failing call can
	// spend; without it the only limit is max_rounds.
	maxCiteSourcesFailRounds = 3

	// citeSourcesWithdrawnInstruction is the hidden user message that ends the
	// round exhausting the budget; citeSourcesWithdrawnResult answers any
	// later call to the withdrawn tool.
	citeSourcesWithdrawnInstruction = "cite_sources failed repeatedly and has been withdrawn for the rest of this turn, so it is no longer among your tools. Do not call it again. Continue your task and write the final answer without new citation links; values that earlier successful cite_sources calls verified may still be used verbatim."
	citeSourcesWithdrawnResult      = "cite_sources is withdrawn for the rest of this turn because its calls kept failing: do not call it again, and answer without new citation links"

	// citeSourcesOperatorServersFormat is appended to the cite_sources
	// description when the agent's tools[] holds operator MCP tools. They
	// reach the model under their registered name alone, which is not the
	// server cite_sources matches on: with the server visible only as a
	// system-prompt heading, a model citing FinGeneralQuery sent
	// mcp_server "FinGeneralQuery" (2026-12-09).
	citeSourcesOperatorServersFormat = " MCP tools registered directly in your tools, with the mcp_server to use for each: %s."
)

var citeSourcesArgsSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "type": {
      "type": "string",
      "enum": ["mcp", "internet"],
      "description": "Kind of the ONE source this call cites."
    },
    "tool_call_id": {
      "type": "string",
      "minLength": 1,
      "description": "Optional exact current-turn tool call ID used to resolve repeated matching sources."
    },
    "mcp_server": {
      "type": "string",
      "minLength": 1,
      "description": "Required for type=mcp: the MCP server name, not the tool name."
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
    },
    "values": {
      "type": "array",
      "minItems": 1,
      "maxItems": 20,
      "items": {
        "type": "string",
        "minLength": 1,
        "maxLength": 500,
        "description": "One atomic value the final answer cites from this source: a number, date, name, term, or URL, at most 80 characters (a URL may be longer), spelled exactly as the source result spells it. Never a sentence or paragraph."
      },
      "description": "The atomic values to verify and render for this one source, in answer order. Call once per source."
    }
  },
  "required": ["type", "values"],
  "additionalProperties": false
}`)

// citeSourcesArgs is one cite_sources call: the identity of a single
// current-turn source plus the atomic values the final answer cites from it.
type citeSourcesArgs struct {
	Type       string   `json:"type"`
	Values     []string `json:"values"`
	ToolCallID *string  `json:"tool_call_id"`
	MCPServer  *string  `json:"mcp_server"`
	MCPTool    *string  `json:"mcp_tool"`
	URL        *string  `json:"url"`
}

type citationRequest struct {
	content    string
	kind       string
	toolCallID string
	mcpServer  string
	mcpTool    string
	url        string
}

// parseCiteSourcesArgs validates one cite_sources call and expands it into one
// citationRequest per value. Every request carries the call's shared source
// identity, so resolution and rendering stay per value.
func parseCiteSourcesArgs(raw string) ([]citationRequest, error) {
	var args citeSourcesArgs
	if err := decodeStrictInteractionArgs(raw, &args); err != nil {
		return nil, fmt.Errorf("cite_sources: %w", err)
	}
	source, err := parseCiteSource(args)
	if err != nil {
		return nil, fmt.Errorf("cite_sources: %w", err)
	}
	if len(args.Values) == 0 {
		return nil, errors.New("cite_sources: values must contain at least one item")
	}
	if len(args.Values) > maxCitationValues {
		return nil, fmt.Errorf("cite_sources: values must contain at most %d items", maxCitationValues)
	}

	requests := make([]citationRequest, 0, len(args.Values))
	for i, rawValue := range args.Values {
		value := strings.TrimSpace(rawValue)
		if err := validateCitationValue(value); err != nil {
			return nil, fmt.Errorf("cite_sources: value %d: %w", i+1, err)
		}
		request := source
		request.content = value
		requests = append(requests, request)
	}
	return requests, nil
}

// parseCiteSource validates the source identity shared by every value of one
// cite_sources call: the kind, its kind-specific fields, and the optional
// exact call locator.
func parseCiteSource(args citeSourcesArgs) (citationRequest, error) {
	source := citationRequest{kind: strings.TrimSpace(args.Type)}
	if args.ToolCallID != nil {
		source.toolCallID = strings.TrimSpace(*args.ToolCallID)
		if source.toolCallID == "" {
			return citationRequest{}, errors.New("tool_call_id must not be empty when provided")
		}
	}

	switch source.kind {
	case provenanceTypeMCP:
		if args.URL != nil {
			return citationRequest{}, errors.New("url is forbidden for type mcp: omit it and send only type, mcp_server, mcp_tool and values")
		}
		if args.MCPServer == nil || args.MCPTool == nil {
			return citationRequest{}, errors.New("mcp_server and mcp_tool are required for type mcp")
		}
		source.mcpServer = strings.TrimSpace(*args.MCPServer)
		source.mcpTool = strings.TrimSpace(*args.MCPTool)
		if source.mcpServer == "" || source.mcpTool == "" {
			return citationRequest{}, errors.New("mcp_server and mcp_tool must not be empty")
		}
	case provenanceTypeInternet:
		if args.MCPServer != nil || args.MCPTool != nil {
			return citationRequest{}, errors.New("mcp_server and mcp_tool are forbidden for type internet: omit both and send only type, url and values")
		}
		if args.URL == nil {
			return citationRequest{}, errors.New("url is required for type internet")
		}
		source.url = strings.TrimSpace(*args.URL)
		if err := validateInternetCitationURL(source.url); err != nil {
			return citationRequest{}, err
		}
	default:
		return citationRequest{}, fmt.Errorf("unsupported type %q", source.kind)
	}
	return source, nil
}

// validateCitationValue enforces the atomic-value contract on one citation
// label: a single line holding one number, date, name, term or URL, short
// enough that a sentence or paragraph can never pass as a value. It runs at
// argument validation and again in the renderer.
func validateCitationValue(content string) error {
	if content == "" {
		return errors.New("value must not be empty")
	}
	if strings.ContainsAny(content, "\r\n") {
		return errors.New("value must be a single line")
	}
	limit := maxCitationValueRunes
	if isHTTPURL(content) {
		limit = maxCitationURLValueRunes
	}
	if utf8.RuneCountInString(content) > limit {
		return fmt.Errorf("value exceeds %d characters; submit only the atomic cited value, not a sentence or paragraph", limit)
	}
	return nil
}

// isHTTPURL reports whether value is itself an http(s) URL — the one label
// shape that stays atomic beyond the ordinary value budget.
func isHTTPURL(value string) bool {
	lower := strings.ToLower(value)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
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

// resolve locates the one current-turn source a value cites. Each failed
// stage reports its own reason, so the model learns which part of the
// citation to fix instead of seeing one blanket "no match": a tool_call_id
// that selects nothing, a source identity nothing returned this turn, a
// value the source does not contain verbatim, or an ambiguous match that
// lists the candidate ids.
func (l *sourceLedger) resolve(request citationRequest) (provenanceSourceRecord, error) {
	if l == nil {
		return provenanceSourceRecord{}, errors.New("no matching current-turn source")
	}
	l.mu.RLock()
	defer l.mu.RUnlock()

	// admitted counts the records tool_call_id selects; identified, those of
	// them that also carry the requested source identity.
	admitted, identified := 0, 0
	matches := make([]provenanceSourceRecord, 0, 1)
	for _, record := range l.records {
		if request.toolCallID != "" && record.toolCallID != request.toolCallID {
			continue
		}
		admitted++
		if !record.matchesIdentity(request) {
			continue
		}
		identified++
		if record.contains(request.content) {
			matches = append(matches, record)
		}
	}
	switch {
	case request.toolCallID != "" && admitted == 0:
		return provenanceSourceRecord{}, errors.New("no matching current-turn source: tool_call_id matches no source call this turn; omit it, or copy the exact id of an earlier successful webfetch or MCP call")
	case identified == 0:
		return provenanceSourceRecord{}, fmt.Errorf("no matching current-turn source: %s", request.identityMissHint())
	case len(matches) == 0:
		return provenanceSourceRecord{}, errors.New("no matching current-turn source contains the value: a matching source was returned this turn, but not with this exact spelling; copy the value verbatim from the source result")
	case len(matches) > 1:
		ids := make([]string, 0, len(matches))
		for _, record := range matches {
			ids = append(ids, record.toolCallID)
		}
		return provenanceSourceRecord{}, fmt.Errorf("multiple current-turn sources match; provide tool_call_id set to one of: %s", strings.Join(ids, ", "))
	}
	return matches[0], nil
}

// identityMissHint names the kind of source identity no record carries. It
// describes the identity instead of echoing what the model submitted.
func (r citationRequest) identityMissHint() string {
	switch r.kind {
	case provenanceTypeInternet:
		return "no successful webfetch this turn used this url; copy the url exactly as it was requested or returned"
	case provenanceTypeMCP:
		return "no successful MCP call this turn used this mcp_server and mcp_tool; copy both names exactly as the earlier successful call shows them"
	default:
		return "no successful source call this turn has this type"
	}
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
	if err := validateCitationValue(request.content); err != nil {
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
		"\\", "%5C",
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
	if c.citeSourcesWithdrawn {
		// No longer offered: a model that calls it anyway gets the same
		// instruction, without argument validation or a ledger lookup.
		return c.emitPreDispatchResult(ctx, hub, call, toolResult{content: citeSourcesWithdrawnResult, isError: true})
	}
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

// observeCiteSourcesRound updates the turn's failure streak once an assistant
// round's tool results are recorded. A round with at least one failed
// cite_sources call extends the streak and a round whose cite_sources calls
// all succeeded resets it: one stubborn source gets maxCiteSourcesFailRounds
// attempts, scattered failures never accumulate, and a round mixing success
// with failure still counts as failing. Rounds without the tool leave the
// streak untouched. When the streak reaches the budget the tool is withdrawn
// for the rest of the Run: later requests offer toolsJSONWithoutCite.
func (c *Confucius) observeCiteSourcesRound(ctx context.Context, calls, failures int) {
	if !c.userInteractionsEnabled || c.citeSourcesWithdrawn || calls == 0 {
		return
	}
	if failures == 0 {
		c.citeFailRounds = 0
		return
	}
	c.citeFailRounds++
	if c.citeFailRounds < maxCiteSourcesFailRounds {
		return
	}
	c.citeSourcesWithdrawn = true
	c.toolsJSON = c.toolsJSONWithoutCite
	logger.FromContext(ctx).Warn("cite_sources withdrawn for the rest of the turn after repeated failures",
		zap.String("op", "agent.cite_sources"),
		zap.String("agent", c.Name()),
	)
}
