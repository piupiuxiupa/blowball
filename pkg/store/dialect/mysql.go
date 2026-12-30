package dialect

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	gomysql "github.com/go-sql-driver/mysql"
)

type mysqlDialect struct{}

// MySQL returns the MySQL dialect implementation.
func MySQL() Dialect { return mysqlDialect{} }

func (mysqlDialect) Backend() Backend       { return MySQLBackend }
func (mysqlDialect) DriverName() string     { return "mysql" }
func (mysqlDialect) Rebind(q string) string { return q }

func (mysqlDialect) UseIndex(table, alias, index string) string {
	if alias == "" {
		return table + " USE INDEX (" + index + ")"
	}
	return table + " " + alias + " USE INDEX (" + index + ")"
}

func (mysqlDialect) StraightJoin() string { return "STRAIGHT_JOIN" }

func (mysqlDialect) OuterOrderBy(string) string { return "" }

func (mysqlDialect) SuppressUpdateTime(context.Context, TxExecer) error { return nil }

func (mysqlDialect) AcquireNamedLock(ctx context.Context, conn LockConn, name string, wait time.Duration) error {
	waitSeconds := int(wait / time.Second)
	var acquired sql.NullInt64
	if err := conn.GetContext(ctx, &acquired, "SELECT GET_LOCK(?, ?)", name, waitSeconds); err != nil {
		return err
	}
	if !acquired.Valid || acquired.Int64 != 1 {
		return ErrLockTimeout
	}
	return nil
}

func (mysqlDialect) ReleaseNamedLock(ctx context.Context, conn LockConn, name string) error {
	var released sql.NullInt64
	return conn.GetContext(ctx, &released, "SELECT RELEASE_LOCK(?)", name)
}

func (mysqlDialect) IsDuplicateKey(err error) bool {
	var me *gomysql.MySQLError
	return errors.As(err, &me) && me.Number == 1062
}

func (mysqlDialect) IsDuplicateKeyForConstraint(err error, constraint string) bool {
	var me *gomysql.MySQLError
	return errors.As(err, &me) && me.Number == 1062 && strings.Contains(me.Message, constraint)
}

func (mysqlDialect) InsertIgnoreInto(table, columns, values string, _ []string) string {
	return "INSERT IGNORE INTO " + table + " " + columns + " VALUES " + values
}

func (mysqlDialect) NoOpUpsertClause(_ []string, mysqlNoOpClause string) string {
	return " " + mysqlNoOpClause
}

func (mysqlDialect) UpsertUpdateClause(_ []string, assignments []string) string {
	return " ON DUPLICATE KEY UPDATE " + strings.Join(assignments, ", ")
}

func (mysqlDialect) Excluded(column string) string { return "VALUES(" + column + ")" }

func (mysqlDialect) TargetColumn(_, column string) string { return column }

func (mysqlDialect) ReturningIDClause() string { return "" }

func (mysqlDialect) EmptyJSONArray() string { return "JSON_ARRAY()" }

func (mysqlDialect) JSONValid(expr string) string { return "JSON_VALID(" + expr + ")" }

func (mysqlDialect) JSONExtractText(expr, key string) string {
	return "JSON_UNQUOTE(JSON_EXTRACT(" + expr + ", '$." + key + "'))"
}

func (mysqlDialect) SessionContentSearch(t SessionSearchTables) SessionSearchQueries {
	return SessionSearchQueries{Single: `SELECT page.session_id AS session_id, page.update_time AS update_time,
       COALESCE(t.title, '') AS title,
       representative.id AS message_id, representative.trace_id AS trace_id,
       representative.msg_index AS msg_index, representative.msg_time AS msg_time,
       representative.role AS role, representative.content AS content
FROM (
    SELECT matched.session_id AS session_id, matched.update_time AS update_time,
           matched.message_id AS message_id
    FROM (
        SELECT m.session_id AS session_id, s.update_time AS update_time,
               m.id AS message_id,
               ROW_NUMBER() OVER (PARTITION BY m.session_id ORDER BY m.msg_time DESC, m.id DESC) AS match_rank
        FROM ` + t.Messages + ` m
        INNER JOIN ` + t.Sessions + ` s
            ON s.session_id = m.session_id AND s.user_id = ?
        WHERE MATCH(m.content) AGAINST (? IN NATURAL LANGUAGE MODE)
          AND (
              (m.role = 'user' AND m.agent = 'user' AND m.event_type = 'message')
              OR
              (m.role = 'assistant' AND m.agent = 'Confucius' AND m.event_type IN ('message', 'token'))
          )
          AND COALESCE(m.run_id, '') = ''
          AND COALESCE(m.agent_instance_id, '') = ''
    ) matched
    WHERE matched.match_rank = 1
      AND (? = '' OR matched.update_time < ? OR (matched.update_time = ? AND matched.session_id < ?))
    ORDER BY matched.update_time DESC, matched.session_id DESC
    LIMIT ?
) page
INNER JOIN ` + t.Messages + ` representative ON representative.id = page.message_id
LEFT JOIN ` + t.Titles + ` t ON t.session_id = page.session_id
ORDER BY page.update_time DESC, page.session_id DESC`}
}

