package mysql

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/store/testsupport"
)

func TestModelCatalogMigrationFreshAndExistingSchema(t *testing.T) {
	store := setupModelCatalogMigrationTest(t)
	migration := "../../../migrations/mysql/033_model_catalog.sql"

	// Fresh installation: the migrations must create all catalog tables with
	// usable defaults, rather than relying on a previous fixture's hand-built
	// schema.
	if !testBackendIsPostgres() {
		execSQLFile(t, store, migration)
		execSQLFile(t, store, "../../../migrations/mysql/037_model_catalog_entry_connections.sql")
		execSQLFile(t, store, "../../../migrations/mysql/039_model_catalog_entry_protocol.sql")
		execSQLFile(t, store, "../../../migrations/mysql/044_model_catalog_entry_efforts.sql")
	}
	_, err := store.db.Exec(`INSERT INTO model_catalog_entries
		(name, display, max_context_tokens, max_completion_tokens, thinking, sort_order)
		VALUES
		('zeta', 'Zeta', 1000, 100, FALSE, 20),
		('beta', 'Beta', 1000, 100, FALSE, 20),
		('alpha', 'Alpha', 1000, 100, TRUE, -10)`)
	require.NoError(t, err)
	_, err = store.db.Exec(`INSERT INTO model_catalog_settings (id) VALUES (1)`)
	require.NoError(t, err)

	var defaults struct {
		DefaultModel           string `db:"default_model"`
		DefaultReasoningEffort string `db:"default_reasoning_effort"`
		TitleModel             string `db:"title_model"`
	}
	require.NoError(t, store.db.Get(&defaults,
		`SELECT default_model, default_reasoning_effort, title_model FROM model_catalog_settings WHERE id = 1`))
	assert.Empty(t, defaults.DefaultModel)
	assert.Empty(t, defaults.DefaultReasoningEffort)
	assert.Empty(t, defaults.TitleModel)

	var entryDefaults struct {
		Vision                   bool   `db:"vision"`
		BaseURL                  string `db:"base_url"`
		APIKey                   string `db:"api_key"`
		Protocol                 string `db:"protocol"`
		LengthContinueExpandStep int    `db:"length_continue_expand_step"`
		LengthContinueMaxRetries int    `db:"length_continue_max_retries"`
	}
	require.NoError(t, store.db.Get(&entryDefaults,
		`SELECT vision, base_url, api_key, protocol, length_continue_expand_step, length_continue_max_retries
		 FROM model_catalog_entries WHERE name = 'alpha'`))
	assert.False(t, entryDefaults.Vision)
	assert.Empty(t, entryDefaults.BaseURL)
	assert.Empty(t, entryDefaults.APIKey)
	assert.Empty(t, entryDefaults.Protocol)
	assert.Zero(t, entryDefaults.LengthContinueExpandStep)
	assert.Zero(t, entryDefaults.LengthContinueMaxRetries)

	var names []string
	require.NoError(t, store.db.Select(&names,
		`SELECT name FROM model_catalog_entries ORDER BY sort_order, name`))
	assert.Equal(t, []string{"alpha", "beta", "zeta"}, names)

	for _, statement := range []string{
		`INSERT INTO model_catalog_entries (name, display, max_context_tokens, max_completion_tokens, thinking)
		 VALUES ('bad-context', 'Bad Context', 0, 100, FALSE)`,
		`INSERT INTO model_catalog_entries (name, display, max_context_tokens, max_completion_tokens, thinking)
		 VALUES ('bad-completion', 'Bad Completion', 1000, 0, FALSE)`,
		`INSERT INTO model_catalog_entries
		 (name, display, max_context_tokens, max_completion_tokens, thinking, length_continue_expand_step)
		 VALUES ('bad-continuation', 'Bad Continuation', 1000, 100, FALSE, -1)`,
		`INSERT INTO model_catalog_settings
		 (id, default_model, default_reasoning_effort, title_model) VALUES (2, '', '', '')`,
	} {
		_, err = store.db.Exec(statement)
		assert.Error(t, err, statement)
	}

	// Existing installation / idempotent initdb replay: reapplying the migration
	// must preserve populated tables and their ordering metadata.
	if !testBackendIsPostgres() {
		execSQLFile(t, store, migration)
	}
	var count int
	require.NoError(t, store.db.Get(&count, `SELECT COUNT(*) FROM model_catalog_entries`))
	assert.Equal(t, 3, count)
	names = nil
	require.NoError(t, store.db.Select(&names,
		`SELECT name FROM model_catalog_entries ORDER BY sort_order, name`))
	assert.Equal(t, []string{"alpha", "beta", "zeta"}, names)
}

