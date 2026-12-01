package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	gomysql "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/lush/blowball/pkg/model"
)

// ErrScheduledConversionNotFound hides missing, wrong-source, and foreign-owner
// conversion sources or mappings behind one API-safe error.
var ErrScheduledConversionNotFound = errors.New("scheduled session conversion not found")

// ErrScheduledConversionOutcomeUnknown prevents file cleanup when the database
// cannot establish whether a conversion committed. An orphan directory is safe
// to clean later; deleting files for a committed session is not.
var ErrScheduledConversionOutcomeUnknown = errors.New("scheduled session conversion outcome unknown")

// ScheduledConversion identifies one explicit copy attempt. TargetSessionID is
// pre-allocated by the service so attachment files can be prepared before the
// database transaction commits.
type ScheduledConversion struct {
	SourceSessionID string
	TargetSessionID string
	UserID          string
	TraceID         string
}

// ScheduledConversionResult returns the one live target. Created is false when
// the persisted mapping already existed or a concurrent conversion won.
type ScheduledConversionResult struct {
	SessionID string
	Created   bool
}

// ScheduledConversionPlan is the read-only preflight used before the execution
// guard and file stage. Existing mappings need neither guard nor attachments.
type ScheduledConversionPlan struct {
	ExistingSessionID string
	Attachments       []model.Attachment
}

// LookupScheduledConversion validates the source and owner, returns an existing
// live mapping, and otherwise lists exactly the attachment bytes to prepare.
func (s *Store) LookupScheduledConversion(ctx context.Context, sourceSessionID, userID string) (*ScheduledConversionPlan, error) {
	source, err := s.ForSource(model.SessionSourceScheduled).GetScheduledSessionByID(ctx, sourceSessionID)
	if err != nil {
		return nil, fmt.Errorf("mysql.LookupScheduledConversion: source: %w", err)
	}
	if source == nil || source.UserID != userID {
		return nil, ErrScheduledConversionNotFound
	}
	existing, err := lookupConversionMapping(ctx, s.db, sourceSessionID, userID, false)
	if err != nil {
		return nil, err
	}
	plan := &ScheduledConversionPlan{ExistingSessionID: existing, Attachments: []model.Attachment{}}
	if existing != "" {
		return plan, nil
	}
	query := `SELECT id, user_id, session_id, filename, mime, size, message_id, create_time
FROM scheduled_attachments WHERE session_id = ? AND user_id = ? ORDER BY create_time, id`
	logQuery(ctx, "scheduled_conversion.attachments", query, sourceSessionID)
	if err := s.db.SelectContext(ctx, &plan.Attachments, query, sourceSessionID, userID); err != nil {
		return nil, fmt.Errorf("mysql.LookupScheduledConversion: attachments: %w", err)
	}
	return plan, nil
}