func (mysqlDialect) ScheduledTaskSearch(columns string, t ScheduledTaskSearchTables) string {
	return `SELECT ` + columns + `
FROM ` + t.Tasks + ` t
WHERE t.user_id = ?
  AND t.deleted_at IS NULL
  AND MATCH(t.name, t.prompt) AGAINST (? IN NATURAL LANGUAGE MODE)
  AND (? = '' OR t.update_time < ? OR (t.update_time = ? AND t.task_id < ?))
ORDER BY t.update_time DESC, t.task_id DESC
LIMIT ?`
}

func (mysqlDialect) ScheduledSessionSearch(t ScheduledSessionSearchTables, filter ScheduledSessionSearchFilter) ScheduledSessionSearchQueries {
	taskFilter := ""
	if filter.TaskScoped {
		taskFilter = "\n  AND s.task_id = ?"
	}
	sessionFilter := scheduledSessionSearchSessionPredicates("s", filter)

	titleCount := `SELECT COUNT(*) AS count
FROM ` + t.Sessions + ` s
INNER JOIN ` + t.Titles + ` t ON t.session_id = s.session_id
WHERE s.user_id = ?` + taskFilter + `
  AND MATCH(t.title) AGAINST (? IN NATURAL LANGUAGE MODE)` + sessionFilter

	title := `SELECT s.session_id AS session_id, s.task_id AS task_id,
       s.occurrence_id AS occurrence_id, s.run_id AS run_id,
       s.update_time AS update_time, s.result_viewed AS result_viewed, t.title AS title
FROM ` + t.Sessions + ` s
INNER JOIN ` + t.Titles + ` t ON t.session_id = s.session_id
WHERE s.user_id = ?` + taskFilter + `
  AND MATCH(t.title) AGAINST (? IN NATURAL LANGUAGE MODE)` + sessionFilter + `
  AND (? = '' OR s.update_time < ? OR (s.update_time = ? AND s.session_id < ?))
ORDER BY s.update_time DESC, s.session_id DESC
LIMIT ?`

	contentCount := `SELECT COUNT(DISTINCT m.session_id) AS count
FROM ` + t.Messages + ` m
INNER JOIN ` + t.Sessions + ` s
    ON s.session_id = m.session_id AND s.user_id = ?
WHERE MATCH(m.content) AGAINST (? IN NATURAL LANGUAGE MODE)` + taskFilter + sessionFilter + `
  AND (
      (m.role = 'user' AND m.agent = 'user' AND m.event_type = 'message')
      OR
      (m.role = 'assistant' AND m.agent = 'Confucius' AND m.event_type IN ('message', 'token'))
  )
  AND COALESCE(m.run_id, '') = ''
  AND COALESCE(m.agent_instance_id, '') = ''`

	content := `SELECT page.session_id AS session_id, page.task_id AS task_id,
       page.occurrence_id AS occurrence_id, page.run_id AS run_id,
       page.update_time AS update_time, page.result_viewed AS result_viewed, COALESCE(t.title, '') AS title,
       representative.id AS message_id, representative.trace_id AS trace_id,
       representative.msg_index AS msg_index, representative.msg_time AS msg_time,
       representative.role AS role, representative.content AS content
FROM (
    SELECT matched.session_id AS session_id, matched.task_id AS task_id,
           matched.occurrence_id AS occurrence_id, matched.run_id AS run_id,
           matched.update_time AS update_time, matched.result_viewed AS result_viewed,
           matched.message_id AS message_id
    FROM (
        SELECT m.session_id AS session_id, s.task_id AS task_id,
               s.occurrence_id AS occurrence_id, s.run_id AS run_id,
               s.update_time AS update_time, s.result_viewed AS result_viewed, m.id AS message_id,
               ROW_NUMBER() OVER (PARTITION BY m.session_id ORDER BY m.msg_time DESC, m.id DESC) AS match_rank
        FROM ` + t.Messages + ` m
        INNER JOIN ` + t.Sessions + ` s
            ON s.session_id = m.session_id AND s.user_id = ?
        WHERE MATCH(m.content) AGAINST (? IN NATURAL LANGUAGE MODE)` + taskFilter + sessionFilter + `
          AND (
              (m.role = 'user' AND m.agent = 'user' AND m.event_type = 'message')
              OR
              (m.role = 'assistant' AND m.agent = 'Confucius' AND m.event_type IN ('message', 'token'))
          )
          AND COALESCE(m.run_id, '') = ''
          AND COALESCE(m.agent_instance_id, '') = ''
    ) matched
    WHERE matched.match_rank = 1
      AND (? = '' OR matched.update_time < ? OR (matched.update_time = ? AND matched.session_id < ?))
    ORDER BY matched.update_time DESC, matched.session_id DESC
    LIMIT ?
) page
INNER JOIN ` + t.Messages + ` representative ON representative.id = page.message_id
LEFT JOIN ` + t.Titles + ` t ON t.session_id = page.session_id
ORDER BY page.update_time DESC, page.session_id DESC`

	return ScheduledSessionSearchQueries{
		TitleSingle:   title,
		TitleCount:    titleCount,
		ContentSingle: content,
		ContentCount:  contentCount,
	}
}

var _ Dialect = mysqlDialect{}
