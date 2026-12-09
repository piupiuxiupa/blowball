package handler

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/stream"
)

func testTurnPersistInfo() turnPersistInfo {
	return turnPersistInfo{
		sessionID: "s", userID: "u", traceID: "trace-1",
		userContent: "hi", userMsgTime: time.Unix(1, 0).UTC(),
	}
}

// tooledTurnEvents builds a two-round turn: round 1 narrates, calls one tool,
// gets its result; round 2 is the final answer. Merged: [start, "Hello",
// tool_call, tool_result, "done"] — round 1 opens at ord 1, round 2 at ord 4.
func tooledTurnEvents() []stream.StreamEvent {
	return []stream.StreamEvent{
		stream.AgentStartEvent(stream.AgentConfucius),
		stream.TokenEvent(stream.AgentConfucius, "Hel"),
		stream.TokenEvent(stream.AgentConfucius, "lo"),
		stream.ToolCallEvent(stream.AgentConfucius, "c1", "grep", json.RawMessage(`{"q":"x"}`)),
		stream.ToolResultEvent(stream.AgentConfucius, "c1", "out"),
		stream.TokenEvent(stream.AgentConfucius, "done"),
	}
}

// TestBuildRoundFinalBatch_ClosedRoundsAndDeterministicIDs covers the core
// round-render mechanics (refactor-message-storage): only closed rounds
// persist mid-turn, ids are stable across overlapping renders, tool calls
// pair with results on one row, and the terminal render closes the trailing
// round as a suffix continuing the cursor.
func TestBuildRoundFinalBatch_ClosedRoundsAndDeterministicIDs(t *testing.T) {
	info := testTurnPersistInfo()
	merged := MergeEvents(tooledTurnEvents()) // 5 merged events
	require.Len(t, merged, 5)

	// Mid-turn render (incremental tick): round 1 closes when "done" opens
	// round 2; the trailing round stays in flight.
	batch, consumed := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(), roundRenderOptions{})
	require.Equal(t, 4, consumed, "cursor stops at the round-2 opening token")
	require.Len(t, batch.msgs, 3) // user + round-1 final + tool placeholder
	require.Len(t, batch.calls, 1)

	round1 := batch.msgs[1]
	assert.Equal(t, "trace-1:1", round1.ClientMsgID)
	assert.Equal(t, "Hello", round1.Content)
	assert.Equal(t, model.EventTypeMessage, round1.EventType)
	assert.Equal(t, model.RoleAssistant, round1.Role)
	assert.Empty(t, round1.ToolCallID, "the final row carries no placeholder anchor")

	ph := batch.msgs[2]
	assert.Equal(t, model.EventTypeToolCall, ph.EventType)
	assert.Equal(t, "c1", ph.ToolCallID)
	assert.Equal(t, "grep", ph.Content, "the placeholder carries the tool name")
	assert.Equal(t, 2, ph.MsgIndex, "the placeholder sits at the call's stream ordinal")
	assert.Equal(t, "trace-1:2", ph.ClientMsgID)

	assert.Equal(t, "grep", batch.calls[0].Name)
	assert.Equal(t, `{"q":"x"}`, batch.calls[0].Arguments)
	assert.Equal(t, "out", batch.calls[0].Result)
	assert.Equal(t, model.ToolCallStatusCompleted, batch.calls[0].Status)

	// Terminal render from the cursor: round 2 only, id keyed on its opening
	// ordinal; re-rendering the full range yields the same ids (idempotency
	// source for the deterministic UK).
	var flushed turnFlushState
	flushed.mark(consumed)
	suffix, _ := info.buildRoundFinalBatch(merged, flushed.count(), flushed.userPersisted(), time.Now().UTC(),
		roundRenderOptions{terminal: true})
	require.Len(t, suffix.msgs, 1)
	assert.Equal(t, "trace-1:4", suffix.msgs[0].ClientMsgID)
	assert.Equal(t, "done", suffix.msgs[0].Content)

	again, _ := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(), roundRenderOptions{terminal: true})
	assert.Equal(t, "trace-1:4", again.msgs[len(again.msgs)-1].ClientMsgID)
}

