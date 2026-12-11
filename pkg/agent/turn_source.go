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

type citeSourcesKey struct{}

// WithCiteSources installs the current interactive turn's provenance choice.
// Executor.Start clears it for scheduled turns; sub-agents never inherit it as
// a tool/prompt capability because their construction does not opt in.
func WithCiteSources(ctx context.Context, enabled bool) context.Context {
	return context.WithValue(ctx, citeSourcesKey{}, enabled)
}

func citeSourcesEnabled(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	enabled, _ := ctx.Value(citeSourcesKey{}).(bool)
	return enabled && userInteractionToolsEnabled(ctx)
}
