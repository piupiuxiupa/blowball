package sessionlog

import (
	"context"
	"time"
)

// RetryOptions is the non-secret effective retry policy for one LLM call.
type RetryOptions struct {
	Enabled        bool
	MaxAttempts    int
	InitialBackoff time.Duration
	MaxBackoff     time.Duration
	BudgetTokens   int
}

// TurnOptions carries only allowlisted turn configuration into audit events.
// Credentials, DSNs, API keys, and arbitrary config maps cannot be attached.
type TurnOptions struct {
	MaxContextTokens  int
	OutputFormat      string
	CiteSources       bool
	MaxTurnDuration   time.Duration
	StreamIdleTimeout time.Duration
	Retry             *RetryOptions
}

type turnOptionsContextKey struct{}

// WithTurnOptions attaches the turn-level options captured at turn admission.
func WithTurnOptions(ctx context.Context, options TurnOptions) context.Context {
	return context.WithValue(ctx, turnOptionsContextKey{}, options)
}

// WithRetryOptions overlays the effective per-call retry policy.
func WithRetryOptions(ctx context.Context, retry RetryOptions) context.Context {
	options := TurnOptionsFromContext(ctx)
	options.Retry = new(retry)
	return WithTurnOptions(ctx, options)
}

// TurnOptionsFromContext returns a copy of the current audit option value.
func TurnOptionsFromContext(ctx context.Context) TurnOptions {
	if ctx == nil {
		return TurnOptions{}
	}
	options, _ := ctx.Value(turnOptionsContextKey{}).(TurnOptions)
	return options
}
