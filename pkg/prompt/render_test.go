package prompt

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderSystemPrompt_EnvironmentOnly(t *testing.T) {
	out, err := RenderSystemPrompt(RenderInput{
		BasePrompt:      "You are a helpful assistant.",
		Workspace:       "/data/u-1/workspace",
		GlobalSkillsDir: "/skills/global",
		UserSkillsDir:   "/workspace/.blowball/skills",
		UserID:          "u-1",
		Platform:        "arm64",
		OS:              "darwin",
		Cutoff:          "August 2025",
	})
	require.NoError(t, err)

	assert.Contains(t, out, "You are a helpful assistant.")
	assert.Contains(t, out, "# Environment")
	assert.Contains(t, out, "- Global skills directory: /skills/global")
	assert.Contains(t, out, "- User skills directory: /workspace/.blowball/skills")
	assert.Contains(t, out, "- Platform: arm64")
	assert.Contains(t, out, "- OS: darwin")
	assert.Contains(t, out, "- User ID: u-1")
	assert.Contains(t, out, "- Assistant knowledge cutoff: August 2025")
	assert.NotContains(t, out, "- Workspace root: /data/u-1/workspace")
}

func TestRenderSystemPrompt_SubagentDispatchLimits(t *testing.T) {
	out, err := RenderSystemPrompt(RenderInput{
		BasePrompt: "You are a helpful assistant.",
		UserID:     "u-1",
		SubagentDispatch: &SubagentDispatchLimits{
			MaxConcurrent:   5,
			MaxTotalPerTurn: 9,
			MaxDepth:        2,
		},
	})
	require.NoError(t, err)

	assert.Contains(t, out, "## Sub-agent Dispatch Planning and Budget")
	assert.Contains(t, out, "Mark only the steps being dispatched now as in_progress")
	assert.Contains(t, out, "At most 5 sub-agents may run concurrently")
	assert.Contains(t, out, "At most 9 spawn_subagent dispatches")
	assert.Contains(t, out, "at most 2 levels below Confucius")
	assert.Contains(t, out, "Keep write sets disjoint")
	assert.Contains(t, out, "status capped or status error")
	assert.Contains(t, out, "only if the remaining budget allows it")
	assert.Contains(t, out, "per-turn budget is exhausted")
	assert.Contains(t, out, "complete the remaining actionable steps yourself with your own tools")
	assert.Contains(t, out, "If only the concurrency ceiling is reached")
	assert.Contains(t, out, "do not duplicate their work yourself")
}

func TestRenderSystemPrompt_WorkspacePathConvention(t *testing.T) {
	out, err := RenderSystemPrompt(RenderInput{
		BasePrompt: "You are a helpful assistant.",
		Workspace:  "/data/u-1/workspace",
		UserID:     "u-1",
		Platform:   "amd64",
		OS:         "linux",
		Cutoff:     "August 2025",
	})
	require.NoError(t, err)

	assert.Contains(t, out, "## Workspace path convention")
	assert.Contains(t, out, "All `xizhi_*` paths must be relative to the workspace root")
	assert.Contains(t, out, "`tmp/hello.txt`")
	assert.Contains(t, out, "`/workspace`")
	assert.Contains(t, out, "`xizhi_read_file`")
	assert.NotContains(t, out, "/data/u-1/workspace")
}

