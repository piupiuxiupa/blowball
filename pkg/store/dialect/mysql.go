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

var _ Dialect = mysqlDialect{}
