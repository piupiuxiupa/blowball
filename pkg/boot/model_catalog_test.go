package boot

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/modelcatalog/modelcatalogtest"
)

func TestValidateModelCatalogSnapshotOutputSchema(t *testing.T) {
	high := modelcatalogtest.New(t, []modelcatalog.Entry{{
		Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100, Thinking: true, ReasoningEfforts: modelcatalog.AllReasoningEfforts(),
	}}, modelcatalog.Settings{DefaultReasoningEffort: "high"})
	tests := []struct {
		name    string
		role    config.Role
		cfg     config.Config
		wantErr string
	}{
		{name: "api shared schema flag", role: config.RoleAPI, cfg: config.Config{OpenAI: config.OpenAIConfig{AnyOutputSchema: true}}, wantErr: "openai.any_output_schema"},
		{name: "agent root schema", role: config.RoleAgent, cfg: config.Config{Agents: config.AgentsConfig{Confucius: config.AgentConfig{OutputSchema: `{}`}}}, wantErr: "agents.confucius.output_schema"},
		{name: "agent subagent schema", role: config.RoleAgent, cfg: config.Config{Agents: config.AgentsConfig{Subagent: config.SubAgentConfig{AgentConfig: config.AgentConfig{OutputSchema: `{}`}}}}, wantErr: "agents.subagent.output_schema"},
		{name: "no schema", role: config.RoleAgent},
		{name: "api without shared flag", role: config.RoleAPI},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateModelCatalogSnapshot(&tt.cfg, tt.role, high)
			if tt.wantErr == "" {
				assert.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.ErrorContains(t, err, tt.wantErr)
				assert.ErrorContains(t, err, "model_catalog_settings.default_reasoning_effort")
			}
		})
	}
}

func TestValidateModelCatalogSnapshotSidecarReferences(t *testing.T) {
	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{
		{Name: "default", Display: "Default", MaxContextTokens: 1000, MaxCompletionTokens: 100},
		{Name: "vision", Display: "Vision", MaxContextTokens: 1000, MaxCompletionTokens: 100, Vision: true},
	}, modelcatalog.Settings{DefaultModel: "default"})
	tests := []struct {
		name    string
		view    config.ViewImageConfig
		digest  config.WebfetchDigestConfig
		wantErr string
	}{
		{name: "known sidecar models", view: config.ViewImageConfig{Enabled: true, Model: "vision"}, digest: config.WebfetchDigestConfig{Enabled: true, Model: "default"}},
		{name: "webfetch uses default entry", digest: config.WebfetchDigestConfig{Enabled: true}},
		{name: "disabled sidecars skip references", view: config.ViewImageConfig{Model: "missing"}, digest: config.WebfetchDigestConfig{Model: "missing"}},
		{name: "view image requires model", view: config.ViewImageConfig{Enabled: true}, wantErr: "tools.xizhi.view_image.model"},
		{name: "view image rejects unknown model", view: config.ViewImageConfig{Enabled: true, Model: "missing"}, wantErr: "tools.xizhi.view_image.model"},
		{name: "webfetch rejects unknown model", digest: config.WebfetchDigestConfig{Enabled: true, Model: "missing"}, wantErr: "tools.webfetch.digest.model"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Tools.Xizhi.ViewImage = tt.view
			cfg.Tools.Webfetch.Digest = tt.digest
			err := validateModelCatalogSnapshot(cfg, config.RoleAgent, snapshot)
			if tt.wantErr == "" {
				assert.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.ErrorContains(t, err, tt.wantErr)
				assert.ErrorContains(t, err, "model_catalog_entries")
			}
		})
	}
}

func TestValidateModelCatalogSnapshotOutputSchemaUsesEffectiveModelDefaults(t *testing.T) {
	high := "high"
	none := "none"
	modelHigh := modelcatalogtest.New(t, []modelcatalog.Entry{{
		Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100,
		Thinking: true, ReasoningEfforts: modelcatalog.AllReasoningEfforts(), DefaultReasoningEffort: &high,
	}}, modelcatalog.Settings{DefaultReasoningEffort: "none"})
	apiSchema := &config.Config{OpenAI: config.OpenAIConfig{AnyOutputSchema: true}}
	err := validateModelCatalogSnapshot(apiSchema, config.RoleAPI, modelHigh)
	require.Error(t, err)
	assert.ErrorContains(t, err, "openai.any_output_schema")
	assert.ErrorContains(t, err, "model_catalog_entries.default_reasoning_effort")
	assert.ErrorContains(t, err, `"model"`)
	assert.NoError(t, validateModelCatalogSnapshot(&config.Config{}, config.RoleAPI, modelHigh))

	agentSchema := &config.Config{Agents: config.AgentsConfig{Confucius: config.AgentConfig{OutputSchema: `{}`}}}
	err = validateModelCatalogSnapshot(agentSchema, config.RoleAgent, modelHigh)
	require.Error(t, err)
	assert.ErrorContains(t, err, "agents.confucius.output_schema")
	assert.NoError(t, validateModelCatalogSnapshot(agentSchema, config.RoleAPI, modelHigh))

	modelNone := modelcatalogtest.New(t, []modelcatalog.Entry{{
		Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100,
		Thinking: true, ReasoningEfforts: modelcatalog.AllReasoningEfforts(), DefaultReasoningEffort: &none,
	}}, modelcatalog.Settings{DefaultReasoningEffort: "high"})
	assert.NoError(t, validateModelCatalogSnapshot(apiSchema, config.RoleAPI, modelNone),
		"effective defaults, not the deployment default alone, decide the conflict")

	nonThinking := modelcatalogtest.New(t, []modelcatalog.Entry{{
		Name: "plain", Display: "Plain", MaxContextTokens: 1000, MaxCompletionTokens: 100,
	}}, modelcatalog.Settings{DefaultReasoningEffort: "high"})
	assert.NoError(t, validateModelCatalogSnapshot(apiSchema, config.RoleAPI, nonThinking))
}
