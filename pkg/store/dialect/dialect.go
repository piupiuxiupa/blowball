// Package dialect captures the SQL differences between the supported
// relational backends (MySQL during the migration and PostgreSQL after the
// switch). The store packages keep one SQL source and ask a Dialect for the
// backend-specific pieces.
package dialect

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Backend identifies a relational database backend.
type Backend string

const (
	// MySQL is the migration-period backend and the default.
	MySQLBackend Backend = "mysql"
	// Postgres is the target backend.
	PostgresBackend Backend = "postgres"
)

// String returns the configuration value of the backend.
func (b Backend) String() string { return string(b) }

// ParseBackend validates a configured backend value. An empty value selects
// MySQL so existing configurations keep working.
func ParseBackend(value string) (Backend, error) {
	switch value {
	case "", string(MySQLBackend):
		return MySQLBackend, nil
	case string(PostgresBackend):
		return PostgresBackend, nil
	default:
		return "", fmt.Errorf("database.backend %q is not supported (only mysql or postgres)", value)
	}
}

// TxExecer is the transaction execution surface used by dialect hooks that
// must run inside the caller's transaction.
type TxExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// ErrLockTimeout is returned when a named lock could not be acquired within its
// timeout.
var ErrLockTimeout = errors.New("dialect: named lock timeout")

// LockConn is the small connection surface needed by named-lock operations.
// sqlx.Conn implements it through its embedded *sql.Conn and GetContext.
type LockConn interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	GetContext(ctx context.Context, dest any, query string, args ...any) error
}

// Dialect is the backend-specific SQL surface shared by the store packages.
type Dialect interface {
	Backend() Backend
	// DriverName is the database/sql driver name (and sqlx bind-style key).
	DriverName() string
	// Rebind converts question-mark placeholders to the backend's positional
	// placeholders. MySQL returns the query unchanged.
	Rebind(query string) string

	// UseIndex renders a table reference with an optimizer index hint. MySQL
	// keeps USE INDEX; PostgreSQL drops the hint but keeps table/alias.
	UseIndex(table, alias, index string) string
	// StraightJoin returns the join keyword used to preserve join order.
	StraightJoin() string
	// OuterOrderBy returns an ORDER BY suffix needed on backends whose join
	// does not preserve the derived table's order. MySQL keeps "" (STRAIGHT_JOIN
	// already fixes the order and legacy SQL must stay byte-identical).
	OuterOrderBy(orderBy string) string
	// SuppressUpdateTime disables the backend's automatic update_time behavior
	// for the remainder of the current transaction. PostgreSQL sets the
	// transaction-local GUC consulted by its shared trigger; MySQL is a no-op
	// because the UPDATE that needs preservation assigns update_time explicitly.
	SuppressUpdateTime(ctx context.Context, tx TxExecer) error

	// AcquireNamedLock takes an exclusive connection-scoped lock, returning
	// ErrLockTimeout on timeout. ReleaseNamedLock unlocks it.
	AcquireNamedLock(ctx context.Context, conn LockConn, name string, wait time.Duration) error
	ReleaseNamedLock(ctx context.Context, conn LockConn, name string) error

	// IsDuplicateKey reports whether err is a unique-constraint violation.
	IsDuplicateKey(err error) bool
	// IsDuplicateKeyForConstraint additionally requires that the violated
	// constraint/index name matches constraint.
	IsDuplicateKeyForConstraint(err error, constraint string) bool

	// InsertIgnoreInto renders an insert that silently skips rows violating
	// the listed unique conflict columns.
	InsertIgnoreInto(table, columns, values string, conflictColumns []string) string
	// NoOpUpsertClause is the suffix for an insert whose conflict action does
	// nothing. mysqlNoOpClause is the exact MySQL ON DUPLICATE KEY UPDATE text.
	NoOpUpsertClause(conflictColumns []string, mysqlNoOpClause string) string
	// UpsertUpdateClause is the suffix for an insert whose conflict action
	// updates columns; assignments must use Excluded/TargetColumn.
	UpsertUpdateClause(conflictColumns, assignments []string) string
	// Excluded references the conflicting insert row's column value.
	Excluded(column string) string
	// TargetColumn qualifies a column of the target table where needed.
	TargetColumn(table, column string) string
	// ReturningIDClause is "" for MySQL (LastInsertId) or " RETURNING id" for
	// PostgreSQL.
	ReturningIDClause() string

	// EmptyJSONArray is an empty JSON array expression.
	EmptyJSONArray() string
	// JSONValid is a boolean validity check for a JSON text expression.
	JSONValid(expr string) string
	// JSONExtractText extracts a top-level string member from a JSON expression
	// and returns it unquoted (NULL for non-JSON input).
	JSONExtractText(expr, key string) string

	// SessionContentSearch returns the full-text session search SQL for the
	// backend. MySQL returns Single (one statement); PostgreSQL returns Page +
	// Representative (two fixed statements using the search projection).
	SessionContentSearch(tables SessionSearchTables) SessionSearchQueries

	// ScheduledTaskSearch returns the full-text scheduled task search SQL for
	// the backend. columns is the qualified column list for the task alias t.
	ScheduledTaskSearch(columns string, tables ScheduledTaskSearchTables) string

	// ScheduledSessionSearch returns the title/content scheduled-session search
	// SQL for the backend. filter selects the fixed optional task, date and
	// viewed-state predicates (never request text).
	ScheduledSessionSearch(tables ScheduledSessionSearchTables, filter ScheduledSessionSearchFilter) ScheduledSessionSearchQueries
}

