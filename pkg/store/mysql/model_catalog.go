package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"

	"github.com/lush/blowball/pkg/modelcatalog"
)

// ErrModelCatalogRead marks a failed catalog transaction. Its error text is
// sanitized and deliberately does not retain a potentially DSN-bearing cause.
var ErrModelCatalogRead = errors.New("mysql model catalog read failed")

// LoadModelCatalog reads settings and entries from one repeatable-read,
// read-only transaction and validates the resulting process snapshot.
func (s *Store) LoadModelCatalog(ctx context.Context) (modelcatalog.Snapshot, error) {
	return loadModelCatalog(ctx, sqlxModelCatalogBeginner{db: s.db})
}

type modelCatalogTx interface {
	GetContext(context.Context, any, string, ...any) error
	SelectContext(context.Context, any, string, ...any) error
	Commit() error
	Rollback() error
}

type modelCatalogBeginner interface {
	BeginTxx(context.Context, *sql.TxOptions) (modelCatalogTx, error)
}

type sqlxModelCatalogBeginner struct {
	db *DB
}

func (b sqlxModelCatalogBeginner) BeginTxx(ctx context.Context, options *sql.TxOptions) (modelCatalogTx, error) {
	return b.db.BeginTxx(ctx, options)
}

type modelCatalogSettingsRow struct {
	DefaultModel           sql.NullString `db:"default_model"`
	DefaultReasoningEffort sql.NullString `db:"default_reasoning_effort"`
	TitleModel             sql.NullString `db:"title_model"`
}

type modelCatalogEntryRow struct {
	Name                     string `db:"name"`
	Display                  string `db:"display"`
	BaseURL                  string `db:"base_url"`
	APIKey                   string `db:"api_key"`
	Protocol                 string `db:"protocol"`
	MaxContextTokens         int    `db:"max_context_tokens"`
	MaxCompletionTokens      int    `db:"max_completion_tokens"`
	Thinking                 bool   `db:"thinking"`
	DefaultReasoningEffort   string `db:"default_reasoning_effort"`
	Vision                   bool   `db:"vision"`
	LengthContinueExpandStep int    `db:"length_continue_expand_step"`
	LengthContinueMaxRetries int    `db:"length_continue_max_retries"`
	SortOrder                int    `db:"sort_order"`
}

type modelCatalogEffortRow struct {
	ModelName string `db:"model_name"`
	Effort    string `db:"effort"`
}

func loadModelCatalog(ctx context.Context, beginner modelCatalogBeginner) (modelcatalog.Snapshot, error) {
	tx, err := beginner.BeginTxx(ctx, &sql.TxOptions{
		Isolation: sql.LevelRepeatableRead,
		ReadOnly:  true,
	})
	if err != nil {
		return modelcatalog.Snapshot{}, modelCatalogReadError("begin transaction", err)
	}
	finished := false
	defer func() {
		if !finished {
			_ = tx.Rollback()
		}
	}()

	var settingsRow modelCatalogSettingsRow
	const settingsQuery = `SELECT default_model, default_reasoning_effort, title_model
FROM model_catalog_settings WHERE id = 1 LIMIT 1`
	logQuery(ctx, "model_catalog.settings", settingsQuery)
	err = tx.GetContext(ctx, &settingsRow, settingsQuery)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return modelcatalog.Snapshot{}, modelCatalogReadError("read settings", err)
	}

	rows := []modelCatalogEntryRow{}
	const entriesQuery = `SELECT name, display, base_url, api_key, protocol, max_context_tokens, max_completion_tokens, thinking, default_reasoning_effort, vision,
       length_continue_expand_step, length_continue_max_retries, sort_order
FROM model_catalog_entries ORDER BY sort_order, name`
	logQuery(ctx, "model_catalog.entries", entriesQuery)
	if err := tx.SelectContext(ctx, &rows, entriesQuery); err != nil {
		return modelcatalog.Snapshot{}, modelCatalogReadError("read entries", err)
	}

	effortRows := []modelCatalogEffortRow{}
	const effortsQuery = `SELECT model_name, effort
FROM model_catalog_entry_efforts ORDER BY model_name, effort`
	logQuery(ctx, "model_catalog.entry_efforts", effortsQuery)
	if err := tx.SelectContext(ctx, &effortRows, effortsQuery); err != nil {
		return modelcatalog.Snapshot{}, modelCatalogReadError("read entry efforts", err)
	}
	effortsByModel := make(map[string][]string, len(rows))
	for _, row := range effortRows {
		effortsByModel[row.ModelName] = append(effortsByModel[row.ModelName], row.Effort)
	}

	settings := modelcatalog.Settings{
		DefaultModel:           nullStringValue(settingsRow.DefaultModel),
		DefaultReasoningEffort: nullStringValue(settingsRow.DefaultReasoningEffort),
		TitleModel:             nullStringValue(settingsRow.TitleModel),
	}
	entries := make([]modelcatalog.Entry, 0, len(rows))
	for _, row := range rows {
		var modelDefault *string
		if row.DefaultReasoningEffort != "" {
			value := row.DefaultReasoningEffort
			modelDefault = &value
		}
		entries = append(entries, modelcatalog.Entry{
			Name:                   row.Name,
			Display:                row.Display,
			BaseURL:                row.BaseURL,
			APIKey:                 row.APIKey,
			Protocol:               row.Protocol,
			MaxContextTokens:       row.MaxContextTokens,
			MaxCompletionTokens:    row.MaxCompletionTokens,
			Thinking:               row.Thinking,
			Vision:                 row.Vision,
			ReasoningEfforts:       effortsByModel[row.Name],
			DefaultReasoningEffort: modelDefault,
			LengthContinue: modelcatalog.LengthContinue{
				ExpandStep: row.LengthContinueExpandStep,
				MaxRetries: row.LengthContinueMaxRetries,
			},
			SortOrder: row.SortOrder,
		})
	}
	snapshot, err := modelcatalog.NewSnapshot(entries, settings)
	if err != nil {
		return modelcatalog.Snapshot{}, fmt.Errorf("load model catalog: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return modelcatalog.Snapshot{}, modelCatalogReadError("commit transaction", err)
	}
	finished = true
	return snapshot, nil
}

func nullStringValue(value sql.NullString) string {
	if !value.Valid {
		return ""
	}
	return value.String
}

var mysqlDSNPattern = regexp.MustCompile(`(?:[A-Za-z0-9._-]+(?::[^@\s]+)?@)?(?:tcp|unix)\([^)]*\)/[^\s]+`)

func modelCatalogReadError(stage string, err error) error {
	message := mysqlDSNPattern.ReplaceAllString(err.Error(), "[redacted DSN]")
	return fmt.Errorf("%w: %s: %s", ErrModelCatalogRead, stage, message)
}
