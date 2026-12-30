// Package modelcatalogtest contains shared model snapshot fixtures. It is
// imported by tests only; production wiring must load MySQL through boot.
package modelcatalogtest

import (
	"testing"

	"github.com/lush/blowball/pkg/modelcatalog"
)

// New builds a validated fixture and stops the test on invalid input.
func New(t testing.TB, entries []modelcatalog.Entry, settings modelcatalog.Settings) modelcatalog.Snapshot {
	t.Helper()
	snapshot, err := modelcatalog.NewSnapshot(entries, settings)
	if err != nil {
		t.Fatalf("build model catalog fixture: %v", err)
	}
	return snapshot
}

// Snapshot returns the two-model fixture formerly duplicated in YAML-based
// test configs. Tests needing different capabilities should call New directly.
func Snapshot(t testing.TB) modelcatalog.Snapshot {
	t.Helper()
	return New(t, []modelcatalog.Entry{
		{
			Name:                "gpt-5",
			Display:             "GPT 5",
			MaxContextTokens:    400000,
			MaxCompletionTokens: 16384,
			Thinking:            true,
			ReasoningEfforts:    modelcatalog.AllReasoningEfforts(),
			SortOrder:           0,
			Vision:              true,
		},
		{
			Name:                "glm-4.7",
			Display:             "GLM 4.7",
			MaxContextTokens:    200000,
			MaxCompletionTokens: 8192,
			SortOrder:           10},
	}, modelcatalog.Settings{DefaultModel: "gpt-5"})
}

// CompactionSnapshot preserves legacy compaction fixtures that deliberately use
// zero quotas to disable output-budget accounting. It is NOT a validated startup
// snapshot and must not be used for catalog-validation or production-path tests.
func CompactionSnapshot(name string, maxContextTokens, maxCompletionTokens int) modelcatalog.Snapshot {
	return modelcatalog.Snapshot{
		Entries: []modelcatalog.Entry{{
			Name: name, Display: name, MaxContextTokens: maxContextTokens, MaxCompletionTokens: maxCompletionTokens,
		}},
		DefaultModel: name, DefaultReasoningEffort: "none", TitleModel: "title-model",
	}
}
