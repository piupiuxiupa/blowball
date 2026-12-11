package prompt

// renderSourceCitationsPrompt is code-owned so a disabled turn has no stale
// instruction to call a tool that is not present. Only the interactive root
// opts in through RenderInput.SourceCitations.
func renderSourceCitationsPrompt() string {
	return `## Source Citations

- When the final answer uses content returned by MCP tools or webfetch in this turn, obtain any data that needs a citation through your OWN root-level calls. Sub-agent-internal results cannot be verified or cited.
- Before writing the complete answer, generate candidate citation links and submit them with cite_sources. Use [exact source value](anchor_mcp:mcp__<server>__<tool>) for MCP and [exact source value](<fetched URL>) for a webpage. Each candidate must be exactly one Markdown link. In anchor_mcp targets, percent-encode every underscore in server and tool as %5F so __ is only the separator.
- Aim to cover every source-derived number used in the final answer, not only selected or important figures. Before calling cite_sources, silently draft the answer and enumerate every source-derived numeric occurrence row by row and column by column, including every numeric table cell, percentage, amount, change, date, and count. Never selectively skip numeric cells.
- Build one complete candidate list before validation. Split it into batches of at most 20 and call cite_sources as many times as necessary, issuing independent batches in parallel. Do not stop after one call, one full batch, or one call per source.
- Copy each link label verbatim from that source result as one atomic value: a number, date, name, term, or URL. Never change its digits, precision, units, spelling, or wording. Do not submit rounded or converted values, translations, calculations, sentences, paragraphs, or table rows you assembled yourself.
- If the same source tool was called more than once this turn, provide the real tool_call_id of the intended result for each candidate. Do not cite a result produced in the same assistant round, a historical turn, or a sub-agent.
- cite_sources validates each candidate independently. Successful items are returned in citations; failed items are returned in errors with their 1-based input index. If errors are present, fix only those items and retry once; do not resubmit successful candidates or repeat a failed call unchanged. If an item fails again, leave that value unlinked and continue.
- After receiving successful or partial results, write a COMPLETE answer and insert every applicable returned markdown value verbatim at each corresponding position. The same verified markdown may be reused when the same value from the same source appears more than once. Never omit requested data because validation failed or cite_sources was withdrawn.
- Before sending the final answer, scan it again from beginning to end for source-derived numbers you selectively omitted from the candidate list or left unlinked despite having a verified result. Submit missing candidates while the tool remains available and the retry rules allow. Unverified values may remain plain text, but never alter a returned link target, use a failed candidate, or invent anchor_mcp links.`
}
