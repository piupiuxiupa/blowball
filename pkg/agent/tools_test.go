package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/lush/blowball/pkg/tool"
	"github.com/lush/blowball/pkg/tool/mcp"
	"github.com/lush/blowball/pkg/tool/webfetch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildConfuciusToolsJSON_RootSyntheticTools(t *testing.T) {
	data, err := buildConfuciusToolsJSON(nil, nil, 0)
	require.NoError(t, err)

	var tools []struct {
		Function struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"function"`
	}
	require.NoError(t, json.Unmarshal(data, &tools))
	require.Len(t, tools, 4)
	assert.Equal(t, SpawnSubagentTool, tools[0].Function.Name)
	assert.Equal(t, SpawnSubagentDescription, tools[0].Function.Description)
	assert.Equal(t, UpdatePlanTool, tools[1].Function.Name)
	assert.Equal(t, UpdatePlanDescription, tools[1].Function.Description)
	assert.Equal(t, ClarificationTool, tools[2].Function.Name)
	assert.Equal(t, ClarificationDescription, tools[2].Function.Description)
	assert.Equal(t, CiteSourcesTool, tools[3].Function.Name)
	assert.Equal(t, CiteSourcesDescription, tools[3].Function.Description)
	assert.NotContains(t, string(data), SuggestFollowUpsTool,
		"suggest_follow_ups is offered by the end-of-turn pass, never by the main loop")
}

func TestBuildFollowUpsToolsJSON_OffersOnlyTheFollowUpTool(t *testing.T) {
	data, err := buildFollowUpsToolsJSON()
	require.NoError(t, err)

	var tools openAIToolList
	require.NoError(t, json.Unmarshal(data, &tools))
	require.Len(t, tools, 1)
	assert.Equal(t, "function", tools[0].Type)
	assert.Equal(t, SuggestFollowUpsTool, tools[0].Function.Name)
	assert.Equal(t, SuggestFollowUpsDescription, tools[0].Function.Description)
	assert.JSONEq(t, suggestFollowUpsArgsSchemaJSON, string(tools[0].Function.Parameters))
}

func TestWithoutCiteSources_KeepsEveryOtherTool(t *testing.T) {
	t.Parallel()

	data, err := buildConfuciusToolsJSON(nil, nil, 0)
	require.NoError(t, err)

	reduced, err := withoutCiteSources(data)
	require.NoError(t, err)

	var full, kept openAIToolList
	require.NoError(t, json.Unmarshal(data, &full))
	require.NoError(t, json.Unmarshal(reduced, &kept))
	assert.Equal(t, []string{SpawnSubagentTool, UpdatePlanTool, ClarificationTool}, openAIToolNames(kept))
	assert.Equal(t, full[:len(kept)], kept, "the remaining entries stay in order and unchanged")
}

// operatorMCPToolsFixture renders the root tools[] of an agent holding two
// operator MCP tools (remote_search on server docs, remote_fetch on server
// remote) beside the non-operator webfetch and mcp_call. The catalog also owns
// remote_translate, which the agent does not hold.
func operatorMCPToolsFixture(t *testing.T) (interactive, scheduled []byte, catalog provenanceSourceCatalog) {
	t.Helper()

	registry := tool.NewRegistry()
	names := []string{webfetch.Name, "remote_search", mcp.ToolCall, "remote_fetch"}
	for _, name := range names {
		require.NoError(t, registry.Register(&tool.ToolSpec{
			Name:    name,
			Execute: func(context.Context, json.RawMessage) (any, error) { return nil, nil },
		}))
	}
	interactive, err := buildConfuciusToolsJSON(registry, names, 0)
	require.NoError(t, err)
	scheduled, err = buildConfuciusToolsJSONForSource(registry, names, 0, false)
	require.NoError(t, err)
	return interactive, scheduled, newProvenanceSourceCatalog(map[string][]string{
		"docs":   {"remote_search"},
		"remote": {"remote_fetch", "remote_translate"},
	})
}

func TestWithNamedOperatorMCPServers_NamesEachOperatorToolWithItsServer(t *testing.T) {
	t.Parallel()

	interactive, _, catalog := operatorMCPToolsFixture(t)

	got, err := withNamedOperatorMCPServers(interactive, catalog)
	require.NoError(t, err)

	var before, after openAIToolList
	require.NoError(t, json.Unmarshal(interactive, &before))
	require.NoError(t, json.Unmarshal(got, &after))
	require.Len(t, after, len(before))
	for i, entry := range before {
		if entry.Function.Name != CiteSourcesTool {
			assert.Equal(t, entry, after[i], entry.Function.Name)
			continue
		}
		assert.Equal(t, CiteSourcesDescription+
			` MCP tools registered directly in your tools, with the mcp_server to use for each: remote_search → "docs", remote_fetch → "remote".`,
			after[i].Function.Description)
	}
}

func TestWithNamedOperatorMCPServers_LeavesListUnchanged(t *testing.T) {
	t.Parallel()

	interactive, scheduled, catalog := operatorMCPToolsFixture(t)

	tests := []struct {
		name    string
		raw     []byte
		catalog provenanceSourceCatalog
	}{
		{name: "without operator tools", raw: interactive, catalog: newProvenanceSourceCatalog(nil)},
		{name: "without cite_sources", raw: scheduled, catalog: catalog},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := withNamedOperatorMCPServers(tt.raw, tt.catalog)
			require.NoError(t, err)
			assert.Equal(t, string(tt.raw), string(got))
		})
	}
}

func TestWithNamedOperatorMCPServers_RejectsMalformedToolsJSON(t *testing.T) {
	t.Parallel()

	_, err := withNamedOperatorMCPServers([]byte("["), newProvenanceSourceCatalog(nil))
	assert.Error(t, err)
}

func TestBuildConfuciusToolsJSON_ScheduledExcludesUserInteractions(t *testing.T) {
	data, err := buildConfuciusToolsJSONForSource(nil, nil, 0, false)
	require.NoError(t, err)
	assert.Contains(t, string(data), SpawnSubagentTool)
	assert.Contains(t, string(data), UpdatePlanTool)
	assert.NotContains(t, string(data), ClarificationTool)
	assert.NotContains(t, string(data), SuggestFollowUpsTool)
}

func TestBuildSubAgentToolsJSON_DepthControlsSpawn(t *testing.T) {
	withSpawn, err := buildSubAgentToolsJSON(nil, nil, true, 100)
	require.NoError(t, err)
	assert.Contains(t, string(withSpawn), SpawnSubagentTool)
	assert.NotContains(t, string(withSpawn), UpdatePlanTool)
	assert.NotContains(t, string(withSpawn), ClarificationTool)
	assert.NotContains(t, string(withSpawn), SuggestFollowUpsTool)

	withoutSpawn, err := buildSubAgentToolsJSON(nil, nil, false, 100)
	require.NoError(t, err)
	assert.NotContains(t, string(withoutSpawn), SpawnSubagentTool)
	assert.NotContains(t, string(withoutSpawn), UpdatePlanTool)
	assert.NotContains(t, string(withoutSpawn), ClarificationTool)
	assert.NotContains(t, string(withoutSpawn), SuggestFollowUpsTool)
}
