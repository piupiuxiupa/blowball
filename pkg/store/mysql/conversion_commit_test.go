package mysql

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveConversionCommitOutcome(t *testing.T) {
	t.Run("candidate committed", func(t *testing.T) {
		store := setupConversionStore(t)
		seedConversionHistory(t, store)
		conversion := ScheduledConversion{SourceSessionID: conversionSourceID, TargetSessionID: conversionTargetID, UserID: conversionUserID, TraceID: conversionTraceID}
		_, err := store.ConvertScheduledSession(context.Background(), conversion)
		require.NoError(t, err)

		result, err := store.resolveConversionCommitOutcome(context.Background(), conversion, errors.New("commit response lost"))
		require.NoError(t, err)
		assert.Equal(t, conversionTargetID, result.SessionID)
		assert.True(t, result.Created)
	})

	t.Run("concurrent winner committed", func(t *testing.T) {
		store := setupConversionStore(t)
		seedConversionHistory(t, store)
		winner := ScheduledConversion{SourceSessionID: conversionSourceID, TargetSessionID: conversionTargetID, UserID: conversionUserID, TraceID: conversionTraceID}
		_, err := store.ConvertScheduledSession(context.Background(), winner)
		require.NoError(t, err)
		loser := winner
		loser.TargetSessionID = "30000000-0000-7000-8000-000000000002"

		result, err := store.resolveConversionCommitOutcome(context.Background(), loser, errors.New("commit response lost"))
		require.NoError(t, err)
		assert.Equal(t, conversionTargetID, result.SessionID)
		assert.False(t, result.Created)
	})

	t.Run("confirmed rollback", func(t *testing.T) {
		store := setupConversionStore(t)
		seedConversionHistory(t, store)
		conversion := ScheduledConversion{SourceSessionID: conversionSourceID, TargetSessionID: conversionTargetID, UserID: conversionUserID, TraceID: conversionTraceID}
		commitErr := errors.New("commit response lost")
		_, err := store.resolveConversionCommitOutcome(context.Background(), conversion, commitErr)
		assert.ErrorIs(t, err, commitErr)
		assert.NotErrorIs(t, err, ErrScheduledConversionOutcomeUnknown)
	})

	t.Run("outcome cannot be read", func(t *testing.T) {
		store := setupConversionStore(t)
		seedConversionHistory(t, store)
		var err error
		if testBackendIsPostgres() {
			_, err = store.db.ExecContext(context.Background(), "DROP TABLE sessions CASCADE")
		} else {
			_, err = store.db.ExecContext(context.Background(), "SET FOREIGN_KEY_CHECKS=0; DROP TABLE sessions; SET FOREIGN_KEY_CHECKS=1")
		}
		require.NoError(t, err)
		conversion := ScheduledConversion{SourceSessionID: conversionSourceID, TargetSessionID: conversionTargetID, UserID: conversionUserID, TraceID: conversionTraceID}
		_, err = store.resolveConversionCommitOutcome(context.Background(), conversion, errors.New("commit response lost"))
		assert.ErrorIs(t, err, ErrScheduledConversionOutcomeUnknown)
	})
}