func setupModelCatalogMigrationTest(t *testing.T) *Store {
	t.Helper()
	dsn := testDSN()
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN not set; skipping MySQL-backed model catalog migration test")
	}
	store, err := openTestStore(t, dsn)
	require.NoError(t, err)
	lockTestSchema(t, store)
	if testBackendIsPostgres() {
		testsupport.ResetPostgresSchema(t, dsn)
		t.Cleanup(func() { _ = store.Close() })
		return store
	}
	for _, table := range []string{"model_catalog_entry_efforts", "model_catalog_settings", "model_catalog_entries"} {
		_, _ = store.db.Exec(`DROP TABLE IF EXISTS ` + table)
	}
	t.Cleanup(func() {
		for _, table := range []string{"model_catalog_entry_efforts", "model_catalog_settings", "model_catalog_entries"} {
			_, _ = store.db.Exec(`DROP TABLE IF EXISTS ` + table)
		}
		_ = store.Close()
	})
	return store
}

func TestModelCatalogEffortsMigrationBackfillsThinkingModels(t *testing.T) {
	store := setupModelCatalogMigrationTest(t)
	ctx := t.Context()

	if !testBackendIsPostgres() {
		execSQLFile(t, store, "../../../migrations/mysql/033_model_catalog.sql")
		execSQLFile(t, store, "../../../migrations/mysql/037_model_catalog_entry_connections.sql")
		execSQLFile(t, store, "../../../migrations/mysql/039_model_catalog_entry_protocol.sql")
	} else {
		for _, statement := range []string{
			`DROP TABLE IF EXISTS model_catalog_entry_efforts`,
			`ALTER TABLE model_catalog_entries DROP COLUMN IF EXISTS default_reasoning_effort`,
		} {
			_, err := store.db.ExecContext(ctx, statement)
			require.NoError(t, err)
		}
	}

	_, err := store.db.ExecContext(ctx, `INSERT INTO model_catalog_entries
		(name, display, max_context_tokens, max_completion_tokens, thinking, vision, sort_order)
		VALUES
		('thinking-model', 'Thinking Model', 1000, 100, TRUE, FALSE, 0),
		('plain-model', 'Plain Model', 1000, 100, FALSE, FALSE, 10)`)
	require.NoError(t, err)

	migration := "../../../migrations/mysql/044_model_catalog_entry_efforts.sql"
	if testBackendIsPostgres() {
		migration = "../../../migrations/postgres/044_model_catalog_entry_efforts.sql"
	}
	execSQLFile(t, store, migration)

	var efforts []string
	require.NoError(t, store.db.SelectContext(ctx, &efforts,
		`SELECT effort FROM model_catalog_entry_efforts WHERE model_name = ? ORDER BY effort`, "thinking-model"))
	assert.Equal(t, []string{"high", "low", "max", "medium", "none", "xhigh"}, efforts)
	var plainEfforts int
	require.NoError(t, store.db.GetContext(ctx, &plainEfforts,
		`SELECT COUNT(*) FROM model_catalog_entry_efforts WHERE model_name = ?`, "plain-model"))
	assert.Zero(t, plainEfforts, "non-thinking entries receive no effort rows")

	var defaults string
	require.NoError(t, store.db.GetContext(ctx, &defaults,
		`SELECT default_reasoning_effort FROM model_catalog_entries WHERE name = ?`, "thinking-model"))
	assert.Empty(t, defaults)

	_, err = store.db.ExecContext(ctx, `INSERT INTO model_catalog_entry_efforts (model_name, effort) VALUES ('thinking-model', 'none')`)
	assert.Error(t, err, "duplicate model/effort pairs are rejected")
	_, err = store.db.ExecContext(ctx, `INSERT INTO model_catalog_entry_efforts (model_name, effort) VALUES ('missing-model', 'none')`)
	assert.Error(t, err, "unknown model names are rejected by the foreign key")

	_, err = store.db.ExecContext(ctx, `DELETE FROM model_catalog_entries WHERE name = 'thinking-model'`)
	require.NoError(t, err)
	var remaining int
	require.NoError(t, store.db.GetContext(ctx, &remaining,
		`SELECT COUNT(*) FROM model_catalog_entry_efforts WHERE model_name = 'thinking-model'`))
	assert.Zero(t, remaining, "deleting an entry cascades to its supported efforts")
}
