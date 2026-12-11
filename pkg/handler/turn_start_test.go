package handler

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/run"
)

func TestSendMessage_CiteSourcesDirect(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{name: "omitted", body: `{"content":"hello"}`},
		{name: "enabled", body: `{"content":"hello","cite_sources":true}`, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newAttachmentSendEnv(t)
			w := env.post(t, tc.body)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Equal(t, tc.want, env.stub.citeSources())
		})
	}
}

func TestQueueEntry_OutputFormatSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name      string
		requested string
		canonical string
	}{
		{name: "html", requested: "html", canonical: "html"},
		{name: "docx", requested: "docx", canonical: "docx"},
		{name: "pptx", requested: "pptx", canonical: "pptx"},
		{name: "pdf", requested: "pdf", canonical: "pdf"},
		{name: "xlsx", requested: "xlsx", canonical: "xlsx"},
		{name: "md", requested: "md", canonical: "md"},
		{name: "auto", requested: "auto"},
		{name: "empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newAttachmentSendEnv(t)
			env.stream.EnableMessageQueue(8)
			env.stream.writeRunEvents = waitOutputFormatTurn
			_, claimed, err := env.runs.Store.ClaimSession(t.Context(), "sess-1", "active")
			require.NoError(t, err)
			require.True(t, claimed)
			w := env.post(t, `{"content":"generate report","output_format":"`+tc.requested+`"}`)
			require.Equal(t, http.StatusOK, w.Code)
			entries, err := env.runs.Store.QueueEntries(t.Context(), "sess-1")
			require.NoError(t, err)
			require.Len(t, entries, 1)
			raw, err := json.Marshal(entries[0])
			require.NoError(t, err)
			var wire map[string]any
			require.NoError(t, json.Unmarshal(raw, &wire))
			if tc.canonical == "" {
				assert.NotContains(t, wire, "output_format")
			} else {
				assert.Equal(t, tc.canonical, wire["output_format"])
			}
			assert.Equal(t, "generate report", wire["content"])
			assert.NotContains(t, string(raw), "artifact_output_preference")

			var restored run.QueueEntry
			require.NoError(t, json.Unmarshal(raw, &restored))
			req, err := env.stream.turnRequestFromQueueEntry(t.Context(), restored)
			require.NoError(t, err)
			assert.Equal(t, tc.canonical, string(req.outputFormat))
			assert.Equal(t, "generate report", req.content)
			assert.True(t, req.fromQueue)
			roundTrip, err := json.Marshal(queueEntryFromRequest(req, restored.EnqueuedAt))
			require.NoError(t, err)
			assert.JSONEq(t, string(raw), string(roundTrip))
		})
	}
}

func TestQueueEntry_OutputFormatLegacyJSON(t *testing.T) {
	env := newAttachmentSendEnv(t)
	var entry run.QueueEntry
	require.NoError(t, json.Unmarshal([]byte(`{"run_id":"old-run","session_id":"sess-1","user_id":"user-1","content":"old message"}`), &entry))
	req, err := env.stream.turnRequestFromQueueEntry(t.Context(), entry)
	require.NoError(t, err)
	assert.Empty(t, req.outputFormat, "old entries default to auto")
	assert.False(t, req.citeSources, "old entries default to provenance disabled")
}

