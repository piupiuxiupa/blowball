package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/lush/blowball/pkg/model"
)

// RecordTurnSelection overwrites the session's read-only mirror with the raw
// request selection of the turn that just started. The values are the request
// parameters as the client sent them — trimmed the way modelselect.Resolve
// trims them — never the resolved selection a turn runs with; an omitted
// parameter stays empty and is stored as NULL.
//
// The mirror is display state for GET /api/v1/sessions/:session_id. Callers
// must not read it back to resolve a request, and treat a returned error as
// non-fatal: it only means the detail lags one turn.
func (s *SessionService) RecordTurnSelection(ctx context.Context, sessionID string, sel model.TurnSelection) error {
	sel.Model = strings.TrimSpace(sel.Model)
	sel.ReasoningEffort = strings.TrimSpace(sel.ReasoningEffort)
	if err := s.mysql.UpdateSessionTurnSelection(ctx, sessionID, sel); err != nil {
		return fmt.Errorf("session.record_turn_selection: %w", err)
	}
	return nil
}
