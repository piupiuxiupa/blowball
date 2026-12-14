# Refactor cite_sources Review Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace atomic candidate citation checks with a five-attempt, full-draft review loop: an independent model reviews content and provenance first, code then checks citation syntax and URL safety only, and the backend directly publishes either the accepted draft or its safe degraded form.

**Architecture:** Keep opt-in/root-only visibility and the current-Run source ledger. Add a narrow structured review-model adapter, full-Markdown positional indexing and format validation, a Run-local draft budget, and an internal terminal outcome that integrates with streaming, artifact gates, persistence, and history replay.

**Tech Stack:** Go 1.26, existing LLMClient/model catalog, structured JSON, Markdown positional parsing, Testify/fakes, OpenSpec.

**Spec:** `openspec/changes/refactor-cite-sources-review/design.md`; `openspec/changes/refactor-cite-sources-review/specs/result-provenance/spec.md`

## Global Constraints

- Review model first, format code second; code never performs numeric, verbatim-containment, source-existence, or tool_call_id provenance checks.
- Preserve complete answer text and data on every degradation path; never emit unapproved links as verified citations.
- No new HTTP fields, database tables, SSE event types, sub-agent/scheduled support, or network/tool access by the reviewer.
- Write all implementation and test code for the current task before running its tests; do not alternate individual fragments and test runs.
- Keep the completed `improve-cite-sources-coverage` artifacts intact until their ordered archive/sync step; do not overwrite them with this new delta.

## Review Focus

- The reviewer receives the exact current-Run evidence boundary and returns valid per-link/source positions; malformed or hallucinated review output cannot pass.
- Full-document parsing skips code examples and handles malformed/nested/escaped links without global regex replacement.
- Attempt counting is per valid draft, includes the first, never resets on partial success, and has a defined fifth-attempt terminal path.
- Accepted/degraded content is the only public final answer; preamble and rejected drafts never reach SSE, MergeEvents, or MySQL.
- Artifact format gates retain priority over citation publication.

---

## 1. Review model configuration and evidence boundary

**Files:**
- Modify: `pkg/config/config.go`, `services/agent/config.example.yaml`
- Modify: `services/agent/agent.go` and the existing agent factory wiring
- Create: focused citation-review client/evidence files under `pkg/agent/`
- Test: `pkg/config/config_test.go` or focused config tests, `pkg/agent/*review*_test.go`

- [x] **1.1 Add citation-review configuration and startup resolution**

Add `tools.cite_sources_review` with model, timeout, max output tokens, and draft/evidence input limits. Resolve defaults, preserve agent-role ownership and unknown-key rejection, and resolve the model from the startup catalog snapshot when unset. Test defaults, explicit values, invalid values, foreign-role keys, and missing catalog entries.

- [x] **1.2 Implement the narrow structured review-model adapter**

Reuse `LLMClient` with no tools and no root streaming callbacks. Add a citation-review sessionlog purpose, untrusted-data system prompt, strict structured response decoding, and validation of verdict, approved link IDs, issue locations, and source IDs. Use fakes to cover pass, per-link failure, coverage issues, timeout, malformed JSON, and nonexistent IDs; assert no answer/link generation channel exists and errors do not echo evidence or credentials.

- [x] **1.3 Serialize the current-Run ledger as bounded review evidence**

Expose an immutable evidence snapshot containing tool_call_id, source identity, and actual decoded rendered text only. Preserve root-only successful calls, MCP preview, webfetch digest/truncation, per-user/Run isolation, and no historical DB/log/spill/remote reads. Test evidence size overflow and confirm incomplete evidence cannot produce an accepted review.

## 2. Full-draft contract, format validation, and review pipeline

**Files:**
- Modify: `pkg/agent/provenance.go`, `pkg/agent/provenance_markdown.go`, `pkg/agent/confucius.go`
- Modify: `pkg/prompt/source_citations.go`
- Create: focused full-document citation parsing/validation/degradation files under `pkg/agent/`
- Test: `pkg/agent/provenance*_test.go`, `pkg/prompt/render_test.go`

- [x] **2.1 Replace the tool schema and prompt with full-content submission**

Accept only nonempty `content` within the configured transport bound, reject old candidate fields, and require cite_sources to be the sole tool call in its assistant round. Update Source Citations and the tool description for complete Markdown drafts, review-model semantics, full-draft retries, and direct publication. Preserve opt-in/root-only visibility and operator server-name disclosure. Test old arguments, mixed calls, disabled/sub-agent calls, and ordinary full documents.

