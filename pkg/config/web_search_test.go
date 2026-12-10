package config

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoad_WebSearchDefaultsDisabled(t *testing.T) {
	cfg, err := Load(writeTempYAML(t, fmt.Sprintf(validBaseYAML, "")), RoleAgent)
	require.NoError(t, err)
	assert.False(t, cfg.Tools.WebSearch.Enabled)
	assert.Empty(t, cfg.Tools.WebSearch.Model)
}

func TestLoad_WebSearchEnabled(t *testing.T) {
	yaml := fmt.Sprintf(validBaseYAML, "") + `
tools:
  web_search:
    enabled: true
    model: search-model
  timeouts:
    web_search: 90s
`
	cfg, err := Load(writeTempYAML(t, yaml), RoleAgent)
	require.NoError(t, err)
	assert.True(t, cfg.Tools.WebSearch.Enabled)
	assert.Equal(t, "search-model", cfg.Tools.WebSearch.Model)
	assert.Equal(t, "1m30s", cfg.Tools.Timeouts["web_search"].String())
}

func TestLoad_WebSearchEnabledRequiresModel(t *testing.T) {
	for _, tt := range []struct {
		name  string
		model string
	}{
		{name: "omitted"},
		{name: "empty", model: `model: ""`},
		{name: "whitespace", model: `model: "   "`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			yaml := fmt.Sprintf(validBaseYAML, "") + `
tools:
  web_search:
    enabled: true
    ` + tt.model + `
`
			_, err := Load(writeTempYAML(t, yaml), RoleAgent)
			require.Error(t, err)
			assert.ErrorContains(t, err, "tools.web_search.model")
		})
	}
}

func TestLoad_WebSearchRejectsUnknownFields(t *testing.T) {
	yaml := fmt.Sprintf(validBaseYAML, "") + `
tools:
  web_search:
    enabled: false
    api_key: must-not-be-accepted
`
	_, err := Load(writeTempYAML(t, yaml), RoleAgent)
	require.Error(t, err)
	assert.ErrorContains(t, err, "api_key")
}
