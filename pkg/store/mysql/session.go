package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/dialect"
)

// ErrScheduledSessionConflict reports that an idempotent scheduled-session
// creation found an existing row with a different task/occurrence/run identity.
// It is never retried as a transient failure.
var ErrScheduledSessionConflict = errors.New("scheduled session identity conflict")

// ErrScheduledResultViewNotApplicable reports that a live owned scheduled
// session exists but its result_viewed state is NULL, so an acknowledgement
// must not be recorded.
var ErrScheduledResultViewNotApplicable = errors.New("scheduled session result view not applicable")

// CreateSession persists an interactive session row. A session carrying
// scheduled-task identity is rejected: task conversations must use the
// scheduled table group, never an ordinary placeholder row.
func (s *SessionStore) CreateSession(ctx context.Context, sess model.Session) error {
	if s.scheduled() {
		_, err := s.CreateScheduledSession(ctx, sess)
		return err
	}
	if sess.TaskID != "" || sess.OccurrenceID != "" {
		return fmt.Errorf("mysql.CreateSession: interactive session cannot carry task identity")
	}
	query := `INSERT INTO ` + s.tables.Sessions + ` (session_id, user_id, trace_id)
VALUES (:session_id, :user_id, :trace_id)`
	logQuery(ctx, "session.create", query)
	_, err := sqlx.NamedExecContext(ctx, s.db, query, sess)
	return err
}

// CreateScheduledSession idempotently creates the one session belonging to an
// occurrence. The stable session/occurrence/run identity is pre-allocated by
// the Scheduler, so a repeated preparation must return the SAME row. A
// duplicate key with a different task/occurrence/run/owner identity is a hard
// conflict — never a second session and never a silent overwrite.
func (s *SessionStore) CreateScheduledSession(ctx context.Context, sess model.Session) (*model.Session, error) {
	if !s.scheduled() {
		return nil, fmt.Errorf("mysql.CreateScheduledSession: store is not bound to the scheduled source")
	}
	if sess.SessionID == "" || sess.UserID == "" || sess.TaskID == "" || sess.OccurrenceID == "" || sess.RunID == "" {
		return nil, fmt.Errorf("mysql.CreateScheduledSession: session/user/task/occurrence/run identities are required")
	}
	query := `INSERT INTO ` + s.tables.Sessions + `
    (session_id, user_id, task_id, occurrence_id, run_id, trace_id)
VALUES (:session_id, :user_id, :task_id, :occurrence_id, :run_id, :trace_id)` + s.db.d.NoOpUpsertClause(nil, "ON DUPLICATE KEY UPDATE session_id = session_id")
	logQuery(ctx, "scheduled_session.create", query)
	if _, err := sqlx.NamedExecContext(ctx, s.db, query, sess); err != nil {
		return nil, err
	}
	existing, err := s.GetScheduledSessionByID(ctx, sess.SessionID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, fmt.Errorf("mysql.CreateScheduledSession: created row is not readable")
	}
	if existing.UserID != sess.UserID || existing.TaskID != sess.TaskID ||
		existing.OccurrenceID != sess.OccurrenceID || existing.RunID != sess.RunID {
		return nil, fmt.Errorf("%w: session %s", ErrScheduledSessionConflict, sess.SessionID)
	}
	return existing, nil
}