// TestBuildRoundFinalBatch_ToolFirstUniquePlaceholderIDs covers a round that
// opens directly with a tool call: its final row and placeholder must not
// collide on the same deterministic client_msg_id.
func TestBuildRoundFinalBatch_ToolFirstUniquePlaceholderIDs(t *testing.T) {
	info := testTurnPersistInfo()
	merged := MergeEvents([]stream.StreamEvent{
		stream.AgentStartEvent(stream.AgentConfucius),
		stream.ToolCallEvent(stream.AgentConfucius, "c1", "grep", json.RawMessage(`{}`)),
		stream.ToolResultEvent(stream.AgentConfucius, "c1", "out"),
	})

	batch, _ := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(), roundRenderOptions{terminal: true})
	require.Len(t, batch.msgs, 3) // user + final + placeholder
	assert.Equal(t, "trace-1:1", batch.msgs[1].ClientMsgID)
	assert.Equal(t, "trace-1:2", batch.msgs[2].ClientMsgID)
}

// TestBuildRoundFinalBatch_NarratedParallelRoundKeepsResponseOrder covers the
// prefix-cache invariant at the persistence layer: call placeholders and
// canonical calls stay in LLM response order even when results complete in the
// opposite order, and the raw argument bytes survive the render.
func TestBuildRoundFinalBatch_NarratedParallelRoundKeepsResponseOrder(t *testing.T) {
	info := testTurnPersistInfo()
	events := []stream.StreamEvent{
		stream.AgentStartEvent(stream.AgentConfucius),
		stream.ReasoningEvent(stream.AgentConfucius, "check both"),
		stream.TokenEvent(stream.AgentConfucius, "running b then a"),
		stream.ToolCallEvent(stream.AgentConfucius, "c-b", "grep", json.RawMessage(`{ "q": "b" }`)),
		stream.ToolCallEvent(stream.AgentConfucius, "c-a", "grep", json.RawMessage(`{ "q": "a" }`)),
		stream.ToolResultEvent(stream.AgentConfucius, "c-a", "A result"),
		stream.ToolResultEvent(stream.AgentConfucius, "c-b", "B result"),
	}
	merged := MergeEvents(events)

	batch, consumed := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(),
		roundRenderOptions{terminal: true})
	require.Equal(t, len(merged), consumed)
	require.Len(t, batch.msgs, 4) // user + final + two placeholders
	require.Len(t, batch.calls, 2)

	assert.Equal(t, []string{"c-b", "c-a"}, []string{
		batch.msgs[2].ToolCallID,
		batch.msgs[3].ToolCallID,
	})
	assert.Equal(t, []string{"c-b", "c-a"}, []string{
		batch.calls[0].ToolCallID,
		batch.calls[1].ToolCallID,
	})
	assert.Equal(t, `{ "q": "b" }`, batch.calls[0].Arguments)
	assert.Equal(t, `{ "q": "a" }`, batch.calls[1].Arguments)

	got, err := MessagesToAgentMessages(batch.msgs, batch.calls)
	require.NoError(t, err)
	require.Len(t, got, 4) // user + one narrated assistant + two results
	require.Len(t, got[1].ToolCalls, 2)
	assert.Equal(t, "running b then a", got[1].Content)
	assert.Equal(t, "check both", got[1].ReasoningContent)
	assert.Equal(t, []string{"c-b", "c-a"}, []string{
		got[1].ToolCalls[0].ID,
		got[1].ToolCalls[1].ID,
	})
}