- [x] **2.2 Implement positional full-Markdown indexing and format-only validation**

Build stable link/fragment IDs and source spans without making pre-review validity decisions. After review, validate Markdown structure, anchor_mcp components/encoding, absolute http(s) URLs, userinfo/dangerous schemes, nesting, and escaping. Normalize only the corresponding link spans. Skip fenced and inline code, avoid global regex replacement, and test prose/tables/images, code examples, parentheses, percent encoding, underscores, malformed targets, and credential redaction. Include explicit tests proving non-verbatim values and syntactically valid unknown sources are not code-validation errors.

- [x] **2.3 Integrate reviewer-first, code-second dispatch**

For each valid draft, call the reviewer with the indexed draft and evidence, then always run format validation after a completed review. Combine positional review issues and format errors; accept only when review and format both pass. Remove the old candidate resolve/contains/tool_call_id path from the new dispatch while retaining ledger capture for evidence. Instrument fakes to assert execution order, code execution after review failure, and no code-side content/source judgment.

- [x] **2.4 Implement the five-draft budget, result shape, and safe degradation**

Add Run-local atomic accounting for valid drafts, returning attempt/remaining/issues/errors for attempts 1–4. Do not count transport or mixed-call contract errors and do not reset on partial success. On attempt 5, produce a terminal degraded draft; on reviewer unavailability, degrade immediately. Preserve only links explicitly approved by review and valid in code, unwrap other parsed links to labels, and neutralize malformed link-like fragments as non-clickable text without deleting answer data. Test concurrent accounting, fifth-attempt behavior, reviewer failure, mixed valid/invalid links, complete-data preservation, and next-Run reset.

## 3. Terminal publication, streaming, and persistence

**Files:**
- Modify: `pkg/agent/confucius.go`, `pkg/agent/provenance_feedback.go` or its scoped replacement
- Modify: agent run/finalization paths and `test/integration/result_provenance_test.go`
- Test: focused agent terminal/stream/persistence/history tests

- [x] **3.1 Add internal terminal outcomes and direct final publication**

Carry accepted or degraded full content from cite_sources dispatch into the Confucius run loop. Stop further main-model calls after terminal publication and remove the old three-failure withdrawal, verified-candidate reuse, and one final-adoption correction only where the new flow makes them obsolete. Preserve ordinary natural termination when the model never calls cite_sources.

- [x] **3.2 Buffer pre-publication output and preserve artifact-gate priority**

Hold same-round preamble token/reasoning before the shared Hub until the citation terminal decision. Release exactly the accepted/degraded content and discard other pending output. Integrate with existing artifact format correction so citation publication never bypasses or consumes the final hard-format correction path. Test accepted, retried, fifth-degraded, reviewer-failure, preamble, empty-content, and artifact-conflict branches for both aggregated and stream-only content.

- [x] **3.3 Persist terminal tool pairs and final content atomically**

Persist the internal cite_sources tool pair and final assistant message in the same round-final batch for accepted/degraded outcomes. Keep earlier failed attempts internal, hide all cite_sources tool events from clients, and preserve old/new tool-pair replay without rebuilding cross-turn evidence. Add HTTP/SSE/persistence integration assertions for one public final answer, no preamble/rejected-draft leakage, exact final content, and historical placeholder omission.

## 4. Documentation and repository verification

**Files:**
- Update synchronized change artifacts if implementation decisions refine behavior
- Update relevant agent configuration/deployment documentation
- Modify only citation-review implementation and focused tests

- [x] **4.1 Align configuration docs and OpenSpec artifacts**

Document the new review-model block, default-model resolution, input/output bounds, timeout, degraded behavior, and lack of deterministic content proof. Keep proposal/design/delta/tasks synchronized with implementation. Record that `improve-cite-sources-coverage` must be archived/synchronized before this change during final spec migration, without editing the main spec directly in this change.

- [x] **4.2 Run focused and repository-wide checks after implementation and tests are complete**

Run `gofmt` on changed Go files, focused `pkg/agent`, `pkg/prompt`, and config tests, the result-provenance integration test, then:

```bash
make test
make lint
openspec validate --all --strict --no-interactive
git diff --check
```

Expected: all exit 0. Do not run heavy concurrent loads during `make test`; rerun only the known timing-sensitive stream idle-watchdog test alone if it is the sole failure. Verify no database migration or generated API binding is required.

- [x] **4.3 Inspect the scoped diff and commit the completed change**

