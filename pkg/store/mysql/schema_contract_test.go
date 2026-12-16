package mysql

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/dialect"
	"github.com/lush/blowball/pkg/store/testsupport"
)

func openPGContractStore(t *testing.T, key string) *Store {
	t.Helper()
	dsn := testsupport.PostgresTestDSN(key)
	if dsn == "" {
		t.Skip("PG_TEST_DSN not set; skipping PostgreSQL schema contract test")
	}
	store, err := NewForBackend(dialect.PostgresBackend, dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	testsupport.ResetPostgresSchema(t, dsn)
	return store
}

func TestPostgresBaselineUpdateTimeTriggersAndCitext(t *testing.T) {
	store := openPGContractStore(t, "store_schema_contract")
	ctx := context.Background()

	// users.username is citext: login lookup is case-insensitive and the
	// unique constraint rejects differently-cased duplicates.
	require.NoError(t, store.CreateUser(ctx, userForTest("u1", "Alice")))
	got, err := store.GetUserByUsername(ctx, "ALICE")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "u1", got.UserID)
	require.Error(t, store.CreateUser(ctx, userForTest("u2", "alice")))

	// Unchanged update keeps update_time; real change bumps it; explicit
	// assignment wins.
	before, err := store.GetUserByID(ctx, "u1")
	require.NoError(t, err)
	_, err = store.DB().ExecContext(ctx, "UPDATE users SET status = ? WHERE user_id = ?", "active", "u1")
	require.NoError(t, err)
	afterNoop, err := store.GetUserByID(ctx, "u1")
	require.NoError(t, err)
	assert.True(t, before.UpdateTime.Equal(afterNoop.UpdateTime), "unchanged update must not bump update_time")

	time.Sleep(1100 * time.Millisecond)
	_, err = store.DB().ExecContext(ctx, "UPDATE users SET status = ? WHERE user_id = ?", "disabled", "u1")
	require.NoError(t, err)
	afterChange, err := store.GetUserByID(ctx, "u1")
	require.NoError(t, err)
	assert.True(t, afterChange.UpdateTime.After(afterNoop.UpdateTime), "changed update must bump update_time")

	explicit := time.Date(2021, 2, 3, 4, 5, 6, 0, time.UTC)
	_, err = store.DB().ExecContext(ctx, "UPDATE users SET status = ?, update_time = ? WHERE user_id = ?", "active", explicit, "u1")
	require.NoError(t, err)
	afterExplicit, err := store.GetUserByID(ctx, "u1")
	require.NoError(t, err)
	assert.True(t, afterExplicit.UpdateTime.Equal(explicit), "explicit update_time assignment must not be overwritten")
}

func TestPostgresProjectionTriggerOnlyIndexesSearchableRows(t *testing.T) {
	store := openPGContractStore(t, "store_schema_contract_projection")
	ctx := context.Background()

	_, err := store.DB().ExecContext(ctx, "INSERT INTO users (user_id, username, password) VALUES ('u1','u1','x')")
	require.NoError(t, err)
	_, err = store.DB().ExecContext(ctx, "INSERT INTO sessions (session_id, user_id, trace_id) VALUES ('s1','u1','t1')")
	require.NoError(t, err)
	_, err = store.DB().ExecContext(ctx, `INSERT INTO messages (session_id, agent, msg_index, role, event_type, content, trace_id) VALUES
		('s1','user',0,'user','message','searchable common report','t1'),
		('s1','Confucius',1,'tool','tool_result','tool common report','t1'),
		('s1','worker',2,'assistant','message','subagent common report','t1')`)
	require.NoError(t, err)
	_, err = store.DB().ExecContext(ctx, "UPDATE messages SET run_id = 'r1' WHERE msg_index = 2")
	require.NoError(t, err)

	var projected int
	require.NoError(t, store.DB().GetContext(ctx, &projected, "SELECT count(*) FROM message_search_projection"))
	assert.Equal(t, 1, projected, "only the user searchable row enters the projection")

	var indexed int
	require.NoError(t, store.DB().GetContext(ctx, &indexed, `SELECT count(*) FROM pg_indexes WHERE schemaname='public' AND indexname='idx_projection_bm25'`))
	assert.Equal(t, 1, indexed, "pg_search BM25 index is created by the 041 migration")
}

func userForTest(userID, username string) model.User {
	return model.User{UserID: userID, Username: username, Password: "hash", Status: "active"}
}