// TestBuildRoundFinalBatch_ConsecutiveToolOnlyRoundsStaySeparate pins the
// tool-first boundary: a call after a completed result opens a new LLM round,
// even when neither response emitted token or reasoning text.
func TestBuildRoundFinalBatch_ConsecutiveToolOnlyRoundsStaySeparate(t *testing.T) {
	info := testTurnPersistInfo()
	events := []stream.StreamEvent{
		stream.AgentStartEvent(stream.AgentConfucius),
		stream.ToolCallEvent(stream.AgentConfucius, "c1", "grep", json.RawMessage(`{}`)),
		stream.ToolCallEvent(stream.AgentConfucius, "c2", "grep", json.RawMessage(`{}`)),
		stream.ToolResultEvent(stream.AgentConfucius, "c2", "second"),
		stream.ToolResultEvent(stream.AgentConfucius, "c1", "first"),
		stream.ToolCallEvent(stream.AgentConfucius, "c3", "grep", json.RawMessage(`{}`)),
		stream.ToolResultEvent(stream.AgentConfucius, "c3", "third"),
	}
	merged := MergeEvents(events)

	mid, consumed := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(), roundRenderOptions{})
	require.Equal(t, 5, consumed, "c3 opens round 2 after both round-1 results")
	require.Len(t, mid.msgs, 4) // user + round-1 final + two placeholders
	require.Len(t, mid.calls, 2)
	assert.Equal(t, []string{"c1", "c2"}, []string{
		mid.calls[0].ToolCallID,
		mid.calls[1].ToolCallID,
	})

	var flushed turnFlushState
	flushed.mark(consumed)
	suffix, _ := info.buildRoundFinalBatch(merged, flushed.count(), flushed.userPersisted(),
		time.Now().UTC(), roundRenderOptions{terminal: true})
	require.Len(t, suffix.msgs, 2) // round-2 final + placeholder
	require.Len(t, suffix.calls, 1)
	assert.Equal(t, "c3", suffix.calls[0].ToolCallID)
}

// TestBuildRoundFinalBatch_UserPersistedGating covers the send-time user-row
// gating in three states: fresh turn (user row included), send-time write
// landed (pure round suffix from 0), cursor past 0 (suffix only regardless of
// the flag).
func TestBuildRoundFinalBatch_UserPersistedGating(t *testing.T) {
	info := testTurnPersistInfo()
	events := []stream.StreamEvent{
		stream.AgentStartEvent(stream.AgentConfucius),
		stream.TokenEvent(stream.AgentConfucius, "one"),
		stream.TokenEvent(stream.AgentConfucius, "two"),
	}
	merged := MergeEvents(events)

	fresh, _ := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(), roundRenderOptions{terminal: true})
	require.Len(t, fresh.msgs, 2)
	assert.Equal(t, model.RoleUser, fresh.msgs[0].Role)
	assert.Equal(t, "trace-1:0", fresh.msgs[0].ClientMsgID)

	sendTimeLanded, _ := info.buildRoundFinalBatch(merged, 0, true, time.Now().UTC(), roundRenderOptions{terminal: true})
	require.Len(t, sendTimeLanded.msgs, 1)
	assert.NotEqual(t, model.RoleUser, sendTimeLanded.msgs[0].Role)

	// from=1 is a round-boundary cursor: the round OPENING at ord 1 is the
	// next un-persisted round and renders.
	from1, _ := info.buildRoundFinalBatch(merged, 1, false, time.Now().UTC(), roundRenderOptions{terminal: true})
	require.Len(t, from1.msgs, 1)
}

// TestBuildRoundFinalBatch_InterruptedTerminal marks the final round truncated
// on the cancel/error path (interrupted-turn-persistence).
func TestBuildRoundFinalBatch_InterruptedTerminal(t *testing.T) {
	info := testTurnPersistInfo()
	merged := MergeEvents(tooledTurnEvents())

	batch, _ := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(),
		roundRenderOptions{terminal: true, interrupted: true})
	require.Len(t, batch.msgs, 4) // user + round1 final + placeholder + round2 final(truncated)
	last := batch.msgs[3]
	assert.Equal(t, model.MessageStatusInterrupted, last.Status)
	assert.Empty(t, batch.msgs[1].Status, "only the truncated final round carries the mark")
}

