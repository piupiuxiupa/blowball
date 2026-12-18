# Improve cite_sources Coverage Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Preserve complete answers while maximizing verified citation coverage through per-item validation, reuse of successful citations after withdrawal, and one bounded final-adoption correction.

**Architecture:** Keep candidate input and source-resolution rules unchanged, but return independent candidate outcomes in `citations + errors`. Maintain a concurrency-safe, Run-local set of canonical successful citations, reuse it in withdrawal/correction instructions, and add one terminal-loop correction without directly rewriting response text.

**Tech Stack:** Go 1.26, standard `encoding/json`, `sync`, `strings`, `testing`, Testify, OpenSpec.

**Spec:** `openspec/changes/improve-cite-sources-coverage/design.md`; `openspec/specs/result-provenance/spec.md`

## Global Constraints

- Always return a complete answer; never omit data merely because validation failed or the tool was withdrawn.
- Only deterministic exact-containment validation may produce a verified link; no global numeric replacement or invented links.
- Keep top-level JSON/schema failures atomic, the 20-item input cap, existing failure-round budget, internal persistence, and per-Run isolation.
- Finish each task's implementation and test code before running its tests; do not alternate fragments and test runs.
- Keep unrelated session-audit working-tree changes out of every commit.

## Review Focus

- Mixed valid/invalid candidates: valid links must survive and error indexes must identify original 1-based positions; covered by Task 1 dispatch tests.
- All candidates invalid versus invalid top-level JSON: the former returns structured item errors, the latter remains a whole-call error; covered by Task 1 tests.
- Duplicate values from different sources: an existing verified link for the same content must not trigger a correction that misattributes another source; covered by Task 2 adoption tests.
- Withdrawal and compaction: the latest instruction must require complete output and reuse of verified Markdown; covered by existing withdrawal/overflow tests updated in Task 2.
- Repeated bad final answers: at most one correction is appended and the second answer terminates normally; covered by Task 2 loop tests.

---

### Task 1: Return per-item citation validation results

**Files:**
- Modify: `pkg/agent/provenance.go`
- Test: `pkg/agent/provenance_test.go`
- Test: `pkg/agent/provenance_optional_test.go`

**Interfaces:**
- Produces `citationItemError{Index int, Error string}` with JSON fields `index`, `error`.
- Produces `citationBatchResult{Citations []provenanceCitationResult, Errors []citationItemError}` with JSON fields `citations`, `errors,omitempty`.
- Changes `parseCiteSourcesArgs` to return parsed requests, candidate errors, and a fatal top-level error. Each internal request retains its original 1-based position.
- Changes `buildCiteSourcesResult` to return the batch result; `dispatchCiteSourcesCall` marshals it and marks results containing any item error as failed without discarding successful citations.

- [x] **Step 1: Add focused tests for partial outcomes**

Add `TestDispatchCiteSources_PartialSuccess` with one valid, one ambiguous, and one label-mismatch candidate. Assert one canonical citation, error indexes 2 and 3, ordered output, and `isError=true`. Add all-invalid and fatal-top-level cases. Update old candidate-invalid tests that currently expect the whole batch to fail.

- [x] **Step 2: Implement independent candidate processing**

Keep strict decoding and top-level 1–20 validation fatal. Parse, resolve, and render each candidate independently; collect successful citations and positional errors without echoing new label/URL/source fields. Ensure `citations` is always an array, including when empty.

- [x] **Step 3: Run Task 1 verification**

Run `go test ./pkg/agent/ -run 'Test(DispatchCiteSources|ParseCiteSourcesArgs|CiteSources|SourceLedger)'`.
Expected: PASS; all previous all-success, source-identity, escaping, and redaction tests remain green.

### Task 2: Reuse verified citations and bound final correction

**Files:**
- Create: `pkg/agent/provenance_feedback.go`
- Test: `pkg/agent/provenance_feedback_test.go`
- Modify: `pkg/agent/confucius.go`
- Modify: `pkg/agent/provenance.go`
- Test: `pkg/agent/provenance_test.go`

**Interfaces:**
- Consumes `citationBatchResult.Citations` from Task 1.
- Adds Run-local, mutex-protected verified-citation storage on `Confucius`, reset at `Run` start and deduplicated by `content + markdown + tool_call_id`.
- Adds a withdrawal-instruction renderer that includes the verified snapshot and a pure missing-adoption selector for terminal answers.

- [x] **Step 1: Add verified-collection and adoption tests**

Test concurrent-safe recording/deduplication through the public-to-package methods. Table-test adoption detection for: plain verified content (missing), canonical Markdown already used (satisfied), content absent (ignored), and duplicate content with one valid source already linked (satisfied without selecting another source).

- [x] **Step 2: Implement verified storage and withdrawal semantics**

