package agent

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCitationDraftIndexAndFormat(t *testing.T) {
	draft := "# Report\n\n" +
		"[200亿](anchor_mcp:mcp__GilData__FinGeneralQuery)\n" +
		"[site](https://example.com/report%282026%29)\n" +
		"[file](blowball://workspace/report.md)\n\n" +
		"`[inline](anchor_mcp:mcp__no__no)`\n\n" +
		"```markdown\n[fenced](anchor_mcp:mcp__no__no)\n```\n\n" +
		"![image](anchor_mcp:mcp__no__no)"
	index := indexCitationDraft(draft)
	require.Len(t, index.Links, 3)
	assert.True(t, index.Links[0].Citation)
	assert.True(t, index.Links[1].Citation)
	assert.False(t, index.Links[2].Citation)
	assert.Equal(t, []string{"link-1", "link-2", "link-3"}, []string{index.Links[0].ID, index.Links[1].ID, index.Links[2].ID})

	outcome := validateCitationDraft(index)
	assert.Empty(t, outcome.Errors)
	assert.Equal(t, draft, outcome.Normalized)
}

func TestCitationDraftFormatOnlyDoesNotCheckValuesOrSources(t *testing.T) {
	index := indexCitationDraft("收入 [200亿](anchor_mcp:mcp__unknown__remote_add)，不是来源逐字文本。")
	outcome := validateCitationDraft(index)
	require.Empty(t, outcome.Errors)
	assert.Equal(t, "收入 [200亿](anchor_mcp:mcp__unknown__remote%5Fadd)，不是来源逐字文本。", outcome.Normalized)
}

func TestCitationDraftNormalizedTargetIsStable(t *testing.T) {
	tests := []struct {
		name  string
		draft string
		want  string
	}{
		{
			name:  "valid character reference",
			draft: `[site](https://example.com/report%282026%29?a=1&amp;b=2)`,
			want:  `[site](https://example.com/report%282026%29?a=1&amp;b=2)`,
		},
		{
			name:  "query parameter without semicolon",
			draft: `[site](https://example.com/report?show=1&not=0)`,
			want:  `[site](https://example.com/report?show=1&amp;not=0)`,
		},
		{
			name:  "unknown entity with valid prefix remains literal",
			draft: `[site](https://example.com/reports/&notit;.html)`,
			want:  `[site](https://example.com/reports/&amp;notit;.html)`,
		},
		{
			name:  "unknown entity with copy prefix remains literal",
			draft: `[site](https://example.com/&copycat;)`,
			want:  `[site](https://example.com/&amp;copycat;)`,
		},
		{
			name:  "complete entity name is decoded",
			draft: `[site](https://example.com/&notin;)`,
			want:  `[site](https://example.com/∉)`,
		},
		{
			name:  "double encoded dangerous scheme remains inert",
			draft: `[x](javascript&amp;colon;alert%281%29)`,
			want:  `[x](javascript&amp;colon;alert%281%29)`,
		},
		{
			name:  "double encoded userinfo remains inert",
			draft: `[x](https://alice&amp;commat;example.com/a)`,
			want:  `[x](https://alice&amp;commat;example.com/a)`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outcome := validateCitationDraft(indexCitationDraft(tt.draft))
			require.Empty(t, outcome.Errors)
			assert.Equal(t, tt.want, outcome.Normalized)

			reparsed := validateCitationDraft(indexCitationDraft(outcome.Normalized))
			require.Empty(t, reparsed.Errors)
			assert.Equal(t, outcome.Normalized, reparsed.Normalized)
		})
	}
}

