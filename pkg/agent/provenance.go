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
	CiteSourcesDescription = "Validate candidate Markdown citation links for content returned by MCP tools or webfetch EARLIER in the CURRENT turn. " +
		"Before writing the final answer, submit citations as objects containing markdown and, only when needed to disambiguate repeated source calls, tool_call_id. " +
		"Each markdown value must be exactly one link: [exact source value](anchor_mcp:mcp__<server>__<tool>) for MCP, or [exact source value](<fetched URL>) for a webpage. " +
		"Copy the label verbatim from that source as one atomic number, date, name, term, or URL; never change digits, precision, units, spelling, or wording, and never submit your own prose, calculations, conversions, or rounded values. " +
		"In anchor_mcp targets, percent-encode every underscore in server and tool as %5F so the __ separator is unambiguous. " +
		"The tool only verifies link syntax, the real current-turn source, and exact containment of the decoded label. Do not cite historical turns, sub-agent-internal calls, or a source produced in the same assistant round. " +
		"After successful validation, write the final answer yourself and insert each returned markdown value verbatim; never alter its link target or use a failed or unverified candidate. " +
		"If a call fails, fix the reported problem and retry once; if it fails again, continue without that citation and never repeat a failed call unchanged."

	// maxCitationValues bounds the candidate links in one cite_sources call.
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
	citeSourcesDisabledResult       = "cite_sources is not enabled for this turn; continue without new verified citation links and do not call it again"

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
    "citations": {
      "type": "array",
      "minItems": 1,
      "maxItems": 20,
      "items": {
        "type": "object",
        "properties": {
          "markdown": {
            "type": "string",
            "minLength": 1,
            "description": "Exactly one candidate link: [exact source value](anchor_mcp:mcp__<server>__<tool>) for MCP, or [exact source value](<fetched URL>) for a webpage. Copy the label verbatim; do not convert, round, translate, or compose it."
          },
          "tool_call_id": {
            "type": "string",
            "minLength": 1,
            "description": "Optional exact current-turn source call ID. Provide it when repeated calls of the same source tool make the intended result ambiguous."
          }
        },
        "required": ["markdown"],
        "additionalProperties": false
      },
      "description": "Candidate citation links to validate, in answer order. Any invalid item rejects the whole call."
    }
  },
  "required": ["citations"],
  "additionalProperties": false
}`)

// citeSourcesArgs is one atomic batch of model-generated candidate links.
// Source identity and evidence stay inside each Markdown link instead of being
// duplicated across separate model-facing fields.
type citeSourcesArgs struct {
	Citations []citationCandidate `json:"citations"`
}

type citationCandidate struct {
	Markdown   string  `json:"markdown"`
	ToolCallID *string `json:"tool_call_id"`
}

type citationRequest struct {
	content    string
	kind       string
	toolCallID string
	mcpServer  string
	mcpTool    string
	url        string
}

// parseCiteSourcesArgs strictly decodes and validates one candidate-link batch.
// Every item becomes an independent request against the same current-Run ledger.
func parseCiteSourcesArgs(raw string) ([]citationRequest, error) {
	var args citeSourcesArgs
	if err := decodeStrictInteractionArgs(raw, &args); err != nil {
		return nil, fmt.Errorf("cite_sources: %w", err)
	}
	if len(args.Citations) == 0 {
		return nil, errors.New("cite_sources: citations must contain at least one item")
	}
	if len(args.Citations) > maxCitationValues {
		return nil, fmt.Errorf("cite_sources: citations must contain at most %d items", maxCitationValues)
	}

	requests := make([]citationRequest, 0, len(args.Citations))
	for i, candidate := range args.Citations {
		request, err := parseCitationMarkdown(candidate.Markdown)
		if err != nil {
			return nil, fmt.Errorf("cite_sources: citation %d: %w", i+1, err)
		}
		if candidate.ToolCallID != nil {
			request.toolCallID = strings.TrimSpace(*candidate.ToolCallID)
			if request.toolCallID == "" {
				return nil, fmt.Errorf("cite_sources: citation %d: tool_call_id must not be empty when provided", i+1)
			}
		}
		requests = append(requests, request)
	}
	return requests, nil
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
		return provenanceSourceRecord{}, errors.New("no matching current-turn source contains the link label: a matching source was returned this turn, but not with this exact spelling; copy the label verbatim from the source result without converting or rewriting it")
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
		return "no successful webfetch this turn used the link target url; regenerate the link with a url exactly as it was requested or returned"
	case provenanceTypeMCP:
		return "no successful MCP call this turn used the link target server and tool; regenerate anchor_mcp with both names exactly as the earlier successful call shows them"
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
		candidate := escapeMarkdownLinkTarget(request.url)
		return escapeMarkdownLinkTarget(r.requestedURL) == candidate || escapeMarkdownLinkTarget(r.finalURL) == candidate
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
		target = "anchor_mcp:mcp__" + escapeMCPAnchorComponent(record.mcpServer) + "__" + escapeMCPAnchorComponent(record.mcpTool)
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
	if !c.citeSourcesEnabled {
		return c.emitPreDispatchResult(ctx, hub, call, toolResult{content: citeSourcesDisabledResult, isError: true})
	}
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
	if !c.citeSourcesEnabled || c.citeSourcesWithdrawn || calls == 0 {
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
