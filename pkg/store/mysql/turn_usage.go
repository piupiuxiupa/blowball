package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/lush/blowball/pkg/model"
)

// SaveTurnUsage inserts one turn cost row into this view's usage table.
func (s *SessionStore) SaveTurnUsage(ctx context.Context, tu model.TurnUsage) error {
	query := `INSERT INTO ` + s.tables.TurnUsage + ` (session_id, trace_id, user_id, usage_json, total_tokens, model, context_tokens)
VALUES (:session_id, :trace_id, :user_id, :usage_json, :total_tokens, NULLIF(:model, ''), :context_tokens)`
	logQuery(ctx, "turn_usage.save", query)
	_, err := s.db.NamedExecContext(ctx, query, tu)
	return err
}

// LatestTurnUsage returns this session's newest usage row by id, or (nil, nil)
// when no turn has been recorded. Incomplete rows are returned without fallback.
func (s *SessionStore) LatestTurnUsage(ctx context.Context, sessionID string) (*model.TurnUsage, error) {
	query := `SELECT id, session_id, trace_id, user_id, usage_json, total_tokens,
       COALESCE(model, '') AS model, context_tokens, created_at
FROM ` + s.tables.TurnUsage + ` WHERE session_id = ? ORDER BY id DESC LIMIT 1`
	logQuery(ctx, "turn_usage.latest", query, sessionID)
	var row model.TurnUsage
	if err := s.db.GetContext(ctx, &row, query, sessionID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("turn_usage.latest: %w", err)
	}
	return &row, nil
}

// SaveTurnUsage writes the interactive turn_usage table.
func (s *Store) SaveTurnUsage(ctx context.Context, tu model.TurnUsage) error {
	return s.ForSource(model.SessionSourceInteractive).SaveTurnUsage(ctx, tu)
}

// LatestTurnUsage reads the interactive turn_usage table.
func (s *Store) LatestTurnUsage(ctx context.Context, sessionID string) (*model.TurnUsage, error) {
	return s.ForSource(model.SessionSourceInteractive).LatestTurnUsage(ctx, sessionID)
}
