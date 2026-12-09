package integration

// Session-turn-selection + embedded context snapshot, end to end over the real
// handler stack (miniredis + memoryMySQL + a scripted LLM): the session detail
// mirrors the raw request axes of the most recently STARTED turn, never feeds
// them back into request resolution, and carries the same context snapshot as
// the standalone endpoint.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/agent"
)

// assertDetailSelection checks the three selection keys of a session detail:
// each must be present (null when unspecified) and equal the wanted value.
func assertDetailSelection(t *testing.T, detail map[string]any, wantModel, wantEffort, wantFormat *string) {
	t.Helper()
	for key, want := range map[string]*string{
		"model": wantModel, "reasoning_effort": wantEffort, "output_format": wantFormat,
	} {
		got, present := detail[key]
		require.True(t, present, "%s must be present; an unspecified parameter is null, not absent", key)
		if want == nil {
			assert.Nil(t, got, key)
			continue
		}
		require.NotNil(t, got, key)
		assert.Equal(t, *want, got, key)
	}
}

// awaitRecorder waits for an async POST to finish and requires it succeeded.
func awaitRecorder(t *testing.T, done chan *httptest.ResponseRecorder, what string) {
	t.Helper()
	select {
	case rec := <-done:
		require.Equal(t, http.StatusOK, rec.Code, "%s: body: %s", what, rec.Body.String())
	case <-time.After(5 * time.Second):
		t.Fatalf("%s never completed", what)
	}
}

// TestSessionTurnSelection_MirrorsRawRequestOfLastStartedTurn walks four turns
// through one session: the mirror always equals what the last request sent,
// and a later request that omits a parameter resolves to the deployment
// default rather than to the mirrored value.
func TestSessionTurnSelection_MirrorsRawRequestOfLastStartedTurn(t *testing.T) {
	llm := newScriptedLLMClient(
		scriptedLLMResponse{tokens: []string{"first answer"}, content: "first answer", finishReason: "stop"},
		scriptedLLMResponse{tokens: []string{"second answer"}, content: "second answer", finishReason: "stop"},
		scriptedLLMResponse{tokens: []string{"third answer"}, content: "third answer", finishReason: "stop"},
		scriptedLLMResponse{tokens: []string{"fourth answer"}, content: "fourth answer", finishReason: "stop",
			usage: agent.Usage{PromptTokens: 88000, CompletionTokens: 2000, TotalTokens: 90000}},
	)
	// Catalog: gpt-5 (thinking) is the deployment default; glm-4.7 is the
	// non-default alternative that makes inheritance observable.
	env := newQueueEnv(t, llm, queueCatalogConfig(), 8)
	token := authToken(t, defaultUserID)

	// Nothing has started: no selection, no snapshot.
	detail := env.getSessionDetail(token)
	assertDetailSelection(t, detail, nil, nil, nil)
	assert.Equal(t, map[string]any{"available": false}, detail["context_usage"])

	send := func(body string) {
		t.Helper()
		w := env.postMessage(body, token)
		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
	}

	// 1. A non-default model and a concrete format are recorded as sent.
	send(`{"content":"first question","model":"glm-4.7","output_format":"docx"}`)
	assertDetailSelection(t, env.getSessionDetail(token), new("glm-4.7"), nil, new("docx"))

	// 2. Everything omitted: the turn runs on the deployment default with the
	// auto format (nothing inherited), and the mirror follows the request.
	send(`{"content":"second question"}`)
	requests := llm.turnRequests()
	require.Len(t, requests, 2)
	assert.Equal(t, "gpt-5", requests[1].Model, "an omitted model resolves to the default, not to the mirrored glm-4.7")
	assertFormatTurn(t, requests[1], "second question", "")
	assertDetailSelection(t, env.getSessionDetail(token), nil, nil, nil)

	// 3. An explicit effort and format are recorded as sent.
	send(`{"content":"third question","model":"gpt-5","reasoning_effort":"high","output_format":"pptx"}`)
	assertDetailSelection(t, env.getSessionDetail(token), new("gpt-5"), new("high"), new("pptx"))

	// 4. Everything omitted again: the effort falls back to the deployment
	// default rather than to the mirrored high.
	send(`{"content":"fourth question"}`)
	requests = llm.turnRequests()
	require.Len(t, requests, 4)
	assert.Equal(t, "gpt-5", requests[3].Model)
	assert.Equal(t, "none", requests[3].ReasoningEffort, "an omitted effort resolves to the default, not to the mirrored high")
	assertFormatTurn(t, requests[3], "fourth question", "")
	assertDetailSelection(t, env.getSessionDetail(token), nil, nil, nil)

	// Every completed turn persists one usage row (zero-valued when the
	// scripted response carried no usage); only the last carries a snapshot.
	require.Eventually(t, func() bool { return len(env.mysqlFake.turnUsagesFor(defaultSessionID)) == 4 },
		2*time.Second, 10*time.Millisecond)
	lastRow := env.mysqlFake.turnUsagesFor(defaultSessionID)[3]

	// The embedded snapshot is the standalone one, minus the redundant id.
	detail = env.getSessionDetail(token)
	standalone := getContextUsage(env, defaultSessionID, token)
	require.Equal(t, http.StatusOK, standalone.Code, "body: %s", standalone.Body.String())
	var want map[string]any
	require.NoError(t, json.Unmarshal(standalone.Body.Bytes(), &want))
	require.Equal(t, true, want["available"], "body: %s", standalone.Body.String())
	delete(want, "session_id")
	assert.Equal(t, want, detail["context_usage"])
	embedded, ok := detail["context_usage"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, lastRow.TraceID, embedded["run_id"], "the snapshot belongs to the last persisted turn")
	assert.Equal(t, "gpt-5", embedded["model"], "the snapshot's model is the resolved one, not the raw selection")
}

