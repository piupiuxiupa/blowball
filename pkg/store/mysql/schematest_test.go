package mysql

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// testSchemaLock serializes MySQL-backed test setups across packages running
// in parallel (go test runs packages concurrently; all of them share one test
// schema). Held for the whole test so another package cannot drop/recreate the
// tables mid-test.
const testSchemaLock = "blowball_test_store_schema"

func lockTestSchema(t *testing.T, store *Store) {
	t.Helper()
	ctx := context.Background()
	conn, err := store.db.Connx(ctx)
	require.NoError(t, err)
	require.NoError(t, store.db.d.AcquireNamedLock(ctx, conn, testSchemaLock, 60*time.Second), "could not acquire the test schema lock")
	t.Cleanup(func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = store.db.d.ReleaseNamedLock(releaseCtx, conn, testSchemaLock)
		_ = conn.Close()
	})
}
