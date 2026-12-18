# Refactor cite_sources Review Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Use best-effort full-draft review within the reviewer’s token budget, then publish either the accepted draft or its latest format-safe version without removing existing citations for semantic review failures.

**Architecture:** Keep opt-in/root-only visibility and the current-Run source ledger. Estimate the actual reviewer request against its model-specific token budget before calling it; always run format validation, preserve every format-safe citation independently of approval verdicts, and integrate accepted/format-only terminal outcomes with streaming, artifact gates, persistence, and history replay.

**Tech Stack:** Go 1.26, existing LLMClient/model catalog and conservative request estimator, structured JSON, Markdown positional parsing, Testify/fakes, OpenSpec.

**Spec:** `openspec/changes/refactor-cite-sources-review/design.md`; `openspec/changes/refactor-cite-sources-review/specs/result-provenance/spec.md`

## Global Constraints

- Review model first when available, format code second always; code never performs numeric, verbatim-containment, source-existence, or tool_call_id provenance checks.
- Never remove a format-safe citation because of missing approval, semantic errors, reviewer failure, or context overflow; only neutralize individually unsafe/malformed spans while preserving answer text and data.
- Default `max_evidence_bytes` to 0 (disabled); explicit positive values remain a pre-request override. Derive the reviewer input budget from `max_context_tokens - max_output_tokens - 4096`.
- No new HTTP fields, database tables, SSE event types, sub-agent/scheduled support, or network/tool access by the reviewer.
- Write all implementation and test code for the current task before running its tests; do not alternate individual fragments and test runs.
- Keep the completed `improve-cite-sources-coverage` artifacts intact until their ordered archive/sync step; do not overwrite them with this new delta.

## Review Focus

- Evidence that fits the reviewer’s context must be sent even when larger than 512KiB; an over-budget request must not call the reviewer and must publish `format_only`.
- Reviewer failure and fifth-attempt semantic rejection must preserve all format-safe links and the latest draft content.
- Malformed or dangerous spans must be neutralized narrowly without deleting table columns, labels, or other answer data.
- Zero versus explicit positive `max_evidence_bytes` must produce distinct unlimited/limited behavior.
- Accepted and format-only terminal outcomes must not leak preambles, emit extra main-model calls, or bypass artifact format gates.
- Unset review effort resolves to `none`; invalid values and non-`none` effort on a `thinking:false` reviewer fail before any LLM call, while a `thinking:true` reviewer receives the exact configured value.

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

### Task 5: Replace fixed evidence bytes with reviewer token budgeting

**Files:**
- Modify: `pkg/config/citation_review.go`, `services/agent/config.example.yaml`
- Modify: `pkg/agent/citation_review.go`, `pkg/agent/provenance.go` only if dispatch needs a signature change
- Test: `pkg/config/cite_sources_review_test.go`, `pkg/agent/citation_review_test.go`, `pkg/agent/provenance_ledger_test.go`

**Interfaces:**
- Consumes: `EstimateRenderedRequest`, `NewRequestBudget`, reviewer `modelcatalog.Entry.MaxContextTokens` and the already capped `maxOutputTokens`.
- Produces: zero-valued `CitationReviewConfig.MaxEvidenceBytes` by default, optional positive byte override, and a pre-`StreamChat` context-budget error that routes to `format_only`.

- [x] **5.1 Add token-budget and configuration regressions**

Verify the default is unlimited by bytes, an explicit positive byte cap still rejects oversized evidence, evidence larger than 512KiB can be reviewed when the model budget fits, and a small reviewer context rejects before any LLM call. Include invalid budgets where output plus the 4096-token margin consumes the model window.

- [x] **5.2 Implement actual-request estimation**

Remove the nonzero default byte cap and guard both byte checks on `MaxEvidenceBytes > 0`. After constructing the review messages and output quota, estimate those exact messages plus the response-format JSON, using `max_context_tokens - max_output_tokens - 4096` when the model window is positive. Do not duplicate the system message in the estimate and do not call the LLM on overflow. Document zero/disabled and explicit override semantics in the example config.

- [x] **5.3 Run token-budget verification**

Run `go test ./pkg/config/ ./pkg/agent/ -run 'Test(CitationReview|SourceLedger|NewCitationReviewer)'`. Expected: PASS, including existing timeout, structured-verdict, draft-size, and output-truncation cases.

- [x] **5.4 Commit the token-budget change**

Commit as `feat(agent): budget citation reviews by tokens` with `Co-Authored-By: Claude Code <noreply@anthropic.com>` as the final trailer.

### Task 6: Publish format-only drafts without citation degradation

**Files:**
- Modify: `pkg/agent/provenance.go`, `pkg/agent/provenance_markdown.go`, `pkg/prompt/source_citations.go`
- Test: `pkg/agent/provenance_test.go`, `pkg/agent/provenance_markdown_test.go`, `pkg/agent/provenance_run_test.go`, `pkg/prompt/render_test.go`, `test/integration/result_provenance_test.go`