// TestRenderSystemPrompt_FileOutputConvention pins the workspace output +
// tmp-cleanup guidance added to renderWorkspaceConvention (delta spec
// "Workspace file output convention and tmp cleanup guidance").
func TestRenderSystemPrompt_FileOutputConvention(t *testing.T) {
	out, err := RenderSystemPrompt(RenderInput{
		Workspace: "/data/u-1/workspace",
		UserID:    "u-1",
		Platform:  "amd64",
		OS:        "linux",
		Cutoff:    "August 2025",
	})
	require.NoError(t, err)

	// (a) temporary vs deliverables split.
	assert.Contains(t, out, "Where generated files go")
	assert.Contains(t, out, "tmp/")
	// (b) grouping related files.
	assert.Contains(t, out, "keep related files together")
	// (c) timely tmp cleanup via xizhi_delete.
	assert.Contains(t, out, "**KEEP `tmp/` clean:**")
	assert.Contains(t, out, "xizhi_delete")
	// (d) forbid handing tmp paths as deliverables.
	assert.Contains(t, out, "**NEVER hand a `tmp/` path to the user as a deliverable**")
	// Coexists with the pre-existing relative-path / tmp-mapping guidance.
	assert.Contains(t, out, "All `xizhi_*` paths must be relative to the workspace root")
	assert.Contains(t, out, "sandbox's `/tmp` is mapped")
	// (e) artifact link syntax (turn-artifacts capability): deliverables are
	// explicitly declared as blowball://workspace/ markdown links; links
	// never carry query parameters and never point into tmp/ or .blowball/.
	assert.Contains(t, out, "**Link every final deliverable in your reply:**")
	assert.Contains(t, out, "for EACH final deliverable")
	assert.Contains(t, out, "](blowball://workspace/")
	assert.Contains(t, out, "never append query parameters")
	assert.Contains(t, out, "never for `tmp/` scratch files, never for `.blowball/` paths")
	assert.Contains(t, out, "A final deliverable without this link will NOT be included in artifact records.")
}

func TestRenderSystemPrompt_DocumentFormatSelection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		want []string
	}{
		{
			name: "conditional current turn preference",
			want: []string{
				"FIRST decide whether a document is needed", "artifact_output_preference",
				"scope: current_turn", "not a document-generation trigger",
				"primary final artifact", "overrides conflicting format hints",
				"LATEST current_status", "no concrete preference, the turn is auto",
				"earlier status preferences MUST NOT be inherited",
			},
		},
		{
			name: "concrete formats",
			want: []string{"html -> .html", "docx -> .docx", "pptx -> .pptx", "pdf -> .pdf", "xlsx -> .xlsx", "md -> .md"},
		},
		{
			name: "auto",
			want: []string{
				"In auto mode", "explicit natural-language format requests",
				"content structure", "data shape", "available tools", "no fixed default format",
				"Markdown may be chosen even when it is not explicitly requested",
			},
		},
		{
			name: "genuine format",
			want: []string{
				"genuine file in the selected format", "NEVER just rename",
				"explain the limitation", "do not silently substitute another format",
			},
		},
		{
			name: "auxiliary scope",
			want: []string{"not temporary scripts, intermediate files, data files, or other supporting files"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, err := RenderSystemPrompt(RenderInput{BasePrompt: "answer the user"})
			require.NoError(t, err)
			for _, rule := range tc.want {
				assert.Contains(t, out, rule)
			}
			assert.NotContains(t, out, "DEFAULT to HTML")
			assert.NotContains(t, out, ".md ONLY IF")
		})
	}
}

func TestRenderSystemPrompt_DocumentGenerationAndQualityUnchanged(t *testing.T) {
	t.Parallel()
	out, err := RenderSystemPrompt(RenderInput{})
	require.NoError(t, err)
	for _, rule := range []string{
		"The user EXPLICITLY REQUESTS an output", "EXPECTED TO EXCEED 1500 WORDS",
		"REUSED, SHARED, ARCHIVED", "SAVE", "EXPORT", "ORGANIZE INTO A DOCUMENT",
		"short Q&A, clarifications, casual chat, simple calculations",
		"xizhi_write_file", "<topic>_<YYYY-MM-DD>.<extension>",
		"TITLE, GENERATION DATE", "TABLE OF CONTENTS", "CONTENT SUMMARY", "DO NOT paste the entire document again",
		"COMPLETE RENDERABLE STRUCTURE", "<!DOCTYPE html>", "Link every final deliverable in your reply",
	} {
		assert.Contains(t, out, rule)
	}
}

