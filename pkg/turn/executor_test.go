package turn

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/run"
	"github.com/lush/blowball/pkg/service"
	"github.com/lush/blowball/pkg/stream"
)

type executorMessages struct {
	service.MySQLStore
	service.RedisStore
	rows []model.Message
	raws [][]byte
}

func (s *executorMessages) ListMessages(context.Context, string) ([]model.Message, error) {
	return s.rows, nil
}

func (s *executorMessages) ListToolCalls(context.Context, string) ([]model.ToolCall, error) {
	return []model.ToolCall{}, nil
}

func (s *executorMessages) GetMessages(context.Context, string) ([][]byte, error) {
	return s.raws, nil
}

func (s *executorMessages) SetMessages(_ context.Context, _ string, raws [][]byte) error {
	s.raws = raws
	return nil
}

func (s *executorMessages) AppendMessagesCache(_ context.Context, _ string, raws [][]byte) error {
	s.raws = append(s.raws, raws...)
	return nil
}

func (s *executorMessages) AppendMessages(_ context.Context, rows []model.Message) ([]int64, error) {
	s.rows = append(s.rows, rows...)
	return make([]int64, len(rows)), nil
}

func (s *executorMessages) AppendFinalBatch(_ context.Context, rows []model.Message, _ []model.ToolCall) error {
	s.rows = append(s.rows, rows...)
	return nil
}

func (s *executorMessages) UpdateSessionTime(context.Context, string) error { return nil }

type executorRecorder struct {
	messages []agent.Message
}

func (r *executorRecorder) Handle(
	_ context.Context,
	_, _ string,
	messages []agent.Message,
	hub *stream.Hub,
	hooks TurnHooks,
	_ agent.ModelOverride,
) ([]stream.StreamEvent, map[string]any, error) {
	r.messages = messages
	defer hooks.Tap.Close()
	event := stream.TokenEvent(stream.AgentConfucius, "answer")
	hub.Send(event)
	hub.Send(stream.DoneEvent(nil))
	return []stream.StreamEvent{event}, nil, nil
}

func newExecutorFormatEnv(t *testing.T) (*Executor, *executorMessages, *executorRecorder) {
	t.Helper()
	store := &executorMessages{rows: []model.Message{}, raws: [][]byte{}}
	deps := service.SessionDeps{MySQL: store, Redis: store}
	sessions := service.NewSessionService(deps)
	recorder := &executorRecorder{}
	executor := NewExecutor(Dependencies{
		Sessions: sessions, Messages: service.NewMessageService(deps, sessions.SaveMessage),
		Orchestrator: recorder, DataDir: t.TempDir(), Runs: run.NewManager(run.NewMemStore(), run.NewRegistry()),
	})
	return executor, store, recorder
}

func startFormatTurn(t *testing.T, executor *Executor, req *Request) {
	t.Helper()
	started, err := executor.Start(t.Context(), req)
	require.NoError(t, err)
	select {
	case <-started.TurnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("turn never completed")
	}
	result := <-started.ResultCh
	require.NoError(t, result.Err)
}

func TestExecutor_OutputFormatCurrentMessage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prefix string
		format OutputFormat
		want   string
	}{
		{name: "prefix and docx", prefix: "resource manifest", format: "docx", want: "resource manifest\n\noriginal question\n\n<artifact_output_preference>\nscope: current_turn\nformat: docx\nextension: .docx\napply_only_when_an_artifact_is_otherwise_needed: true\n</artifact_output_preference>"},
		{name: "prefix and auto", prefix: "resource manifest", want: "resource manifest\n\noriginal question"},
		{name: "explicit auto", format: "auto", want: "original question"},
		{name: "no prefix", format: "pdf", want: "original question\n\n<artifact_output_preference>\nscope: current_turn\nformat: pdf\nextension: .pdf\napply_only_when_an_artifact_is_otherwise_needed: true\n</artifact_output_preference>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executor, store, recorder := newExecutorFormatEnv(t)
			startFormatTurn(t, executor, &Request{
				SessionID: "session", UserID: "user", RunID: "run", Content: "original question",
				OutputFormat: tc.format, LLMContextPrefix: tc.prefix, UserMsgTime: time.Now(),
			})
			require.Len(t, recorder.messages, 1)
			assert.Equal(t, tc.want, recorder.messages[0].Content)
			require.NotEmpty(t, store.rows)
			assert.Equal(t, "original question", store.rows[0].Content)
		})
	}
}

