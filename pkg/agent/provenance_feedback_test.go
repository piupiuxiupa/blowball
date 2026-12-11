package agent

import (
	"sync"
	"testing"

	"github.com/lush/blowball/pkg/stream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfucius_VerifiedCitationsConcurrentDedup(t *testing.T) {
	t.Parallel()

	confucius := &Confucius{}
	item := provenanceCitationResult{
		Content: "42", Markdown: "[42](anchor_mcp:mcp__s__query)", Verified: true, ToolCallID: "call_1",
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			confucius.recordVerifiedCitations([]provenanceCitationResult{item, item})
		})
	}
	wg.Wait()

	snapshot := confucius.verifiedCitationSnapshot()
	require.Len(t, snapshot, 1)
	assert.Equal(t, item, snapshot[0])
	snapshot[0].Content = "mutated"
	assert.Equal(t, "42", confucius.verifiedCitationSnapshot()[0].Content)
}

func TestMissingCitationAdoptions(t *testing.T) {
	t.Parallel()

	first := provenanceCitationResult{Content: "42", Markdown: "[42](anchor_mcp:mcp__s__first)", Verified: true, ToolCallID: "call_1"}
	second := provenanceCitationResult{Content: "42", Markdown: "[42](anchor_mcp:mcp__s__second)", Verified: true, ToolCallID: "call_2"}
	unused := provenanceCitationResult{Content: "7", Markdown: "[7](anchor_mcp:mcp__s__third)", Verified: true, ToolCallID: "call_3"}
	verified := []provenanceCitationResult{first, first, second, unused}

	tests := []struct {
		name   string
		answer string
		want   []provenanceCitationResult
	}{
		{name: "empty answer", answer: "", want: nil},
		{name: "content absent", answer: "unrelated answer", want: nil},
		{name: "plain verified content", answer: "value 42", want: []provenanceCitationResult{first, second}},
		{name: "one source already linked", answer: "value [42](anchor_mcp:mcp__s__first)", want: nil},
		{name: "all content already linked", answer: "[42](anchor_mcp:mcp__s__first) and [7](anchor_mcp:mcp__s__third)", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, missingCitationAdoptions(tt.answer, verified))
		})
	}
}

func TestCitationRoundStream_NonOutputEventPreventsLateDiscard(t *testing.T) {
	t.Parallel()

	hub := &recordingHub{}
	buffered := newCitationRoundStream(hub, true)
	assert.True(t, buffered.canCorrect())
	assert.True(t, buffered.SendCtx(t.Context(), stream.TokenEvent("Confucius", "draft")))
	assert.Empty(t, hub.events)

	assert.True(t, buffered.SendCtx(t.Context(), stream.ToolCallEvent("Confucius", "call_1", "lookup", nil)))
	assert.False(t, buffered.canCorrect(), "released draft output cannot be retracted later")
	require.Len(t, hub.events, 2)
	assert.Equal(t, stream.EventToken, hub.events[0].Type)
	assert.Equal(t, stream.EventToolCall, hub.events[1].Type)
}

func TestCitationWithdrawalInstruction_PreservesAnswerAndVerifiedLinks(t *testing.T) {
	t.Parallel()

	confucius := &Confucius{}
	confucius.recordVerifiedCitations([]provenanceCitationResult{{
		Content: "42", Markdown: "[42](anchor_mcp:mcp__s__query)", Verified: true, ToolCallID: "call_1",
	}})
	instruction := confucius.citationWithdrawalInstruction()
	assert.Contains(t, instruction, "Do not call it again")
	assert.Contains(t, instruction, "COMPLETE answer")
	assert.Contains(t, instruction, "do not omit requested data")
	assert.Contains(t, instruction, `[42](anchor_mcp:mcp__s__query)`)
	assert.NotContains(t, instruction, "without new citation links")
}

func TestCitationAdoptionCorrection_ReturnsOnlyMissedResults(t *testing.T) {
	t.Parallel()

	confucius := &Confucius{}
	confucius.recordVerifiedCitations([]provenanceCitationResult{
		{Content: "42", Markdown: "[42](anchor_mcp:mcp__s__query)", Verified: true, ToolCallID: "call_1"},
		{Content: "7", Markdown: "[7](anchor_mcp:mcp__s__query)", Verified: true, ToolCallID: "call_1"},
	})
	correction, ok := confucius.citationAdoptionCorrection("value 42 and linked [7](anchor_mcp:mcp__s__query)")
	require.True(t, ok)
	assert.Contains(t, correction, "COMPLETE answer")
	assert.Contains(t, correction, `[42](anchor_mcp:mcp__s__query)`)
	assert.NotContains(t, correction, `[7](anchor_mcp:mcp__s__query)`)

	_, ok = confucius.citationAdoptionCorrection("linked [42](anchor_mcp:mcp__s__query) and [7](anchor_mcp:mcp__s__query)")
	assert.False(t, ok)
}
