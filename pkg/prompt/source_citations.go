package prompt

// renderSourceCitationsPrompt is code-owned so a disabled turn has no stale
// instruction to call a tool that is not present. Only the interactive root
// opts in through RenderInput.SourceCitations.
func renderSourceCitationsPrompt() string {
	return `## Source Citations

- When the final answer uses content returned by MCP tools or webfetch in this turn, obtain any data that needs a citation through your OWN root-level calls. Sub-agent-internal results cannot be verified or cited.
- Before writing the complete answer, generate candidate citation links and submit them with cite_sources. Use [exact source value](anchor_mcp:mcp__<server>__<tool>) for MCP and [exact source value](<fetched URL>) for a webpage. Each candidate must be exactly one Markdown link. In anchor_mcp targets, percent-encode every underscore in server and tool as %5F so __ is only the separator.
- Copy each link label verbatim from that source result as one atomic value: a number, date, name, term, or URL. Never change its digits, precision, units, spelling, or wording. Do not submit rounded or converted values, translations, calculations, sentences, paragraphs, or table rows you assembled yourself.
- If the same source tool was called more than once this turn, provide the real tool_call_id of the intended result for each candidate. Do not cite a result produced in the same assistant round, a historical turn, or a sub-agent.
- cite_sources only verifies link syntax, the actual current-turn source, and exact verbatim containment of the label. It does not write your answer. After receiving successful results, write your own answer as needed and insert every returned markdown value verbatim at its corresponding position.
- Never alter a returned link target, use a failed or unverified candidate, or invent anchor_mcp links. If a call fails, fix the reported problem and retry once; if it fails again, answer without that citation and never repeat a failed call unchanged.`
}
