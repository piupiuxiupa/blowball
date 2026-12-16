package mysql

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/modelcatalog"
)

func TestLoadModelCatalogUsesOneReadOnlyConsistentTransaction(t *testing.T) {
	db := newFakeModelCatalogDB()
	db.tx.entries = []modelCatalogEntryRow{
		{Name: "zeta", Display: "Shared label", MaxContextTokens: 1000, MaxCompletionTokens: 100, SortOrder: 20},
		{Name: "beta", Display: "Shared label", MaxContextTokens: 1000, MaxCompletionTokens: 100, SortOrder: 20},
		{Name: "alpha", Display: "Alpha", MaxContextTokens: 1000, MaxCompletionTokens: 100, SortOrder: -10,
			BaseURL: " https://alpha.models.test/v1 ", APIKey: " sk-alpha-secret ", Protocol: " responses ", LengthContinueExpandStep: 4096},
	}
	db.tx.settingsMissing = true

	snapshot, err := loadModelCatalog(t.Context(), db)
	require.NoError(t, err)

	require.NotNil(t, db.options)
	assert.True(t, db.options.ReadOnly)
	assert.Equal(t, sql.LevelRepeatableRead, db.options.Isolation)
	assert.Equal(t, []string{"settings", "entries"}, db.tx.queries)
	assert.True(t, db.tx.committed)
	assert.False(t, db.tx.rolledBack)
	assert.Equal(t, []string{"alpha", "beta", "zeta"}, entryNamesForRows(snapshot.Entries))
	assert.Equal(t, "Alpha", snapshot.Entries[0].Display)
	assert.Equal(t, "https://alpha.models.test/v1", snapshot.Entries[0].BaseURL)
	assert.Equal(t, "sk-alpha-secret", snapshot.Entries[0].APIKey)
	assert.Equal(t, modelcatalog.ProtocolResponses, snapshot.Entries[0].Protocol)
	assert.Empty(t, snapshot.Entries[1].Protocol)
	assert.Empty(t, snapshot.Entries[1].BaseURL)
	assert.Empty(t, snapshot.Entries[1].APIKey)
	assert.Equal(t, "Shared label", snapshot.Entries[1].Display)
	assert.Equal(t, "alpha", snapshot.DefaultModel)
	assert.Equal(t, "none", snapshot.DefaultReasoningEffort)
	assert.Equal(t, "alpha", snapshot.TitleModel)
	assert.Equal(t, 4096, snapshot.Entries[0].LengthContinue.ExpandStep)
	assert.Equal(t, 3, snapshot.Entries[0].LengthContinue.MaxRetries)
}

func TestLoadModelCatalogRejectsEmptyInvalidAndUnknownDefault(t *testing.T) {
	tests := []struct {
		name      string
		entries   []modelCatalogEntryRow
		settings  modelCatalogSettingsRow
		want      string
		forbidden string
	}{
		{name: "empty catalog", settings: modelCatalogSettingsRow{}, want: "at least one"},
		{name: "invalid row", entries: []modelCatalogEntryRow{{Name: "bad", Display: "Bad", MaxCompletionTokens: 100}}, settings: modelCatalogSettingsRow{}, want: "max_context_tokens"},
		{name: "negative continuation", entries: []modelCatalogEntryRow{{Name: "bad", Display: "Bad", MaxContextTokens: 1000, MaxCompletionTokens: 100, LengthContinueMaxRetries: -1}}, settings: modelCatalogSettingsRow{}, want: "length_continue"},
		{name: "missing base URL", entries: []modelCatalogEntryRow{{Name: "bad", Display: "Bad", MaxContextTokens: 1000, MaxCompletionTokens: 100, APIKey: "sk-mysql-secret"}}, settings: modelCatalogSettingsRow{}, want: "base_url", forbidden: "sk-mysql-secret"},
		{name: "missing API key", entries: []modelCatalogEntryRow{{Name: "bad", Display: "Bad", MaxContextTokens: 1000, MaxCompletionTokens: 100, BaseURL: "https://mysql.models.test/v1"}}, settings: modelCatalogSettingsRow{}, want: "api_key", forbidden: "https://mysql.models.test/v1"},
		{name: "invalid protocol", entries: []modelCatalogEntryRow{{Name: "bad", Display: "Bad", MaxContextTokens: 1000, MaxCompletionTokens: 100, Protocol: "anthropic", BaseURL: "https://mysql.models.test/v1", APIKey: "sk-mysql-secret"}}, settings: modelCatalogSettingsRow{}, want: "protocol", forbidden: "sk-mysql-secret"},
		{name: "unknown default", entries: []modelCatalogEntryRow{{Name: "known", Display: "Known", MaxContextTokens: 1000, MaxCompletionTokens: 100}}, settings: modelCatalogSettingsRow{DefaultModel: sql.NullString{String: "missing", Valid: true}}, want: "default_model"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := newFakeModelCatalogDB()
			db.tx.entries = tt.entries
			db.tx.settings = tt.settings

			_, err := loadModelCatalog(t.Context(), db)
			require.Error(t, err)
			assert.ErrorIs(t, err, modelcatalog.ErrInvalidSnapshot)
			assert.ErrorContains(t, err, tt.want)
			if tt.forbidden != "" {
				assert.NotContains(t, err.Error(), tt.forbidden)
			}
			assert.True(t, db.tx.rolledBack)
			assert.False(t, db.tx.committed)
		})
	}
}