// ConvertScheduledSession creates a complete interactive copy in one
// transaction. Numeric primary keys always come from the target tables; stable
// tool, sub-agent, and attachment identities remain unchanged.
func (s *Store) ConvertScheduledSession(ctx context.Context, conversion ScheduledConversion) (ScheduledConversionResult, error) {
	if conversion.SourceSessionID == "" || conversion.UserID == "" {
		return ScheduledConversionResult{}, ErrScheduledConversionNotFound
	}
	targetUUID, err := uuid.Parse(conversion.TargetSessionID)
	if err != nil || targetUUID.Version() != uuid.Version(7) || conversion.TargetSessionID == conversion.SourceSessionID {
		return ScheduledConversionResult{}, fmt.Errorf("mysql.ConvertScheduledSession: target must be a distinct uuid v7")
	}

	tx, err := s.db.BeginTxx(ctx, nil)
	if err != nil {
		return ScheduledConversionResult{}, fmt.Errorf("mysql.ConvertScheduledSession: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var source model.Session
	sourceQuery := `SELECT session_id, user_id, context_compacted FROM scheduled_sessions WHERE session_id = ? FOR UPDATE`
	logQuery(ctx, "scheduled_conversion.lock_source", sourceQuery, conversion.SourceSessionID)
	if err := tx.GetContext(ctx, &source, sourceQuery, conversion.SourceSessionID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ScheduledConversionResult{}, ErrScheduledConversionNotFound
		}
		return ScheduledConversionResult{}, fmt.Errorf("mysql.ConvertScheduledSession: lock source: %w", err)
	}
	if source.UserID != conversion.UserID {
		return ScheduledConversionResult{}, ErrScheduledConversionNotFound
	}
	// The source row lock already serializes conversions of this source. Do not
	// lock a missing mapping here: its secondary-index gap lock can deadlock two
	// different sources when both subsequently insert. The unique key remains
	// the final arbiter if a live mapping changes concurrently.
	existing, err := lookupConversionMapping(ctx, tx, conversion.SourceSessionID, conversion.UserID, false)
	if err != nil {
		return ScheduledConversionResult{}, err
	}
	if existing != "" {
		if err := tx.Commit(); err != nil {
			return ScheduledConversionResult{}, fmt.Errorf("mysql.ConvertScheduledSession: existing commit: %w", err)
		}
		return ScheduledConversionResult{SessionID: existing}, nil
	}

	sessionQuery := `INSERT INTO sessions
	(session_id, user_id, trace_id, context_compacted, converted_from_scheduled_session_id, create_time, update_time)
	VALUES (?, ?, ?, ?, ?, NOW(), NOW())`
	logQuery(ctx, "scheduled_conversion.create_session", sessionQuery, conversion.TargetSessionID)
	if _, err := tx.ExecContext(ctx, sessionQuery, conversion.TargetSessionID, conversion.UserID, conversion.TraceID, source.ContextCompacted, conversion.SourceSessionID); err != nil {
		if isConversionMappingConflict(err) {
			_ = tx.Rollback()
			return s.resolveConversionConflict(ctx, conversion, err)
		}
		return ScheduledConversionResult{}, fmt.Errorf("mysql.ConvertScheduledSession: create session: %w", err)
	}

	messageIDs, sourceMessages, err := copyConversionMessages(ctx, tx, conversion)
	if err != nil {
		return ScheduledConversionResult{}, err
	}
	if err := copyConversionAuxiliaryRows(ctx, tx, conversion); err != nil {
		return ScheduledConversionResult{}, err
	}
	if err := copyConversionAttachments(ctx, tx, conversion, messageIDs); err != nil {
		return ScheduledConversionResult{}, err
	}
	if err := copyConversionCompactions(ctx, tx, conversion, messageIDs, sourceMessages); err != nil {
		return ScheduledConversionResult{}, err
	}
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		return s.resolveConversionCommitOutcome(ctx, conversion, err)
	}
	return ScheduledConversionResult{SessionID: conversion.TargetSessionID, Created: true}, nil
}