// SessionSearchTables holds the physical table names used by session search.
type SessionSearchTables struct {
	Sessions, Messages, Titles, Projection string
}

// SessionSearchQueries is either a single MySQL statement or the two fixed
// PostgreSQL statements (page sessions + representatives).
type SessionSearchQueries struct {
	Single         string
	Page           string
	Representative string
}

// ScheduledTaskSearchTables holds the physical task table and PostgreSQL
// search projection names.
type ScheduledTaskSearchTables struct {
	Tasks, Projection string
}

// ScheduledSessionSearchTables holds the physical scheduled-session table
// group and its PostgreSQL search projection names.
type ScheduledSessionSearchTables struct {
	Sessions, Messages, Titles string
	TitleProjection            string
	MessageProjection          string
}

// ScheduledSessionSearchFilter selects the fixed optional scheduled-session
// search predicates. TimeField is create_time or update_time (default
// update_time); ResultViewed is "", "true", "false" or "null".
type ScheduledSessionSearchFilter struct {
	TaskScoped   bool
	TimeField    string
	StartTime    bool
	EndTime      bool
	ResultViewed string
}

// ScheduledSessionSearchQueries carries the backend-specific fixed search SQL.
// MySQL returns TitleSingle/TitleCount and ContentSingle/ContentCount;
// PostgreSQL returns TitlePage/TitleCount plus ContentPage/ContentCount/
// ContentRepresentative.
type ScheduledSessionSearchQueries struct {
	TitleSingle           string
	TitleCount            string
	ContentSingle         string
	ContentCount          string
	TitlePage             string
	ContentPage           string
	ContentRepresentative string
}

func scheduledSessionSearchSessionPredicates(alias string, filter ScheduledSessionSearchFilter) string {
	timeColumn := alias + ".update_time"
	if filter.TimeField == "create_time" {
		timeColumn = alias + ".create_time"
	}
	var b strings.Builder
	if filter.StartTime {
		b.WriteString("\n  AND " + timeColumn + " >= ?")
	}
	if filter.EndTime {
		b.WriteString("\n  AND " + timeColumn + " < ?")
	}
	switch filter.ResultViewed {
	case "true":
		b.WriteString("\n  AND " + alias + ".result_viewed = TRUE")
	case "false":
		b.WriteString("\n  AND " + alias + ".result_viewed = FALSE")
	case "null":
		b.WriteString("\n  AND " + alias + ".result_viewed IS NULL")
	}
	return b.String()
}