// TestBuildRoundFinalBatch_SubAgentEventsExcluded pins the sub-agent split:
// events carrying agent_instance_id never produce messages/tool_calls rows.
func TestBuildRoundFinalBatch_SubAgentEventsExcluded(t *testing.T) {
	info := testTurnPersistInfo()
	sub := stream.TokenEvent(stream.AgentConfucius, "sub says")
	sub.Meta = map[string]any{stream.MetaAgentInstanceID: "inst-1", stream.MetaParentToolCallID: "call_x"}
	events := append(tooledTurnEvents(), sub)
	merged := MergeEvents(events)

	batch, _ := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(), roundRenderOptions{terminal: true})
	for _, m := range batch.msgs {
		assert.Empty(t, m.AgentInstanceID)
		assert.NotEqual(t, "sub says", m.Content)
	}
}

// TestRoundPersistSequence_UserRowExactlyOnce simulates the full batch
// sequence of a tooled turn under send-time persistence: send-time [user] →
// round flush [round 1] → turn-end [round 2]. Concatenated, the batches
// reproduce the turn exactly once.
func TestRoundPersistSequence_UserRowExactlyOnce(t *testing.T) {
	info := testTurnPersistInfo()
	merged := MergeEvents(tooledTurnEvents())
	var flushed turnFlushState

	sendBatch := []model.Message{UserMessage(info.sessionID, info.traceID, info.userContent, info.userMsgTime)}
	flushed.markUserPersisted()

	midBatch, consumed := info.buildRoundFinalBatch(merged, flushed.count(), flushed.userPersisted(),
		time.Now().UTC(), roundRenderOptions{})
	require.Equal(t, 4, consumed)
	flushed.mark(consumed)

	endBatch, _ := info.buildRoundFinalBatch(merged, flushed.count(), flushed.userPersisted(),
		time.Now().UTC(), roundRenderOptions{terminal: true})

	all := append(append(sendBatch, midBatch.msgs...), endBatch.msgs...)
	require.Len(t, all, 4, "user + round-1 final + placeholder + round-2 final, nothing duplicated or dropped")
	seen := map[string]int{}
	for _, m := range all {
		seen[m.ClientMsgID]++
	}
	for id, n := range seen {
		assert.Equal(t, 1, n, "client_msg_id %s appears exactly once", id)
	}
	totalCalls := len(midBatch.calls) + len(endBatch.calls)
	assert.Equal(t, 1, totalCalls)
}

func TestBuildRoundFinalBatch_PersistsArtifactEvent(t *testing.T) {
	info := testTurnPersistInfo()
	ai := stream.ArtifactInfo{Path: "a.md", VersionID: "v1", Size: 3, Mime: "text/markdown", Op: "create"}
	merged := MergeEvents([]stream.StreamEvent{
		stream.TokenEvent(stream.AgentConfucius, "[a](blowball://workspace/a.md)"),
		stream.ArtifactEvent("", ai),
	})
	require.Len(t, merged, 2)

	mid, _ := info.buildRoundFinalBatch(merged, 0, true, time.Now().UTC(), roundRenderOptions{})
	for _, m := range mid.msgs {
		assert.NotEqual(t, model.EventTypeArtifact, m.EventType, "incremental renders must not claim terminal artifact rows")
	}

	batch, consumed := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(),
		roundRenderOptions{terminal: true})
	require.Equal(t, len(merged), consumed)
	require.Len(t, batch.msgs, 3) // user + assistant final + artifact

	var row *model.Message
	for i := range batch.msgs {
		if batch.msgs[i].EventType == model.EventTypeArtifact {
			row = &batch.msgs[i]
			break
		}
	}
	require.NotNil(t, row, "artifact event must render as a message row")
	assert.Empty(t, row.Role)
	assert.Empty(t, row.Agent)
	assert.Equal(t, `{"path":"a.md","version_id":"v1","size":3,"mime":"text/markdown","op":"create"}`, row.Content)
	assert.Equal(t, "trace-1:1", row.ClientMsgID)

	reconstructed, err := MessagesToAgentMessages(batch.msgs, nil)
	require.NoError(t, err)
	require.Len(t, reconstructed, 2) // user + assistant; artifact excluded
	assert.NotContains(t, reconstructed[1].Content, `"version_id"`)
}

