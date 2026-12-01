package config

import (
	"fmt"
	"strings"
	"testing"
)

// validBaseYAML is the minimal loadable agent config after the model catalog
// moved to MySQL. Residual-field cases splice removed keys into openai via %s.
const validBaseYAML = `
openai:
  api_key: sk-test
%s
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "super-secret"
  expire: 7d
agents:
  confucius:
    name: Confucius
    system_prompt: "you are confucius"
`

// loadWithRemovedOpenAIField loads validBaseYAML with an extra raw line
// spliced into the openai block.
func loadWithRemovedOpenAIField(t *testing.T, extra string) (*Config, error) {
	t.Helper()
	return Load(writeTempYAML(t, fmt.Sprintf(validBaseYAML, extra)), RoleAgent)
}

// TestLoad_OpenAIModelResidualRejected rejects every residual form, including
// null/empty, and points at the database title setting.
func TestLoad_OpenAIModelResidualRejected(t *testing.T) {
	for _, extra := range []string{
		"  model: gpt-4o-mini\n",
		"  model: \"\"\n",
		"  model:\n",
	} {
		_, err := loadWithRemovedOpenAIField(t, extra)
		if err == nil {
			t.Fatalf("Load accepted residual openai.model %q; want migration error", extra)
		}
		if !strings.Contains(err.Error(), "openai.model was removed") || !strings.Contains(err.Error(), "model_catalog_settings.title_model") {
			t.Errorf("error %q does not point at the model_catalog_settings.title_model migration", err)
		}
	}
}

// TestLoad_OpenAIMaxContextTokensResidualRejected: the top-level
// openai.max_context_tokens moved into the catalog entries; every residual
// form (zero, negative, fractional, string) fails load pointing at the
// replacement — never silently ignored, never rounded.
func TestLoad_OpenAIMaxContextTokensResidualRejected(t *testing.T) {
	for _, extra := range []string{
		"  max_context_tokens: 0\n",
		"  max_context_tokens: 128000\n",
		"  max_context_tokens: -5\n",
		"  max_context_tokens: 12.5\n",
		"  max_context_tokens: \"128k\"\n",
		"  max_context_tokens:\n",
	} {
		_, err := loadWithRemovedOpenAIField(t, extra)
		if err == nil {
			t.Fatalf("Load accepted residual openai.max_context_tokens %q; want migration error", extra)
		}
		if !strings.Contains(err.Error(), "openai.max_context_tokens was removed") || !strings.Contains(err.Error(), "model_catalog_entries") {
			t.Errorf("error %q does not point at the model_catalog_entries catalog migration", err)
		}
	}
}

// TestLoad_BaseConfigLoads proves the catalog is no longer a YAML prerequisite.
func TestLoad_BaseConfigLoads(t *testing.T) {
	cfg, err := loadWithRemovedOpenAIField(t, "")
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.OpenAI.APIKey != "sk-test" {
		t.Errorf("OpenAI.APIKey = %q, want sk-test", cfg.OpenAI.APIKey)
	}
}
