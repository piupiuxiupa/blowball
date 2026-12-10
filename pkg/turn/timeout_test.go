package turn

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/run"
	"github.com/lush/blowball/pkg/service"
	"github.com/lush/blowball/pkg/stream"
)

const wantTurnTimeoutMessage = "本次处理已超过配置的最长运行时间，系统已自动停止。你可以发送新消息，让我基于已有进度继续。"

type executorTimeoutRunner struct {
	entered       chan struct{}
	returned      chan struct{}
	waitForCancel bool
	extraEvent    bool
	delay         time.Duration
}

func (r *executorTimeoutRunner) Handle(
	ctx context.Context,
	_, _ string,
	_ []agent.Message,
	hub *stream.Hub,
	_ TurnHooks,
	_ agent.ModelOverride,
) ([]stream.StreamEvent, map[string]any, error) {
	if r.entered != nil {
		close(r.entered)
	}
	if r.delay > 0 {
		time.Sleep(r.delay)
	}
	events := []stream.StreamEvent{stream.TokenEvent(stream.AgentConfucius, "partial")}
	if r.extraEvent {
		events = append(events, stream.ReasoningEvent(stream.AgentConfucius, "thinking"))
	}
	for _, event := range events {
		hub.Send(event)
	}
	if r.waitForCancel {
		<-ctx.Done()
		if r.returned != nil {
			close(r.returned)
		}
		return events, nil, ctx.Err()
	}
	hub.Send(stream.DoneEvent(nil))
	return events, nil, nil
}

type executorTimeoutEnv struct {
	executor *Executor
	messages *executorMessages
	runs     *run.Manager
	runStore *run.MemStore
}

func newExecutorTimeoutEnv(t *testing.T, runner OrchestratorRunner, includeScheduled bool) *executorTimeoutEnv {
	t.Helper()
	messageStore := &executorMessages{rows: []model.Message{}, raws: [][]byte{}}
	sessionDeps := service.SessionDeps{MySQL: messageStore, Redis: messageStore}
	sessions := service.NewSessionService(sessionDeps)
	messages := service.NewMessageService(sessionDeps, sessions.SaveMessage)
	compaction := service.NewCompactionService(sessionDeps, nil, "", 0)
	runStore := run.NewMemStore()
	manager := run.NewManager(runStore, run.NewRegistry())
	deps := Dependencies{
		Sessions: sessions, Messages: messages, Compaction: compaction,
		Orchestrator: runner, DataDir: t.TempDir(), Runs: manager,
	}
	if includeScheduled {
		deps.Scheduled = &ScheduledServices{Sessions: sessions, Messages: messages, Compaction: compaction}
	}
	return &executorTimeoutEnv{
		executor: NewExecutor(deps), messages: messageStore, runs: manager, runStore: runStore,
	}
}

func (e *executorTimeoutEnv) start(t *testing.T, req *Request) *Started {
	t.Helper()
	_, claimed, err := e.runStore.ClaimSession(t.Context(), req.SessionID, req.RunID)
	require.NoError(t, err)
	require.True(t, claimed)
	started, err := e.executor.Start(t.Context(), req)
	require.NoError(t, err)
	return started
}

func awaitTimeoutTestResult(t *testing.T, started *Started) Result {
	t.Helper()
	select {
	case <-started.TurnDone:
	case <-time.After(time.Second):
		t.Fatal("turn never completed")
	}
	return <-started.ResultCh
}

func timeoutTestRequest(source model.SessionSource) *Request {
	return &Request{
		SessionID: "session", UserID: "user", RunID: "run", Content: "question",
		UserMsgTime: time.Now(), Source: source,
	}
}

func countRunTimeoutEvents(t *testing.T, store *run.MemStore) int {
	t.Helper()
	entries, err := store.ReadEvents(t.Context(), "run", "0", 0)
	require.NoError(t, err)
	count := 0
	for _, entry := range entries {
		if entry.Event.Type == stream.EventAgentError && entry.Event.Meta[stream.MetaCode] == TurnTimeoutErrorCode {
			count++
			assert.Equal(t, wantTurnTimeoutMessage, entry.Event.Content)
		}
	}
	return count
}

func countResultTimeoutEvents(events []stream.StreamEvent) int {
	count := 0
	for _, event := range events {
		if event.Type == stream.EventAgentError && event.Meta[stream.MetaCode] == TurnTimeoutErrorCode {
			count++
		}
	}
	return count
}

type blockingEventStore struct {
	*run.MemStore
	firstStarted chan struct{}
	releaseFirst chan struct{}
	once         sync.Once
}

func (s *blockingEventStore) AppendEvent(ctx context.Context, runID string, event stream.StreamEvent) error {
	s.once.Do(func() {
		close(s.firstStarted)
		<-s.releaseFirst
	})
	return s.MemStore.AppendEvent(ctx, runID, event)
}

func TestExecutor_DefaultMaxTurnDuration(t *testing.T) {
	env := newExecutorTimeoutEnv(t, &executorTimeoutRunner{}, false)
	assert.Equal(t, 2*time.Hour, env.executor.maxTurnDuration)
	assert.Equal(t, 2*time.Hour, DefaultMaxTurnDuration)
}

