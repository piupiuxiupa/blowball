package mysql

import (
	"context"
	"fmt"

	"github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/dialect"
)

// appendMessageColumns is the column list shared by the single-row and batch
// inserts. The table name is injected from the fixed Tables value.
const appendMessageColumns = `(session_id, msg_time, agent, msg_index, tool_call_id, role, event_type, status, content, attachments_json, reasoning_content, trace_id, client_msg_id, run_id, agent_instance_id)`

const appendMessageValues = `(:session_id, :msg_time, :agent, :msg_index, :tool_call_id, :role, :event_type, :status, :content, :attachments_json, :reasoning_content, :trace_id, :client_msg_id, :run_id, :agent_instance_id)`

const appendMessagePlaceholders = `(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

func appendMessageSQL(t Tables, d dialect.Dialect) string {
	return d.InsertIgnoreInto(t.Messages, appendMessageColumns, appendMessageValues, []string{"client_msg_id"})
}

// listMessagesSQL returns every message for sessionID in (msg_time, msg_index)
// order. NULL-tolerance columns are COALESCEd so the plain model string fields
// scan cleanly.
func listMessagesSQL(t Tables) string {
	return `SELECT msg.id as id, session_id, msg_time, agent, msg_index, COALESCE(tool_call_id, '') AS tool_call_id, COALESCE(role, '') AS role, event_type, COALESCE(status, '') AS status, content, attachments_json, COALESCE(reasoning_content, '') AS reasoning_content, trace_id, COALESCE(client_msg_id, '') AS client_msg_id, COALESCE(run_id, '') AS run_id, COALESCE(agent_instance_id, '') AS agent_instance_id, update_time
FROM ` + t.Messages + ` msg
INNER JOIN
(
	SELECT id FROM ` + t.Messages + `
	WHERE session_id = ?
	ORDER BY msg_time ASC, msg_index ASC
) AS sub ON msg.id = sub.id
ORDER BY msg.msg_time ASC, msg.msg_index ASC, msg.id ASC`
}

// nilIfEmpty maps an absent client_msg_id (legacy rows / callers that predate
// the idempotency key) onto SQL NULL. run_id and agent_instance_id share the
// mapping for the plain NULL-tolerance reason.
func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// AppendMessage inserts m into this view's message table and returns the
// auto-incremented id. INSERT IGNORE collapses a redelivered client_msg_id.
func (s *SessionStore) AppendMessage(ctx context.Context, m model.Message) (int64, error) {
	query := appendMessageSQL(s.tables, s.db.d)
	logQuery(ctx, "message.append", query)

	params := map[string]any{
		"session_id":        m.SessionID,
		"msg_time":          m.MsgTime,
		"agent":             m.Agent,
		"msg_index":         m.MsgIndex,
		"tool_call_id":      nilIfEmpty(m.ToolCallID),
		"role":              m.Role,
		"event_type":        m.EventType,
		"status":            nilIfEmpty(m.Status),
		"content":           m.Content,
		"attachments_json":  model.MarshalAttachmentRefs(m.Attachments),
		"reasoning_content": nilIfEmpty(m.ReasoningContent),
		"trace_id":          m.TraceID,
		"client_msg_id":     nilIfEmpty(m.ClientMsgID),
		"run_id":            nilIfEmpty(m.RunID),
		"agent_instance_id": nilIfEmpty(m.AgentInstanceID),
	}

	return s.db.NamedInsertIDContext(ctx, query, params)
}

// AppendMessages inserts msgs in a single multi-value INSERT.
func (s *SessionStore) AppendMessages(ctx context.Context, msgs []model.Message) ([]int64, error) {
	return appendMessages(ctx, s.db, s.tables, s.db.d, msgs)
}

// appendMessages is the ExtContext core shared with the round-batch
// transaction.
// appendMessages inserts each message with its own INSERT and collects the
// generated id row by row. This avoids assuming contiguous ids from a
// multi-row insert (which is false on PostgreSQL under concurrency).
func appendMessages(ctx context.Context, q insertIDExecutor, tables Tables, d dialect.Dialect, msgs []model.Message) ([]int64, error) {
	if len(msgs) == 0 {
		return []int64{}, nil
	}

	query := d.InsertIgnoreInto(tables.Messages, appendMessageColumns, appendMessagePlaceholders, []string{"client_msg_id"})
	logQuery(ctx, "message.append_batch", query)

	ids := make([]int64, 0, len(msgs))
	for _, m := range msgs {
		args := []any{
			m.SessionID,
			m.MsgTime,
			m.Agent,
			m.MsgIndex,
			nilIfEmpty(m.ToolCallID),
			m.Role,
			m.EventType,
			nilIfEmpty(m.Status),
			m.Content,
			model.MarshalAttachmentRefs(m.Attachments),
			nilIfEmpty(m.ReasoningContent),
			m.TraceID,
			nilIfEmpty(m.ClientMsgID),
			nilIfEmpty(m.RunID),
			nilIfEmpty(m.AgentInstanceID),
		}
		id, err := q.InsertIDContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func listMessagesPagedAscSQL(t Tables, d dialect.Dialect) string {
	return `SELECT msg.id as id, session_id, msg_time, agent, msg_index, COALESCE(tool_call_id, '') AS tool_call_id, COALESCE(role, '') AS role, event_type, COALESCE(status, '') AS status, content, attachments_json, COALESCE(reasoning_content, '') AS reasoning_content, trace_id, COALESCE(client_msg_id, '') AS client_msg_id, COALESCE(run_id, '') AS run_id, COALESCE(agent_instance_id, '') AS agent_instance_id, update_time
