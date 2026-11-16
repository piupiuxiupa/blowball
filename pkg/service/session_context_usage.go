package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// SessionContextUsage is the latest durable turn's provider observation, not a
// live estimate of the next request. Snapshot fields are absent when unavailable.
type SessionContextUsage struct {
	Available bool   `json:"available"`
	SessionID string `json:"session_id"`
	*ContextUsageSnapshot
}

// ContextUsageSnapshot keeps the model window and input budget recorded by the
// same turn. RemainingTokens is always serialized, including zero.
type ContextUsageSnapshot struct {
	RunID             string    `json:"run_id"`
	Model             string    `json:"model"`
	ContextTokens     int       `json:"context_tokens"`
	MaxContextTokens  int       `json:"max_context_tokens"`
	InputBudgetTokens int       `json:"input_budget_tokens"`
	RemainingTokens   int       `json:"remaining_tokens"`
	MeasurementBasis  string    `json:"measurement_basis"`
	MeasuredAt        time.Time `json:"measured_at"`
}

// GetContextUsage reads only the newest MySQL usage row. Missing or incomplete
// metadata is unavailable; storage and JSON decoding errors are propagated.
// The caller must validate session ownership before calling this method.
func (s *SessionService) GetContextUsage(ctx context.Context, sessionID string) (SessionContextUsage, error) {
	out := SessionContextUsage{SessionID: sessionID}
	row, err := s.mysql.LatestTurnUsage(ctx, sessionID)
	if err != nil {
		return out, fmt.Errorf("session.context_usage: read latest usage: %w", err)
	}
	if row == nil {
		return out, nil
	}
	var usage struct {
		Meta struct {
			ContextTokens     int `json:"context_tokens"`
			MaxContextTokens  int `json:"max_context_tokens"`
			InputBudgetTokens int `json:"input_budget_tokens"`
		} `json:"meta"`
	}
	if err := json.Unmarshal([]byte(row.UsageJSON), &usage); err != nil {
		return out, fmt.Errorf("session.context_usage: decode usage: %w", err)
	}
	meta := usage.Meta
	if meta.ContextTokens <= 0 || meta.MaxContextTokens <= 0 || meta.InputBudgetTokens <= 0 ||
		strings.TrimSpace(row.Model) == "" || strings.TrimSpace(row.TraceID) == "" || row.CreatedAt.IsZero() {
		return out, nil
	}
	out.Available = true
	out.ContextUsageSnapshot = &ContextUsageSnapshot{
		RunID:             row.TraceID,
		Model:             row.Model,
		ContextTokens:     meta.ContextTokens,
		MaxContextTokens:  meta.MaxContextTokens,
		InputBudgetTokens: meta.InputBudgetTokens,
		RemainingTokens:   max(meta.InputBudgetTokens-meta.ContextTokens, 0),
		MeasurementBasis:  "last_turn_provider_usage",
		MeasuredAt:        row.CreatedAt.UTC(),
	}
	return out, nil
}
