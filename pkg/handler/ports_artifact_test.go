package handler

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/stream"
)

// fakeInnerRunner is a canned innerRunner for adapter tests: it emits the
// scripted events then a done event, mimicking the orchestrator's terminal
// sequence.
type fakeInnerRunner struct {
	emit []stream.StreamEvent
	done *stream.StreamEvent
	err  error
}

func (f *fakeInnerRunner) Handle(_ context.Context, _, _ string, _ []agent.Message, hub *stream.Hub, _ agent.RoundHook, _ agent.ModelOverride) error {
	for _, e := range f.emit {
		hub.Send(e)
	}
	done := stream.DoneEvent(map[string]any{"total": map[string]any{"total_tokens": 1}})
	if f.done != nil {
		done = *f.done
	}
	hub.Send(done)
	return f.err
}

// collectHub drains a hub until it closes and returns the received events.
func collectHub(h *stream.Hub) []stream.StreamEvent {
	var got []stream.StreamEvent
	events := h.Events()
	done := h.Done()
	for {
		select {
		case e := <-events:
			got = append(got, e)
		case <-done:
			for {
				select {
				case e := <-events:
					got = append(got, e)
				default:
					return got
				}
			}
		}
	}
}

func TestAdapter_EmitsArtifactEventsBeforeDone(t *testing.T) {
	inner := &fakeInnerRunner{emit: []stream.StreamEvent{
		stream.TokenEvent(stream.AgentConfucius, "see "),
		stream.TokenEvent(stream.AgentConfucius, "[a](blowball://workspace/a.md)"),
	}}
	adapter := newOrchestratorAdapter(inner)

	hub := stream.NewHub(stream.DefaultHubBufferSize)
	received := make(chan []stream.StreamEvent, 1)
	go func() { received <- collectHub(hub) }()

	hooks := TurnHooks{
		FinalizeTurn: func(_ context.Context, assistantText string) []stream.ArtifactInfo {
			assert.Equal(t, "see [a](blowball://workspace/a.md)", assistantText)
			return []stream.ArtifactInfo{
				{Path: "a.md", VersionID: "v-1", Size: 3, Mime: "text/markdown", Op: "create"},
			}
		},
	}
	events, usage, err := adapter.Handle(context.Background(), "/ws", "u1", nil, hub, hooks, agent.ModelOverride{})
	hub.Close()
	require.NoError(t, err)
	require.NotNil(t, usage)

	got := <-received
	require.Len(t, got, 4) // 2 tokens + artifact + done

	// Order: tokens, artifact, done.
	assert.Equal(t, stream.EventToken, got[0].Type)
	assert.Equal(t, stream.EventToken, got[1].Type)
	assert.Equal(t, stream.EventArtifact, got[2].Type)
	assert.Equal(t, stream.EventDone, got[3].Type)

	// Artifact event content carries the pin data.
	var ai stream.ArtifactInfo
	require.NoError(t, json.Unmarshal([]byte(got[2].Content), &ai))
	assert.Equal(t, "a.md", ai.Path)
	assert.Equal(t, "v-1", ai.VersionID)
	assert.Equal(t, "create", ai.Op)

	// done carries the live summary but is NOT in the persisted slice.
	arts, ok := got[3].Meta[stream.MetaArtifacts].([]stream.ArtifactInfo)
	require.True(t, ok, "done meta must carry []stream.ArtifactInfo summary")
	require.Len(t, arts, 1)
	assert.Equal(t, "v-1", arts[0].VersionID)

	// Persisted events: tokens + artifact, no done.
	require.Len(t, events, 3)
	assert.Equal(t, stream.EventArtifact, events[2].Type)
}

func TestAdapter_FinalizeTurnExcludesSubAgentText(t *testing.T) {
	subAgent := stream.TokenEvent("Sub", "[secret](blowball://workspace/sub.md)")
	subAgent.Meta = map[string]any{stream.MetaParentToolCallID: "call-1"}
	inner := &fakeInnerRunner{emit: []stream.StreamEvent{
		subAgent,
		stream.TokenEvent(stream.AgentConfucius, "[top](blowball://workspace/top.md)"),
	}}
	adapter := newOrchestratorAdapter(inner)
	hub := stream.NewHub(stream.DefaultHubBufferSize)
	hub.Close()

	var got string
	hooks := TurnHooks{FinalizeTurn: func(_ context.Context, assistantText string) []stream.ArtifactInfo {
		got = assistantText
		return nil
	}}

	_, _, err := adapter.Handle(context.Background(), "/ws", "u1", nil, hub, hooks, agent.ModelOverride{})
	require.NoError(t, err)
	assert.Equal(t, "[top](blowball://workspace/top.md)", got)
}

func TestAdapter_NoFinalizeHookIsZeroChange(t *testing.T) {
	inner := &fakeInnerRunner{emit: []stream.StreamEvent{
		stream.TokenEvent(stream.AgentConfucius, "hi"),
	}}
	adapter := newOrchestratorAdapter(inner)

	hub := stream.NewHub(stream.DefaultHubBufferSize)
	received := make(chan []stream.StreamEvent, 1)
	go func() { received <- collectHub(hub) }()

	events, _, err := adapter.Handle(context.Background(), "/ws", "u1", nil, hub, TurnHooks{}, agent.ModelOverride{})
	hub.Close()
	require.NoError(t, err)

	got := <-received
	require.Len(t, got, 2) // token + done
	assert.Equal(t, stream.EventToken, got[0].Type)
	assert.Equal(t, stream.EventDone, got[1].Type)
	_, hasArtifacts := got[1].Meta[stream.MetaArtifacts]
	assert.False(t, hasArtifacts)
	require.Len(t, events, 1)
}

