package sessionlog

import (
	"context"
	"encoding/json"

	"go.uber.org/zap"

	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/model"
)

// ContextChange describes one actual mutation of model-visible context.
// Content is serialized in full; target positions are agent-message indexes.
type ContextChange struct {
	Source        string
	Action        string
	Content       any
	TargetStart   int
	TargetEnd     int
	TokenEstimate int
}

// RecordContext emits one context audit event without affecting orchestration.
func RecordContext(ctx context.Context, eventType model.SessionLogEventType, change ContextChange) {
	recorder := FromContext(ctx)
	if recorder == nil {
		return
	}
	payload, err := json.Marshal(struct {
		Source        string `json:"source"`
		Action        string `json:"action"`
		Content       any    `json:"content"`
		TargetStart   int    `json:"target_start"`
		TargetEnd     int    `json:"target_end"`
		TokenEstimate int    `json:"token_estimate,omitempty"`
	}{
		Source: change.Source, Action: change.Action, Content: change.Content,
		TargetStart: change.TargetStart, TargetEnd: change.TargetEnd, TokenEstimate: change.TokenEstimate,
	})
	if err != nil {
		logger.L().Warn("session audit context encode failed",
			zap.String("op", "sessionlog.context"), zap.Error(err))
		return
	}
	event := model.SessionLogEvent{EventType: eventType, PayloadJSON: string(payload)}
	if text, ok := change.Content.(string); ok {
		event.Content = text
	}
	recorder.Record(ctx, event)
}