// resolveConversionCommitOutcome distinguishes a committed/lost conversion from
// a confirmed rollback. Locking the candidate primary key waits out any commit
// still in flight; cancellation is detached only for this short reconciliation
// so a disconnected client cannot turn a committed copy into broken attachments.
func (s *Store) resolveConversionCommitOutcome(ctx context.Context, conversion ScheduledConversion, commitErr error) (ScheduledConversionResult, error) {
	reconcileCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	tx, err := s.db.BeginTxx(reconcileCtx, nil)
	if err != nil {
		return ScheduledConversionResult{}, errors.Join(commitErr, fmt.Errorf("%w: begin reconciliation: %v", ErrScheduledConversionOutcomeUnknown, err))
	}
	defer func() { _ = tx.Rollback() }()

	var row struct {
		UserID   string  `db:"user_id"`
		SourceID *string `db:"converted_from_scheduled_session_id"`
	}
	query := `SELECT user_id, converted_from_scheduled_session_id FROM sessions WHERE session_id = ? FOR UPDATE`
	logQuery(reconcileCtx, "scheduled_conversion.resolve_commit", query, conversion.TargetSessionID)
	err = tx.GetContext(reconcileCtx, &row, query, conversion.TargetSessionID)
	if err == nil {
		if row.UserID == conversion.UserID && row.SourceID != nil && *row.SourceID == conversion.SourceSessionID {
			return ScheduledConversionResult{SessionID: conversion.TargetSessionID, Created: true}, nil
		}
		return ScheduledConversionResult{}, commitErr
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return ScheduledConversionResult{}, errors.Join(commitErr, fmt.Errorf("%w: target read: %v", ErrScheduledConversionOutcomeUnknown, err))
	}
	existing, err := lookupConversionMapping(reconcileCtx, tx, conversion.SourceSessionID, conversion.UserID, true)
	if errors.Is(err, ErrScheduledConversionNotFound) {
		return ScheduledConversionResult{}, err
	}
	if err != nil {
		return ScheduledConversionResult{}, errors.Join(commitErr, fmt.Errorf("%w: mapping read: %v", ErrScheduledConversionOutcomeUnknown, err))
	}
	if existing != "" {
		return ScheduledConversionResult{SessionID: existing}, nil
	}
	return ScheduledConversionResult{}, commitErr
}

func lookupConversionMapping(ctx context.Context, q sqlx.QueryerContext, sourceSessionID, userID string, forUpdate bool) (string, error) {
	query := `SELECT session_id, user_id FROM sessions WHERE converted_from_scheduled_session_id = ?`
	if forUpdate {
		query += ` FOR UPDATE`
	}
	logQuery(ctx, "scheduled_conversion.lookup_mapping", query, sourceSessionID)
	var row struct {
		SessionID string `db:"session_id"`
		UserID    string `db:"user_id"`
	}
	if err := sqlx.GetContext(ctx, q, &row, query, sourceSessionID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", fmt.Errorf("mysql scheduled conversion mapping: %w", err)
	}
	if row.UserID != userID {
		return "", ErrScheduledConversionNotFound
	}
	return row.SessionID, nil
}

func isConversionMappingConflict(err error) bool {
	mysqlErr, ok := errors.AsType[*gomysql.MySQLError](err)
	return ok && mysqlErr.Number == 1062 && strings.Contains(mysqlErr.Message, "uk_sessions_converted_from_scheduled")
}

func (s *Store) resolveConversionConflict(ctx context.Context, conversion ScheduledConversion, conflict error) (ScheduledConversionResult, error) {
	existing, err := lookupConversionMapping(ctx, s.db, conversion.SourceSessionID, conversion.UserID, false)
	if err != nil {
		return ScheduledConversionResult{}, err
	}
	if existing == "" {
		return ScheduledConversionResult{}, fmt.Errorf("mysql.ConvertScheduledSession: conflict winner disappeared: %w", conflict)
	}
	return ScheduledConversionResult{SessionID: existing}, nil
}

