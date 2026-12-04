package agent

import "context"

type scheduledTurnKey struct{}

// WithScheduledTurn marks a root construction as non-interactive. Scheduled
// turns retain orchestration tools but never expose user-interaction tools.
func WithScheduledTurn(ctx context.Context) context.Context {
	return context.WithValue(ctx, scheduledTurnKey{}, true)
}

func userInteractionToolsEnabled(ctx context.Context) bool {
	if ctx == nil {
		return true
	}
	scheduled, _ := ctx.Value(scheduledTurnKey{}).(bool)
	return !scheduled
}
