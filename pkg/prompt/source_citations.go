package prompt

// renderSourceCitationsPrompt is code-owned so a disabled turn has no stale
// instruction to call a tool that is not present. Only the interactive root
// opts in through RenderInput.SourceCitations.
func renderSourceCitationsPrompt() string {
	return `## Source Citations

- When the final answer uses content returned by MCP tools or webfetch in this turn, obtain the underlying data through your OWN root-level calls. Sub-agent-internal results cannot be reviewed as current-Run sources.
- Write a COMPLETE Markdown answer draft and wrap every source-derived fact, number, date, name, term, conversion, or URL in the appropriate citation form: [source-supported value](anchor_mcp:mcp__<server>__<tool>) for MCP or [source-supported value](<fetched URL>) for a webpage. In anchor_mcp targets, percent-encode every underscore in server and tool as %5F so __ is only the separator.
- Cover every source-derived item used in the answer, including every numeric table cell, percentage, amount, change, date, and count. Never selectively skip cells or omit requested data. Calculations, unit conversions, rounding, translations, and faithful paraphrases are allowed when the cited source supports them.
- Submit the entire draft in one cite_sources call as its content field. cite_sources must be the only tool call in that assistant round; put the answer in content rather than emitting answer tokens alongside the call. Links inside fenced code blocks or inline code are examples, not citations.
- An independent review model first checks values, semantics, calculations, source identity and attribution, current-Run membership, and missing citations. Tool code then checks only citation Markdown syntax, target encoding, and URL safety; it does not compare values or require labels to appear verbatim in sources.
- At most five drafts are reviewed per Run, including the first. Before the fifth, review issues and format errors identify what to fix: revise the COMPLETE draft and resubmit it rather than sending partial candidates or repeating a failed draft unchanged.
- Accepted drafts are published directly by the backend, so do not repeat the answer afterward. On the fifth draft, or when review is unavailable or exceeds its token budget, the latest draft is published with format-only fallback. Every format-safe citation remains a link; only unsafe or malformed spans are neutralized, and no requested data is removed.`
}
