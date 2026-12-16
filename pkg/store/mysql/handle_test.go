package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"sync"
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/store/dialect"
)

// recordingDriver records every SQL string sent through database/sql so the
// handle test can prove the MySQL backend passes queries through byte-for-byte.
type recordingDriver struct {
	mu      sync.Mutex
	queries []string
}

func (d *recordingDriver) record(query string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.queries = append(d.queries, query)
}

func (d *recordingDriver) snapshot() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.queries...)
}

func (d *recordingDriver) Open(string) (driver.Conn, error) { return &recordingConn{d: d}, nil }

type recordingConnector struct{ d *recordingDriver }

func (c recordingConnector) Connect(context.Context) (driver.Conn, error) {
	return &recordingConn{d: c.d}, nil
}
func (c recordingConnector) Driver() driver.Driver { return c.d }

type recordingConn struct{ d *recordingDriver }

func (c *recordingConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c *recordingConn) Close() error                        { return nil }
func (c *recordingConn) Begin() (driver.Tx, error)           { return recordingTx{}, nil }
func (c *recordingConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return recordingTx{}, nil
}

func (c *recordingConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.d.record(query)
	return recordingResult{}, nil
}

func (c *recordingConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.d.record(query)
	return &recordingRows{}, nil
}

type recordingTx struct{}

func (recordingTx) Commit() error   { return nil }
func (recordingTx) Rollback() error { return nil }

type recordingResult struct{}

func (recordingResult) LastInsertId() (int64, error) { return 7, nil }
func (recordingResult) RowsAffected() (int64, error) { return 1, nil }

type recordingRows struct{ done bool }

func (*recordingRows) Columns() []string { return []string{"v"} }
func (*recordingRows) Close() error      { return nil }
func (r *recordingRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = int64(42)
	return nil
}

func newRecordingHandle(t *testing.T) (*DB, *recordingDriver) {
	t.Helper()
	d := &recordingDriver{}
	sqlDB := sql.OpenDB(recordingConnector{d: d})
	t.Cleanup(func() { _ = sqlDB.Close() })
	return newDB(sqlx.NewDb(sqlDB, "mysql"), dialect.MySQL()), d
}

func TestHandleMySQLPassesQueriesThroughUnchanged(t *testing.T) {
	ctx := context.Background()
	db, rec := newRecordingHandle(t)

	assert.Equal(t, "SELECT ? WHERE x = ?", db.Rebind("SELECT ? WHERE x = ?"))

	_, err := db.ExecContext(ctx, "UPDATE items SET a = ? WHERE b = ?", 1, 2)
	require.NoError(t, err)

	var got int64
	require.NoError(t, db.GetContext(ctx, &got, "SELECT ?", 1))
	assert.Equal(t, int64(42), got)

	tx, err := db.BeginTxx(ctx, nil)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, "INSERT INTO items VALUES (?)", 1)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())

	conn, err := db.Connx(ctx)
	require.NoError(t, err)
	_, err = conn.ExecContext(ctx, "DELETE FROM items WHERE id = ?", 1)
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	id, err := db.InsertIDContext(ctx, "INSERT INTO items VALUES (?)", 1)
	require.NoError(t, err)
	assert.Equal(t, int64(7), id)

	assert.Equal(t, []string{
		"UPDATE items SET a = ? WHERE b = ?",
		"SELECT ?",
		"INSERT INTO items VALUES (?)",
		"DELETE FROM items WHERE id = ?",
		"INSERT INTO items VALUES (?)",
	}, rec.snapshot())
}