FROM ` + t.Messages + ` msg
INNER JOIN
(
	SELECT id FROM ` + t.Messages + `
	WHERE session_id = ?
		AND (msg_time, msg_index, id) > (?, ?, ?)
	ORDER BY msg_time ASC, msg_index ASC, id ASC
	LIMIT ?
) AS sub ON msg.id = sub.id` + d.OuterOrderBy("msg.msg_time ASC, msg.msg_index ASC, msg.id ASC")
}

func listMessagesPagedDescSQL(t Tables, d dialect.Dialect) string {
	return `SELECT msg.id as id, session_id, msg_time, agent, msg_index, COALESCE(tool_call_id, '') AS tool_call_id, COALESCE(role, '') AS role, event_type, COALESCE(status, '') AS status, content, attachments_json, COALESCE(reasoning_content, '') AS reasoning_content, trace_id, COALESCE(client_msg_id, '') AS client_msg_id, COALESCE(run_id, '') AS run_id, COALESCE(agent_instance_id, '') AS agent_instance_id, update_time
FROM
(
	SELECT id FROM ` + t.Messages + `
	WHERE session_id = ?
		AND (msg_time, msg_index, id) > (?, ?, ?)
	ORDER BY msg_time DESC, msg_index DESC, id DESC
	LIMIT ?
) AS sub ` + d.StraightJoin() + ` ` + t.Messages + ` msg ON msg.id = sub.id` + d.OuterOrderBy("msg.msg_time DESC, msg.msg_index DESC, msg.id DESC")
}

// subagentPlaceholderFilter restricts a message listing to the placeholder
// sub-agent view, applied inside the inner subselect so filtering happens
// BEFORE pagination. The correlated EXISTS reads the same source's sub-agent
// run table, so a scheduled session never consults ordinary rows.
func subagentPlaceholderFilter(t Tables, d dialect.Dialect) string {
	return `
		AND (
			agent_instance_id IS NULL
			OR tool_call_id IS NOT NULL
			OR event_type IN ('agent_start', 'agent_end', 'agent_error')
		)
		AND NOT (
			event_type = 'tool_result'
			AND agent_instance_id IS NULL
			AND ` + d.JSONValid("messages.content") + `
			AND EXISTS (
				SELECT 1 FROM ` + t.SubAgentRuns + ` sr
				WHERE sr.session_id = messages.session_id
					AND sr.run_id = ` + d.JSONExtractText("messages.content", "tool_call_id") + `
			)
		)`
}

func listMessagesPagedPlaceholderAscSQL(t Tables, d dialect.Dialect) string {
	return `SELECT msg.id as id, session_id, msg_time, agent, msg_index, COALESCE(tool_call_id, '') AS tool_call_id, COALESCE(role, '') AS role, event_type, COALESCE(status, '') AS status, content, attachments_json, COALESCE(reasoning_content, '') AS reasoning_content, trace_id, COALESCE(client_msg_id, '') AS client_msg_id, COALESCE(run_id, '') AS run_id, COALESCE(agent_instance_id, '') AS agent_instance_id, update_time
FROM ` + t.Messages + ` msg
INNER JOIN
(
	SELECT id FROM ` + t.Messages + ` messages
	WHERE session_id = ?
		AND (msg_time, msg_index, id) > (?, ?, ?)
` + subagentPlaceholderFilter(t, d) + `
	ORDER BY msg_time ASC, msg_index ASC, id ASC
	LIMIT ?
) AS sub ON msg.id = sub.id` + d.OuterOrderBy("msg.msg_time ASC, msg.msg_index ASC, msg.id ASC")
}

func listMessagesPagedPlaceholderDescSQL(t Tables, d dialect.Dialect) string {
	return `SELECT msg.id as id, session_id, msg_time, agent, msg_index, COALESCE(tool_call_id, '') AS tool_call_id, COALESCE(role, '') AS role, event_type, COALESCE(status, '') AS status, content, attachments_json, COALESCE(reasoning_content, '') AS reasoning_content, trace_id, COALESCE(client_msg_id, '') AS client_msg_id, COALESCE(run_id, '') AS run_id, COALESCE(agent_instance_id, '') AS agent_instance_id, update_time