func copyConversionMessages(ctx context.Context, tx *sqlx.Tx, conversion ScheduledConversion) (map[int64]int64, map[int64]model.Message, error) {
	query := `SELECT id, session_id, msg_time, agent, msg_index,
	       COALESCE(tool_call_id, '') AS tool_call_id, COALESCE(role, '') AS role,
	       event_type, COALESCE(status, '') AS status, content, attachments_json,
	       COALESCE(reasoning_content, '') AS reasoning_content, trace_id,
	       COALESCE(client_msg_id, '') AS client_msg_id, COALESCE(run_id, '') AS run_id,
	       COALESCE(agent_instance_id, '') AS agent_instance_id, update_time
	FROM scheduled_messages WHERE session_id = ?
	ORDER BY msg_time ASC, msg_index ASC, id ASC`
	logQuery(ctx, "scheduled_conversion.read_messages", query, conversion.SourceSessionID)
	var messages []model.Message
	if err := tx.SelectContext(ctx, &messages, query, conversion.SourceSessionID); err != nil {
		return nil, nil, fmt.Errorf("mysql scheduled conversion messages read: %w", err)
	}
	messageIDs := make(map[int64]int64, len(messages))
	sourceByID := make(map[int64]model.Message, len(messages))
	insert := `INSERT INTO messages
	(session_id, msg_time, agent, msg_index, tool_call_id, role, event_type, status, content,
	 attachments_json, reasoning_content, trace_id, client_msg_id, run_id, agent_instance_id, update_time)
	VALUES (?, ?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, NULLIF(?, ''), ?, ?, NULLIF(?, ''), ?, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), ?)`
	for _, message := range messages {
		logQuery(ctx, "scheduled_conversion.copy_message", insert, message.ID)
		result, err := tx.ExecContext(ctx, insert,
			conversion.TargetSessionID, message.MsgTime, message.Agent, message.MsgIndex, message.ToolCallID,
			message.Role, message.EventType, message.Status, message.Content, message.AttachmentsJSON,
			message.ReasoningContent, message.TraceID, message.ClientMsgID, message.RunID, message.AgentInstanceID, message.UpdateTime)
		if err != nil {
			return nil, nil, fmt.Errorf("mysql scheduled conversion message %d: %w", message.ID, err)
		}
		newID, err := result.LastInsertId()
		if err != nil || newID == 0 {
			return nil, nil, fmt.Errorf("mysql scheduled conversion message %d: invalid target id", message.ID)
		}
		messageIDs[message.ID] = newID
		sourceByID[message.ID] = message
	}
	return messageIDs, sourceByID, nil
}

func copyConversionAuxiliaryRows(ctx context.Context, tx *sqlx.Tx, conversion ScheduledConversion) error {
	titleQuery := `INSERT INTO titles (session_id, title, trace_id, is_manual, update_time, create_time)
SELECT ?, title, trace_id, is_manual, update_time, create_time FROM scheduled_titles WHERE session_id = ?`
	logQuery(ctx, "scheduled_conversion.copy_title", titleQuery, conversion.SourceSessionID)
	if _, err := tx.ExecContext(ctx, titleQuery, conversion.TargetSessionID, conversion.SourceSessionID); err != nil {
		return fmt.Errorf("mysql scheduled conversion title: %w", err)
	}
	// Every identifier below is a fixed internal schema identifier; request data
	// appears only as bound session-id parameters.
	copies := []struct {
		target  string
		source  string
		columns string
	}{
		{target: "tool_calls", source: "scheduled_tool_calls", columns: "turn_id, tool_call_id, name, arguments, result, status, create_time, update_time"},
		{target: "turn_usage", source: "scheduled_turn_usage", columns: "trace_id, user_id, usage_json, total_tokens, model, context_tokens, created_at"},
		{target: "subagent_instances", source: "scheduled_subagent_instances", columns: "agent_instance_id, parent_instance_id, depth, name, system_prompt, tools_json, latest_run_id, create_time, update_time"},
		{target: "subagent_runs", source: "scheduled_subagent_runs", columns: "agent_instance_id, run_id, previous_run_id, run_no, parent_instance_id, depth, name, tools_json, status, snapshot_kind, resume_eligible, base_message_count, message_count, context_message_count, context_bytes, messages_json, started_at, finished_at, create_time, update_time"},
	}
	for _, copy := range copies {
		query := `INSERT INTO ` + copy.target + ` (session_id, ` + copy.columns + `)
SELECT ?, ` + copy.columns + ` FROM ` + copy.source + ` WHERE session_id = ? ORDER BY id`
		logQuery(ctx, "scheduled_conversion.copy_"+copy.target, query, conversion.SourceSessionID)
		if _, err := tx.ExecContext(ctx, query, conversion.TargetSessionID, conversion.SourceSessionID); err != nil {
			return fmt.Errorf("mysql scheduled conversion %s: %w", copy.target, err)
		}
	}
	return nil
}

