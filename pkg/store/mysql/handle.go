package mysql

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/jmoiron/sqlx"

	"github.com/lush/blowball/pkg/store/dialect"
)

// DB is the execution handle used by the store. It wraps *sqlx.DB with the
// dialect's placeholder conversion (MySQL passes through unchanged; PostgreSQL
// rewrites ? to $n) and exposes transactions/connections using the same
// dialect.
type DB struct {
	*sqlx.DB
	d dialect.Dialect
}

func newDB(db *sqlx.DB, d dialect.Dialect) *DB { return &DB{DB: db, d: d} }

// Dialect returns the backend dialect of this handle.
func (db *DB) Dialect() dialect.Dialect { return db.d }

func (db *DB) Rebind(query string) string { return db.d.Rebind(query) }

func (db *DB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return db.DB.ExecContext(ctx, db.d.Rebind(query), args...)
}

func (db *DB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return db.DB.QueryContext(ctx, db.d.Rebind(query), args...)
}

func (db *DB) QueryxContext(ctx context.Context, query string, args ...any) (*sqlx.Rows, error) {
	return db.DB.QueryxContext(ctx, db.d.Rebind(query), args...)
}

func (db *DB) QueryRowxContext(ctx context.Context, query string, args ...any) *sqlx.Row {
	return db.DB.QueryRowxContext(ctx, db.d.Rebind(query), args...)
}

func (db *DB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return db.DB.QueryRowContext(ctx, db.d.Rebind(query), args...)
}

func (db *DB) Exec(query string, args ...any) (sql.Result, error) {
	return db.DB.Exec(db.d.Rebind(query), args...)
}
func (db *DB) Query(query string, args ...any) (*sql.Rows, error) {
	return db.DB.Query(db.d.Rebind(query), args...)
}
func (db *DB) Queryx(query string, args ...any) (*sqlx.Rows, error) {
	return db.DB.Queryx(db.d.Rebind(query), args...)
}
func (db *DB) QueryRowx(query string, args ...any) *sqlx.Row {
	return db.DB.QueryRowx(db.d.Rebind(query), args...)
}
func (db *DB) QueryRow(query string, args ...any) *sql.Row {
	return db.DB.QueryRow(db.d.Rebind(query), args...)
}
func (db *DB) Get(dest any, query string, args ...any) error {
	return db.DB.Get(dest, db.d.Rebind(query), args...)
}
func (db *DB) Select(dest any, query string, args ...any) error {
	return db.DB.Select(dest, db.d.Rebind(query), args...)
}
func (db *DB) GetContext(ctx context.Context, dest any, query string, args ...any) error {
	return db.DB.GetContext(ctx, dest, db.d.Rebind(query), args...)
}

func (db *DB) SelectContext(ctx context.Context, dest any, query string, args ...any) error {
	return db.DB.SelectContext(ctx, dest, db.d.Rebind(query), args...)
}

func (db *DB) BeginTxx(ctx context.Context, opts *sql.TxOptions) (*Tx, error) {
	tx, err := db.DB.BeginTxx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &Tx{Tx: tx, d: db.d}, nil
}

func (db *DB) Connx(ctx context.Context) (*Conn, error) {
	conn, err := db.DB.Connx(ctx)
	if err != nil {
		return nil, err
	}
	return &Conn{Conn: conn, d: db.d}, nil
}

// InsertIDContext executes an auto-increment insert and returns the generated
// id. MySQL uses ExecContext + LastInsertId; PostgreSQL appends RETURNING id.
// A conflicting INSERT ... ON CONFLICT DO NOTHING returns (0, nil), matching
// MySQL INSERT IGNORE's LastInsertId behaviour.
func (db *DB) InsertIDContext(ctx context.Context, query string, args ...any) (int64, error) {
	return insertIDContext(ctx, db, db.d, query, args...)
}

// NamedInsertIDContext is the named-parameter form of InsertIDContext.
func (db *DB) NamedInsertIDContext(ctx context.Context, query string, arg any) (int64, error) {
	q, args, err := bindNamed(db.DriverName(), query, arg)
	if err != nil {
		return 0, err
	}
	return db.InsertIDContext(ctx, q, args...)
}

// Tx is the transaction execution handle wrapper with the same dialect
// passthrough as DB.
type Tx struct {
	*sqlx.Tx
	d dialect.Dialect
}

// Dialect returns the backend dialect of this transaction.
func (tx *Tx) Dialect() dialect.Dialect { return tx.d }

func (tx *Tx) Rebind(query string) string { return tx.d.Rebind(query) }

func (tx *Tx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.Tx.ExecContext(ctx, tx.d.Rebind(query), args...)
}

func (tx *Tx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return tx.Tx.QueryContext(ctx, tx.d.Rebind(query), args...)
}

func (tx *Tx) QueryxContext(ctx context.Context, query string, args ...any) (*sqlx.Rows, error) {
	return tx.Tx.QueryxContext(ctx, tx.d.Rebind(query), args...)
}

func (tx *Tx) QueryRowxContext(ctx context.Context, query string, args ...any) *sqlx.Row {
	return tx.Tx.QueryRowxContext(ctx, tx.d.Rebind(query), args...)
}