func TestQueueEntry_CiteSourcesSnapshot(t *testing.T) {
	env := newAttachmentSendEnv(t)
	env.stream.EnableMessageQueue(8)
	env.stream.writeRunEvents = waitOutputFormatTurn
	_, claimed, err := env.runs.Store.ClaimSession(t.Context(), "sess-1", "active")
	require.NoError(t, err)
	require.True(t, claimed)
	w := env.post(t, `{"content":"verify this","cite_sources":true}`)
	require.Equal(t, http.StatusOK, w.Code)

	entries, err := env.runs.Store.QueueEntries(t.Context(), "sess-1")
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.True(t, entries[0].CiteSources)
	raw, err := json.Marshal(entries[0])
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"cite_sources":true`)

	var restored run.QueueEntry
	require.NoError(t, json.Unmarshal(raw, &restored))
	req, err := env.stream.turnRequestFromQueueEntry(t.Context(), restored)
	require.NoError(t, err)
	assert.True(t, req.citeSources)
	roundTrip, err := json.Marshal(queueEntryFromRequest(req, restored.EnqueuedAt))
	require.NoError(t, err)
	assert.JSONEq(t, string(raw), string(roundTrip))
}

func TestQueuePump_OutputFormatRestored(t *testing.T) {
	for _, tc := range []struct {
		name        string
		reconciler  bool
		format      string
		citeSources bool
	}{
		{name: "pump", format: "pptx", citeSources: true},
		{name: "reconciler", format: "pptx", reconciler: true, citeSources: true},
		{name: "legacy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newAttachmentSendEnv(t)
			env.stream.EnableMessageQueue(8)
			var entry run.QueueEntry
			citeJSON := ""
			if tc.citeSources {
				citeJSON = `,"cite_sources":true`
			}
			require.NoError(t, json.Unmarshal([]byte(`{"run_id":"restored","session_id":"sess-1","user_id":"user-1","content":"restored message","output_format":"`+tc.format+`"`+citeJSON+`}`), &entry))
			entry.Selection = selectionToQueue(modelSelection{Model: "test-model", MaxContextTokens: 128000})
			entry.Model = "test-model"
			entry.EnqueuedAt = time.Now()
			_, claimed, err := env.runs.Store.ClaimSession(t.Context(), "sess-1", "crashed")
			require.NoError(t, err)
			require.True(t, claimed)
			result, err := env.runs.Store.AdmitMessage(t.Context(), "sess-1", entry, 8)
			require.NoError(t, err)
			require.Equal(t, run.AdmitQueued, result.Outcome)
			require.NoError(t, env.runs.Store.ReleaseSession(t.Context(), "sess-1", "crashed"))
			if tc.reconciler {
				reconciler := NewQueueReconciler(env.stream, time.Millisecond)
				reconciler.Start()
				defer reconciler.Close()
			} else {
				env.stream.pumpQueuedNext("sess-1")
			}
			require.Eventually(t, func() bool {
				meta, ok, err := env.runs.Store.GetMeta(t.Context(), "restored")
				return err == nil && ok && meta.Status == run.StatusDone
			}, 3*time.Second, time.Millisecond)
			messages := env.stub.messages()
			require.Len(t, messages, 1)
			assert.Equal(t, "restored message", messages[0].Content)
			preference := env.stub.preference()
			if tc.format == "" {
				assert.Empty(t, preference.Format)
				assert.Empty(t, preference.Extension)
			} else {
				assert.Equal(t, agent.ArtifactOutputPreference{Format: "pptx", Extension: ".pptx"}, preference)
			}
			assert.Equal(t, tc.citeSources, env.stub.citeSources())
			depth, err := env.runs.Store.QueueLen(t.Context(), "sess-1")
			require.NoError(t, err)
			assert.Zero(t, depth)
		})
	}
}

func TestQueuePump_RejectsAttachmentsAfterModelLosesVision(t *testing.T) {
	env := newAttachmentSendEnv(t)
	env.stream.EnableMessageQueue(8)
	env.stream.writeRunEvents = waitOutputFormatTurn
	env.plant(t, att1, "shot.png", "image/png", pngBytes, "user-1")
	_, claimed, err := env.runs.Store.ClaimSession(t.Context(), "sess-1", "active")
	require.NoError(t, err)
	require.True(t, claimed)
	response := env.post(t, attachmentBody(att1))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	entries, err := env.runs.Store.QueueEntries(t.Context(), "sess-1")
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.True(t, entries[0].Selection.Vision, "the enqueue-time catalog must accept the image")
	require.Empty(t, env.stub.messages())

	// Simulate the pumping process's new fixed catalog snapshot: the same model
	// still exists, but is no longer vision-capable.
	env.stream.selection = testSelectionConfig()
	require.NoError(t, env.runs.Store.ReleaseSession(t.Context(), "sess-1", "active"))
	env.stream.pumpQueuedNext("sess-1")

	require.Eventually(t, func() bool {
		meta, ok, err := env.runs.Store.GetMeta(t.Context(), "trace-1")
		return err == nil && ok && run.Terminal(meta.Status)
	}, 3*time.Second, time.Millisecond)
	meta, ok, err := env.runs.Store.GetMeta(t.Context(), "trace-1")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, run.StatusError, meta.Status)
	assert.Empty(t, env.stub.messages(), "a non-vision selection must never reach the orchestrator")
	assert.Empty(t, env.redis.dualBatches, "queue-start rejection must precede durable message writes")
}

func TestQueuePump_UpdatesRunMetaAfterDefaultModelChanges(t *testing.T) {
	env := newAttachmentSendEnv(t)
	env.stream.EnableMessageQueue(8)
	entry := run.QueueEntry{
		RunID:           "queued-model",
		SessionID:       "sess-1",
		UserID:          "user-1",
		Content:         "use the new default",
		Model:           "old-model",
		RequestedModel:  new(""),
		RequestedEffort: new(""),
		Selection:       run.QueueSelection{Model: "old-model", Effort: "none", MaxContextTokens: 128000},
		EnqueuedAt:      time.Date(2026, 8, 20, 1, 2, 3, 0, time.UTC),
	}
	_, claimed, err := env.runs.Store.ClaimSession(t.Context(), "sess-1", "active")
	require.NoError(t, err)
	require.True(t, claimed)
	admitted, err := env.runs.Store.AdmitMessage(t.Context(), "sess-1", entry, 8)
	require.NoError(t, err)
	require.Equal(t, run.AdmitQueued, admitted.Outcome)
	before, ok, err := env.runs.Store.GetMeta(t.Context(), entry.RunID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "old-model", before.Model)

	env.stream.selection = ModelSelectionConfig{
		Catalog: []modelcatalog.Entry{
			{Name: "old-model", Display: "Old Model", MaxContextTokens: 128000},
			{Name: "new-model", Display: "New Model", MaxContextTokens: 128000},
		},
		Default:       "new-model",
		DefaultEffort: "none",
	}
	require.NoError(t, env.runs.Store.ReleaseSession(t.Context(), "sess-1", "active"))
	env.stream.pumpQueuedNext("sess-1")

	require.Eventually(t, func() bool {
		meta, ok, err := env.runs.Store.GetMeta(t.Context(), entry.RunID)
		return err == nil && ok && meta.Status == run.StatusDone
	}, 3*time.Second, time.Millisecond)
	env.stub.mu.Lock()
	override := env.stub.gotModelOverride
	env.stub.mu.Unlock()
	assert.Equal(t, "new-model", override.Model, "the turn must execute the re-resolved default")
	after, ok, err := env.runs.Store.GetMeta(t.Context(), entry.RunID)
	require.NoError(t, err)
	require.True(t, ok)
	expected := before
	expected.Status = run.StatusDone
	expected.Model = "new-model"
	assert.Equal(t, expected, after, "only status and re-resolved model may change")
}

// TestQueueEntry_RawSelectionRestored pins the queue→turn hand-off of the raw
// request axes. startTurn mirrors exactly these onto the session, so a
// rebuilt request must carry what its entry asked for — an empty selection
// here would wipe the mirror on every pumped turn. A legacy entry (written
// before the raw axes were stored) keeps its explicit values, as the
// revalidation above it already assumes.
func TestQueueEntry_RawSelectionRestored(t *testing.T) {
	for _, tc := range []struct {
		name       string
		entry      string
		wantModel  string
		wantEffort string
	}{
		{
			name:      "explicit axes",
			entry:     `,"requested_model":"test-model","requested_effort":"none"`,
			wantModel: "test-model", wantEffort: "none",
		},
		{
			name:  "omitted axes stay empty",
			entry: `,"requested_model":"","requested_effort":""`,
		},
		{
			name:       "legacy entry keeps its explicit values",
			wantModel:  "test-model",
			wantEffort: "none",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newAttachmentSendEnv(t)
			var entry run.QueueEntry
			require.NoError(t, json.Unmarshal([]byte(`{"run_id":"queued","session_id":"sess-1","user_id":"user-1","content":"queued message","model":"test-model"`+tc.entry+`}`), &entry))
			entry.Selection = selectionToQueue(modelSelection{Model: "test-model", Effort: "none", MaxContextTokens: 128000})

			req, err := env.stream.turnRequestFromQueueEntry(t.Context(), entry)

			require.NoError(t, err)
			assert.Equal(t, tc.wantModel, req.requestedModel)
			assert.Equal(t, tc.wantEffort, req.requestedEffort)
			// The raw axes never change what the turn runs on.
			assert.Equal(t, "test-model", req.sel.Model)
			assert.Equal(t, "none", req.sel.Effort)
		})
	}
}

// TestQueuePump_RecordsItsRawSelection drives the real pump path end to end
// (popped entry → turnRequestFromQueueEntry → startTurn): the queued entry's
// own raw axes land on the session mirror.
func TestQueuePump_RecordsItsRawSelection(t *testing.T) {
	env := newQueueEnv(t, newQueueStub(), 8)
	entry := run.QueueEntry{
		RunID: "trace-2", SessionID: "sess-1", UserID: "user-1", Content: "queued B",
		OutputFormat: "pptx", CiteSources: true, Model: "test-model",
		// Raw axes carried by the entry, exactly as its request sent them.
		RequestedModel:  new("test-model"),
		RequestedEffort: new("none"),
		Selection:       selectionToQueue(modelSelection{Model: "test-model", Effort: "none", MaxContextTokens: 128000}),
		EnqueuedAt:      time.Now(),
	}
	_, claimed, err := env.store.ClaimSession(t.Context(), "sess-1", "crashed")
	require.NoError(t, err)
	require.True(t, claimed)
	admitted, err := env.store.AdmitMessage(t.Context(), "sess-1", entry, 8)
	require.NoError(t, err)
	require.Equal(t, run.AdmitQueued, admitted.Outcome)
	require.NoError(t, env.store.ReleaseSession(t.Context(), "sess-1", "crashed"))

	env.streamH.pumpQueuedNext("sess-1")

	require.Eventually(t, func() bool {
		calls, _, _ := recordedTurnSelection(env)
		return calls == 1
	}, 3*time.Second, time.Millisecond, "the pumped turn never updated the mirror")
	_, sessionID, sel := recordedTurnSelection(env)
	assert.Equal(t, "sess-1", sessionID)
	assert.Equal(t, model.TurnSelection{Model: "test-model", ReasoningEffort: "none", OutputFormat: "pptx", CiteSources: true}, sel)

	close(env.stub.release)
	require.Eventually(t, func() bool {
		meta, ok, err := env.store.GetMeta(t.Context(), entry.RunID)
		return err == nil && ok && meta.Status == run.StatusDone
	}, 3*time.Second, time.Millisecond)
}