func TestCitationDraftFormatErrors(t *testing.T) {
	tests := []struct {
		name      string
		draft     string
		wantError string
	}{
		{name: "ambiguous MCP separator", draft: `[x](anchor_mcp:mcp__data__prod__lookup)`, wantError: "ambiguous"},
		{name: "bad percent encoding", draft: `[x](anchor_mcp:mcp__s%zz__t)`, wantError: "percent"},
		{name: "raw target whitespace", draft: `[x](https://example.com/a b)`, wantError: "percent-encode"},
		{name: "raw target parentheses", draft: `[x](https://example.com/a(b))`, wantError: "percent-encode"},
		{name: "empty target", draft: `[x]()`, wantError: "empty"},
		{name: "blank label", draft: `[ ](anchor_mcp:mcp__s__t)`, wantError: "label"},
		{name: "nested link label", draft: `[outer [inner](https://example.com)](anchor_mcp:mcp__s__t)`, wantError: "nested"},
		{name: "unclosed citation", draft: `[200亿](anchor_mcp:mcp__s__t`, wantError: "complete"},
		{name: "dangerous scheme", draft: `[x](javascript:alert(1))`, wantError: "scheme"},
		{name: "percent-encoded dangerous call", draft: `[x](javascript:alert%281%29)`, wantError: "scheme"},
		{name: "entity-encoded dangerous scheme", draft: `[x](javascript&colon;alert%281%29)`, wantError: "scheme"},
		{name: "entity-encoded userinfo", draft: `[x](https://alice:secret&commat;example.com/a)`, wantError: "userinfo"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outcome := validateCitationDraft(indexCitationDraft(tt.draft))
			require.NotEmpty(t, outcome.Errors)
			assert.Contains(t, strings.ToLower(outcome.Errors[0].Error), strings.ToLower(tt.wantError))
		})
	}
}

func TestCitationDraftURLUserinfoErrorIsRedacted(t *testing.T) {
	for _, tt := range []struct {
		name  string
		draft string
	}{
		{name: "literal", draft: `[x](https://alice:secret@example.com/a)`},
		{name: "entity encoded", draft: `[x](https://alice:secret&commat;example.com/a)`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			outcome := validateCitationDraft(indexCitationDraft(tt.draft))
			require.NotEmpty(t, outcome.Errors)
			assert.Contains(t, outcome.Errors[0].Error, "userinfo")
			assert.NotContains(t, outcome.Errors[0].Error, "alice")
			assert.NotContains(t, outcome.Errors[0].Error, "secret")
		})
	}
}

func TestDegradeCitationDraft(t *testing.T) {
	draft := "表格行 734.11 必须保留。\n" +
		"[good](anchor_mcp:mcp__s__good_tool) 和 [bad](anchor_mcp:mcp__s__bad_tool)。\n" +
		"[file](blowball://workspace/report.md)\n" +
		"[broken](anchor_mcp:mcp__s__missing"
	index := indexCitationDraft(draft)
	format := validateCitationDraft(index)

	t.Run("keeps only approved and format-valid citation links", func(t *testing.T) {
		got := degradeCitationDraft(index, format, map[string]bool{"link-1": true}, true)
		assert.Contains(t, got, "[good](anchor_mcp:mcp__s__good%5Ftool)")
		assert.Contains(t, got, "bad。")
		assert.NotContains(t, got, "[bad](")
		assert.Contains(t, got, "[file](blowball://workspace/report.md)")
		assert.Contains(t, got, "broken")
		assert.NotContains(t, got, "[broken](")
		assert.Contains(t, got, "734.11")
	})

	t.Run("review unavailable unwraps every citation", func(t *testing.T) {
		got := degradeCitationDraft(index, format, nil, false)
		assert.NotContains(t, got, "[good](")
		assert.NotContains(t, got, "[bad](")
		assert.Contains(t, got, "good 和 bad")
		assert.Contains(t, got, "734.11")
	})

	t.Run("malformed link preserves the remaining table columns", func(t *testing.T) {
		malformed := indexCitationDraft(`| [20](anchor_mcp:mcp__s__t | 30 |`)
		got := degradeCitationDraft(malformed, validateCitationDraft(malformed), nil, true)
		assert.Equal(t, `| \[20\](anchor\_mcp:mcp\_\_s\_\_t \| 30 \|`, got)
	})
}
