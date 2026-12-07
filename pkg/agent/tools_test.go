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
	require.Len(t, tools, 5)
	assert.Equal(t, SpawnSubagentTool, tools[0].Function.Name)
	assert.Equal(t, SpawnSubagentDescription, tools[0].Function.Description)
	assert.Equal(t, UpdatePlanTool, tools[1].Function.Name)
	assert.Equal(t, UpdatePlanDescription, tools[1].Function.Description)
	assert.Equal(t, ClarificationTool, tools[2].Function.Name)
	assert.Equal(t, ClarificationDescription, tools[2].Function.Description)
	assert.Equal(t, SuggestFollowUpsTool, tools[3].Function.Name)
	assert.Equal(t, SuggestFollowUpsDescription, tools[3].Function.Description)
	assert.Equal(t, CiteSourcesTool, tools[4].Function.Name)
	assert.Equal(t, CiteSourcesDescription, tools[4].Function.Description)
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