FROM
(
	SELECT id FROM ` + t.Messages + ` messages
	WHERE session_id = ?
		AND (msg_time, msg_index, id) > (?, ?, ?)
` + subagentPlaceholderFilter(t, d) + `
	ORDER BY msg_time DESC, msg_index DESC, id DESC
	LIMIT ?
) AS sub ` + d.StraightJoin() + ` ` + t.Messages + ` msg ON msg.id = sub.id` + d.OuterOrderBy("msg.msg_time DESC, msg.msg_index DESC, msg.id DESC")
}

// ListMessages returns every message for sessionID in (msg_time, msg_index)
// order, or an empty (non-nil) slice when the session has no messages.
func (s *SessionStore) ListMessages(ctx context.Context, sessionID string) ([]model.Message, error) {
	query := listMessagesSQL(s.tables)
	logQuery(ctx, "message.list", query, sessionID)

	var messages []model.Message
	if err := s.db.SelectContext(ctx, &messages, query, sessionID); err != nil {
		return nil, err
	}
	hydrateAttachments(messages)
	return messages, nil
}

// hydrateAttachments fills each row's Attachments slice from its
// attachments_json payload. A NULL/empty/malformed payload leaves it nil.
func hydrateAttachments(msgs []model.Message) {
	for i := range msgs {
		msgs[i].Attachments = model.UnmarshalAttachmentRefs(msgs[i].AttachmentsJSON)
	}
}

// ListMessagesPaged returns a page of messages for sessionID ordered by
// (msg_time, msg_index, id). order must be "asc" or "desc"; any other value
// defaults to "asc". pageSize is clamped to [1, 5000].
func (s *SessionStore) ListMessagesPaged(ctx context.Context, sessionID, cursorStr string, pageSize int, order, subagentContent string) ([]model.Message, string, error) {
	if pageSize < 1 {
		pageSize = 1
	}
	if pageSize > 5000 {
		pageSize = 5000
	}

	cur, err := cursor.Decode(cursorStr)
	if err != nil {
		return nil, "", fmt.Errorf("message.list_paged: decode cursor: %w", err)
	}

	var query string
	switch {
	case subagentContent == model.SubagentContentPlaceholder && order == "desc":
		query = listMessagesPagedPlaceholderDescSQL(s.tables, s.db.d)
	case subagentContent == model.SubagentContentPlaceholder:
		query = listMessagesPagedPlaceholderAscSQL(s.tables, s.db.d)
	case order == "desc":
		query = listMessagesPagedDescSQL(s.tables, s.db.d)
	default:
		query = listMessagesPagedAscSQL(s.tables, s.db.d)
	}

	logQuery(ctx, "message.list_paged", query, sessionID, cur.MsgTime, cur.MsgIndex, cur.ID, pageSize)

	var messages []model.Message
	if err := s.db.SelectContext(ctx, &messages, query, sessionID, cur.MsgTime, cur.MsgIndex, cur.ID, pageSize); err != nil {
		return nil, "", err
	}
	hydrateAttachments(messages)

	if len(messages) == 0 {
		return messages, "", nil
	}

	last := messages[len(messages)-1]
	nextToken, err := cursor.Encode(cursor.Cursor{MsgTime: last.MsgTime, MsgIndex: last.MsgIndex, ID: last.ID})
	if err != nil {
		return nil, "", fmt.Errorf("message.list_paged: encode next cursor: %w", err)
	}
	return messages, nextToken, nil
}

// ── interactive-source compatibility wrappers ──────────────────────────────

// AppendMessage inserts into the interactive messages table.
func (s *Store) AppendMessage(ctx context.Context, m model.Message) (int64, error) {
	return s.ForSource(model.SessionSourceInteractive).AppendMessage(ctx, m)
}

// AppendMessages inserts into the interactive messages table.
func (s *Store) AppendMessages(ctx context.Context, msgs []model.Message) ([]int64, error) {
	return s.ForSource(model.SessionSourceInteractive).AppendMessages(ctx, msgs)
}

// ListMessages reads the interactive messages table.
func (s *Store) ListMessages(ctx context.Context, sessionID string) ([]model.Message, error) {
	return s.ForSource(model.SessionSourceInteractive).ListMessages(ctx, sessionID)
}

// ListMessagesPaged reads a page from the interactive messages table.
func (s *Store) ListMessagesPaged(ctx context.Context, sessionID, cursorStr string, pageSize int, order, subagentContent string) ([]model.Message, string, error) {
	return s.ForSource(model.SessionSourceInteractive).ListMessagesPaged(ctx, sessionID, cursorStr, pageSize, order, subagentContent)
}
