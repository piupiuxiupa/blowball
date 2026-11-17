package agent

import (
	"context"
	"fmt"
	"time"

	"go.uber.org/zap"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/trace"
	"github.com/lush/blowball/pkg/prompt"
)

const (
	RuntimeStatusCurrent    = "current_status"
	RuntimeStatusToolBudget = "tool_budget"
)

// ArtifactOutputPreference is the validated, turn-local artifact choice carried
// to the root current-status renderer. It is never serialized into a real user
// message; the zero value means auto.
type ArtifactOutputPreference struct {
	Format    string
	Extension string
}

type artifactOutputPreferenceContextKey struct{}

// WithArtifactOutputPreference installs the turn's validated artifact choice.
// Incomplete values (including auto) normalize to the zero preference.
func WithArtifactOutputPreference(ctx context.Context, preference ArtifactOutputPreference) context.Context {
	if preference.Format == "" || preference.Extension == "" {
		preference = ArtifactOutputPreference{}
	}
	return context.WithValue(ctx, artifactOutputPreferenceContextKey{}, preference)
}

// ArtifactOutputPreferenceFromContext returns the turn's artifact choice, or
// the zero auto preference when none was installed.
func ArtifactOutputPreferenceFromContext(ctx context.Context) ArtifactOutputPreference {
	if ctx == nil {
		return ArtifactOutputPreference{}
	}
	preference, _ := ctx.Value(artifactOutputPreferenceContextKey{}).(ArtifactOutputPreference)
	return preference
}

func (p ArtifactOutputPreference) block() string {
	if p.Format == "" || p.Extension == "" {
		return ""
	}
	return fmt.Sprintf(`<artifact_output_preference>
scope: current_turn
format: %s
extension: %s
apply_only_when_an_artifact_is_otherwise_needed: true
</artifact_output_preference>`, p.Format, p.Extension)
}

// RuntimeStatusStore is the session-scoped, cache-only status log used by the
// root agent. Append failures are deliberately non-fatal to a turn.
type RuntimeStatusStore interface {
	AppendRuntimeStatus(ctx context.Context, sessionID string, status model.RuntimeStatus) error
	ListRuntimeStatus(ctx context.Context, sessionID string) ([]model.RuntimeStatus, error)
	ClearRuntimeStatus(ctx context.Context, sessionID string) error
}

type runtimeStatusStoreContextKey struct{}

// WithRuntimeStatusStore installs the per-turn cache-only status store.
func WithRuntimeStatusStore(ctx context.Context, store RuntimeStatusStore) context.Context {
	return context.WithValue(ctx, runtimeStatusStoreContextKey{}, store)
}

func runtimeStatusStoreFromContext(ctx context.Context) RuntimeStatusStore {
	if ctx == nil {
		return nil
	}
	store, _ := ctx.Value(runtimeStatusStoreContextKey{}).(RuntimeStatusStore)
	return store
}

func runtimeStatusSequence(messages []Message) int64 {
	var latest int64
	for _, message := range messages {
		if message.RuntimeStatusSeq > latest {
			latest = message.RuntimeStatusSeq
		}
	}
	return latest
}

func durableMessages(messages []Message) []Message {
	out := make([]Message, 0, len(messages))
	for _, message := range messages {
		if message.RuntimeStatus == "" {
			out = append(out, message)
		}
	}
	return out
}

func appendRootRuntimeStatus(
	ctx context.Context, status Message, seq int64, afterUser bool, afterToolCallID string,
) {
	store := runtimeStatusStoreFromContext(ctx)
	sessionID := SessionIDFromContext(ctx)
	traceID := trace.FromContext(ctx)
	if store == nil || sessionID == "" || traceID == "" {
		return
	}
	entry := model.RuntimeStatus{
		StatusID:        fmt.Sprintf("%s:%d:%s", traceID, seq, status.RuntimeStatus),
		Kind:            status.RuntimeStatus,
		Content:         status.Content,
		Seq:             seq,
		AfterToolCallID: afterToolCallID,
	}
	if afterUser {
		entry.AfterClientMsgID = traceID + ":0"
	}
	if err := store.AppendRuntimeStatus(ctx, sessionID, entry); err != nil {
		logger.FromContext(ctx).Warn("runtime status cache append failed; continuing the turn",
			zap.String("op", "agent.runtime_status.append"),
			zap.String("session_id", sessionID),
			zap.String("trace_id", traceID),
			zap.String("status_id", entry.StatusID),
			zap.Error(err),
		)
	}
}

