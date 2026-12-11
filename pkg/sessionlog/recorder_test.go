package sessionlog

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
)

type captureSink struct {
	mu     sync.Mutex
	events []model.SessionLogEvent
	err    error
}

func (s *captureSink) Append(_ context.Context, event model.SessionLogEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.events = append(s.events, event)
	return nil
}

func (s *captureSink) Events() []model.SessionLogEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.events)
}

type blockingSink struct {
	started chan struct{}
	once    sync.Once
}

func (s *blockingSink) Append(ctx context.Context, _ model.SessionLogEvent) error {
	s.once.Do(func() { close(s.started) })
	<-ctx.Done()
	return ctx.Err()
}

func testIdentity() Identity {
	return Identity{
		UserID:    "user-1",
		SessionID: "session-1",
		TraceID:   "trace-1",
		Source:    model.SessionSourceInteractive,
	}
}

func TestRecorderConcurrentEventSequence(t *testing.T) {
	must := require.New(t)
	is := assert.New(t)
	sink := &captureSink{}
	recorder := NewRecorder(testIdentity(), sink)
	ctx := WithScope(t.Context(), Scope{
		Agent:       "Confucius",
		AgentRunID:  "root",
		ParentRunID: "parent-1",
		RoundNo:     1,
		StepNo:      2,
	})

	const count = 64
	var wg sync.WaitGroup
	for range count {
		wg.Go(func() {
			recorder.Record(ctx, model.SessionLogEvent{EventType: model.SessionLogEventToolResult})
		})
	}
	wg.Wait()

	events := sink.Events()
	must.Len(events, count)
	slices.SortFunc(events, func(a, b model.SessionLogEvent) int {
		return cmp.Compare(a.EventSeq, b.EventSeq)
	})
	ids := make(map[string]struct{}, count)
	for i, event := range events {
		is.Equal(uint64(i+1), event.EventSeq)
		_, err := uuid.Parse(event.EventID)
		is.NoError(err)
		ids[event.EventID] = struct{}{}
		is.Equal("user-1", event.UserID)
		is.Equal("session-1", event.SessionID)
		is.Equal("trace-1", event.TraceID)
		is.Equal(model.SessionSourceInteractive, event.Source)
		is.Equal("Confucius", event.Agent)
		is.Equal("root", event.AgentRunID)
		is.Equal("parent-1", event.ParentRunID)
		must.NotNil(event.RoundNo)
		is.Equal(1, *event.RoundNo)
		must.NotNil(event.StepNo)
		is.Equal(2, *event.StepNo)
		is.Equal(time.UTC, event.EventTime.Location())
		is.Zero(event.EventTime.Nanosecond() % int(time.Millisecond))
	}
	is.Len(ids, count)
	is.Zero(recorder.Stats().DroppedEvents)
}

func TestBeginLLMCallSharesCallIdentity(t *testing.T) {
	must := require.New(t)
	is := assert.New(t)
	sink := &captureSink{}
	recorder := NewRecorder(testIdentity(), sink)
	ctx := WithRecorder(t.Context(), recorder)
	ctx = WithScope(ctx, Scope{Agent: "Confucius", AgentRunID: "root", RoundNo: 1})

	callCtx, call := BeginLLMCall(ctx, model.SessionLogPurposeMain)
	must.NotEmpty(call.ID)
	is.Equal(int64(1), call.Seq)
	recorder.Record(callCtx, model.SessionLogEvent{EventType: model.SessionLogEventLLMRequest})
	recorder.Record(callCtx, model.SessionLogEvent{EventType: model.SessionLogEventLLMResponse})

	_, secondCall := BeginLLMCall(ctx, model.SessionLogPurposeRetry)
	is.Equal(int64(2), secondCall.Seq)
	is.NotEqual(call.ID, secondCall.ID)

	events := sink.Events()
	must.Len(events, 2)
	is.Equal(call.ID, events[0].CallID)
	is.Equal(call.ID, events[1].CallID)
	must.NotNil(events[0].CallSeq)
	must.NotNil(events[1].CallSeq)
	is.Equal(call.Seq, *events[0].CallSeq)
	is.Equal(call.Seq, *events[1].CallSeq)
	is.Equal(model.SessionLogPurposeMain, events[0].Purpose)
	is.NotEqual(events[0].EventID, events[1].EventID)
	is.Less(events[0].EventSeq, events[1].EventSeq)
}

func TestRecorderSinkFailureIsContained(t *testing.T) {
	sink := &captureSink{err: errors.New("redis unavailable")}
	recorder := NewRecorder(testIdentity(), sink)

	recorder.Record(t.Context(), model.SessionLogEvent{EventType: model.SessionLogEventTurnStarted})

	assert.Zero(t, sink.Events())
	assert.Equal(t, uint64(1), recorder.Stats().DroppedEvents)
}

func TestRecorderSinkTimeoutIgnoresParentCancellation(t *testing.T) {
	sink := &blockingSink{started: make(chan struct{})}
	recorder := NewRecorder(testIdentity(), sink)
	recorder.enqueueTimeout = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	start := time.Now()
	recorder.Record(ctx, model.SessionLogEvent{EventType: model.SessionLogEventTurnFinished})

	assert.Less(t, time.Since(start), time.Second)
	assert.Equal(t, uint64(1), recorder.Stats().DroppedEvents)
}