// GetSessionByID returns the session matching sessionID from this view's table
// group, or (nil, nil) when no such session exists. There is no cross-table
// fallback: an ID that exists in the other group reads as missing.
func (s *SessionStore) GetSessionByID(ctx context.Context, sessionID string) (*model.Session, error) {
	if s.scheduled() {
		return s.GetScheduledSessionByID(ctx, sessionID)
	}
	query := `SELECT session_id, user_id, trace_id, update_time, create_time, context_compacted, converted_from_scheduled_session_id,
       last_model, last_reasoning_effort, last_output_format, last_cite_sources
FROM ` + s.tables.Sessions + `
WHERE session_id = ?
LIMIT 1`
	logQuery(ctx, "session.get_by_id", query, sessionID)

	var sess model.Session
	err := s.db.GetContext(ctx, &sess, query, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sess.HydrateSource(s.source)
	return &sess, nil
}

// GetScheduledSessionByID is the scheduled-group read. It carries the task
// linkage so callers can validate occurrence/run provenance without trusting a
// client-supplied label.
func (s *SessionStore) GetScheduledSessionByID(ctx context.Context, sessionID string) (*model.Session, error) {
	if !s.scheduled() {
		return nil, fmt.Errorf("mysql.GetScheduledSessionByID: store is not bound to the scheduled source")
	}
	query := `SELECT session_id, user_id, task_id, occurrence_id, run_id, trace_id,
       update_time, create_time, context_compacted, result_viewed
FROM ` + s.tables.Sessions + `
WHERE session_id = ?
LIMIT 1`
	logQuery(ctx, "scheduled_session.get_by_id", query, sessionID)

	var sess model.Session
	err := s.db.GetContext(ctx, &sess, query, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sess.HydrateSource(s.source)
	return &sess, nil
}

// ListSessionsByUser returns every session for the given user ordered by
// update_time DESC.
func (s *SessionStore) ListSessionsByUser(ctx context.Context, userID string) ([]model.Session, error) {
	cols := `session_id, user_id, trace_id, update_time, create_time, context_compacted`
	if s.scheduled() {
		cols = `session_id, user_id, task_id, occurrence_id, run_id, trace_id, update_time, create_time, context_compacted`
	}
	query := `SELECT ` + cols + ` FROM ` + s.tables.Sessions + ` WHERE user_id = ? ORDER BY update_time DESC`
	logQuery(ctx, "session.list_by_user", query, userID)

	var sessions []model.Session
	if err := s.db.SelectContext(ctx, &sessions, query, userID); err != nil {
		return nil, err
	}
	for i := range sessions {
		sessions[i].HydrateSource(s.source)
	}
	return sessions, nil
}

// SessionWithTitle mirrors the joined sessions+titles row projected by
// ListSessionsWithTitle. Title is empty when no titles row exists.
type SessionWithTitle struct {
	SessionID        string    `db:"session_id"        json:"session_id"`
	UserID           string    `db:"user_id"           json:"user_id"`
	TraceID          string    `db:"trace_id"          json:"trace_id"`
	UpdateTime       time.Time `db:"update_time"       json:"update_time"`
	CreateTime       time.Time `db:"create_time"       json:"create_time"`
	ContextCompacted bool      `db:"context_compacted" json:"context_compacted"`
	Title            string    `db:"title"             json:"title"`
	// Scheduled linkage; zero for interactive rows.
	TaskID       string `db:"task_id"       json:"task_id,omitempty"`
	OccurrenceID string `db:"occurrence_id" json:"occurrence_id,omitempty"`
	RunID        string `db:"run_id"        json:"run_id,omitempty"`
	// ResultViewed mirrors scheduled_sessions.result_viewed (migration 043);
	// nil for interactive rows and untracked scheduled sessions.
	ResultViewed *bool `db:"result_viewed" json:"result_viewed"`
}

// ListSessionsWithTitle returns one owner page and its pre-pagination count.
// The count deliberately scans only the main table; titles are joined only for
// the current page.
func (s *SessionStore) ListSessionsWithTitle(ctx context.Context, userID string, filter model.HistoryListFilter) ([]SessionWithTitle, int64, error) {
	filter = normalizeHistoryListFilter(filter)
	timeColumn := "s.update_time"
	indexName := "idx_sessions_user_update"
	if filter.TimeField == "create_time" {
		timeColumn = "s.create_time"
		indexName = "idx_sessions_user_create"
	}
	// COUNT has no ORDER BY; MySQL may otherwise pick another covering index
	// and scan every owner row instead of the selected time range.
	tableRef := s.db.d.UseIndex(s.tables.Sessions, "s", indexName)
	where := "WHERE s.user_id = ?"
	args := []any{userID}
	if filter.StartTime != nil {
		where += " AND " + timeColumn + " >= ?"
		args = append(args, *filter.StartTime)
	}
	if filter.EndTime != nil {
		where += " AND " + timeColumn + " < ?"
		args = append(args, *filter.EndTime)
	}

	countQuery := `SELECT COUNT(*) FROM ` + tableRef + ` ` + where
	logQuery(ctx, "session.count", countQuery, args...)
	var count int64
	if err := s.db.GetContext(ctx, &count, countQuery, args...); err != nil {
		return nil, 0, err
	}

	var query string
	if s.scheduled() {
		query = `SELECT s.session_id AS session_id, s.user_id AS user_id, s.task_id AS task_id,
       s.occurrence_id AS occurrence_id, s.run_id AS run_id, s.trace_id AS trace_id,
       s.update_time AS update_time, s.create_time AS create_time,
       s.context_compacted AS context_compacted, COALESCE(t.title, '') AS title
FROM ` + tableRef + `
LEFT JOIN ` + s.tables.Titles + ` t ON t.session_id = s.session_id
` + where + `
ORDER BY ` + timeColumn + ` DESC, s.session_id DESC
LIMIT ? OFFSET ?`
	} else {
		query = `SELECT s.session_id AS session_id, s.user_id AS user_id, s.trace_id AS trace_id,
       s.update_time AS update_time, s.create_time AS create_time,
       s.context_compacted AS context_compacted,
       COALESCE(t.title, '') AS title
FROM ` + tableRef + `
LEFT JOIN ` + s.tables.Titles + ` t ON t.session_id = s.session_id
` + where + `
ORDER BY ` + timeColumn + ` DESC, s.session_id DESC
LIMIT ? OFFSET ?`
	}
	pageArgs := append(append([]any{}, args...), filter.Limit, filter.Offset)
	logQuery(ctx, "session.list_with_title", query, pageArgs...)
	var rows []SessionWithTitle
	if err := s.db.SelectContext(ctx, &rows, query, pageArgs...); err != nil {
		return nil, 0, err
	}
	return rows, count, nil
}

func normalizeHistoryListFilter(filter model.HistoryListFilter) model.HistoryListFilter {
	if filter.TimeField == "" {
		filter.TimeField = "update_time"
	}
	if filter.Limit < 1 {
		filter.Limit = 20
	}
	if filter.Limit > 100 {
		filter.Limit = 100
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	return filter
}

// ListScheduledSessions returns one scheduled-table owner page and its exact
// pre-pagination count. Optional task and time predicates are added once and
// shared by both statements; no ordinary-table fallback exists.
func (s *SessionStore) ListScheduledSessions(ctx context.Context, userID, taskID string, filter model.HistoryListFilter) ([]SessionWithTitle, int64, error) {
	if !s.scheduled() {
		return nil, 0, fmt.Errorf("mysql.ListScheduledSessions: store is not bound to the scheduled source")
	}
	filter = normalizeHistoryListFilter(filter)
	timeColumn := "s.update_time"
	indexName := "idx_scheduled_sessions_user_update"
	if filter.TimeField == "create_time" {
		timeColumn = "s.create_time"
		indexName = "idx_scheduled_sessions_user_create"
	}
	if taskID != "" {
		indexName = "idx_scheduled_sessions_task_updated"
		if filter.TimeField == "create_time" {
			indexName = "idx_scheduled_sessions_task_created"
		}
	}
	tableRef := s.db.d.UseIndex(s.tables.Sessions, "s", indexName)
	where := "WHERE s.user_id = ?"
	args := []any{userID}
	if taskID != "" {
		where += " AND s.task_id = ?"
		args = append(args, taskID)
	}
	if filter.StartTime != nil {
		where += " AND " + timeColumn + " >= ?"
		args = append(args, *filter.StartTime)
	}
	if filter.EndTime != nil {
		where += " AND " + timeColumn + " < ?"
		args = append(args, *filter.EndTime)
	}

	countQuery := `SELECT COUNT(*) FROM ` + tableRef + ` ` + where
	logQuery(ctx, "scheduled_session.count", countQuery, args...)
	var count int64
	if err := s.db.GetContext(ctx, &count, countQuery, args...); err != nil {
		return nil, 0, err
	}

	query := `SELECT s.session_id AS session_id, s.user_id AS user_id, s.task_id AS task_id,
       s.occurrence_id AS occurrence_id, s.run_id AS run_id, s.trace_id AS trace_id,
       s.update_time AS update_time, s.create_time AS create_time,
       s.context_compacted AS context_compacted, s.result_viewed AS result_viewed,
       COALESCE(t.title, '') AS title
FROM ` + tableRef + `
LEFT JOIN ` + s.tables.Titles + ` t ON t.session_id = s.session_id
` + where + `
ORDER BY ` + timeColumn + ` DESC, s.session_id DESC
LIMIT ? OFFSET ?`
	pageArgs := append(append([]any{}, args...), filter.Limit, filter.Offset)
	logQuery(ctx, "scheduled_session.list", query, pageArgs...)
	var rows []SessionWithTitle
	if err := s.db.SelectContext(ctx, &rows, query, pageArgs...); err != nil {
		return nil, 0, err
	}
	return rows, count, nil
}

// MarkScheduledSessionResultViewed atomically acknowledges one owned live task
// session's final result. It locks only the scheduled_sessions row matching
// sessionID and userID (never archives or ordinary tables) and returns:
//   - (false, nil) when no such live row exists (missing, deleted, ordinary or
//     another user's session);
//   - (true, nil) when FALSE becomes TRUE, or TRUE is acknowledged again;
//   - (false, ErrScheduledResultViewNotApplicable) when result_viewed is NULL.
//
// The acknowledgement and an idempotent repeat preserve update_time.
func (s *SessionStore) MarkScheduledSessionResultViewed(ctx context.Context, userID, sessionID string) (bool, error) {
	if !s.scheduled() {
		return false, fmt.Errorf("mysql.MarkScheduledSessionResultViewed: store is not bound to the scheduled source")
	}
	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("mysql.MarkScheduledSessionResultViewed: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var viewed sql.NullBool
	err = tx.GetContext(ctx, &viewed, `SELECT result_viewed FROM `+s.tables.Sessions+`
WHERE session_id = ? AND user_id = ? FOR UPDATE`, sessionID, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("mysql.MarkScheduledSessionResultViewed: lock: %w", err)
	}
	if !viewed.Valid {
		return false, ErrScheduledResultViewNotApplicable
	}
	if !viewed.Bool {
		update := `UPDATE ` + s.tables.Sessions + ` SET result_viewed = TRUE, update_time = update_time
WHERE session_id = ? AND user_id = ? AND result_viewed = FALSE`
		if s.db.d.Backend() == dialect.PostgresBackend {
			// The SQL pins update_time explicitly (update_time = update_time);
			// MySQL treats that as an explicit assignment and skips ON UPDATE.
			// PostgreSQL's trigger cannot see the SET list, so suppress the shared
			// trigger for this transaction-local write.
			update = `UPDATE ` + s.tables.Sessions + ` SET result_viewed = TRUE
WHERE session_id = ? AND user_id = ? AND result_viewed = FALSE`
			if err := suppressScheduledSessionUpdateTime(ctx, tx); err != nil {
				return false, fmt.Errorf("mysql.MarkScheduledSessionResultViewed: suppress update_time: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, update, sessionID, userID); err != nil {
			return false, fmt.Errorf("mysql.MarkScheduledSessionResultViewed: acknowledge: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("mysql.MarkScheduledSessionResultViewed: commit: %w", err)
	}
	return true, nil
}

// suppressScheduledSessionUpdateTime disables the shared PostgreSQL
// update_time trigger for the current transaction. MySQL writes instead pin
// update_time with an explicit self-assignment.
func suppressScheduledSessionUpdateTime(ctx context.Context, tx *Tx) error {
	_, err := tx.ExecContext(ctx, "SELECT set_config('blowball.suppress_update_time', 'on', true)")
	return err
}

// UpdateSessionTime touches the source's session row so it bubbles to the top
// of the list.
func (s *SessionStore) UpdateSessionTime(ctx context.Context, sessionID string) error {
	query := `UPDATE ` + s.tables.Sessions + ` SET update_time = NOW() WHERE session_id = ?`
	logQuery(ctx, "session.update_time", query, sessionID)
	_, err := s.db.ExecContext(ctx, query, sessionID)
	return err
}

// UpdateSessionTurnSelection overwrites the session row's read-only mirror
// with the raw request selection of its most recently started turn (migration
// 038). An empty value is stored as NULL. The statement pins update_time so
// the mirror never reorders the session list on its own — that timestamp is
// refreshed by the message persistence paths. A view bound to the scheduled
// table group rejects the call: scheduled_sessions carries no such columns.
func (s *SessionStore) UpdateSessionTurnSelection(ctx context.Context, sessionID string, sel model.TurnSelection) error {
	if s.scheduled() {
		return fmt.Errorf("mysql.UpdateSessionTurnSelection: store is bound to the scheduled source")
	}
	query := `UPDATE ` + s.tables.Sessions + `
SET last_model = ?, last_reasoning_effort = ?, last_output_format = ?, last_cite_sources = ?, update_time = update_time
WHERE session_id = ?`
	args := []any{nullIfEmpty(sel.Model), nullIfEmpty(sel.ReasoningEffort), nullIfEmpty(sel.OutputFormat), sel.CiteSources, sessionID}
	logQuery(ctx, "session.update_turn_selection", query, args...)
	if s.db.d.Backend() == dialect.PostgresBackend {
		// The SQL pins update_time explicitly (update_time = update_time);
		// MySQL treats that as an explicit assignment and skips ON UPDATE.
		// PostgreSQL's trigger cannot see the SET list, so suppress the shared
		// trigger for this read-modify-write statement.
		tx, err := s.db.BeginTxx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, "SELECT set_config('blowball.suppress_update_time', 'on', true)"); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}
		return tx.Commit()
	}
	_, err := s.db.ExecContext(ctx, query, args...)
	return err
}

// nullIfEmpty maps an unspecified (empty) mirror value to a SQL NULL.
func nullIfEmpty(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// DeleteSession archives the session's conversation rows into the mirror
// tables and purges the live row in one transaction. The cascade removes child
// rows; the archive captures the conversation-bearing ones.
func (s *SessionStore) DeleteSession(ctx context.Context, sessionID string) error {
	if s.scheduled() {
		return s.deleteScheduledSession(ctx, sessionID)
	}
	deletionID := newDeletionID()
	deletedAt := time.Now().UTC()
	logQuery(ctx, "session.delete_archive", "archive "+s.tables.Sessions, deletionID, deletedAt, sessionID)

	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("mysql.DeleteSession: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	archive := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO ` + s.tables.SessionsDeleted + ` (session_id, user_id, trace_id, update_time, create_time, converted_from_scheduled_session_id, last_model, last_reasoning_effort, last_output_format, last_cite_sources, deletion_id, deleted_at)
SELECT session_id, user_id, trace_id, update_time, create_time, converted_from_scheduled_session_id, last_model, last_reasoning_effort, last_output_format, last_cite_sources, ?, ? FROM ` + s.tables.Sessions + ` WHERE session_id = ?`,
			[]any{deletionID, deletedAt, sessionID}},
		{`INSERT INTO ` + s.tables.TitlesDeleted + ` (session_id, title, trace_id, update_time, create_time, deletion_id, deleted_at)
SELECT session_id, title, trace_id, update_time, create_time, ?, ? FROM ` + s.tables.Titles + ` WHERE session_id = ?`,
			[]any{deletionID, deletedAt, sessionID}},
		{`INSERT INTO ` + s.tables.MessagesDeleted + ` (id, session_id, msg_time, agent, msg_index, role, event_type, content, attachments_json, trace_id, update_time, deletion_id, deleted_at)
SELECT id, session_id, msg_time, agent, msg_index, role, event_type, content, attachments_json, trace_id, update_time, ?, ? FROM ` + s.tables.Messages + ` WHERE session_id = ?`,
			[]any{deletionID, deletedAt, sessionID}},
		{`INSERT INTO ` + s.tables.AttachmentsDeleted + ` (id, user_id, session_id, filename, mime, size, message_id, create_time, deleted_at, deletion_id)
SELECT id, user_id, session_id, filename, mime, size, message_id, create_time, ?, ? FROM ` + s.tables.Attachments + ` WHERE session_id = ?`,
			[]any{deletedAt, deletionID, sessionID}},
	}
	for _, a := range archive {
		if _, err := tx.ExecContext(ctx, a.query, a.args...); err != nil {
			return fmt.Errorf("mysql.DeleteSession: archive: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM `+s.tables.Sessions+` WHERE session_id = ?`, sessionID); err != nil {
		return fmt.Errorf("mysql.DeleteSession: purge: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("mysql.DeleteSession: commit: %w", err)
	}
	return nil
}

// deleteScheduledSession archives the scheduled conversation group. The
// scheduled session mirror carries the task/occurrence/run provenance so a
// deleted occurrence remains attributable.
func (s *SessionStore) deleteScheduledSession(ctx context.Context, sessionID string) error {
	deletionID := newDeletionID()
	deletedAt := time.Now().UTC()
	logQuery(ctx, "scheduled_session.delete_archive", "archive "+s.tables.Sessions, deletionID, deletedAt, sessionID)

	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("mysql.DeleteScheduledSession: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	archive := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO ` + s.tables.SessionsDeleted + ` (session_id, user_id, task_id, occurrence_id, run_id, trace_id, context_compacted, result_viewed, update_time, create_time, deletion_id, deleted_at)
SELECT session_id, user_id, task_id, occurrence_id, run_id, trace_id, context_compacted, result_viewed, update_time, create_time, ?, ? FROM ` + s.tables.Sessions + ` WHERE session_id = ?`,
			[]any{deletionID, deletedAt, sessionID}},
		{`INSERT INTO ` + s.tables.TitlesDeleted + ` (session_id, title, trace_id, update_time, create_time, deletion_id, deleted_at)
SELECT session_id, title, trace_id, update_time, create_time, ?, ? FROM ` + s.tables.Titles + ` WHERE session_id = ?`,
			[]any{deletionID, deletedAt, sessionID}},
		{`INSERT INTO ` + s.tables.MessagesDeleted + ` (id, session_id, msg_time, agent, msg_index, role, event_type, content, attachments_json, trace_id, update_time, deletion_id, deleted_at)
SELECT id, session_id, msg_time, agent, msg_index, role, event_type, content, attachments_json, trace_id, update_time, ?, ? FROM ` + s.tables.Messages + ` WHERE session_id = ?`,
			[]any{deletionID, deletedAt, sessionID}},
		{`INSERT INTO ` + s.tables.AttachmentsDeleted + ` (id, user_id, session_id, filename, mime, size, message_id, create_time, deleted_at, deletion_id)
SELECT id, user_id, session_id, filename, mime, size, message_id, create_time, ?, ? FROM ` + s.tables.Attachments + ` WHERE session_id = ?`,
			[]any{deletedAt, deletionID, sessionID}},
	}
	for _, a := range archive {
		if _, err := tx.ExecContext(ctx, a.query, a.args...); err != nil {
			return fmt.Errorf("mysql.DeleteScheduledSession: archive: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM `+s.tables.Sessions+` WHERE session_id = ?`, sessionID); err != nil {
		return fmt.Errorf("mysql.DeleteScheduledSession: purge: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("mysql.DeleteScheduledSession: commit: %w", err)
	}
	return nil
}

// SessionContentExists checks whether a session row still exists in the table
// group named by its explicit source. It is used only to annotate historical
// occurrences with "content deleted"; it never infers a source by fallback.
func (s *Store) SessionContentExists(ctx context.Context, source model.SessionSource, sessionID string) (bool, error) {
	if !source.Valid() {
		return false, fmt.Errorf("mysql.SessionContentExists: invalid source %q", source)
	}
	sess, err := s.ForSource(source).GetSessionByID(ctx, sessionID)
	if err != nil {
		return false, err
	}
	return sess != nil, nil
}

// ── interactive-source compatibility wrappers ──────────────────────────────
//
// The raw *Store keeps its pre-split method surface bound to the interactive
// table group. Production scheduling code receives an explicit ForSource view,
// so these wrappers can never serve a scheduled write.

// CreateSession persists an interactive session.
func (s *Store) CreateSession(ctx context.Context, sess model.Session) error {
	return s.ForSource(model.SessionSourceInteractive).CreateSession(ctx, sess)
}

// GetSessionByID reads an interactive session.
func (s *Store) GetSessionByID(ctx context.Context, sessionID string) (*model.Session, error) {
	return s.ForSource(model.SessionSourceInteractive).GetSessionByID(ctx, sessionID)
}

// ListSessionsByUser lists an interactive user's sessions.
func (s *Store) ListSessionsByUser(ctx context.Context, userID string) ([]model.Session, error) {
	return s.ForSource(model.SessionSourceInteractive).ListSessionsByUser(ctx, userID)
}

// ListSessionsWithTitle lists an interactive user's sessions with titles.
func (s *Store) ListSessionsWithTitle(ctx context.Context, userID string, filter model.HistoryListFilter) ([]SessionWithTitle, int64, error) {
	return s.ForSource(model.SessionSourceInteractive).ListSessionsWithTitle(ctx, userID, filter)
}

// UpdateSessionTime touches an interactive session.
func (s *Store) UpdateSessionTime(ctx context.Context, sessionID string) error {
	return s.ForSource(model.SessionSourceInteractive).UpdateSessionTime(ctx, sessionID)
}

// UpdateSessionTurnSelection overwrites an interactive session's turn-selection mirror.
func (s *Store) UpdateSessionTurnSelection(ctx context.Context, sessionID string, sel model.TurnSelection) error {
	return s.ForSource(model.SessionSourceInteractive).UpdateSessionTurnSelection(ctx, sessionID, sel)
}

// DeleteSession archives and purges an interactive session.
func (s *Store) DeleteSession(ctx context.Context, sessionID string) error {
	return s.ForSource(model.SessionSourceInteractive).DeleteSession(ctx, sessionID)
}
