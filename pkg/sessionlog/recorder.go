// Package sessionlog provides the turn-scoped, backend-neutral session audit
// recorder. Logging failures are contained here and never returned to the turn.
package sessionlog

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/model"
)

const defaultEnqueueTimeout = 500 * time.Millisecond

// Sink accepts one fully attributed event. Implementations must honor ctx so a
// failed backend cannot hold the turn beyond the recorder's bounded timeout.
type Sink interface {
	Append(ctx context.Context, event model.SessionLogEvent) error
}

// SinkFunc adapts a function to Sink, keeping backend wiring lightweight.
type SinkFunc func(context.Context, model.SessionLogEvent) error

// Append calls f(ctx, event).
func (f SinkFunc) Append(ctx context.Context, event model.SessionLogEvent) error {
	return f(ctx, event)
}

// Identity is the server-derived ownership and turn identity for a recorder.
type Identity struct {
	UserID    string
	SessionID string
	TraceID   string
	Source    model.SessionSource
}

// Scope is request-scoped execution metadata applied to events recorded with a
// derived context. Round and step numbers are local to AgentRunID.
type Scope struct {
	Agent       string
	AgentRunID  string
	ParentRunID string
	Purpose     model.SessionLogPurpose
	RoundNo     int
	StepNo      int
	CallID      string
	CallSeq     int64
}

// Call identifies one LLM request and its terminal response/error event.
type Call struct {
	ID  string
	Seq int64
}

// RecorderStats contains process-local observability counters. Backend flush
// and pending counters are exposed by their respective workers.
type RecorderStats struct {
	DroppedEvents    uint64
	RoundCount       int
	StepCount        int
	ToolCallCount    int
	ToolSuccessCount int
	InputTokens      int64
	CacheReadTokens  int64
	OutputTokens     int64
	TotalTokens      int64
	InputTokensSeen  bool
	CacheReadSeen    bool
	OutputTokensSeen bool
	TotalTokensSeen  bool
	UsageComplete    bool
	UsageSeen        bool
}

// Recorder attributes and forwards events for exactly one turn.
type Recorder struct {
	identity Identity
	sink     Sink

	mu       sync.Mutex
	eventSeq uint64
	callSeq  int64

	enqueueTimeout time.Duration
	droppedEvents  atomic.Uint64

	rounds          map[string]int
	steps           map[string]int
	toolCalls       int
	toolSuccesses   int
	inputTokens     int64
	cacheReadTokens int64
	outputTokens    int64
	totalTokens     int64
	inputSeen       bool
	cacheReadSeen   bool
	outputSeen      bool
	totalSeen       bool
	usageSeen       bool
	usageComplete   bool
}

// NewRecorder constructs a turn recorder. A nil sink disables recording.
func NewRecorder(identity Identity, sink Sink) *Recorder {
	return &Recorder{
		identity: identity, sink: sink, enqueueTimeout: defaultEnqueueTimeout,
		rounds: make(map[string]int), steps: make(map[string]int),
	}
}

