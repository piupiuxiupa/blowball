package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfuciusCiteSourcesDisabledByDefault(t *testing.T) {
	client := newFake(citeSourcesRound("c1", citeArgsVerified))
	confucius, err := NewConfucius(testConfuciusConfig(), client, newCiteSourcesRegistry(t), testSpawnCoordinator(nil, nil), testTurn())
	require.NoError(t, err)
	assert.False(t, confucius.citeSourcesEnabled)
	assert.Nil(t, confucius.sources)

	result := confucius.dispatchCiteSourcesCall(t.Context(), testDispatchCall("c1", CiteSourcesTool, citeArgsVerified), &recordingHub{}, true)
	assert.True(t, result.isError)
	assert.Contains(t, result.content, "not enabled")
	assert.Zero(t, confucius.citationAttempts.Load())
}

func TestCiteSourcesEnabledContextScheduledTurnFailsClosed(t *testing.T) {
	ctx := WithCiteSources(t.Context(), true)
	assert.True(t, citeSourcesEnabled(ctx))
	assert.False(t, citeSourcesEnabled(WithScheduledTurn(ctx)))
}