**Interfaces:**
- Produces `formatCitationDraftFallback(index citationDraftIndex, format citationFormatOutcome) string`, with no approval or review-availability parameter.
- Uses statuses `accepted` and `format_only`; only `retry` remains an error tool result. `format_only` publishes the latest draft and never consults `ApprovedLinkIDs` or issue locations when deciding whether to keep links.

- [x] **6.1 Add format-only publication regressions**

Cover fifth-attempt numeric/source rejection, immediate reviewer failure, and context overflow: every format-safe citation must survive with the latest labels and targets, status must be `format_only`, and the tool result must not be an error. Keep malformed-table preservation, dangerous-target neutralization, normalization idempotence, no-extra-main-call, preamble, artifact-gate, SSE, persistence, and history assertions.

- [x] **6.2 Implement approval-independent format fallback**

Replace `degradeCitationDraft` with `formatCitationDraftFallback`: preserve every link whose format result has no error, retain readable labels for parseable invalid links, and escape complete malformed spans. Remove approval-map construction and excerpt revocation from dispatch. Publish fallback content on the fifth attempt or any review error, set `status=format_only`, `remaining=0`, and `isError=false`; retain diagnostic `review_error` where applicable. Update Source Citations and the tool description to promise best-effort review plus format-only publication, not approval-gated unlinking.

- [x] **6.3 Run format-only verification**

Run `go test ./pkg/agent/ ./pkg/prompt/ ./test/integration/ -run 'Test.*(Citation|CiteSources|ResultProvenance)'`. Expected: PASS, with no fifth-attempt or reviewer-failure path converting valid citations to plain text.

- [x] **6.4 Commit the publication-semantics change**

Commit as `feat(agent): preserve citations through review fallback` with `Co-Authored-By: Claude Code <noreply@anthropic.com>` as the final trailer.

### Task 7: Synchronize the contract and run repository gates

**Files:**
- Modify: `openspec/changes/refactor-cite-sources-review/design.md`
- Modify: `openspec/changes/refactor-cite-sources-review/specs/result-provenance/spec.md`
- Modify: `openspec/changes/refactor-cite-sources-review/tasks.md`

- [x] **7.1 Rewrite the affected delta requirements**

Replace evidence-byte/degradation language with actual-request token budgeting and `accepted`/`format_only` semantics. Add scenarios for >512KiB evidence that fits, over-budget no-call fallback, fifth-attempt semantic rejection, reviewer failure, optional byte override, and format-only link preservation. Remove approval-dependent degradation and stale `degraded` statuses while retaining safety, streaming, persistence, and artifact invariants.

- [x] **7.2 Run document checks**

Run `openspec validate --all --strict --no-interactive` and `git diff --check`. Expected: all items pass and no stale normative degradation rule remains in the active delta.

- [x] **7.3 Run full repository verification**

Run `make test` and `make lint` sequentially without concurrent heavy loads. Expected: both exit 0; report any unrelated failure by name and verify it independently before claiming success.

- [x] **7.4 Inspect and commit the synchronized artifacts**

Verify only the approved design/spec/tasks and implementation/test files are included, then commit remaining documentation as `docs: align citation format-only fallback` with `Co-Authored-By: Claude Code <noreply@anthropic.com>` as the final trailer.

### Task 8: Configure citation review reasoning effort

**Files:**
- Modify: `pkg/config/citation_review.go`, `pkg/agent/citation_review.go`, `services/agent/config.example.yaml`
- Test: `pkg/config/cite_sources_review_test.go`, `pkg/agent/citation_review_test.go`
- Modify: `openspec/changes/refactor-cite-sources-review/proposal.md`, `design.md`, `specs/result-provenance/spec.md`, `tasks.md`

**Interfaces:**
- Produces `CitationReviewConfig.ReasoningEffort string` with YAML key `reasoning_effort` and default `DefaultCitationReviewReasoningEffort = "none"`.
- `NewCitationReviewer` validates `none | low | medium | high | xhigh | max` and rejects non-`none` effort with a `thinking:false` catalog entry; `Review` sends the resolved value only for `thinking:true` entries.

- [x] **8.1 Add reasoning-effort regression tests**

Cover config defaulting and YAML parsing, default `none` and explicit `high` on a thinking reviewer, invalid values, and non-`none` effort on a non-thinking reviewer. Assert constructor failures are explicit and no LLM request is made.

- [x] **8.2 Implement configuration, validation, request propagation, and example documentation**

Add the focused config field and default, validate at reviewer construction, replace the hardcoded request effort with the resolved config, and document the YAML key. Keep turn-level effort and all other sidecars unchanged. Write all implementation and test code before running tests, per repository policy.

- [x] **8.3 Run focused verification**

Run `gofmt` on changed Go files and `go test ./pkg/config/ ./pkg/agent/`. Expected: both packages pass, including existing citation-review limits, truncation, and verdict tests.