// TestBuildRoundFinalBatch_AgentErrorMarkersPersist pins the durable error
// trace: an agent_error inside a round lands with the round's batch, and a
// turn-start marker (no round open) lands directly.
func TestBuildRoundFinalBatch_AgentErrorMarkersPersist(t *testing.T) {
	info := testTurnPersistInfo()
	marker := stream.AgentErrorEvent(stream.AgentConfucius, "confucius: stream chat: 503", "retry")
	events := []stream.StreamEvent{
		stream.AgentStartEvent(stream.AgentConfucius),
		stream.TokenEvent(stream.AgentConfucius, "Hel"),
		stream.ToolCallEvent(stream.AgentConfucius, "c1", "grep", json.RawMessage(`{}`)),
		stream.ToolResultEvent(stream.AgentConfucius, "c1", "out"),
		marker,
		stream.TokenEvent(stream.AgentConfucius, "done"),
	}
	merged := MergeEvents(events)

	// Mid-turn render: round 1 closes when "done" arrives; the marker rides
	// that batch.
	batch, consumed := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(), roundRenderOptions{})
	require.Equal(t, 5, consumed)
	var markerRow *model.Message
	for i := range batch.msgs {
		if batch.msgs[i].EventType == model.EventTypeAgentError {
			markerRow = &batch.msgs[i]
		}
	}
	require.NotNil(t, markerRow, "the retry marker must persist with the closed round")
	assert.Contains(t, markerRow.Content, "503")
	assert.Empty(t, markerRow.Role)
	assert.Equal(t, "trace-1:4", markerRow.ClientMsgID)

	// Turn-start marker with no round open emits directly.
	solo := stream.AgentErrorEvent(stream.AgentConfucius, "immediate failure", "llm_error")
	b2, consumed2 := info.buildRoundFinalBatch([]stream.StreamEvent{
		stream.AgentStartEvent(stream.AgentConfucius), solo,
	}, 0, false, time.Now().UTC(), roundRenderOptions{})
	require.Len(t, b2.msgs, 2) // user + marker
	assert.Equal(t, model.EventTypeAgentError, b2.msgs[1].EventType)
	assert.Equal(t, 2, consumed2, "cursor advances past a round-less marker")
}

// TestBuildRoundFinalBatch_SpawnPlaceholderCarriesInstanceID pins the
// sub-agent lazy-load link: the spawn placeholder row carries the dispatched
// agent_instance_id (harvested from the skipped sub-agent events), while
// sub-agent content itself never lands in messages.
func TestBuildRoundFinalBatch_SpawnPlaceholderCarriesInstanceID(t *testing.T) {
	info := testTurnPersistInfo()
	sub := stream.TokenEvent(stream.AgentChongzhi, "child work")
	sub.Meta = map[string]any{stream.MetaAgentInstanceID: "inst-9", stream.MetaParentToolCallID: "c1"}
	events := []stream.StreamEvent{
		stream.AgentStartEvent(stream.AgentConfucius),
		stream.TokenEvent(stream.AgentConfucius, "dispatching"),
		stream.ToolCallEvent(stream.AgentConfucius, "c1", "spawn_subagent", json.RawMessage(`{"task":"x"}`)),
		sub,
		stream.ToolResultEvent(stream.AgentConfucius, "c1", "child answer"),
		stream.TokenEvent(stream.AgentConfucius, "done"),
	}
	merged := MergeEvents(events)

	batch, _ := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(), roundRenderOptions{})
	var ph *model.Message
	for i := range batch.msgs {
		if batch.msgs[i].EventType == model.EventTypeToolCall && batch.msgs[i].ToolCallID == "c1" {
			ph = &batch.msgs[i]
		}
	}
	require.NotNil(t, ph, "the spawn placeholder must persist")
	assert.Equal(t, "inst-9", ph.AgentInstanceID,
		"the spawn placeholder links to the dispatched instance")
	assert.Empty(t, ph.RunID, "the placeholder is a parent-level row, not a sub-agent row")
	for _, m := range batch.msgs {
		assert.NotEqual(t, "child work", m.Content, "sub-agent content never lands in messages")
	}

	// Reconstruction keeps the spawn tool unit in the prompt history even
	// though the placeholder carries an instance id.
	finals := append([]model.Message{}, batch.msgs...)
	rec, err := MessagesToAgentMessages(finals, batch.calls)
	require.NoError(t, err)
	var sawSpawn bool
	for _, m := range rec {
		for _, tc := range m.ToolCalls {
			if tc.ID == "c1" {
				sawSpawn = true
			}
		}
		if m.Role == "tool" && m.ToolCallID == "c1" {
			sawSpawn = true
		}
	}
	assert.True(t, sawSpawn, "the spawn call+result stay in the reconstructed prompt")
}