func TestLoadModelCatalogReadErrorsAreDomainErrorsWithoutDSN(t *testing.T) {
	const dsn = "root:super-secret@tcp(10.0.0.8:3306)/private_db?parseTime=true"
	tests := []struct {
		name         string
		configure    func(*fakeModelCatalogDB)
		wantStage    string
		wantRollback bool
	}{
		{name: "begin transaction", configure: func(db *fakeModelCatalogDB) { db.beginErr = errors.New("open " + dsn) }, wantStage: "begin"},
		{name: "read settings", configure: func(db *fakeModelCatalogDB) { db.tx.settingsErr = errors.New("query " + dsn) }, wantStage: "settings", wantRollback: true},
		{name: "read entries", configure: func(db *fakeModelCatalogDB) { db.tx.entriesErr = errors.New("query " + dsn) }, wantStage: "entries", wantRollback: true},
		{name: "commit", configure: func(db *fakeModelCatalogDB) { db.tx.commitErr = errors.New("commit " + dsn) }, wantStage: "commit", wantRollback: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := newFakeModelCatalogDB()
			tt.configure(db)

			_, err := loadModelCatalog(t.Context(), db)
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrModelCatalogRead)
			assert.ErrorContains(t, err, tt.wantStage)
			assert.NotContains(t, err.Error(), dsn)
			assert.NotContains(t, err.Error(), "super-secret")
			assert.NotContains(t, err.Error(), "private_db")
			assert.Equal(t, tt.wantRollback, db.tx.rolledBack)
			assert.False(t, db.tx.committed)
		})
	}
}

