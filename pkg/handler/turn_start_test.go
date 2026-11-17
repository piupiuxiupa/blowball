package handler

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/run"
)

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
}

func TestQueuePump_OutputFormatRestored(t *testing.T) {
	for _, tc := range []struct {
		name       string
		reconciler bool
		format     string
	}{
		{name: "pump", format: "pptx"},
		{name: "reconciler", format: "pptx", reconciler: true},
		{name: "legacy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newAttachmentSendEnv(t)
			env.stream.EnableMessageQueue(8)
			var entry run.QueueEntry
			require.NoError(t, json.Unmarshal([]byte(`{"run_id":"restored","session_id":"sess-1","user_id":"user-1","content":"restored message","output_format":"`+tc.format+`"}`), &entry))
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
			depth, err := env.runs.Store.QueueLen(t.Context(), "sess-1")
			require.NoError(t, err)
			assert.Zero(t, depth)
		})
	}
}