func TestBuildRoundFinalBatch_UserInteractionEventsOnlyPersistToolPairs(t *testing.T) {
	t.Run("clarification", func(t *testing.T) {
		info := testTurnPersistInfo()
		result := `{"status":"awaiting_user","question":"Which range?","options":["7 days","30 days"]}`
		merged := MergeEvents([]stream.StreamEvent{
			stream.AgentStartEvent(stream.AgentConfucius),
			stream.ToolCallEvent(stream.AgentConfucius, "clarify", "clarification", json.RawMessage(`{"question":"Which range?","options":["7 days","30 days"]}`)),
			stream.ClarificationEvent(stream.AgentConfucius, "clarify", "Which range?", []string{"7 days", "30 days"}),
			stream.ToolResultEvent(stream.AgentConfucius, "clarify", result),
			stream.AgentEndEvent(stream.AgentConfucius),
		})
		batch, consumed := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(), roundRenderOptions{terminal: true})
		require.Equal(t, len(merged), consumed)
		require.Len(t, batch.msgs, 3) // user + assistant final + one placeholder
		require.Len(t, batch.calls, 1)
		assert.Empty(t, batch.msgs[1].Content)
		assert.Equal(t, "clarification", batch.msgs[2].Content)
		assert.Equal(t, "clarification", batch.calls[0].Name)
		assert.Equal(t, result, batch.calls[0].Result)
		assert.Equal(t, model.ToolCallStatusCompleted, batch.calls[0].Status)

		reconstructed, err := MessagesToAgentMessages(batch.msgs, batch.calls)
		require.NoError(t, err)
		require.Len(t, reconstructed, 3) // user + assistant tool call + tool result
		assert.Equal(t, "clarification", reconstructed[1].ToolCalls[0].Function.Name)
		assert.Equal(t, result, reconstructed[2].Content)
	})

	t.Run("follow ups", func(t *testing.T) {
		info := testTurnPersistInfo()
		result := `{"status":"recorded","questions":["Next?"]}`
		merged := MergeEvents([]stream.StreamEvent{
			stream.AgentStartEvent(stream.AgentConfucius),
			stream.ToolCallEvent(stream.AgentConfucius, "follow", "suggest_follow_ups", json.RawMessage(`{"questions":["Next?"]}`)),
			stream.ToolResultEvent(stream.AgentConfucius, "follow", result),
			stream.TokenEvent(stream.AgentConfucius, "Answer"),
			stream.FollowUpsEvent(stream.AgentConfucius, []string{"Next?"}),
			stream.AgentEndEvent(stream.AgentConfucius),
		})
		batch, _ := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(), roundRenderOptions{terminal: true})
		require.Len(t, batch.msgs, 4) // user + tool round final/placeholder + answer final
		require.Len(t, batch.calls, 1)
		assert.Equal(t, result, batch.calls[0].Result)
		assert.Equal(t, "Answer", batch.msgs[3].Content)
		for _, row := range batch.msgs {
			assert.NotContains(t, row.Content, `"questions":["Next?"]`)
		}

		// Stored follow-up pairs are display-only history: the model's transcript
		// keeps the answer and drops the pair.
		reconstructed, err := MessagesToAgentMessages(batch.msgs, batch.calls)
		require.NoError(t, err)
		require.Len(t, reconstructed, 2) // user + answer
		assert.Equal(t, model.RoleUser, reconstructed[0].Role)
		assert.Equal(t, model.RoleAssistant, reconstructed[1].Role)
		assert.Equal(t, "Answer", reconstructed[1].Content)
		assert.Empty(t, reconstructed[1].ToolCalls)
	})
}