func clearRootRuntimeStatus(ctx context.Context) {
	store := runtimeStatusStoreFromContext(ctx)
	sessionID := SessionIDFromContext(ctx)
	if store == nil || sessionID == "" {
		return
	}
	if err := store.ClearRuntimeStatus(ctx, sessionID); err != nil {
		logger.FromContext(ctx).Warn("runtime status cache cleanup failed",
			zap.String("op", "agent.runtime_status.clear"),
			zap.String("session_id", sessionID),
			zap.Error(err),
		)
	}
}

func (c *Confucius) resetRuntimeStatusAfterCompaction(
	ctx context.Context, recovered []Message, tools []byte, timestamp time.Time,
	budget RequestBudget, statusSeq *int64,
) []Message {
	clearRootRuntimeStatus(ctx)
	*statusSeq = 1
	status := newCurrentStatusForRequest(ctx, c.cfg.SystemPrompt, recovered, tools, timestamp, budget)
	status.RuntimeStatusSeq = *statusSeq
	// A compacted session starts a fresh replay epoch on the next turn, so this
	// projection-local status need not be persisted to Redis.
	return withInitialCurrentStatus(recovered, status)
}

func newCurrentStatusMessage(timestamp time.Time, usage *prompt.ContextUsage, preference ArtifactOutputPreference) Message {
	return Message{
		Role:          "user",
		Content:       currentStatusContent(prompt.RenderCurrentStatus(timestamp, usage), preference),
		RuntimeStatus: RuntimeStatusCurrent,
	}
}

func currentStatusContent(status string, preference ArtifactOutputPreference) string {
	if block := preference.block(); block != "" {
		return status + "\n\n" + block
	}
	return status
}

func newCurrentStatusForRequest(
	ctx context.Context, system string, messages []Message, tools []byte, timestamp time.Time, budget RequestBudget,
) Message {
	preference := ArtifactOutputPreferenceFromContext(ctx)
	if !budget.Valid() {
		return newCurrentStatusMessage(timestamp, nil, preference)
	}
	measurement := Message{
		Role:          "user",
		Content:       currentStatusContent(prompt.RenderCurrentStatusMeasurement(timestamp), preference),
		RuntimeStatus: RuntimeStatusCurrent,
	}
	candidate := withInitialCurrentStatus(messages, measurement)
	estimated := EstimateRenderedRequest(system, candidate, tools).Tokens
	return newCurrentStatusMessage(timestamp, &prompt.ContextUsage{
		EstimatedInputTokens:     estimated,
		InputBudgetTokens:        budget.InputTokens,
		EstimatedRemainingTokens: max(budget.InputTokens-estimated, 0),
	}, preference)
}

// EstimateCurrentStatusOverhead reserves one conservative current_status user
// message, including the turn's concrete artifact preference, in compaction
// candidates before the fresh status is actually built.
func EstimateCurrentStatusOverhead(ctx context.Context, timestamp time.Time) int {
	measurement := Message{
		Role: "user",
		Content: currentStatusContent(
			prompt.RenderCurrentStatusMeasurement(timestamp), ArtifactOutputPreferenceFromContext(ctx),
		),
		RuntimeStatus: RuntimeStatusCurrent,
	}
	return EstimateRenderedRequest("", []Message{measurement}, nil).Tokens
}

func newToolBudgetMessage(roundsUsed, maxRounds int) Message {
	return Message{
		Role:          "user",
		Content:       prompt.RenderToolBudget(roundsUsed, maxRounds),
		RuntimeStatus: RuntimeStatusToolBudget,
	}
}

func withInitialCurrentStatus(messages []Message, status Message) []Message {
	out := make([]Message, 0, len(messages)+1)
	out = append(out, messages...)
	return append(out, status)
}
