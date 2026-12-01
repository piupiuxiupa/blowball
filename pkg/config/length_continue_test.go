package config

import (
	"strings"
	"testing"
)

// TestLoad_LengthContinue_GlobalBlockResidualRejected points the retired global
// block at the two per-row database continuation fields. Per-entry defaulting
// and validation are covered by pkg/modelcatalog snapshot tests.
func TestLoad_LengthContinue_GlobalBlockResidualRejected(t *testing.T) {
	for _, extra := range []string{
		"  length_continue:\n    expand_step: 8192\n",
		"  length_continue:\n",
		"  length_continue: {}\n",
	} {
		_, err := loadWithRemovedOpenAIField(t, extra)
		if err == nil {
			t.Fatalf("Load accepted residual openai.length_continue %q; want migration error", extra)
		}
		if !strings.Contains(err.Error(), "openai.length_continue was removed") ||
			!strings.Contains(err.Error(), "model_catalog_entries.length_continue_expand_step") {
			t.Errorf("error %q does not point at the database continuation migration", err)
		}
	}
}