// TestMessagesToAgentMessages_FollowUpPairsStayOutOfTheModelTranscript covers
// turns stored before follow-up suggestions became a temporary end-of-turn
// pass: their stored suggest_follow_ups pairs still render the history cards
// but must never reach the model, which no longer offers the tool. A
// clarification pair in the same session replays as before.
func TestMessagesToAgentMessages_FollowUpPairsStayOutOfTheModelTranscript(t *testing.T) {
	info := testTurnPersistInfo()
	recorded := `{"status":"recorded","questions":["Next?"]}`
	storedTurn, consumed := info.buildRoundFinalBatch(MergeEvents([]stream.StreamEvent{
		stream.AgentStartEvent(stream.AgentConfucius),
		stream.TokenEvent(stream.AgentConfucius, "Answer"),
		stream.ToolCallEvent(stream.AgentConfucius, "follow", "suggest_follow_ups", json.RawMessage(`{"questions":["Next?"]}`)),
		stream.ToolResultEvent(stream.AgentConfucius, "follow", recorded),
		stream.FollowUpsEvent(stream.AgentConfucius, []string{"Next?"}),
		stream.AgentEndEvent(stream.AgentConfucius),
	}), 0, false, time.Now().UTC(), roundRenderOptions{terminal: true})
	require.Equal(t, 6, consumed)
	require.Len(t, storedTurn.calls, 1, "the stored pair itself stays available to the history view")

	clarification := `{"status":"awaiting_user","question":"Pick?","options":["A","B"]}`
	later := testTurnPersistInfo()
	later.traceID = "trace-3"
	clarifyTurn, _ := later.buildRoundFinalBatch(MergeEvents([]stream.StreamEvent{
		stream.AgentStartEvent(stream.AgentConfucius),
		stream.ToolCallEvent(stream.AgentConfucius, "clarify", "clarification", json.RawMessage(`{"question":"Pick?","options":["A","B"]}`)),
		stream.ClarificationEvent(stream.AgentConfucius, "clarify", "Pick?", []string{"A", "B"}),
		stream.ToolResultEvent(stream.AgentConfucius, "clarify", clarification),
		stream.AgentEndEvent(stream.AgentConfucius),
	}), 0, false, time.Now().UTC(), roundRenderOptions{terminal: true})

	// Three stored turns in a row: the one with stored follow-ups, an ordinary
	// question, and one that ended with a clarification.
	rows := append([]model.Message{}, storedTurn.msgs...)
	rows = append(rows, UserMessage("s", "trace-2", "second question", time.Unix(2, 0).UTC()))
	rows = append(rows, clarifyTurn.msgs...)
	calls := append([]model.ToolCall{}, storedTurn.calls...)
	calls = append(calls, clarifyTurn.calls...)

	reconstructed, err := MessagesToAgentMessages(rows, calls)
	require.NoError(t, err)
	require.Len(t, reconstructed, 6)
	assert.Equal(t, []string{model.RoleUser, model.RoleAssistant, model.RoleUser, model.RoleUser, model.RoleAssistant, model.RoleTool},
		messageRoles(reconstructed))
	assert.Equal(t, "Answer", reconstructed[1].Content, "the answer replays without its follow-up call")
	assert.Empty(t, reconstructed[1].ToolCalls)
	assert.Equal(t, "second question", reconstructed[2].Content)
	require.Len(t, reconstructed[4].ToolCalls, 1, "clarification pairs still replay")
	assert.Equal(t, "clarification", reconstructed[4].ToolCalls[0].Function.Name)
	assert.Equal(t, clarification, reconstructed[5].Content)
	for _, message := range reconstructed {
		assert.NotEqual(t, "suggest_follow_ups", message.Name)
		assert.NotContains(t, message.Content, `"questions":`)
	}
}