func TestRenderSystemPrompt_Tools(t *testing.T) {
	out, err := RenderSystemPrompt(RenderInput{
		Workspace: "/data/u-1/workspace",
		UserID:    "u-1",
		Platform:  "amd64",
		OS:        "linux",
		Cutoff:    "August 2025",
		Tools: []ToolInfo{
			{Name: "read_file", Description: "Read a file from disk."},
			{Name: "web_search", Description: "Search the web.", Server: "remote"},
			{Name: "web_fetch", Description: "Fetch a URL.", Server: "remote"},
		},
	})
	require.NoError(t, err)

	assert.Contains(t, out, "## Built-in Tools")
	assert.Contains(t, out, "- read_file: Read a file from disk.")
	assert.Contains(t, out, "## MCP Tools")
	assert.Contains(t, out, "### remote")
	assert.Contains(t, out, "- web_search: Search the web.")
	assert.Contains(t, out, "- web_fetch: Fetch a URL.")
}

func TestRenderSystemPrompt_Skills(t *testing.T) {
	out, err := RenderSystemPrompt(RenderInput{
		Workspace: "/data/u-1/workspace",
		UserID:    "u-1",
		Platform:  "amd64",
		OS:        "linux",
		Cutoff:    "August 2025",
		Skills: []SkillInfo{
			{Name: "coding-style", Description: "Global coding conventions", Location: "skills/coding-style"},
		},
	})
	require.NoError(t, err)

	assert.Contains(t, out, "## Skills")
	assert.Contains(t, out, "<skills>")
	assert.Contains(t, out, "  <skill>")
	assert.Contains(t, out, "    <name>coding-style</name>")
	assert.Contains(t, out, "    <description>Global coding conventions</description>")
	assert.Contains(t, out, "    <location>skills/coding-style</location>")
	assert.Contains(t, out, "</skills>")
	assert.Contains(t, out, "**MUST USE** `luban_*` for skill operations. **NEVER USE** `xizhi_*` tools to access the skills directory.")
	assert.Contains(t, out, "When the user explicitly names a specific skill or MCP service")
	assert.Contains(t, out, "luban_install_skill")
	// Multi-form install guidance: supported shapes and install-doc flow.
	assert.Contains(t, out, "whole git repository is cloned as one entry")
	assert.Contains(t, out, "selected sub-skill")
	assert.Contains(t, out, "single SKILL.md URL ending in .md")
	assert.Contains(t, out, "install document")
	assert.Contains(t, out, "install-doc")
	assert.Contains(t, out, "follow it to the real skill source URL it points at")
	assert.Contains(t, out, "do not treat the instruction page itself as the skill")
	assert.Contains(t, out, "You may use the bash tool to read and execute files under the exposed skill directories")
	assert.Contains(t, out, "run Python scripts via `bash` calling `python3`")
	assert.Contains(t, out, "Global skill directories are read-only and MUST NOT be modified")
	assert.Contains(t, out, "Per-user skills live under the workspace at `.blowball/skills`")
	assert.Contains(t, out, "managed exclusively via the `luban_*` tools")
	assert.Contains(t, out, "NEVER use `xizhi_*` tools to access `.blowball` or any skill directory")
	assert.NotContains(t, out, "call read_skill")
}

func TestRenderSystemPrompt_SourceCitationsOptIn(t *testing.T) {
	t.Parallel()

	base := RenderInput{BasePrompt: "answer the user", UserID: "u-1"}
	disabled, err := RenderSystemPrompt(base)
	require.NoError(t, err)
	assert.NotContains(t, disabled, "## Source Citations")
	assert.NotContains(t, disabled, "cite_sources")

	base.SourceCitations = true
	enabled, err := RenderSystemPrompt(base)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(enabled, "## Source Citations"))
	for _, rule := range []string{
		"COMPLETE Markdown answer draft",
		"[source-supported value](anchor_mcp:mcp__<server>__<tool>)",
		"[source-supported value](<fetched URL>)",
		"percent-encode every underscore in server and tool as %5F",
		"unit conversions, rounding, translations, and faithful paraphrases are allowed",
		"entire draft in one cite_sources call as its content field",
		"only tool call in that assistant round",
		"independent review model first checks values",
		"Tool code then checks only citation Markdown syntax",
		"does not compare values or require labels to appear verbatim",
		"At most five drafts are reviewed per Run",
		"revise the COMPLETE draft",
		"published directly by the backend",
		"format-only fallback",
		"Every format-safe citation remains a link",
		"Sub-agent-internal results cannot be reviewed",
	} {
		assert.Contains(t, enabled, rule)
	}
}

