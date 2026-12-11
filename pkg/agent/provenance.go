package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/stream"
	"go.uber.org/zap"
)

const (
	CiteSourcesTool        = "cite_sources"
	CiteSourcesDescription = "Submit one COMPLETE Markdown answer draft for citation review. " +
		"The review model first checks values, calculations, conversions, semantics, source identity and attribution, current-Run membership, and missing citations; tool code then checks only citation Markdown syntax and URL safety. " +
		"Use [source-supported value](anchor_mcp:mcp__<server>__<tool>) for MCP and [source-supported value](<fetched URL>) for a webpage. Percent-encode every underscore in server and tool as %5F. " +
		"The content field must contain the complete answer, not partial candidates, and cite_sources must be the only tool call in the assistant round. " +
		"At most five drafts are reviewed per Run, including the first. Before the fifth, revise the complete draft using the positional review issues and format errors. " +
		"Approved and fifth-draft degraded answers are published directly by the backend. Never omit requested data; unapproved or malformed citations become plain text on degradation."

	citeSourcesDisabledResult = "cite_sources is not enabled for this turn; continue without new verified citation links and do not call it again"
	maxCitationDraftAttempts  = 5

	// citeSourcesOperatorServersFormat is appended when operator MCP tools are
	// present so the model can construct the same identities the reviewer sees.
	citeSourcesOperatorServersFormat = " MCP tools registered directly in your tools, with the mcp_server to use for each: %s."
)

var citeSourcesArgsSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "content": {
      "type": "string",
      "minLength": 1,
      "description": "The COMPLETE Markdown answer draft with every source-derived item wrapped in its citation link. Do not submit partial candidates."
    }
  },
  "required": ["content"],
  "additionalProperties": false
}`)

type citeSourcesArgs struct {
	Content string `json:"content"`
}

type citationDraftResult struct {
	Status      string                `json:"status"`
	Attempt     int                   `json:"attempt"`
	Remaining   int                   `json:"remaining"`
	Issues      []CitationReviewIssue `json:"issues"`
	Errors      []citationFormatError `json:"errors"`
	ReviewError string                `json:"review_error,omitempty"`
}

func parseCiteSourcesArgs(raw string, maxBytes int) (string, error) {
	var args citeSourcesArgs
	if err := decodeStrictInteractionArgs(raw, &args); err != nil {
		return "", fmt.Errorf("cite_sources: %w", err)
	}
	if strings.TrimSpace(args.Content) == "" {
		return "", errors.New("cite_sources: content must not be empty")
	}
	if maxBytes > 0 && len(args.Content) > maxBytes {
		return "", fmt.Errorf("cite_sources: content exceeds %d bytes", maxBytes)
	}
	return args.Content, nil
}

func (c *Confucius) nextCitationAttempt() int {
	return int(c.citationAttempts.Add(1))
}

func (c *Confucius) formatCitationDraft(index citationDraftIndex) citationFormatOutcome {
	if c.citationValidateDraft != nil {
		return c.citationValidateDraft(index)
	}
	return validateCitationDraft(index)
}

func (c *Confucius) dispatchCiteSourcesCall(ctx context.Context, call ToolCall, hub stream.EventHub, exclusive bool) toolResult {
	if !c.citeSourcesEnabled {
		return c.emitPreDispatchResult(ctx, hub, call, toolResult{content: citeSourcesDisabledResult, isError: true})
	}
	if !exclusive {
		return c.emitPreDispatchResult(ctx, hub, call, toolResult{
			content: "cite_sources must be the only tool call in its assistant round; submit the complete draft in a later round", isError: true,
		})
	}
	cfg := c.citationReviewCfg.Resolve()
	draft, err := parseCiteSourcesArgs(call.Function.Arguments, cfg.MaxDraftBytes)
	if err != nil {
		return c.emitPreDispatchResult(ctx, hub, call, toolResult{content: err.Error(), isError: true})
	}
	attempt := c.nextCitationAttempt()
	index := indexCitationDraft(draft)

	var (
		review    CitationReviewResult
		reviewErr error
	)
	if attempt > maxCitationDraftAttempts {
		reviewErr = errors.New("citation review budget exhausted")
	} else {
		evidence, evidenceErr := c.sources.reviewEvidence(cfg.MaxEvidenceBytes)
		switch {
		case evidenceErr != nil:
			reviewErr = evidenceErr
		case c.citationReviewer == nil:
			reviewErr = errors.New("citation reviewer is not configured")
		default:
			review, reviewErr = c.citationReviewer.Review(ctx, CitationReviewRequest{
				Draft: draft, Links: index.Links, Evidence: evidence,
			})
		}
	}

	// Format validation deliberately follows the model call, even when the model
	// rejected the draft. Its per-link results are required for safe degradation.
	format := c.formatCitationDraft(index)
	if reviewErr == nil {
		reviewErr = validateCompletedCitationReview(index, review)
	}
	accepted := reviewErr == nil && review.Pass && len(review.Issues) == 0 && len(format.Errors) == 0
	result := citationDraftResult{
		Status: "retry", Attempt: attempt, Remaining: max(0, maxCitationDraftAttempts-attempt),
		Issues: []CitationReviewIssue{}, Errors: format.Errors,
	}
	if reviewErr == nil {
		result.Issues = review.Issues
	}
	approved := make(map[string]bool, len(review.ApprovedLinkIDs))
	for _, id := range review.ApprovedLinkIDs {
		approved[id] = true
	}

	var terminalContent string
	switch {
	case accepted:
		result.Status = "accepted"
		result.Remaining = 0
		terminalContent = format.Normalized
	case attempt >= maxCitationDraftAttempts || reviewErr != nil:
		result.Status = "degraded"
		result.Remaining = 0
		terminalContent = degradeCitationDraft(index, format, approved, reviewErr == nil)
		if reviewErr != nil {
			result.ReviewError = "citation review unavailable"
			logger.FromContext(ctx).Warn("cite_sources review unavailable; publishing degraded draft",
				zap.String("op", "agent.cite_sources"), zap.String("agent", c.Name()), zap.Error(reviewErr))
		}
	}
	content, err := json.Marshal(result)
	if err != nil {
		return c.emitPreDispatchResult(ctx, hub, call, toolResult{content: "cite_sources: encode result failed", isError: true})
	}
	return c.emitPreDispatchResult(ctx, hub, call, toolResult{
		content: string(content), isError: result.Status != "accepted", terminalContent: terminalContent,
	})
}

func containsCiteSourcesCall(calls []ToolCall) bool {
	for _, call := range calls {
		if call.Function.Name == CiteSourcesTool {
			return true
		}
	}
	return false
}

// validateCompletedCitationReview independently enforces the pass contract at
// the dispatch boundary, including lightweight test reviewers and future adapters.
func validateCompletedCitationReview(index citationDraftIndex, review CitationReviewResult) error {
	approved := make(map[string]bool, len(review.ApprovedLinkIDs))
	for _, id := range review.ApprovedLinkIDs {
		approved[id] = true
	}
	for _, link := range index.Links {
		if link.Citation && review.Pass && !approved[link.ID] {
			return errors.New("citation review pass verdict does not approve every citation")
		}
	}
	if review.Pass && len(review.Issues) != 0 {
		return errors.New("citation review pass verdict contains issues")
	}
	if !review.Pass && len(review.Issues) == 0 {
		return errors.New("citation review fail verdict contains no issues")
	}
	return nil
}