func TestExecutor_OutputFormatImages(t *testing.T) {
	for _, tc := range []struct {
		name    string
		missing bool
	}{
		{name: "inline"},
		{name: "missing file", missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executor, store, recorder := newExecutorFormatEnv(t)
			if !tc.missing {
				dir := filepath.Join(executor.dataDir, "user", "attachments", "session")
				require.NoError(t, os.MkdirAll(dir, 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "image.png"), []byte("image bytes"), 0o644))
			}
			startFormatTurn(t, executor, &Request{
				SessionID: "session", UserID: "user", RunID: "run", Content: "describe image", OutputFormat: "md",
				Attachments: []model.MessageAttachmentRef{{ID: "image", Filename: "shot.png", MIME: "image/png"}},
				UserMsgTime: time.Now(),
			})
			require.Len(t, recorder.messages, 1)
			message := recorder.messages[0]
			assert.Contains(t, message.Content, "describe image")
			assert.Contains(t, message.Content, "\n\n<artifact_output_preference>")
			assert.Contains(t, message.Content, "format: md\nextension: .md")
			assert.True(t, strings.HasSuffix(message.Content, "</artifact_output_preference>"))
			if tc.missing {
				assert.Empty(t, message.Images)
				assert.Contains(t, message.Content, "[图片: shot.png]")
			} else {
				require.Len(t, message.Images, 1)
				assert.Equal(t, []byte("image bytes"), message.Images[0].Data)
			}
			assert.Equal(t, "describe image", store.rows[0].Content)
			assert.Len(t, store.rows[0].Attachments, 1)
		})
	}
}

func TestExecutor_OutputFormatHistoryDoesNotReplay(t *testing.T) {
	executor, store, recorder := newExecutorFormatEnv(t)
	for i, tc := range []struct {
		name    string
		format  OutputFormat
		content string
	}{
		{name: "word", format: "docx", content: "first question"},
		{name: "pdf", format: "pdf", content: "second question"},
		{name: "auto", content: "third question"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			startFormatTurn(t, executor, &Request{
				SessionID: "session", UserID: "user", RunID: tc.name, Content: tc.content,
				OutputFormat: tc.format, UserMsgTime: time.Now(),
			})
			messages := recorder.messages
			require.Len(t, messages, i*2+1)
			for _, prior := range messages[:len(messages)-1] {
				assert.NotContains(t, prior.Content, "artifact_output_preference")
			}
			current := messages[len(messages)-1]
			if tc.format == "" {
				assert.Equal(t, "third question", current.Content)
			} else {
				assert.Contains(t, current.Content, "format: "+string(tc.format)+"\n")
				assert.Equal(t, 1, strings.Count(current.Content, "<artifact_output_preference>"))
			}
		})
	}
	require.Len(t, store.rows, 6)
	for _, row := range store.rows {
		assert.NotContains(t, row.Content, "artifact_output_preference")
	}
	for _, raw := range store.raws {
		var row model.Message
		require.NoError(t, json.Unmarshal(raw, &row))
		assert.NotContains(t, row.Content, "artifact_output_preference")
	}
}

