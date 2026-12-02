package mysql

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
)

func TestConvertScheduledSession_PreservesNullMessageRole(t *testing.T) {
	store := setupConversionStore(t)
	seedConversionHistory(t, store)
	ctx := context.Background()
	const clientMsgID = "legacy-marker:0"
	_, err := store.db.ExecContext(ctx, `INSERT INTO scheduled_messages
		(session_id, msg_time, agent, msg_index, role, event_type, content, trace_id, client_msg_id)
		VALUES (?, ?, 'Confucius', 99, NULL, 'agent_start', '', 'legacy-trace', ?)`,
		conversionSourceID, time.Date(2026, 2, 3, 4, 5, 10, 0, time.UTC), clientMsgID)
	require.NoError(t, err)

	result, err := store.ConvertScheduledSession(ctx, ScheduledConversion{SourceSessionID: conversionSourceID, TargetSessionID: conversionTargetID, UserID: conversionUserID, TraceID: conversionTraceID})
	require.NoError(t, err)
	assert.True(t, result.Created)
	var role sql.NullString
	require.NoError(t, store.db.GetContext(ctx, &role, "SELECT role FROM messages WHERE session_id = ? AND client_msg_id = ?", conversionTargetID, clientMsgID))
	assert.False(t, role.Valid, "a legacy NULL role must remain NULL in the copy")

	readers := []struct {
		name string
		read func() ([]model.Message, error)
	}{
		{name: "full list", read: func() ([]model.Message, error) {
			return store.ListMessages(ctx, conversionTargetID)
		}},
		{name: "page ascending", read: func() ([]model.Message, error) {
			messages, _, err := store.ListMessagesPaged(ctx, conversionTargetID, "", 5000, "asc", model.SubagentContentFull)
			return messages, err
		}},
		{name: "page descending", read: func() ([]model.Message, error) {
			messages, _, err := store.ListMessagesPaged(ctx, conversionTargetID, "", 5000, "desc", model.SubagentContentFull)
			return messages, err
		}},
		{name: "placeholder ascending", read: func() ([]model.Message, error) {
			messages, _, err := store.ListMessagesPaged(ctx, conversionTargetID, "", 5000, "asc", model.SubagentContentPlaceholder)
			return messages, err
		}},
		{name: "placeholder descending", read: func() ([]model.Message, error) {
			messages, _, err := store.ListMessagesPaged(ctx, conversionTargetID, "", 5000, "desc", model.SubagentContentPlaceholder)
			return messages, err
		}},
	}
	for _, reader := range readers {
		t.Run(reader.name, func(t *testing.T) {
			messages, err := reader.read()
			require.NoError(t, err, "a converted NULL role must remain readable")
			assert.NotEmpty(t, messages)
		})
	}
}
