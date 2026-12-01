package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfigRejectsDatabaseBackedModelKeys(t *testing.T) {
	tests := []struct {
		name      string
		openAI    string
		wantTable string
	}{
		{
			name: "models",
			openAI: "  models:\n" +
				"    - name: gpt-5\n" +
				"      max_context_tokens: 400000\n" +
				"      max_completion_tokens: 16384\n" +
				"      thinking: true\n",
			wantTable: "model_catalog_entries",
		},
		{name: "default model", openAI: "  default_model: hidden-production-model\n", wantTable: "model_catalog_settings"},
		{name: "default effort", openAI: "  default_reasoning_effort: high\n", wantTable: "model_catalog_settings"},
		{name: "title model", openAI: "  title_model: hidden-title-model\n", wantTable: "model_catalog_settings"},
	}
	for _, tt := range tests {
		for _, role := range []Role{RoleAPI, RoleAgent} {
			t.Run(tt.name+"/"+string(role), func(t *testing.T) {
				credentials := ""
				if role == RoleAgent {
					credentials = "  api_key: sk-test\n  base_url: https://gateway.example/v1\n"
				}
				body := "openai:\n" + credentials + tt.openAI + `
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "super-secret"
`
				for _, source := range []string{"parse", "load"} {
					t.Run(source, func(t *testing.T) {
						var err error
						if source == "parse" {
							_, err = Parse([]byte(body), "nacos-role.yaml", role)
						} else {
							path := filepath.Join(t.TempDir(), "config.yaml")
							require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
							_, err = Load(path, role)
						}
						require.Error(t, err)
						assert.ErrorContains(t, err, tt.wantTable)
						assert.ErrorContains(t, err, "openai.")
						assert.NotContains(t, err.Error(), "hidden-production-model")
						assert.NotContains(t, err.Error(), "hidden-title-model")
					})
				}
			})
		}
	}
}