// Stats returns a point-in-time copy of recorder counters.
func (r *Recorder) Stats() RecorderStats {
	if r == nil {
		return RecorderStats{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	stats := RecorderStats{
		DroppedEvents: r.droppedEvents.Load(), ToolCallCount: r.toolCalls, ToolSuccessCount: r.toolSuccesses,
		InputTokens: r.inputTokens, CacheReadTokens: r.cacheReadTokens, OutputTokens: r.outputTokens,
		TotalTokens: r.totalTokens, InputTokensSeen: r.inputSeen, CacheReadSeen: r.cacheReadSeen,
		OutputTokensSeen: r.outputSeen, TotalTokensSeen: r.totalSeen,
		UsageComplete: r.usageSeen && r.usageComplete, UsageSeen: r.usageSeen,
	}
	for _, rounds := range r.rounds {
		stats.RoundCount += rounds
	}
	for _, steps := range r.steps {
		stats.StepCount += steps
	}
	return stats
}

// Record assigns event identity/sequence and makes one bounded delivery attempt.
// Validation and sink failures increment DroppedEvents and are logged through
// the ordinary application logger, never recursively through session logging.
func (r *Recorder) Record(ctx context.Context, event model.SessionLogEvent) {
	if r == nil || r.sink == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	r.mu.Lock()
	r.eventSeq++
	event.EventSeq = r.eventSeq
	r.mu.Unlock()

	event.SchemaVersion = model.SessionLogSchemaVersion
	event.EventID = uuid.NewString()
	if event.EventTime.IsZero() {
		event.EventTime = time.Now()
	}
	event.EventTime = event.EventTime.UTC().Truncate(time.Millisecond)
	event.UserID = r.identity.UserID
	event.SessionID = r.identity.SessionID
	event.TraceID = r.identity.TraceID
	event.Source = r.identity.Source
	applyScope(&event, scopeFromContext(ctx))

	if err := event.Validate(); err != nil {
		r.drop(event, "validate", err)
		return
	}
	r.observe(event)
	appendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.enqueueTimeout)
	defer cancel()
	if err := r.sink.Append(appendCtx, event); err != nil {
		r.drop(event, "enqueue", err)
	}
}

func (r *Recorder) drop(event model.SessionLogEvent, stage string, err error) {
	dropped := r.droppedEvents.Add(1)
	logger.L().Warn("session audit event dropped",
		zap.String("op", "sessionlog.record"),
		zap.String("stage", stage),
		zap.String("event_type", string(event.EventType)),
		zap.String("session_id", event.SessionID),
		zap.String("trace_id", event.TraceID),
		zap.Uint64("event_seq", event.EventSeq),
		zap.Uint64("dropped_events", dropped),
		zap.Error(err))
}

func (r *Recorder) observe(event model.SessionLogEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()

	runKey := event.AgentRunID
	if runKey == "" {
		runKey = event.Agent
	}
	if event.RoundNo != nil && *event.RoundNo > r.rounds[runKey] {
		r.rounds[runKey] = *event.RoundNo
	}
	if event.StepNo != nil && *event.StepNo > r.steps[runKey] {
		r.steps[runKey] = *event.StepNo
	}
	switch event.EventType {
	case model.SessionLogEventToolCall:
		r.toolCalls++
	case model.SessionLogEventToolResult:
		if event.RequestStatus == model.SessionLogStatusCompleted {
			r.toolSuccesses++
		}
	case model.SessionLogEventLLMResponse, model.SessionLogEventLLMError:
		if event.InputTokens != nil {
			r.inputTokens += *event.InputTokens
			r.inputSeen = true
		}
		if event.CacheReadTokens != nil {
			r.cacheReadTokens += *event.CacheReadTokens
			r.cacheReadSeen = true
		}
		if event.OutputTokens != nil {
			r.outputTokens += *event.OutputTokens
			r.outputSeen = true
		}
		if event.TotalTokens != nil {
			r.totalTokens += *event.TotalTokens
			r.totalSeen = true
		}
		complete := event.UsageComplete != nil && *event.UsageComplete
		if !r.usageSeen {
			r.usageComplete = complete
		} else if !complete {
			r.usageComplete = false
		}
		r.usageSeen = true
	}
}

func applyScope(event *model.SessionLogEvent, scope Scope) {
	if scope.Agent != "" {
		event.Agent = scope.Agent
	}
	if scope.AgentRunID != "" {
		event.AgentRunID = scope.AgentRunID
	}
	if scope.ParentRunID != "" {
		event.ParentRunID = scope.ParentRunID
	}
	if scope.Purpose != "" {
		event.Purpose = scope.Purpose
	}
	if scope.RoundNo > 0 {
		event.RoundNo = new(scope.RoundNo)
	}
	if scope.StepNo > 0 {
		event.StepNo = new(scope.StepNo)
	}
	if scope.CallID != "" {
		event.CallID = scope.CallID
	}
	if scope.CallSeq > 0 {
		event.CallSeq = new(scope.CallSeq)
	}
}

// BeginLLMCall allocates a call identity and returns a context that shares it
// with the request and terminal event. Without a recorder it is a no-op.
func BeginLLMCall(ctx context.Context, purpose model.SessionLogPurpose) (context.Context, Call) {
	recorder := FromContext(ctx)
	if recorder == nil {
		return ctx, Call{}
	}
	scope := scopeFromContext(ctx)
	if purpose == "" {
		purpose = scope.Purpose
	}
	if purpose == "" {
		purpose = model.SessionLogPurposeUnspecified
	}
	recorder.mu.Lock()
	recorder.callSeq++
	seq := recorder.callSeq
	recorder.mu.Unlock()
	call := Call{ID: uuid.NewString(), Seq: seq}
	scope.CallID = call.ID
	scope.CallSeq = seq
	scope.Purpose = purpose
	return WithScope(ctx, scope), call
}

type recorderContextKey struct{}
type scopeContextKey struct{}

// WithRecorder attaches a turn recorder to ctx.
func WithRecorder(ctx context.Context, recorder *Recorder) context.Context {
	if recorder == nil {
		return ctx
	}
	return context.WithValue(ctx, recorderContextKey{}, recorder)
}

// FromContext returns the turn recorder, or nil when audit logging is absent.
func FromContext(ctx context.Context) *Recorder {
	if ctx == nil {
		return nil
	}
	recorder, _ := ctx.Value(recorderContextKey{}).(*Recorder)
	return recorder
}

// WithScope replaces the execution metadata attached to ctx. BeginLLMCall
// derives a new scope instead of mutating the shared value.
func WithScope(ctx context.Context, scope Scope) context.Context {
	return context.WithValue(ctx, scopeContextKey{}, scope)
}

// WithAgent preserves the current execution scope while overriding agent
// attribution for an internal call such as the web_search sidecar.
func WithAgent(ctx context.Context, agent string) context.Context {
	scope := scopeFromContext(ctx)
	scope.Agent = agent
	return WithScope(ctx, scope)
}

// WithPurpose preserves the current execution scope while classifying the next
// LLM call. Protocol clients inherit this purpose when they begin a call.
func WithPurpose(ctx context.Context, purpose model.SessionLogPurpose) context.Context {
	scope := scopeFromContext(ctx)
	scope.Purpose = purpose
	return WithScope(ctx, scope)
}

// PurposeFromContext returns the explicitly assigned LLM call purpose.
func PurposeFromContext(ctx context.Context) model.SessionLogPurpose {
	return scopeFromContext(ctx).Purpose
}

func scopeFromContext(ctx context.Context) Scope {
	if ctx == nil {
		return Scope{}
	}
	scope, _ := ctx.Value(scopeContextKey{}).(Scope)
	return scope
}