Confirm only citation-review code, focused tests, configuration examples/docs, and this OpenSpec change are staged. Commit as `feat(agent): review complete citation drafts` with `Co-Authored-By: Claude Code <noreply@anthropic.com>` as the final trailer. Report that real-model accuracy, latency, and retry behavior still require deployment verification; do not present fake-review tests as real-model quality evidence.

- [x] **4.4 Allow informational issues in successful review verdicts**

Reproduce a real reviewer response with pass=true, all citation links approved, and severity=info observations. Update the adapter, dispatch validation, acceptance condition, and structured prompt/schema so informational observations do not trigger degradation, while error issues and info-only fail verdicts remain invalid. Add adapter and dispatch regression tests, synchronize design/spec, run focused and repository-wide checks, and commit as `fix(agent): allow informational citation review issues` with `Co-Authored-By: Kimi <noreply@moonshot.cn>` as the final trailer.

- [x] **4.5 Resolve contradictory review verdicts from approvals and error issues**

Handle reviewer outputs with pass=true plus error issues, pass=false plus only info, missing approvals, and empty issues without treating them as infrastructure failures. Accept only when every citation is approved, no error issue exists, and format validation passes; return incomplete_review for missing approvals. Add adapter and dispatch regression tests, synchronize design/spec, run repository checks, and commit as `fix(agent): resolve citation review verdicts` with `Co-Authored-By: Kimi <noreply@moonshot.cn>` as the final trailer.

- [x] **4.6 Bound citation review output length without truncating verdicts**

Raise the default review output budget to 8192, cap it by the selected catalog entry, and reject finish_reason=length explicitly without parsing partial JSON. Add default, model-ceiling, and truncation regression tests; synchronize design/spec/example config; run repository checks; and commit as `fix(agent): raise citation review output budget` with `Co-Authored-By: Kimi <noreply@moonshot.cn>` as the final trailer.

### 4.7 Harden draft degradation and continuation terminal paths

- [x] **4.7.1 Add CR-01 through CR-04 and P2CITE-001 regressions**

Cover entity-encoded dangerous schemes and userinfo, malformed table rows, contradictory approval/error verdicts on the fifth draft, citation terminal outcomes in length continuation, and control events that must not release unreviewed preambles.

- [x] **4.7.2 Apply the scoped review fixes**

Decode Markdown character references before target validation and normalization; preserve complete malformed spans during degradation; remove links with blocking error issues from the degraded approval set; stop length continuation on citation terminal outcomes; pass control events through without releasing pending token/reasoning output.

- [x] **4.7.3 Run repository checks and commit**

Run focused agent tests, `make test`, `make lint`, strict OpenSpec validation, and `git diff --check`; inspect the scoped diff and commit as `fix(agent): harden citation terminal handling` with `Co-Authored-By: Claude Code <noreply@anthropic.com>` as the final trailer.

### 4.8 Resolve second-round CR-01/CR-03 and new CR-05 findings

- [x] **4.8.1 Add normalization-stability and excerpt regressions**

Reparse every accepted target to prove byte-stable normalization, cover double-encoded scheme/userinfo and the valid no-semicolon `&not=0` query parameter, and table-test fifth-draft blocking errors located by LinkID or unique excerpt.

- [x] **4.8.2 Apply the scoped follow-up fixes**

Decode only semicolon-terminated CommonMark character references exactly once, escape `&` as `&amp;` when regenerating targets, and revoke degraded approvals for citation spans overlapping a blocking excerpt.

- [x] **4.8.3 Run repository checks and commit**

Run focused agent tests, `make test`, `make lint`, strict OpenSpec validation, and `git diff --check`; inspect the scoped diff and commit as `fix(agent): resolve citation review follow-ups` with `Co-Authored-By: Claude Code <noreply@anthropic.com>` as the final trailer.

### 4.9 Resolve second-round CR-05 entity-prefix decoding

- [x] **4.9.1 Add exact-name entity regressions**

Cover unknown `&notit;` and `&copycat;` names whose prefixes are valid entities, contrast them with complete `&notin;`, and retain the reparse-stability assertions.

- [x] **4.9.2 Require full HTML5 entity-name matches**

Use the pinned Goldmark HTML5 entity lookup for named references, preserve unknown names literally, and keep standard numeric-reference decoding and output `&` escaping unchanged.

- [x] **4.9.3 Run repository checks and commit**

Run focused agent tests, `make test`, `make lint`, strict OpenSpec validation, and `git diff --check`; inspect the scoped diff and commit as `fix(agent): match citation entities exactly` with `Co-Authored-By: Claude Code <noreply@anthropic.com>` as the final trailer.