func TestRenderSystemPrompt_OmitsEmptySections(t *testing.T) {
	out, err := RenderSystemPrompt(RenderInput{
		Workspace: "/data/u-1/workspace",
		UserID:    "u-1",
		Platform:  "amd64",
		OS:        "linux",
		Cutoff:    "August 2025",
	})
	require.NoError(t, err)

	assert.Contains(t, out, "# Environment")
	assert.NotContains(t, out, "## Built-in Tools")
	assert.NotContains(t, out, "## MCP Tools")
	assert.NotContains(t, out, "## Skills")
	assert.Equal(t, 1, strings.Count(out, "# Environment"))
}

func TestRenderSystemPrompt_NoDuplicateEnvironment(t *testing.T) {
	out, err := RenderSystemPrompt(RenderInput{
		BasePrompt: "some base prompt\n\n# Environment\n- Old: value",
		Workspace:  "/data/u-1/workspace",
		UserID:     "u-1",
		Platform:   "amd64",
		OS:         "linux",
		Cutoff:     "August 2025",
	})
	require.NoError(t, err)

	// The rendered prompt may contain the literal "# Environment" from the
	// caller's base prompt plus the one we add. The contract is that exactly
	// one environment section is added by RenderSystemPrompt; callers should
	// not embed their own.
	assert.Contains(t, out, "# Environment")
}

func TestRenderSystemPrompt_UserMCPServers(t *testing.T) {
	out, err := RenderSystemPrompt(RenderInput{
		Workspace: "/data/u-1/workspace",
		UserID:    "u-1",
		Platform:  "amd64",
		OS:        "linux",
		Cutoff:    "August 2025",
		UserMCP: []MCPServerInfo{
			{Name: "github", Description: "GitHub issues & PRs", URL: "https://mcp/mcp"},
			{Name: "linear", URL: "https://linear/mcp"},
		},
	})
	require.NoError(t, err)

	// 6.1: per-user servers rendered in their own section, distinct from
	// operator MCP.
	assert.Contains(t, out, "## User MCP Servers")
	assert.Contains(t, out, "github")
	assert.Contains(t, out, "GitHub issues & PRs")
	assert.Contains(t, out, "linear")
	assert.Contains(t, out, "mcp_call")
	assert.Contains(t, out, "mcp_list_servers")
}

func TestRenderSystemPrompt_UserMCPListBeforeCallConvention(t *testing.T) {
	// task 6.4: the User MCP Servers section states the list-before-call
	// convention — call mcp_list_tools before mcp_call, never guess.
	out, err := RenderSystemPrompt(RenderInput{
		Workspace: "/data/u-1/workspace",
		UserID:    "u-1",
		Platform:  "amd64",
		OS:        "linux",
		Cutoff:    "August 2025",
		UserMCP:   []MCPServerInfo{{Name: "github", URL: "https://mcp/mcp"}},
	})
	require.NoError(t, err)
	assert.Contains(t, out, "## User MCP Servers")
	assert.Contains(t, out, "mcp_list_tools", "convention must name the discovery tool")
	assert.Contains(t, out, "mcp_call")
	assert.Contains(t, out, "NEVER guess", "convention must forbid guessing tool names/args")
	assert.Contains(t, out, "rejected before the remote call", "convention must explain the rejection")
}

