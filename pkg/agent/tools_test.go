package agent

import (
	"encoding/json"
	"testing"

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
