package agent

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/stream"
)

func TestCitationRoundStreamHoldsAndDiscardsPreamble(t *testing.T) {
	hub := &recordingHub{}
	output := newCitationRoundStream(hub, true)
	require.True(t, output.Send(stream.TokenEvent("Confucius", "unreviewed preamble")))
	require.True(t, output.Send(stream.ReasoningEvent("Confucius", "reasoning")))
	assert.Empty(t, hub.snapshot())

	output.discardPending()
	assert.Empty(t, hub.snapshot())
	assert.False(t, output.canCorrect())
}

func TestCitationRoundStreamReleasesOrdinaryOutput(t *testing.T) {
	hub := &recordingHub{}
	output := newCitationRoundStream(hub, true)
	output.Send(stream.TokenEvent("Confucius", "answer"))
	output.flush(t.Context())
	events := hub.snapshot()
	require.Len(t, events, 1)
	assert.Equal(t, "answer", events[0].Content)
}

func TestCitationRoundStreamValidationText(t *testing.T) {
	output := newCitationRoundStream(&recordingHub{}, true)
	assert.Equal(t, "accepted\n\ncurrent", output.validationText("accepted", "current"))
	output.discardPending()
	assert.Equal(t, "accepted", output.validationText("accepted", "current"))
}
