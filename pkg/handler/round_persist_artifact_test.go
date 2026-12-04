package handler

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/stream"
)

func TestRoundPersistence_ArtifactCorrectionKeepsSeparateRoundsWithoutSyntheticUser(t *testing.T) {
	retry := stream.AgentErrorEvent(stream.AgentConfucius, "artifact format mismatch", "artifact_format_mismatch")
	retry.Meta[stream.MetaRetry] = true
	events := []stream.StreamEvent{
		stream.AgentStartEvent(stream.AgentConfucius),
		stream.TokenEvent(stream.AgentConfucius, "wrong draft"),
		retry,
		stream.ToolCallEvent(stream.AgentConfucius, "write-1", "xizhi_write_file", nil),
		stream.ToolResultEvent(stream.AgentConfucius, "write-1", "written"),
		stream.TokenEvent(stream.AgentConfucius, "corrected reply"),
	}
	merged := MergeEvents(events)
	info := testTurnPersistInfo()
	info.userContent = "make the real report"

	mid, consumed := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(), roundRenderOptions{})
	require.Positive(t, consumed)
	suffix, _ := info.buildRoundFinalBatch(merged, consumed, true, time.Now().UTC(), roundRenderOptions{terminal: true})
	rows := append(mid.msgs, suffix.msgs...)
	calls := append(mid.calls, suffix.calls...)

	require.Len(t, rows, 6)
	assert.Equal(t, model.RoleUser, rows[0].Role)
	assert.Equal(t, "make the real report", rows[0].Content)
	assert.Equal(t, "wrong draft", rows[1].Content)
	assert.Equal(t, model.EventTypeAgentError, rows[2].EventType)
	assert.Equal(t, "artifact format mismatch", rows[2].Content)
	assert.Equal(t, model.MessageStatusArtifactFormatRetry, rows[2].Status)
	assert.Equal(t, model.EventTypeMessage, rows[3].EventType)
	assert.Empty(t, rows[3].Content)
	assert.Equal(t, model.EventTypeToolCall, rows[4].EventType)
	assert.Equal(t, "corrected reply", rows[5].Content)
	require.Len(t, calls, 1)
	assert.Equal(t, model.ToolCallStatusCompleted, calls[0].Status)
	assert.Equal(t, "written", calls[0].Result)

	userRows := 0
	for _, row := range rows {
		if row.Role == model.RoleUser {
			userRows++
		}
		assert.NotContains(t, row.Content, "Required format extension")
	}
	assert.Equal(t, 1, userRows, "the synthetic correction instruction must not become a user row")

	reconstructed, err := MessagesToAgentMessages(rows, calls)
	require.NoError(t, err)
	require.Len(t, reconstructed, 5)
	assert.Equal(t, "wrong draft", reconstructed[1].Content)
	assert.Equal(t, "xizhi_write_file", reconstructed[2].ToolCalls[0].Function.Name)
	assert.Equal(t, "written", reconstructed[3].Content)
	assert.Equal(t, "corrected reply", reconstructed[4].Content)

	// Re-rendering the complete stream produces the same deterministic rows, so
	// incremental and terminal batches remain idempotent on overlap.
	all, _ := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(), roundRenderOptions{terminal: true})
	require.Len(t, all.msgs, len(rows))
	for i := range rows {
		assert.Equal(t, rows[i].ClientMsgID, all.msgs[i].ClientMsgID)
		assert.Equal(t, rows[i].Content, all.msgs[i].Content)
	}
}