func TestAdapter_EmptyArtifactsStillTagDone(t *testing.T) {
	inner := &fakeInnerRunner{}
	adapter := newOrchestratorAdapter(inner)

	hub := stream.NewHub(stream.DefaultHubBufferSize)
	received := make(chan []stream.StreamEvent, 1)
	go func() { received <- collectHub(hub) }()

	hooks := TurnHooks{FinalizeTurn: func(ctx context.Context, assistantText string) []stream.ArtifactInfo { return nil }}
	events, _, err := adapter.Handle(context.Background(), "/ws", "u1", nil, hub, hooks, agent.ModelOverride{})
	hub.Close()
	require.NoError(t, err)

	got := <-received
	require.Len(t, got, 1) // done only
	arts, ok := got[0].Meta[stream.MetaArtifacts].([]stream.ArtifactInfo)
	require.True(t, ok)
	assert.Empty(t, arts)
	assert.Empty(t, events)
}

func TestAdapter_ArtifactFormatFinalizesOnceAfterCorrection(t *testing.T) {
	retry := stream.AgentErrorEvent(stream.AgentConfucius, "mismatch", "artifact_format_mismatch")
	retry.Meta[stream.MetaRetry] = true
	inner := &fakeInnerRunner{emit: []stream.StreamEvent{
		stream.TokenEvent(stream.AgentConfucius, "wrong draft"),
		retry,
		stream.TokenEvent(stream.AgentConfucius, "corrected reply"),
	}}
	adapter := newOrchestratorAdapter(inner)
	hub := stream.NewHub(stream.DefaultHubBufferSize)
	received := make(chan []stream.StreamEvent, 1)
	go func() { received <- collectHub(hub) }()
	calls := 0
	hooks := TurnHooks{FinalizeTurn: func(_ context.Context, text string) []stream.ArtifactInfo {
		calls++
		assert.Equal(t, "wrong draft\n\ncorrected reply", text)
		return []stream.ArtifactInfo{{Path: "report.docx", VersionID: "v-final"}}
	}}

	events, _, err := adapter.Handle(context.Background(), "/ws", "u1", nil, hub, hooks, agent.ModelOverride{})
	hub.Close()
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
	got := <-received
	requireEventOrder(t, got, stream.EventAgentError, stream.EventToken, stream.EventArtifact, stream.EventDone)
	assert.Equal(t, stream.EventArtifact, events[len(events)-1].Type)
}

func TestAdapter_ArtifactFormatFailOpenStillFinalizes(t *testing.T) {
	done := stream.DoneEvent(map[string]any{"total": map[string]any{"total_tokens": 1}})
	done.Meta[stream.MetaArtifactValidationSkipped] = true
	inner := &fakeInnerRunner{
		emit: []stream.StreamEvent{stream.TokenEvent(stream.AgentConfucius, "valid reply")},
		done: &done,
	}
	adapter := newOrchestratorAdapter(inner)
	hub := stream.NewHub(stream.DefaultHubBufferSize)
	calls := 0
	hooks := TurnHooks{FinalizeTurn: func(_ context.Context, _ string) []stream.ArtifactInfo {
		calls++
		return []stream.ArtifactInfo{{Path: "report.pdf"}}
	}}
	_, _, err := adapter.Handle(context.Background(), "/ws", "u1", nil, hub, hooks, agent.ModelOverride{})
	hub.Close()
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
}

func TestAdapter_ArtifactFormatTerminalFailureAnnouncesActualArtifactsAndKeepsError(t *testing.T) {
	done := stream.DoneEvent(map[string]any{
		"total": map[string]any{"total_tokens": 1},
		"error": "confucius: artifact format mismatch: expected .docx",
	})
	inner := &fakeInnerRunner{
		emit: []stream.StreamEvent{
			stream.TokenEvent(stream.AgentConfucius, "[draft](blowball://workspace/draft.html)"),
			stream.AgentErrorEvent(stream.AgentConfucius, "mismatch", "artifact_format_mismatch"),
		},
		done: &done,
		err:  assert.AnError,
	}
	adapter := newOrchestratorAdapter(inner)
	hub := stream.NewHub(stream.DefaultHubBufferSize)
	received := make(chan []stream.StreamEvent, 1)
	go func() { received <- collectHub(hub) }()
	calls := 0
	hooks := TurnHooks{FinalizeTurn: func(_ context.Context, text string) []stream.ArtifactInfo {
		calls++
		assert.Equal(t, "[draft](blowball://workspace/draft.html)", text)
		return []stream.ArtifactInfo{{Path: "draft.html", VersionID: "v-html"}}
	}}

	events, usage, err := adapter.Handle(context.Background(), "/ws", "u1", nil, hub, hooks, agent.ModelOverride{})
	hub.Close()
	require.Error(t, err)
	assert.Equal(t, 1, calls)
	assert.Contains(t, usage["error"], "artifact format mismatch")
	assert.Equal(t, stream.EventArtifact, events[len(events)-1].Type)
	got := <-received
	requireEventOrder(t, got, stream.EventAgentError, stream.EventArtifact, stream.EventDone)
	finalDone := got[len(got)-1]
	finalUsage := finalDone.Meta[stream.MetaUsage].(map[string]any)
	assert.Contains(t, finalUsage["error"], "artifact format mismatch")
}

func requireEventOrder(t *testing.T, events []stream.StreamEvent, types ...string) {
	t.Helper()
	position := 0
	for _, event := range events {
		if position < len(types) && event.Type == types[position] {
			position++
		}
	}
	require.Equal(t, len(types), position, "event order %v does not contain %v", eventTypesForTest(events), types)
}

func eventTypesForTest(events []stream.StreamEvent) []string {
	out := make([]string, len(events))
	for i, event := range events {
		out[i] = event.Type
	}
	return out
}