func TestBuildRoundFinalBatch_CiteSourcesReplay(t *testing.T) {
	info := testTurnPersistInfo()
	result := `{"citations":[{"content":"99.95%","markdown":"[99.95%](anchor_mcp:mcp__gildata__query)","verified":true,"tool_call_id":"call_mcp"}]}`
	answer := "Answer: [99.95%](anchor_mcp:mcp__gildata__query)"
	merged := MergeEvents([]stream.StreamEvent{
		stream.AgentStartEvent(stream.AgentConfucius),
		stream.ToolCallEvent(stream.AgentConfucius, "cite_1", "cite_sources", json.RawMessage(`{"type":"mcp","mcp_server":"gildata","mcp_tool":"query","values":["99.95%"]}`)),
		stream.ToolResultEvent(stream.AgentConfucius, "cite_1", result),
		stream.TokenEvent(stream.AgentConfucius, answer),
		stream.AgentEndEvent(stream.AgentConfucius),
	})

	batch, consumed := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(), roundRenderOptions{terminal: true})
	require.Equal(t, len(merged), consumed)
	require.Len(t, batch.msgs, 4) // user + citation round final/placeholder + answer final
	require.Len(t, batch.calls, 1)
	assert.Equal(t, "cite_sources", batch.msgs[2].Content)
	assert.Equal(t, "cite_sources", batch.calls[0].Name)
	assert.Equal(t, result, batch.calls[0].Result)
	assert.Equal(t, model.ToolCallStatusCompleted, batch.calls[0].Status)
	assert.Equal(t, answer, batch.msgs[3].Content)

	reconstructed, err := MessagesToAgentMessages(batch.msgs, batch.calls)
	require.NoError(t, err)
	require.Len(t, reconstructed, 4) // user + assistant tool call + tool result + answer
	assert.Equal(t, "cite_sources", reconstructed[1].ToolCalls[0].Function.Name)
	assert.Equal(t, "cite_1", reconstructed[2].ToolCallID)
	assert.Equal(t, result, reconstructed[2].Content)
	assert.Equal(t, answer, reconstructed[3].Content)
}

func TestMessagesToAgentMessages_ClarificationAnswerReplaysOnlyToolPair(t *testing.T) {
	info := testTurnPersistInfo()
	result := `{"status":"awaiting_user","question":"Which range?","options":["7 days","30 days"]}`
	merged := MergeEvents([]stream.StreamEvent{
		stream.AgentStartEvent(stream.AgentConfucius),
		stream.ToolCallEvent(stream.AgentConfucius, "clarify", "clarification", json.RawMessage(`{"question":"Which range?","options":["7 days","30 days"]}`)),
		stream.ClarificationEvent(stream.AgentConfucius, "clarify", "Which range?", []string{"7 days", "30 days"}),
		stream.ToolResultEvent(stream.AgentConfucius, "clarify", result),
		stream.AgentEndEvent(stream.AgentConfucius),
	})
	firstTurn, _ := info.buildRoundFinalBatch(merged, 0, false, time.Now().UTC(), roundRenderOptions{terminal: true})
	rows := append(firstTurn.msgs, UserMessage("s", "trace-2", "7 days", time.Unix(2, 0).UTC()))

	reconstructed, err := MessagesToAgentMessages(rows, firstTurn.calls)
	require.NoError(t, err)
	require.Len(t, reconstructed, 4) // original user + clarification pair + new user answer
	require.Len(t, reconstructed[1].ToolCalls, 1)
	assert.Equal(t, "clarification", reconstructed[1].ToolCalls[0].Function.Name)
	assert.Equal(t, model.RoleTool, reconstructed[2].Role)
	assert.Equal(t, "clarify", reconstructed[2].ToolCallID)
	assert.Equal(t, result, reconstructed[2].Content)
	assert.Equal(t, model.RoleUser, reconstructed[3].Role)
	assert.Equal(t, "7 days", reconstructed[3].Content)
	for _, message := range reconstructed {
		if message.Role != model.RoleTool {
			assert.NotContains(t, message.Content, "awaiting_user")
		}
	}
}

func messageRoles(messages []agent.Message) []string {
	roles := make([]string, 0, len(messages))
	for _, message := range messages {
		roles = append(roles, message.Role)
	}
	return roles
}