func TestExecutor_InteractiveTurnTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const maxDuration = 20 * time.Millisecond
		runner := &executorTimeoutRunner{waitForCancel: true}
		env := newExecutorTimeoutEnv(t, runner, false)
		env.executor.SetMaxTurnDuration(maxDuration)
		var terminal TerminalResult
		req := timeoutTestRequest(model.SessionSourceInteractive)
		req.OnTerminal = func(_ context.Context, result TerminalResult) { terminal = result }

		result := awaitTimeoutTestResult(t, env.start(t, req))
		require.ErrorIs(t, result.Err, context.DeadlineExceeded)
		assert.Equal(t, run.StatusCancelled, terminal.Status)
		assert.True(t, terminal.MessagesDurable)
		assert.Equal(t, 1, countResultTimeoutEvents(result.Events))
		assert.Equal(t, 1, countRunTimeoutEvents(t, env.runStore))

		var interrupted, persistedTimeout int
		for _, row := range env.messages.rows {
			switch {
			case row.EventType == model.EventTypeMessage && row.Role == model.RoleAssistant && row.Content == "partial":
				interrupted++
				assert.Equal(t, model.MessageStatusInterrupted, row.Status)
			case row.EventType == model.EventTypeAgentError && row.Content == wantTurnTimeoutMessage:
				persistedTimeout++
			}
		}
		assert.Equal(t, 1, interrupted)
		assert.Equal(t, 1, persistedTimeout)

		meta, ok, err := env.runStore.GetMeta(t.Context(), "run")
		require.NoError(t, err)
		require.True(t, ok)
		assert.Equal(t, run.StatusCancelled, meta.Status)
		_, claimed, err := env.runStore.ClaimSession(t.Context(), "session", "next")
		require.NoError(t, err)
		assert.True(t, claimed, "timed-out turn must release the session")
	})
}

func TestExecutor_InteractiveTurnTimeoutWithFullHub(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runner := &executorTimeoutRunner{
			waitForCancel: true, extraEvent: true, returned: make(chan struct{}),
		}
		env := newExecutorTimeoutEnv(t, runner, false)
		env.executor.SetMaxTurnDuration(20 * time.Millisecond)
		env.executor.newHub = func() *stream.Hub { return stream.NewHub(1) }
		blockedStore := &blockingEventStore{
			MemStore: env.runStore, firstStarted: make(chan struct{}), releaseFirst: make(chan struct{}),
		}
		env.runs.Store = blockedStore
		started := env.start(t, timeoutTestRequest(model.SessionSourceInteractive))

		select {
		case <-blockedStore.firstStarted:
		case <-time.After(time.Second):
			t.Fatal("drainer never blocked on its first append")
		}
		select {
		case <-runner.returned:
		case <-time.After(time.Second):
			t.Fatal("orchestrator never returned after the turn deadline")
		}
		// The first append is still blocked and the second event occupies the
		// sole hub slot. Wait until the timeout send is also blocked (or, in the
		// broken implementation, has dropped the event and reached drainDone).
		synctest.Wait()
		close(blockedStore.releaseFirst)

		result := awaitTimeoutTestResult(t, started)
		require.ErrorIs(t, result.Err, context.DeadlineExceeded)
		assert.Equal(t, 1, countResultTimeoutEvents(result.Events))
		assert.Equal(t, 1, countRunTimeoutEvents(t, env.runStore),
			"a full hub must not drop the only online/resume timeout notification")
	})
}

func TestExecutor_NormalCompletionHasNoTimeoutNotification(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runner := &executorTimeoutRunner{}
		env := newExecutorTimeoutEnv(t, runner, false)
		env.executor.SetMaxTurnDuration(20 * time.Millisecond)
		req := timeoutTestRequest(model.SessionSourceInteractive)

		result := awaitTimeoutTestResult(t, env.start(t, req))
		require.NoError(t, result.Err)
		assert.Zero(t, countResultTimeoutEvents(result.Events))
		assert.Zero(t, countRunTimeoutEvents(t, env.runStore))
	})
}

func TestExecutor_ManualCancelHasNoTimeoutNotification(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runner := &executorTimeoutRunner{entered: make(chan struct{}), waitForCancel: true}
		env := newExecutorTimeoutEnv(t, runner, false)
		env.executor.SetMaxTurnDuration(time.Hour)
		var terminal TerminalResult
		req := timeoutTestRequest(model.SessionSourceInteractive)
		req.OnTerminal = func(_ context.Context, result TerminalResult) { terminal = result }
		started := env.start(t, req)
		select {
		case <-runner.entered:
		case <-time.After(time.Second):
			t.Fatal("orchestrator never started")
		}
		require.True(t, env.runs.Registry.Cancel("run"))

		result := awaitTimeoutTestResult(t, started)
		require.ErrorIs(t, result.Err, context.Canceled)
		assert.Equal(t, run.StatusCancelled, terminal.Status)
		assert.Zero(t, countResultTimeoutEvents(result.Events))
		assert.Zero(t, countRunTimeoutEvents(t, env.runStore))
	})
}

func TestExecutor_ScheduledTurnIgnoresInteractiveMaxDuration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const interactiveDuration = 20 * time.Millisecond
		runner := &executorTimeoutRunner{delay: 3 * interactiveDuration}
		env := newExecutorTimeoutEnv(t, runner, true)
		env.executor.SetMaxTurnDuration(interactiveDuration)
		var terminal TerminalResult
		req := timeoutTestRequest(model.SessionSourceScheduled)
		req.OnTerminal = func(_ context.Context, result TerminalResult) { terminal = result }

		result := awaitTimeoutTestResult(t, env.start(t, req))
		require.NoError(t, result.Err)
		assert.Equal(t, run.StatusDone, terminal.Status)
		assert.Zero(t, countResultTimeoutEvents(result.Events))
		assert.Zero(t, countRunTimeoutEvents(t, env.runStore))
	})
}