func copyConversionAttachments(ctx context.Context, tx *sqlx.Tx, conversion ScheduledConversion, messageIDs map[int64]int64) error {
	query := `SELECT id, user_id, session_id, filename, mime, size, message_id, create_time
FROM scheduled_attachments WHERE session_id = ? ORDER BY create_time, id`
	logQuery(ctx, "scheduled_conversion.read_attachments", query, conversion.SourceSessionID)
	var attachments []model.Attachment
	if err := tx.SelectContext(ctx, &attachments, query, conversion.SourceSessionID); err != nil {
		return fmt.Errorf("mysql scheduled conversion attachments read: %w", err)
	}
	insert := `INSERT INTO attachments (id, user_id, session_id, filename, mime, size, message_id, create_time)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)`
	for _, attachment := range attachments {
		if attachment.UserID != conversion.UserID {
			return fmt.Errorf("mysql scheduled conversion attachment %s: owner mismatch", attachment.ID)
		}
		var targetMessageID any
		if attachment.MessageID != nil {
			mapped, ok := messageIDs[*attachment.MessageID]
			if !ok {
				return fmt.Errorf("mysql scheduled conversion attachment %s: message mapping missing", attachment.ID)
			}
			targetMessageID = mapped
		}
		if _, err := tx.ExecContext(ctx, insert, attachment.ID, conversion.UserID, conversion.TargetSessionID,
			attachment.Filename, attachment.MIME, attachment.Size, targetMessageID, attachment.CreateTime); err != nil {
			return fmt.Errorf("mysql scheduled conversion attachment %s: %w", attachment.ID, err)
		}
	}
	return nil
}

func copyConversionCompactions(ctx context.Context, tx *sqlx.Tx, conversion ScheduledConversion, messageIDs map[int64]int64, sourceMessages map[int64]model.Message) error {
	query := strings.Replace(latestCompactionSQL(scheduledTables), "ORDER BY id DESC\nLIMIT 1", "ORDER BY id", 1)
	logQuery(ctx, "scheduled_conversion.read_compactions", query, conversion.SourceSessionID)
	var rows []compactionRecordRow
	if err := tx.SelectContext(ctx, &rows, query, conversion.SourceSessionID); err != nil {
		return fmt.Errorf("mysql scheduled conversion compactions read: %w", err)
	}
	insert := insertCompactionSQL(interactiveTables)
	for _, row := range rows {
		record := row.model()
		sourceMessage, ok := sourceMessages[record.BoundaryMsgID]
		if !ok {
			return fmt.Errorf("mysql scheduled conversion compaction %d: boundary mapping missing", record.ID)
		}
		if sourceMessage.MsgIndex != record.BoundaryMsgIndex || !sourceMessage.MsgTime.Equal(record.BoundaryMsgTime) {
			return fmt.Errorf("mysql scheduled conversion compaction %d: boundary mapping mismatch", record.ID)
		}
		record.ID = 0
		record.SessionID = conversion.TargetSessionID
		record.BoundaryMsgID = messageIDs[record.BoundaryMsgID]
		result, err := tx.NamedExecContext(ctx, insert, record)
		if err != nil {
			return fmt.Errorf("mysql scheduled conversion compaction %d: %w", row.ID, err)
		}
		newID, err := result.LastInsertId()
		if err != nil || newID == 0 {
			return fmt.Errorf("mysql scheduled conversion compaction %d: invalid target id", row.ID)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE context_compactions SET create_time = ? WHERE id = ?", record.CreateTime, newID); err != nil {
			return fmt.Errorf("mysql scheduled conversion compaction %d create time: %w", row.ID, err)
		}
	}
	return nil
}
