package mysql

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/lush/blowball/pkg/store/dialect"
)

func TestMySQLHintSQLMatchesLegacyText(t *testing.T) {
	d := dialect.MySQL()
	assert.Equal(t, "sessions s USE INDEX (idx_sessions_user_update)",
		d.UseIndex("sessions", "s", "idx_sessions_user_update"))
	assert.Equal(t, "scheduled_tasks USE INDEX (idx_scheduled_tasks_owner_history)",
		d.UseIndex("scheduled_tasks", "", "idx_scheduled_tasks_owner_history"))

	desc := listMessagesPagedDescSQL(interactiveTables, d)
	assert.Contains(t, desc, ") AS sub STRAIGHT_JOIN messages msg ON msg.id = sub.id")
	placeholderDesc := listMessagesPagedPlaceholderDescSQL(scheduledTables, d)
	assert.Contains(t, placeholderDesc, ") AS sub STRAIGHT_JOIN scheduled_messages msg ON msg.id = sub.id")
}