// TestSessionTurnSelection_QueuedEntryRecordsWhenItStarts verifies the pump
// path: while turn A runs the mirror describes A, a queued message does not
// touch it, and once the queued turn starts it records its OWN raw axes.
func TestSessionTurnSelection_QueuedEntryRecordsWhenItStarts(t *testing.T) {
	gated := newGatedLLM(newScriptedLLMClient(
		scriptedLLMResponse{tokens: []string{"answer A"}, finishReason: "stop"},
		scriptedLLMResponse{tokens: []string{"answer B"}, finishReason: "stop"},
	))
	env := newQueueEnv(t, gated, queueCatalogConfig(), 8)
	t.Cleanup(gated.release)
	token := authToken(t, defaultUserID)

	// Turn A holds the LLM gate.
	wA := env.postMessageAsync(`{"content":"question A","model":"gpt-5","reasoning_effort":"high"}`, token)
	select {
	case <-gated.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("turn A did not reach the LLM gate")
	}

	// The running turn is already mirrored, with no snapshot persisted yet.
	detail := env.getSessionDetail(token)
	assert.Equal(t, true, detail["generating"])
	assertDetailSelection(t, detail, new("gpt-5"), new("high"), nil)
	assert.Equal(t, map[string]any{"available": false}, detail["context_usage"])

	// Message B queues behind it with a different model and format.
	wB := env.postMessageAsync(`{"content":"question B","model":"glm-4.7","output_format":"pptx"}`, token)
	require.Eventually(t, func() bool {
		code, entries := env.getQueue(token)
		return code == http.StatusOK && len(entries) == 1
	}, 2*time.Second, 20*time.Millisecond, "message B never appeared in the queue")

	// A queued entry is not a started turn: the mirror still describes A.
	assertDetailSelection(t, env.getSessionDetail(token), new("gpt-5"), new("high"), nil)

	gated.release()
	awaitRecorder(t, wA, "turn A")
	awaitRecorder(t, wB, "queued turn B")

	// B omitted reasoning_effort: the mirror follows B's request exactly.
	assertDetailSelection(t, env.getSessionDetail(token), new("glm-4.7"), nil, new("pptx"))
}