- [x] **8.4 Run repository and specification gates**

Run `make test`, `make lint`, `openspec validate --all --strict --no-interactive`, and `git diff --check` sequentially without concurrent heavy loads. Expected: all exit 0.

- [x] **8.5 Inspect and commit the scoped change**

Verify only citation-review configuration/adapter code, focused tests, example configuration, and this active change are included. Commit as `feat(agent): configure citation review effort` with `Co-Authored-By: Claude Code <noreply@anthropic.com>` as the final trailer.

### Task 9: Harden citation review preflight (P2CR-06, P2CR-07)

**Files:**
- Modify: `pkg/agent/context_budget.go`, `pkg/agent/citation_review.go`
- Test: `pkg/agent/context_budget_test.go`, `pkg/agent/citation_review_test.go`
- Modify: `openspec/changes/refactor-cite-sources-review/design.md`, `specs/result-provenance/spec.md`, `tasks.md`

**Interfaces:**
- Produces `estimateContextJSONContent(string) int`, charging valid structured request JSON at 2 non-CJK runes/token and 1 CJK rune/token without changing the shared prose/tool estimators.
- When `MaxEvidenceBytes == 0`, `reviewEvidence` and `Review` perform no independent evidence JSON encoding; only the complete request is marshaled.

- [x] **9.1 Add dense-budget regressions and an evidence-preflight allocation benchmark**

Pin the 2-rune numeric estimate, reproduce 9 × 98KiB isolated-digit evidence against a 387712-token input budget, and assert rejection before any LLM call. Add a 96 × 100KiB benchmark comparing unlimited evidence with explicit-byte-cap rejection. Preserve the existing >512KiB ordinary-evidence acceptance case.

- [x] **9.2 Implement scoped dense estimation and eliminate unconditional evidence encodings**

Re-rate only the citation-review user JSON while retaining existing request overhead. Guard both independent evidence marshals on a positive byte cap and keep actual request encoding unchanged. Do not add a tokenizer dependency or change main-turn estimation. Write all implementation and test code before running tests, per repository policy.

- [x] **9.3 Run focused tests and the allocation benchmark**

Run `gofmt` on changed Go files, `go test ./pkg/agent/ ./pkg/config/`, and `go test ./pkg/agent/ -run "^$" -bench BenchmarkCitationReviewerEvidencePreflight -benchmem -benchtime=3x`. Expected: tests pass; the benchmark records allocations for both paths and no benchmark performs an LLM call.

- [x] **9.4 Run repository and specification gates**

Run `make test`, `make lint`, `openspec validate --all --strict --no-interactive`, and `git diff --check` sequentially without concurrent heavy loads. Expected: all exit 0.

- [x] **9.5 Inspect and commit the scoped preflight change**

Verify only citation-review preflight code, focused tests/benchmark, and this active change are included. Commit as `fix(agent): harden citation review preflight` with `Co-Authored-By: Kimi <noreply@moonshot.cn>` as the final trailer.

### Task 10: Resolve CR-06 round 2 numeric-punctuation underestimation

**Files:**
- Modify: `pkg/agent/context_budget.go`
- Test: `pkg/agent/context_budget_test.go`, `pkg/agent/citation_review_test.go`
- Modify: `openspec/changes/refactor-cite-sources-review/design.md`, `specs/result-provenance/spec.md`, `tasks.md`

**Interfaces:**
- `estimateContextJSONContent(string) int` charges CJK runes, digits, Unicode punctuation, and Unicode symbols at 1 rune/token; all other non-CJK runes remain at 2 runes/token.

- [x] **10.1 Add CR-06 round 2 regressions**

Retain the 9 × 98KiB case and add 6 × 98000-byte repeated `7,` evidence against the 387712-token budget. Assert both reject before any LLM call. Pin digit/punctuation/symbol and ordinary-letter estimates without adding a tokenizer dependency.

- [x] **10.2 Implement character-class dense estimation**

Replace the flat non-CJK divisor in the citation-review-only estimator with per-rune classes: CJK, digits, Unicode punctuation, and Unicode symbols cost 1; other non-CJK runes cost 1/2. Keep the shared prose/tool estimators and production request encoding unchanged. Write all implementation and test code before running tests.

- [x] **10.3 Run focused verification**

Run `gofmt` on changed Go files, `go test ./pkg/agent/ ./pkg/config/`, and the existing citation-review preflight benchmark. Expected: tests pass and no benchmark invokes an LLM.

- [x] **10.4 Run repository and specification gates**

Run `make test`, `make lint`, `openspec validate --all --strict --no-interactive`, and `git diff --check` sequentially without concurrent heavy loads. Expected: all exit 0.

- [x] **10.5 Inspect and commit the scoped CR-06 round 2 fix**

Commit as `fix(agent): charge dense citation runes conservatively` with `Co-Authored-By: Kimi <noreply@moonshot.cn>` as the final trailer. Preserve the CR-06 issue identity and round history; do not reset its counter.
