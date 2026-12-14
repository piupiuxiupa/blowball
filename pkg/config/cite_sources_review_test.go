package config

import (
	"strings"
	"testing"
	"time"
)

func TestCitationReviewConfigResolve(t *testing.T) {
	t.Run("defaults replace non-positive values", func(t *testing.T) {
		got := CitationReviewConfig{
			ReasoningEffort:  " ",
			Timeout:          -time.Second,
			MaxOutputTokens:  -1,
			MaxDraftBytes:    -1,
			MaxEvidenceBytes: -1,
		}.Resolve()
		if got.ReasoningEffort != DefaultCitationReviewReasoningEffort ||
			got.Timeout != DefaultCitationReviewTimeout ||
			got.MaxOutputTokens != DefaultCitationReviewMaxOutputTokens ||
			got.MaxDraftBytes != DefaultCitationReviewMaxDraftBytes ||
			got.MaxEvidenceBytes != 0 {
			t.Fatalf("Resolve() = %+v, want documented defaults", got)
		}
	})

	t.Run("explicit values are retained", func(t *testing.T) {
		want := CitationReviewConfig{
			Model:            "review-model",
			ReasoningEffort:  "high",
			Timeout:          45 * time.Second,
			MaxOutputTokens:  1234,
			MaxDraftBytes:    1000,
			MaxEvidenceBytes: 2000,
		}
		if got := want.Resolve(); got != want {
			t.Fatalf("Resolve() = %+v, want %+v", got, want)
		}
	})
}

func TestCitationReviewDefaultOutputBudget(t *testing.T) {
	if DefaultCitationReviewMaxOutputTokens != 8192 {
		t.Fatalf("DefaultCitationReviewMaxOutputTokens = %d, want 8192", DefaultCitationReviewMaxOutputTokens)
	}
}

func TestLoadCitationReviewConfig(t *testing.T) {
	block := `
tools:
  cite_sources_review:
    model: missing-model
    reasoning_effort: high
    timeout: 45s
    max_output_tokens: 1234
    max_draft_bytes: 1000
    max_evidence_bytes: 2000
`
	t.Run("agent defers model resolution to startup snapshot", func(t *testing.T) {
		cfg, err := Parse([]byte(minimalAgentYAML+block), "test.yaml", RoleAgent)
		if err != nil {
			t.Fatal(err)
		}
		got := cfg.Tools.CiteSourcesReview
		if got.Model != "missing-model" || got.ReasoningEffort != "high" || got.MaxDraftBytes != 1000 || got.MaxEvidenceBytes != 2000 {
			t.Fatalf("CitationReview = %+v", got)
		}
	})

	t.Run("api rejects agent-only block", func(t *testing.T) {
		_, err := Parse([]byte(minimalAPIYAML+block), "test.yaml", RoleAPI)
		if err == nil || !strings.Contains(err.Error(), "tools is an agent-service") {
			t.Fatalf("want agent-service ownership error, got %v", err)
		}
	})

	t.Run("unknown fields are rejected", func(t *testing.T) {
		_, err := Parse([]byte(minimalAgentYAML+"tools:\n  cite_sources_review:\n    unexpected: true\n"), "test.yaml", RoleAgent)
		if err == nil || !strings.Contains(err.Error(), "unexpected") {
			t.Fatalf("want unknown-field error, got %v", err)
		}
	})
}