// TestSessionTurnSelection_RejectedRequestsLeaveMirror verifies that requests
// refused before a turn starts — parameter validation, a busy session and a
// full queue — never touch the mirror.
func TestSessionTurnSelection_RejectedRequestsLeaveMirror(t *testing.T) {
	for _, tc := range []struct {
		name       string
		queueDepth int // 0 keeps the queue disabled
		busyCode   string
	}{
		{name: "queue disabled: session busy", busyCode: "SESSION_BUSY"},
		{name: "queue full", queueDepth: 1, busyCode: "QUEUE_FULL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gated := newGatedLLM(newScriptedLLMClient(
				scriptedLLMResponse{tokens: []string{"answer A"}, finishReason: "stop"},
				scriptedLLMResponse{tokens: []string{"answer B"}, finishReason: "stop"},
			))
			var env *testEnv
			if tc.queueDepth == 0 {
				env = newTestEnvWithConfig(t, gated, queueCatalogConfig(), queueCatalogSnapshot(t))
			} else {
				env = newQueueEnv(t, gated, queueCatalogConfig(), tc.queueDepth)
			}
			t.Cleanup(gated.release)
			token := authToken(t, defaultUserID)

			wA := env.postMessageAsync(`{"content":"question A","model":"gpt-5","reasoning_effort":"high","output_format":"pdf"}`, token)
			select {
			case <-gated.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("turn A did not reach the LLM gate")
			}
			var waiting chan *httptest.ResponseRecorder
			if tc.queueDepth > 0 {
				waiting = env.postMessageAsync(`{"content":"question B"}`, token)
				require.Eventually(t, func() bool {
					_, entries := env.getQueue(token)
					return len(entries) == 1
				}, 2*time.Second, 20*time.Millisecond)
			}

			for _, rejected := range []struct {
				body   string
				status int
				code   string
			}{
				{`{"content":"c1","model":"gpt-99","output_format":"xlsx"}`, http.StatusBadRequest, "INVALID_MODEL"},
				{`{"content":"c2","model":"glm-4.7","output_format":"exe"}`, http.StatusBadRequest, "INVALID_OUTPUT_FORMAT"},
				{`{"content":"c3","model":"gpt-5","reasoning_effort":"sideways"}`, http.StatusBadRequest, "INVALID_EFFORT"},
				{`{"content":"c4","output_format":"docx"}`, http.StatusConflict, tc.busyCode},
			} {
				w := env.postMessage(rejected.body, token)
				require.Equal(t, rejected.status, w.Code, "body: %s", w.Body.String())
				assert.Contains(t, w.Body.String(), rejected.code)
			}

			// The mirror still describes the running turn alone.
			detail := env.getSessionDetail(token)
			assert.Equal(t, true, detail["generating"])
			assertDetailSelection(t, detail, new("gpt-5"), new("high"), new("pdf"))

			gated.release()
			awaitRecorder(t, wA, "turn A")
			if waiting != nil {
				awaitRecorder(t, waiting, "queued turn B")
				// B started last with everything omitted, so it owns the mirror.
				assertDetailSelection(t, env.getSessionDetail(token), nil, nil, nil)
			}
		})
	}
}

// TestSessionTurnSelection_ListEntriesStayUnchanged pins the scope: listing
// sessions exposes neither the turn selection nor the context snapshot.
func TestSessionTurnSelection_ListEntriesStayUnchanged(t *testing.T) {
	env := newQueueEnv(t, newScriptedLLMClient(
		scriptedLLMResponse{tokens: []string{"answer"}, content: "answer", finishReason: "stop"},
	), queueCatalogConfig(), 8)
	token := authToken(t, defaultUserID)
	w := env.postMessage(`{"content":"question","model":"glm-4.7","output_format":"docx"}`, token)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	req := httptest.NewRequest(http.MethodGet, "/api/v1/sessions", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	list := httptest.NewRecorder()
	env.engine.ServeHTTP(list, req)

	require.Equal(t, http.StatusOK, list.Code, "body: %s", list.Body.String())
	var body struct {
		Sessions []map[string]json.RawMessage `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(list.Body.Bytes(), &body))
	require.Len(t, body.Sessions, 1)
	for _, key := range []string{"model", "reasoning_effort", "output_format", "context_usage"} {
		assert.NotContains(t, body.Sessions[0], key)
	}
}
