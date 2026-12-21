package dialect

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // register the pgx database/sql driver
)

type postgresDialect struct{}

// Postgres returns the PostgreSQL dialect implementation.
func Postgres() Dialect { return postgresDialect{} }

// ForBackend returns the dialect for a validated backend.
func ForBackend(backend Backend) (Dialect, error) {
	switch backend {
	case MySQLBackend:
		return MySQL(), nil
	case PostgresBackend:
		return Postgres(), nil
	default:
		return nil, fmt.Errorf("unsupported database backend %q", backend)
	}
}

func (postgresDialect) Backend() Backend   { return PostgresBackend }
func (postgresDialect) DriverName() string { return "pgx" }

// Rebind converts ? placeholders to $n while leaving question marks inside
// single/double quotes and SQL comments untouched.
func (postgresDialect) Rebind(query string) string {
	var b strings.Builder
	b.Grow(len(query) + 8)
	n := 1
	inSingle := false
	inDouble := false
	inLineComment := false
	inBlockComment := false
	for i := 0; i < len(query); i++ {
		c := query[i]
		if inLineComment {
			b.WriteByte(c)
			if c == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			b.WriteByte(c)
			if c == '*' && i+1 < len(query) && query[i+1] == '/' {
				b.WriteByte('/')
				i++
				inBlockComment = false
			}
			continue
		}
		if inSingle {
			b.WriteByte(c)
			if c == '\'' {
				if i+1 < len(query) && query[i+1] == '\'' {
					b.WriteByte('\'')
					i++
				} else {
					inSingle = false
				}
			}
			continue
		}
		if inDouble {
			b.WriteByte(c)
			if c == '"' {
				if i+1 < len(query) && query[i+1] == '"' {
					b.WriteByte('"')
					i++
				} else {
					inDouble = false
				}
			}
			continue
		}
		switch {
		case c == '\'':
			inSingle = true
			b.WriteByte(c)
		case c == '"':
			inDouble = true
			b.WriteByte(c)
		case c == '-' && i+1 < len(query) && query[i+1] == '-':
			inLineComment = true
			b.WriteString("--")
			i++
		case c == '/' && i+1 < len(query) && query[i+1] == '*':
			inBlockComment = true
			b.WriteString("/*")
			i++
		case c == '?':
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
			n++
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func (postgresDialect) UseIndex(table, alias, _ string) string {
	if alias == "" {
		return table
	}
	return table + " " + alias
}

func (postgresDialect) StraightJoin() string { return "JOIN" }

func (postgresDialect) OuterOrderBy(orderBy string) string { return " ORDER BY " + orderBy }

func (postgresDialect) SuppressUpdateTime(ctx context.Context, tx TxExecer) error {
	_, err := tx.ExecContext(ctx, "SELECT set_config('blowball.suppress_update_time', 'on', true)")
	return err
}

func namedLockKey(name string) int64 {
	sum := sha256.Sum256([]byte(name))
	return int64(binary.BigEndian.Uint64(sum[:8]))
}

func (postgresDialect) AcquireNamedLock(ctx context.Context, conn LockConn, name string, wait time.Duration) error {
	key := namedLockKey(name)
	timeout := wait
	if timeout <= 0 {
		timeout = time.Millisecond
	}
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("SET lock_timeout = '%dms'", timeout.Milliseconds())); err != nil {
		return err
	}
	_, acquireErr := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", key)
	resetCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_, resetErr := conn.ExecContext(resetCtx, "RESET lock_timeout")
	if acquireErr != nil {
		if isPostgresLockTimeout(acquireErr) {
			return ErrLockTimeout
		}
		return acquireErr
	}
	if resetErr != nil {
		_, _ = conn.ExecContext(resetCtx, "SELECT pg_advisory_unlock($1)", key)
		return resetErr
	}
	return nil
}

func (postgresDialect) ReleaseNamedLock(ctx context.Context, conn LockConn, name string) error {
	_, err := conn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", namedLockKey(name))
	return err
}

func isPostgresLockTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "55P03"
}

func (postgresDialect) IsDuplicateKey(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func (postgresDialect) IsDuplicateKeyForConstraint(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == constraint
}

func (postgresDialect) InsertIgnoreInto(table, columns, values string, conflictColumns []string) string {
	query := "INSERT INTO " + table + " " + columns + " VALUES " + values
	return query + postgresConflictTarget(conflictColumns) + " DO NOTHING"
}

func postgresConflictTarget(conflictColumns []string) string {
	if len(conflictColumns) == 0 {
		return " ON CONFLICT"
	}
	return " ON CONFLICT (" + strings.Join(conflictColumns, ", ") + ")"
}

func (postgresDialect) NoOpUpsertClause(conflictColumns []string, _ string) string {
	return postgresConflictTarget(conflictColumns) + " DO NOTHING"
}

func (postgresDialect) UpsertUpdateClause(conflictColumns, assignments []string) string {
	return postgresConflictTarget(conflictColumns) + " DO UPDATE SET " + strings.Join(assignments, ", ")
}

func (postgresDialect) Excluded(column string) string { return "EXCLUDED." + column }

func (postgresDialect) TargetColumn(table, column string) string { return table + "." + column }

func (postgresDialect) ReturningIDClause() string { return " RETURNING id" }

func (postgresDialect) EmptyJSONArray() string { return "'[]'::jsonb" }

func (postgresDialect) JSONValid(expr string) string { return "(" + expr + " IS JSON)" }

func (postgresDialect) JSONExtractText(expr, key string) string {
	return "(CASE WHEN " + expr + " IS JSON THEN (" + expr + "::jsonb ->> '" + strings.ReplaceAll(key, "'", "''") + "') END)"
}

func (postgresDialect) SessionContentSearch(t SessionSearchTables) SessionSearchQueries {
	page := `WITH matched_sessions AS MATERIALIZED (
    SELECT DISTINCT p.session_id
    FROM ` + t.Projection + ` p
    WHERE p.user_id === ? AND p.content ||| ?
),
page AS MATERIALIZED (
    SELECT s.session_id, s.update_time
    FROM matched_sessions ms
    INNER JOIN ` + t.Sessions + ` s ON s.session_id = ms.session_id AND s.user_id = ?
    WHERE (? = ''
           OR s.update_time < NULLIF(?, '')::timestamptz
           OR (s.update_time = NULLIF(?, '')::timestamptz AND s.session_id < ?))
    ORDER BY s.update_time DESC, s.session_id DESC
    LIMIT ?
)
SELECT page.session_id AS session_id, page.update_time AS update_time,
       COALESCE(t.title, '') AS title
FROM page
LEFT JOIN ` + t.Titles + ` t ON t.session_id = page.session_id
ORDER BY page.update_time DESC, page.session_id DESC`

	representative := `SELECT matched.session_id AS session_id,
       representative.id AS message_id, representative.trace_id AS trace_id,
       representative.msg_index AS msg_index, representative.msg_time AS msg_time,
       representative.role AS role, representative.content AS content
FROM (
    SELECT p.session_id AS session_id, p.message_id AS message_id,
           ROW_NUMBER() OVER (PARTITION BY p.session_id ORDER BY p.msg_time DESC, p.message_id DESC) AS match_rank
    FROM ` + t.Projection + ` p
    WHERE p.user_id === ?
      AND p.content ||| ?
      AND p.session_id === ?::text[]
) matched
INNER JOIN ` + t.Messages + ` representative ON representative.id = matched.message_id
WHERE matched.match_rank = 1
ORDER BY matched.session_id`

	return SessionSearchQueries{Page: page, Representative: representative}
}

func (postgresDialect) ScheduledTaskSearch(columns string, t ScheduledTaskSearchTables) string {
	return `WITH matched_tasks AS MATERIALIZED (
    SELECT p.task_id AS task_id
    FROM ` + t.Projection + ` p
    WHERE p.user_id === ?
      AND (p.name ||| ? OR p.prompt ||| ?)
)
SELECT ` + columns + `
FROM matched_tasks mt
INNER JOIN ` + t.Tasks + ` t ON t.task_id = mt.task_id
WHERE t.deleted_at IS NULL
  AND (? = '' OR t.update_time < NULLIF(?, '')::timestamptz
          OR (t.update_time = NULLIF(?, '')::timestamptz AND t.task_id < ?))
ORDER BY t.update_time DESC, t.task_id DESC
LIMIT ?`
}

func (postgresDialect) ScheduledSessionSearch(t ScheduledSessionSearchTables, taskScoped bool) ScheduledSessionSearchQueries {
	projectionTask := ""
	sessionTask := ""
	if taskScoped {
		projectionTask = "\n      AND p.task_id === ?"
		sessionTask = "\n      AND s.task_id = ?"
	}

	titlePage := `WITH matched_sessions AS MATERIALIZED (
    SELECT DISTINCT p.session_id AS session_id
    FROM ` + t.TitleProjection + ` p
    WHERE p.user_id === ?` + projectionTask + `
      AND p.title ||| ?
),
page AS MATERIALIZED (
    SELECT s.session_id, s.task_id, s.occurrence_id, s.run_id, s.update_time,
           COALESCE(tl.title, '') AS title
    FROM matched_sessions ms
    INNER JOIN ` + t.Sessions + ` s ON s.session_id = ms.session_id AND s.user_id = ?` + sessionTask + `
    LEFT JOIN ` + t.Titles + ` tl ON tl.session_id = s.session_id
    WHERE (? = '' OR s.update_time < NULLIF(?, '')::timestamptz
           OR (s.update_time = NULLIF(?, '')::timestamptz AND s.session_id < ?))
    ORDER BY s.update_time DESC, s.session_id DESC
    LIMIT ?
)
SELECT page.session_id AS session_id, page.task_id AS task_id,
       page.occurrence_id AS occurrence_id, page.run_id AS run_id,
       page.update_time AS update_time, page.title AS title
FROM page
ORDER BY page.update_time DESC, page.session_id DESC`

	contentPage := `WITH matched_sessions AS MATERIALIZED (
    SELECT DISTINCT p.session_id AS session_id
    FROM ` + t.MessageProjection + ` p
    WHERE p.user_id === ?` + projectionTask + `
      AND p.content ||| ?
),
page AS MATERIALIZED (
    SELECT s.session_id, s.task_id, s.occurrence_id, s.run_id, s.update_time,
           COALESCE(tl.title, '') AS title
    FROM matched_sessions ms
    INNER JOIN ` + t.Sessions + ` s ON s.session_id = ms.session_id AND s.user_id = ?` + sessionTask + `
    LEFT JOIN ` + t.Titles + ` tl ON tl.session_id = s.session_id
    WHERE (? = '' OR s.update_time < NULLIF(?, '')::timestamptz
           OR (s.update_time = NULLIF(?, '')::timestamptz AND s.session_id < ?))
    ORDER BY s.update_time DESC, s.session_id DESC
    LIMIT ?
)
SELECT page.session_id AS session_id, page.task_id AS task_id,
       page.occurrence_id AS occurrence_id, page.run_id AS run_id,
       page.update_time AS update_time, page.title AS title
FROM page
ORDER BY page.update_time DESC, page.session_id DESC`

	representative := `SELECT matched.session_id AS session_id,
       representative.id AS message_id, representative.trace_id AS trace_id,
       representative.msg_index AS msg_index, representative.msg_time AS msg_time,
       representative.role AS role, representative.content AS content
FROM (
    SELECT p.session_id AS session_id, p.message_id AS message_id,
           ROW_NUMBER() OVER (PARTITION BY p.session_id ORDER BY p.msg_time DESC, p.message_id DESC) AS match_rank
    FROM ` + t.MessageProjection + ` p
    WHERE p.user_id === ?` + projectionTask + `
      AND p.content ||| ?
      AND p.session_id === ?::text[]
) matched
INNER JOIN ` + t.Messages + ` representative ON representative.id = matched.message_id
WHERE matched.match_rank = 1
  AND (
      (representative.role = 'user' AND representative.agent = 'user' AND representative.event_type = 'message')
      OR
      (representative.role = 'assistant' AND representative.agent = 'Confucius' AND representative.event_type IN ('message', 'token'))
  )
  AND COALESCE(representative.run_id, '') = ''
  AND COALESCE(representative.agent_instance_id, '') = ''
ORDER BY matched.session_id`

	return ScheduledSessionSearchQueries{
		TitlePage:             titlePage,
		ContentPage:           contentPage,
		ContentRepresentative: representative,
	}
}

// TextArrayLiteral formats values as a PostgreSQL text[] array literal
// (always double-quoted elements; backslash and double quote escaped).
func TextArrayLiteral(values []string) string {
	var b strings.Builder
	b.WriteByte('{')
	for i, value := range values {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('"')
		for _, r := range value {
			switch r {
			case '\\', '"':
				b.WriteByte('\\')
				b.WriteRune(r)
			default:
				b.WriteRune(r)
			}
		}
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

var _ Dialect = postgresDialect{}