func TestStoreLoadModelCatalogMySQL(t *testing.T) {
	store := setupModelCatalogMigrationTest(t)
	if !testBackendIsPostgres() {
		execSQLFile(t, store, "../../../migrations/033_model_catalog.sql")
		execSQLFile(t, store, "../../../migrations/037_model_catalog_entry_connections.sql")
		execSQLFile(t, store, "../../../migrations/039_model_catalog_entry_protocol.sql")
	}
	ctx := t.Context()

	_, err := store.LoadModelCatalog(ctx)
	assert.ErrorIs(t, err, modelcatalog.ErrInvalidSnapshot)

	_, err = store.db.ExecContext(ctx, `INSERT INTO model_catalog_entries
		(name, display, max_context_tokens, max_completion_tokens, thinking, vision,
		 length_continue_expand_step, length_continue_max_retries, sort_order)
		VALUES
		('second', 'Second', 2000, 200, FALSE, FALSE, 0, 0, 20),
		('first', 'First', 1000, 100, TRUE, TRUE, 4096, 0, 10)`)
	require.NoError(t, err)

	snapshot, err := store.LoadModelCatalog(ctx)
	require.NoError(t, err)
	assert.Equal(t, "first", snapshot.DefaultModel)
	assert.Equal(t, "none", snapshot.DefaultReasoningEffort)
	assert.Equal(t, "first", snapshot.TitleModel)
	require.Len(t, snapshot.Entries, 2)
	assert.Equal(t, 3, snapshot.Entries[0].LengthContinue.MaxRetries)
	assert.Empty(t, snapshot.Entries[0].BaseURL)
	assert.Empty(t, snapshot.Entries[0].APIKey)

	_, err = store.db.ExecContext(ctx, `INSERT INTO model_catalog_settings
		(id, default_model, default_reasoning_effort, title_model)
		VALUES (1, 'missing', 'none', '')`)
	require.NoError(t, err)
	_, err = store.LoadModelCatalog(ctx)
	assert.ErrorIs(t, err, modelcatalog.ErrInvalidSnapshot)

	_, err = store.db.ExecContext(ctx, `UPDATE model_catalog_entries
		SET base_url = ' https://first.models.test/v1 ', api_key = ' sk-first-secret ' WHERE name = 'first'`)
	require.NoError(t, err)
	_, err = store.db.ExecContext(ctx, `UPDATE model_catalog_settings
		SET default_model = 'second', default_reasoning_effort = 'high', title_model = 'title-only' WHERE id = 1`)
	require.NoError(t, err)
	snapshot, err = store.LoadModelCatalog(ctx)
	require.NoError(t, err)
	assert.Equal(t, "second", snapshot.DefaultModel)
	assert.Equal(t, "high", snapshot.DefaultReasoningEffort)
	assert.Equal(t, "title-only", snapshot.TitleModel)
	assert.Equal(t, "https://first.models.test/v1", snapshot.Entries[0].BaseURL)
	assert.Equal(t, "sk-first-secret", snapshot.Entries[0].APIKey)
}

type fakeModelCatalogDB struct {
	tx       *fakeModelCatalogTx
	beginErr error
	options  *sql.TxOptions
}

func newFakeModelCatalogDB() *fakeModelCatalogDB {
	return &fakeModelCatalogDB{tx: &fakeModelCatalogTx{
		entries: []modelCatalogEntryRow{{Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100}},
	}}
}

func (f *fakeModelCatalogDB) BeginTxx(_ context.Context, options *sql.TxOptions) (modelCatalogTx, error) {
	f.options = options
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	return f.tx, nil
}

type fakeModelCatalogTx struct {
	settings        modelCatalogSettingsRow
	settingsMissing bool
	settingsErr     error
	entries         []modelCatalogEntryRow
	entriesErr      error
	commitErr       error
	queries         []string
	committed       bool
	rolledBack      bool
}

func (f *fakeModelCatalogTx) GetContext(_ context.Context, dest any, _ string, _ ...any) error {
	f.queries = append(f.queries, "settings")
	if f.settingsErr != nil {
		return f.settingsErr
	}
	if f.settingsMissing {
		return sql.ErrNoRows
	}
	row, ok := dest.(*modelCatalogSettingsRow)
	if !ok {
		return errors.New("unexpected settings destination")
	}
	*row = f.settings
	return nil
}

func (f *fakeModelCatalogTx) SelectContext(_ context.Context, dest any, _ string, _ ...any) error {
	f.queries = append(f.queries, "entries")
	if f.entriesErr != nil {
		return f.entriesErr
	}
	rows, ok := dest.(*[]modelCatalogEntryRow)
	if !ok {
		return errors.New("unexpected entries destination")
	}
	*rows = append([]modelCatalogEntryRow(nil), f.entries...)
	return nil
}

func (f *fakeModelCatalogTx) Commit() error {
	if f.commitErr != nil {
		return f.commitErr
	}
	f.committed = true
	return nil
}

func (f *fakeModelCatalogTx) Rollback() error {
	f.rolledBack = true
	return nil
}

func entryNamesForRows(entries []modelcatalog.Entry) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	return names
}
