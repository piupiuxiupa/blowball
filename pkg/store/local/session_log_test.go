package local

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
)

const (
	testLogUserID    = "11111111-1111-1111-1111-111111111111"
	testLogSessionID = "22222222-2222-2222-2222-222222222222"
	testLogTraceID   = "33333333-3333-3333-3333-333333333333"
	otherLogTraceID  = "44444444-4444-4444-4444-444444444444"
)

func localTestEvent(traceID string, seq uint64, content string) model.SessionLogEvent {
	return model.SessionLogEvent{
		SchemaVersion: model.SessionLogSchemaVersion,
		EventID:       uuid.NewString(),
		EventType:     model.SessionLogEventUserMessage,
		EventTime:     time.Date(2026, time.December, 10, 8, 0, 0, 0, time.UTC),
		EventSeq:      seq,
		UserID:        testLogUserID,
		SessionID:     testLogSessionID,
		TraceID:       traceID,
		Source:        model.SessionSourceInteractive,
		Content:       content,
	}
}

func readSessionLogLines(t *testing.T, dataDir, traceID string) []model.SessionLogEvent {
	t.Helper()
	path := filepath.Join(dataDir, "logs", "sessions", testLogUserID, testLogSessionID, traceID+".jsonl")
	file, err := os.Open(path)
	require.NoError(t, err)
	defer file.Close()

	var events []model.SessionLogEvent
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 16*1024*1024)
	for scanner.Scan() {
		var event model.SessionLogEvent
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &event))
		events = append(events, event)
	}
	require.NoError(t, scanner.Err())
	return events
}

func TestSessionLogWriterWritesPerTurnJSONL(t *testing.T) {
	must := require.New(t)
	is := assert.New(t)
	dataDir := t.TempDir()
	writer, err := NewSessionLogWriter(dataDir)
	must.NoError(err)
	writer.Start()

	fullText := strings.Repeat("完整工具结果🙂", 100000)
	must.NoError(writer.Append(t.Context(), localTestEvent(testLogTraceID, 1, "first")))
	must.NoError(writer.Append(t.Context(), localTestEvent(testLogTraceID, 2, fullText)))
	must.NoError(writer.Append(t.Context(), localTestEvent(otherLogTraceID, 1, "other turn")))
	writer.Close()

	events := readSessionLogLines(t, dataDir, testLogTraceID)
	must.Len(events, 2)
	is.Equal("first", events[0].Content)
	is.Equal(fullText, events[1].Content)
	is.Equal(uint64(1), events[0].EventSeq)
	is.Equal(uint64(2), events[1].EventSeq)
	other := readSessionLogLines(t, dataDir, otherLogTraceID)
	must.Len(other, 1)
	is.Equal("other turn", other[0].Content)

	userDir := filepath.Join(dataDir, "logs", "sessions", testLogUserID)
	info, err := os.Stat(userDir)
	must.NoError(err)
	is.Equal(os.FileMode(0o700), info.Mode().Perm())
	fileInfo, err := os.Stat(filepath.Join(userDir, testLogSessionID, testLogTraceID+".jsonl"))
	must.NoError(err)
	is.Equal(os.FileMode(0o600), fileInfo.Mode().Perm())
}

func TestSessionLogWriterReopenAppends(t *testing.T) {
	dataDir := t.TempDir()
	for _, content := range []string{"first", "second"} {
		writer, err := NewSessionLogWriter(dataDir)
		require.NoError(t, err)
		require.NoError(t, writer.Append(t.Context(), localTestEvent(testLogTraceID, 1, content)))
		writer.Close()
	}

	events := readSessionLogLines(t, dataDir, testLogTraceID)
	require.Len(t, events, 2)
	assert.Equal(t, "first", events[0].Content)
	assert.Equal(t, "second", events[1].Content)
}

func TestSessionLogWriterAcceptsSafeSingleSegmentIDs(t *testing.T) {
	dataDir := t.TempDir()
	writer, err := NewSessionLogWriter(dataDir)
	require.NoError(t, err)
	event := localTestEvent(testLogTraceID, 1, "safe")
	event.UserID = "user-int"
	event.SessionID = "sess-int"
	require.NoError(t, writer.Append(t.Context(), event))
	writer.Close()

	_, err = os.Stat(filepath.Join(dataDir, "logs", "sessions", "user-int", "sess-int", testLogTraceID+".jsonl"))
	assert.NoError(t, err)
}

func TestSessionLogWriterRejectsUnsafeIdentity(t *testing.T) {
	for _, invalid := range []string{"../escape", "a/b", "..", "user\\escape"} {
		t.Run(invalid, func(t *testing.T) {
			dataDir := t.TempDir()
			writer, err := NewSessionLogWriter(dataDir)
			require.NoError(t, err)
			err = writer.Append(t.Context(), localTestEvent(invalid, 1, "secret"))
			assert.ErrorIs(t, err, ErrInvalidSessionLogID)
			writer.Close()
			assert.NoFileExists(t, filepath.Join(dataDir, "escape.jsonl"))
		})
	}
}

func TestSessionLogWriterBoundsPendingQueue(t *testing.T) {
	writer, err := NewSessionLogWriter(t.TempDir())
	require.NoError(t, err)
	writer.maxPendingEvents = 1

	require.NoError(t, writer.Append(t.Context(), localTestEvent(testLogTraceID, 1, "first")))
	err = writer.Append(t.Context(), localTestEvent(otherLogTraceID, 1, "second"))
	assert.ErrorIs(t, err, ErrSessionLogQueueFull)
	writer.Close()
	assert.Zero(t, writer.Stats().PendingEvents)
}

func TestSessionLogWriterRejectsAppendAfterClose(t *testing.T) {
	writer, err := NewSessionLogWriter(t.TempDir())
	require.NoError(t, err)
	writer.Close()
	err = writer.Append(t.Context(), localTestEvent(testLogTraceID, 1, "late"))
	assert.True(t, errors.Is(err, ErrSessionLogWriterClosed), err)
}