Record every successful item, including partial successes. Replace “answer without new citation links” in both withdrawal paths with mandatory complete output and applicable verified-Markdown reuse; unverified values may remain plain, invented links remain forbidden. Include the successful snapshot in the hidden withdrawal instruction and retain live-overlay/sessionlog behavior.

- [x] **Step 3: Add one terminal adoption correction**

When a natural non-tool answer contains a verified value but none of that value's verified Markdown, append one hidden correction containing the missed results. Require a complete revised answer and applicable link reuse. Permit only one correction per Run, preserve the artifact gate, and never rewrite `finalContent` directly. Exercise both empty-response and ordinary terminal branches if the implementation shares no helper path.

- [x] **Step 4: Add loop-level regression tests**

Reproduce the incident: a source and successful citation followed by three failed rounds must leave a latest instruction requiring complete output and the verified link. Script a plain-text final answer containing that value, then assert one correction request and adoption in the revised answer. A second plain answer must terminate without another correction. Update existing withdrawal tests that reference the old constant.

- [x] **Step 5: Run Task 2 verification**

Run `go test ./pkg/agent/ -run 'Test(Confucius_CiteSources|Confucius_Citation|VerifiedCitation|MissingCitation|DispatchCiteSources)'`.
Expected: PASS, including withdrawal, compaction, length-continuation, and one-correction cases.

### Task 3: Align prompts and the OpenSpec contract

**Files:**
- Modify: `pkg/prompt/source_citations.go`
- Modify: `pkg/agent/provenance.go`
- Test: `pkg/prompt/render_test.go`
- Test: `pkg/agent/provenance_test.go`
- Modify: `openspec/specs/result-provenance/spec.md` only through the change delta until archive/sync
- Create: `openspec/changes/improve-cite-sources-coverage/specs/result-provenance/spec.md`

**Interfaces:**
- Consumes the `citations + errors` result and complete-output/reuse/correction behavior from Tasks 1–2.
- Preserves existing tool names, candidate schema fields, and source identity rules.

- [x] **Step 1: Update prompt assertions and text**

Require best-effort coverage of all source-derived numbers used in the answer, parallel batches of at most 20, retries limited to `errors[]` indexes, complete output after failure/withdrawal, and mandatory reuse of applicable verified Markdown. Explicitly allow unverified values as plain text while forbidding invented links. Replace the old “invalid item rejects the whole call” schema description.

- [x] **Step 2: Write the result-provenance delta**

Modify the candidate-result, final-answer, and withdrawal requirements. Include scenarios for mixed success, all-invalid candidates, fatal top-level input, failed-item-only retry, complete output after withdrawal, verified-link reuse, and at most one final correction. Preserve exact containment, ambiguity, security, persistence, and failure-budget invariants.

- [x] **Step 3: Run all repository gates after implementation and tests are complete**

Run `gofmt` on changed Go files, then:

```bash
go test ./pkg/agent/ ./pkg/prompt/
make test
make lint
openspec validate --all --strict --no-interactive
git diff --check
```

Expected: all exit 0. Do not run heavy concurrent loads during `make test`; rerun only the known timing-sensitive stream idle-watchdog test alone if it is the sole failure.

- [x] **Step 4: Inspect the scoped diff and commit once**

Confirm that only citation coverage files and this OpenSpec change are staged; leave session-audit changes untouched. Commit as `feat(agent): improve citation validation coverage` with `Co-Authored-By: Claude Code <noreply@anthropic.com>` as the final trailer. Report that real-model coverage still requires deployment verification.

### Task 4: Fix review findings P2CITE-001 and P2CITE-002

**Files:**
- Modify: `pkg/agent/confucius.go`, `pkg/agent/provenance_feedback.go`
- Test: `pkg/agent/provenance_test.go`, `pkg/agent/provenance_feedback_test.go`, `pkg/agent/artifact_format_test.go`
- Test: `test/integration/result_provenance_test.go`

- [x] **Step 1: Reproduce both review findings**

Assert raw SSE tokens and persisted messages contain only the revised citation answer. Script wrong artifact format plus missing citation adoption with one remaining round, covering aggregated and stream-only content branches.

- [x] **Step 2: Buffer correctable model-round output**

Buffer token/reasoning events before the shared Hub; release only after gates pass, discard rejected drafts, and disable late correction after output has already been released by an intermediate event. Keep artifact validation text complete while buffered.

- [x] **Step 3: Prioritize artifact correction**

Run the artifact gate before citation adoption correction in both natural terminal branches so best-effort citation work cannot consume the final hard-format correction round.

- [x] **Step 4: Run all review-fix gates**

Run affected agent tests, the real HTTP/SSE/persistence integration regression, `make test`, `make lint`, strict OpenSpec validation, and `git diff --check`.

- [x] **Step 5: Commit the review fixes**

Stage only the review-fix implementation, tests, and synchronized change artifacts. Commit as `fix(agent): bound citation correction output` with the required attribution trailer.