func TestExecutor_OutputFormatCompactionOverlay(t *testing.T) {
	for _, tc := range []struct {
		name       string
		summarized bool
		images     bool
	}{
		{name: "retained"},
		{name: "retained image", images: true},
		{name: "summarized", summarized: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			executor, store, recorder := newExecutorFormatEnv(t)
			req := &Request{
				SessionID: "session", UserID: "user", RunID: "run", Content: "current report", OutputFormat: "pdf",
				LLMContextPrefix: "resource manifest", UserMsgTime: time.Now(),
			}
			if tc.images {
				dir := filepath.Join(executor.dataDir, "user", "attachments", "session")
				require.NoError(t, os.MkdirAll(dir, 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "image.png"), []byte("image bytes"), 0o644))
				req.Attachments = []model.MessageAttachmentRef{{ID: "image", Filename: "shot.png", MIME: "image/png"}}
			}
			startFormatTurn(t, executor, req)
			durable, err := MessagesToAgentMessages(store.rows, nil)
			require.NoError(t, err)
			live := recorder.messages[len(recorder.messages)-1]
			anchor := agent.Message{Role: "user", Content: "anchor"}
			summary := agent.Message{Role: "user", Content: agent.FrameCompactedSummary("checkpoint")}
			source := append([]agent.Message{anchor}, durable...)
			projected := []agent.Message{anchor, summary}
			if !tc.summarized {
				projected = append(projected, durable[0])
			}
			projected = append(projected, durable[1])
			got := agent.ApplyLiveOverlay(source, projected, []agent.Message{live})
			require.Len(t, got, 4, "runtime instructions must replace the current stored row, not duplicate or reorder it")
			assert.Equal(t, anchor, got[0])
			assert.Equal(t, summary, got[1])
			assert.Equal(t, live.Content, got[2].Content)
			assert.Equal(t, live.Images, got[2].Images)
			assert.Equal(t, "answer", got[3].Content)
		})
	}
}

func TestExecutor_OutputFormatCompactionMissingImages(t *testing.T) {
	executor, store, recorder := newExecutorFormatEnv(t)
	startFormatTurn(t, executor, &Request{
		SessionID: "session", UserID: "user", RunID: "run", Content: strings.Repeat("x", 3000),
		OutputFormat: "pdf", UserMsgTime: time.Now(),
		Attachments: []model.MessageAttachmentRef{
			{ID: "missing-a", Filename: strings.Repeat("a", 251) + ".png", MIME: "image/png"},
			{ID: "missing-b", Filename: strings.Repeat("b", 251) + ".png", MIME: "image/png"},
		},
	})
	durable, err := MessagesToAgentMessages(store.rows, nil)
	require.NoError(t, err)
	anchor := agent.Message{Role: "user", Content: "anchor"}
	summary := agent.Message{Role: "user", Content: agent.FrameCompactedSummary("checkpoint")}
	source := append([]agent.Message{anchor}, durable...)
	projected := []agent.Message{anchor, summary, durable[1]}
	live := recorder.messages[0]
	got := agent.ApplyLiveOverlay(source, projected, []agent.Message{live})
	require.Len(t, got, 4)
	assert.Equal(t, "answer", got[3].Content)
	assert.Contains(t, got[2].Content, "truncated for replay", "fixture must exercise bounded replay")
	assert.Contains(t, got[2].Content, "<artifact_output_preference>\nscope: current_turn\nformat: pdf\nextension: .pdf\napply_only_when_an_artifact_is_otherwise_needed: true\n</artifact_output_preference>")
	assert.True(t, strings.HasSuffix(got[2].Content, "</artifact_output_preference>"),
		"the preference must stay at the end even after missing-image placeholders and truncation")
}

func TestExecutor_OutputFormatCountsTowardRequestBudget(t *testing.T) {
	executor, _, recorder := newExecutorFormatEnv(t)
	startFormatTurn(t, executor, &Request{
		SessionID: "session", UserID: "user", RunID: "run", Content: "report", OutputFormat: "xlsx",
		UserMsgTime: time.Now(),
	})
	plain := []agent.Message{{Role: "user", Content: "report"}}
	const system = "answer the user"
	tools := []byte(`[{"type":"function","function":{"name":"write_file"}}]`)
	plainEstimate := agent.EstimateRenderedRequest(system, plain, tools)
	liveEstimate := agent.EstimateRenderedRequest(system, recorder.messages, tools)
	assert.Greater(t, liveEstimate.Tokens, plainEstimate.Tokens)
	assert.False(t, agent.EstimateRequestOverBudget(system, plain, tools, plainEstimate.Tokens))
	assert.True(t, agent.EstimateRequestOverBudget(system, recorder.messages, tools, plainEstimate.Tokens),
		"the complete request must account for the live format block")
}
