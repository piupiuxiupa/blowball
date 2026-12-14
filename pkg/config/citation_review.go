package config

import (
	"cmp"
	"strings"
	"time"
)

const (
	DefaultCitationReviewTimeout         = 120 * time.Second
	DefaultCitationReviewMaxOutputTokens = 8192
	DefaultCitationReviewMaxDraftBytes   = 256 << 10
	DefaultCitationReviewReasoningEffort = "none"
)

// CitationReviewConfig configures the independent full-draft citation reviewer.
// The per-turn cite_sources flag controls use; model defaults to the startup
// catalog's default entry.
type CitationReviewConfig struct {
	Model           string        `yaml:"model"`
	ReasoningEffort string        `yaml:"reasoning_effort"`
	Timeout         time.Duration `yaml:"timeout"`
	MaxOutputTokens int           `yaml:"max_output_tokens"`
	MaxDraftBytes   int           `yaml:"max_draft_bytes"`
	// MaxEvidenceBytes is an optional byte cap; zero uses only the reviewer token budget.
	MaxEvidenceBytes int `yaml:"max_evidence_bytes"`
}

// Resolve replaces unset or invalid numeric values with bounded defaults.
func (c CitationReviewConfig) Resolve() CitationReviewConfig {
	c.ReasoningEffort = cmp.Or(strings.TrimSpace(c.ReasoningEffort), DefaultCitationReviewReasoningEffort)
	if c.Timeout <= 0 {
		c.Timeout = DefaultCitationReviewTimeout
	}
	if c.MaxOutputTokens <= 0 {
		c.MaxOutputTokens = DefaultCitationReviewMaxOutputTokens
	}
	if c.MaxDraftBytes <= 0 {
		c.MaxDraftBytes = DefaultCitationReviewMaxDraftBytes
	}
	if c.MaxEvidenceBytes < 0 {
		c.MaxEvidenceBytes = 0
	}
	return c
}