func (tx *Tx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return tx.Tx.QueryRowContext(ctx, tx.d.Rebind(query), args...)
}

func (tx *Tx) Exec(query string, args ...any) (sql.Result, error) {
	return tx.Tx.Exec(tx.d.Rebind(query), args...)
}
func (tx *Tx) Query(query string, args ...any) (*sql.Rows, error) {
	return tx.Tx.Query(tx.d.Rebind(query), args...)
}
func (tx *Tx) Queryx(query string, args ...any) (*sqlx.Rows, error) {
	return tx.Tx.Queryx(tx.d.Rebind(query), args...)
}
func (tx *Tx) QueryRowx(query string, args ...any) *sqlx.Row {
	return tx.Tx.QueryRowx(tx.d.Rebind(query), args...)
}
func (tx *Tx) QueryRow(query string, args ...any) *sql.Row {
	return tx.Tx.QueryRow(tx.d.Rebind(query), args...)
}
func (tx *Tx) Get(dest any, query string, args ...any) error {
	return tx.Tx.Get(dest, tx.d.Rebind(query), args...)
}
func (tx *Tx) Select(dest any, query string, args ...any) error {
	return tx.Tx.Select(dest, tx.d.Rebind(query), args...)
}
func (tx *Tx) GetContext(ctx context.Context, dest any, query string, args ...any) error {
	return tx.Tx.GetContext(ctx, dest, tx.d.Rebind(query), args...)
}

func (tx *Tx) SelectContext(ctx context.Context, dest any, query string, args ...any) error {
	return tx.Tx.SelectContext(ctx, dest, tx.d.Rebind(query), args...)
}

// InsertIDContext executes an auto-increment insert inside the transaction.
func (tx *Tx) InsertIDContext(ctx context.Context, query string, args ...any) (int64, error) {
	return insertIDContext(ctx, tx, tx.d, query, args...)
}

// NamedInsertIDContext is the named-parameter form of InsertIDContext.
func (tx *Tx) NamedInsertIDContext(ctx context.Context, query string, arg any) (int64, error) {
	q, args, err := bindNamed(tx.DriverName(), query, arg)
	if err != nil {
		return 0, err
	}
	return tx.InsertIDContext(ctx, q, args...)
}

// Conn is the exclusive connection handle wrapper used for named locks and
// lock-protected transaction bodies.
type Conn struct {
	*sqlx.Conn
	d dialect.Dialect
}

// Dialect returns the backend dialect of this connection.
func (c *Conn) Dialect() dialect.Dialect { return c.d }

func (c *Conn) Rebind(query string) string { return c.d.Rebind(query) }

func (c *Conn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.Conn.ExecContext(ctx, c.d.Rebind(query), args...)
}

func (c *Conn) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return c.Conn.QueryContext(ctx, c.d.Rebind(query), args...)
}

func (c *Conn) QueryxContext(ctx context.Context, query string, args ...any) (*sqlx.Rows, error) {
	return c.Conn.QueryxContext(ctx, c.d.Rebind(query), args...)
}

func (c *Conn) QueryRowxContext(ctx context.Context, query string, args ...any) *sqlx.Row {
	return c.Conn.QueryRowxContext(ctx, c.d.Rebind(query), args...)
}

func (c *Conn) Exec(query string, args ...any) (sql.Result, error) {
	return c.Conn.ExecContext(context.Background(), c.d.Rebind(query), args...)
}
func (c *Conn) Get(dest any, query string, args ...any) error {
	return c.Conn.GetContext(context.Background(), dest, c.d.Rebind(query), args...)
}
func (c *Conn) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return c.Conn.QueryRowContext(ctx, c.d.Rebind(query), args...)
}

func (c *Conn) GetContext(ctx context.Context, dest any, query string, args ...any) error {
	return c.Conn.GetContext(ctx, dest, c.d.Rebind(query), args...)
}

func (c *Conn) SelectContext(ctx context.Context, dest any, query string, args ...any) error {
	return c.Conn.SelectContext(ctx, dest, c.d.Rebind(query), args...)
}

func (c *Conn) BeginTxx(ctx context.Context, opts *sql.TxOptions) (*Tx, error) {
	tx, err := c.Conn.BeginTxx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &Tx{Tx: tx, d: c.d}, nil
}

type insertIDExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	GetContext(ctx context.Context, dest any, query string, args ...any) error
	InsertIDContext(ctx context.Context, query string, args ...any) (int64, error)
}

func insertIDContext(ctx context.Context, q insertIDExecutor, d dialect.Dialect, query string, args ...any) (int64, error) {
	if suffix := d.ReturningIDClause(); suffix != "" {
		var id int64
		err := q.GetContext(ctx, &id, strings.TrimRight(query, " \t\r\n;")+suffix, args...)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		return id, nil
	}
	res, err := q.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// bindNamed binds :name parameters using the driver's placeholder style.
// sqlx recognises "pgx" as DOLLAR and "mysql" as QUESTION.
func bindNamed(driverName, query string, arg any) (string, []any, error) {
	return sqlx.BindNamed(sqlx.BindType(driverName), query, arg)
}