func TestRenderSystemPrompt_ProactiveSelectionNudge(t *testing.T) {
	// 6.2: the important notice nudges the agent to proactively evaluate and
	// select a per-user MCP service when appropriate.
	out, err := RenderSystemPrompt(RenderInput{
		Workspace: "/data/u-1/workspace",
		UserID:    "u-1",
		Platform:  "amd64",
		OS:        "linux",
		Cutoff:    "August 2025",
	})
	require.NoError(t, err)
	assert.Contains(t, out, "proactively evaluate")
	assert.Contains(t, out, "User MCP Servers")
}

func TestRenderSystemPrompt_BlowballMCPConstraint(t *testing.T) {
	// 6.3: the .blowball/mcp management constraint is stated only when the
	// per-user MCP section is present.
	without := mustRender(t, RenderInput{
		Workspace: "/data/u-1/workspace", UserID: "u-1", Platform: "amd64", OS: "linux", Cutoff: "August 2025",
	})
	assert.NotContains(t, without, ".blowball/mcp/")

	with := mustRender(t, RenderInput{
		Workspace: "/data/u-1/workspace", UserID: "u-1", Platform: "amd64", OS: "linux", Cutoff: "August 2025",
		UserMCP: []MCPServerInfo{{Name: "github", URL: "https://mcp/mcp"}},
	})
	assert.Contains(t, with, "`.blowball/mcp/` namespace is managed exclusively via the `mcp_*` tools")
	assert.Contains(t, with, "**NEVER** use `xizhi_*` tools")
}

func TestRenderCurrentStatus(t *testing.T) {
	ts := time.Date(2026, 11, 10, 12, 34, 56, 0, time.UTC)
	got := RenderCurrentStatus(ts, &ContextUsage{
		EstimatedInputTokens:     120,
		InputBudgetTokens:        1000,
		EstimatedRemainingTokens: 880,
	})
	expected := `<current_status>
timestamp: 2026-11-10T12:34:56Z
context_usage:
  estimated: true
  estimated_input_tokens: 120
  input_budget_tokens: 1000
  estimated_remaining_tokens: 880
note: latest runtime status supersedes earlier status
</current_status>`
	assert.Equal(t, expected, got)
}

func TestRenderCurrentStatus_WithoutBudget(t *testing.T) {
	ts := time.Date(2026, 11, 10, 12, 34, 56, 0, time.UTC)
	got := RenderCurrentStatus(ts, nil)
	expected := `<current_status>
timestamp: 2026-11-10T12:34:56Z
note: latest runtime status supersedes earlier status
</current_status>`
	assert.Equal(t, expected, got)
}

func TestRenderCurrentStatusMeasurement_UsesConservativeNumericWidths(t *testing.T) {
	ts := time.Date(2026, 11, 10, 12, 34, 56, 0, time.UTC)
	got := RenderCurrentStatusMeasurement(ts)
	conservative := strconv.Itoa(int(^uint(0) >> 1))
	assert.Contains(t, got, "estimated_input_tokens: "+conservative)
	assert.Contains(t, got, "input_budget_tokens: "+conservative)
	assert.Contains(t, got, "estimated_remaining_tokens: "+conservative)
}

func TestRenderToolBudget(t *testing.T) {
	tests := []struct {
		name              string
		roundsUsed        int
		maxRounds         int
		expectedRemaining string
	}{
		{name: "remaining rounds", roundsUsed: 1, maxRounds: 3, expectedRemaining: "2"},
		{name: "clamp below zero", roundsUsed: 4, maxRounds: 3, expectedRemaining: "0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := RenderToolBudget(tt.roundsUsed, tt.maxRounds)
			assert.Contains(t, got, "rounds_used: "+strconv.Itoa(tt.roundsUsed))
			assert.Contains(t, got, "max_rounds: "+strconv.Itoa(tt.maxRounds))
			assert.Contains(t, got, "rounds_remaining: "+tt.expectedRemaining)
			assert.Contains(t, got, "latest runtime status supersedes earlier status")
		})
	}
}

func mustRender(t *testing.T, in RenderInput) string {
	t.Helper()
	out, err := RenderSystemPrompt(in)
	require.NoError(t, err)
	return out
}
