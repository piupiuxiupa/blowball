package agent

import (
	"context"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/sessionlog"
)

// withSystemAudit preserves withSystem's pure message construction and records
// the exact non-empty prompt at the point it enters the model request.
func withSystemAudit(ctx context.Context, prompt string, messages []Message) []Message {
	if prompt != "" {
		sessionlog.RecordContext(ctx, model.SessionLogEventContextInjected, sessionlog.ContextChange{
			Source: "system_prompt", Action: "prepend", Content: prompt, TargetStart: 0, TargetEnd: 0,
		})
	}
	return withSystem(prompt, messages)
}
