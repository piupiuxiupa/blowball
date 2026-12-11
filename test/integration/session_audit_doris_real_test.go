//go:build integration

package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/sessionlog"
	dorisstore "github.com/lush/blowball/pkg/store/doris"
	redisstore "github.com/lush/blowball/pkg/store/redis"
)

func realDoris(t *testing.T) (*sql.DB, *dorisstore.StreamLoader) {
	t.Helper()
	endpoint := os.Getenv("DORIS_TEST_ENDPOINT")
	dsn := os.Getenv("DORIS_TEST_MYSQL_DSN")
	database := os.Getenv("DORIS_TEST_DATABASE")
	if endpoint == "" || dsn == "" || database == "" {
		t.Skip("DORIS_TEST_ENDPOINT, DORIS_TEST_MYSQL_DSN and DORIS_TEST_DATABASE are required")
	}
	db, err := sql.Open("mysql", dsn)
	require.NoError(t, err)
	db.SetMaxOpenConns(4)
	require.NoError(t, db.PingContext(t.Context()))
	t.Cleanup(func() { _ = db.Close() })
	loader := dorisstore.NewStreamLoader(dorisstore.Config{
		Endpoint: endpoint, Database: database,
		Username: os.Getenv("DORIS_TEST_USERNAME"), Password: os.Getenv("DORIS_TEST_PASSWORD"),
	})
	t.Cleanup(loader.CloseIdleConnections)
	return db, loader
}

func realSessionLogRedis(t *testing.T) *redisstore.Store {
	t.Helper()
	addr := os.Getenv("REDIS_TEST_ADDR")
	dbText := os.Getenv("REDIS_TEST_DB")
	if addr == "" || dbText == "" {
		t.Skip("REDIS_TEST_ADDR and an explicit REDIS_TEST_DB are required")
	}
	db, err := strconv.Atoi(dbText)
	require.NoError(t, err)
	require.Positive(t, db, "real session-log tests must not use the default Redis DB")
	store, err := redisstore.New(addr, "", db, time.Hour)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func prepareRealSessionLogStream(t *testing.T, store *redisstore.Store) {
	t.Helper()
	length, err := store.SessionLogQueueLen(t.Context())
	require.NoError(t, err)
	require.Zero(t, length, "the shared Redis test DB must have no queued session-log events")
	require.NoError(t, store.EnsureSessionLogGroup(t.Context(), sessionlog.DorisConsumerGroup))
	pending, err := store.SessionLogPendingCount(t.Context(), sessionlog.DorisConsumerGroup)
	require.NoError(t, err)
	require.Zero(t, pending, "the shared Redis test DB must have no pending session-log events")
}

func realSessionEvent(sessionID, traceID string, seq uint64, eventTime time.Time, size int) model.SessionLogEvent {
	payload := strings.Repeat("0123456789abcdef", (size+15)/16)[:size]
	event := model.SessionLogEvent{
		SchemaVersion: model.SessionLogSchemaVersion,
		EventID:       uuid.NewString(),
		EventTime:     eventTime.UTC(),
		EventSeq:      seq,
		UserID:        "11111111-1111-4111-8111-111111111111",
		SessionID:     sessionID,
		TraceID:       traceID,
		Source:        model.SessionSourceInteractive,
		Agent:         "real-doris-verification",
		TotalTokens:   new(int64(7)),
	}
	switch seq % 4 {
	case 0:
		event.EventType = model.SessionLogEventUserMessage
		event.Content = payload
	case 1:
		event.EventType = model.SessionLogEventLLMRequest
		event.Purpose = model.SessionLogPurposeMain
		event.RequestJSON = `{"messages":[{"role":"user","content":` + strconv.Quote(payload) + `}]}`
	case 2:
		event.EventType = model.SessionLogEventLLMResponse
		event.Purpose = model.SessionLogPurposeMain
		event.ResponseJSON = `{"choices":[{"message":{"content":` + strconv.Quote(payload) + `}}]}`
	case 3:
		event.EventType = model.SessionLogEventToolResult
		event.ToolCallID = uuid.NewString()
		event.ToolName = "read_file"
		event.ToolOutput = payload
	}
	return event
}

func pushRealSessionEvents(t *testing.T, store *redisstore.Store, events []model.SessionLogEvent) {
	t.Helper()
	for _, event := range events {
		require.NoError(t, store.PushSessionLog(t.Context(), event))
	}
}

func waitRealSessionQueueEmpty(t *testing.T, store *redisstore.Store, timeout time.Duration) {
	t.Helper()
	require.Eventually(t, func() bool {
		length, err := store.SessionLogQueueLen(t.Context())
		return err == nil && length == 0
	}, timeout, 100*time.Millisecond)
}

func realSessionStats(t *testing.T, db *sql.DB, sessionID string) (count, distinct, tokens int64) {
	t.Helper()
	err := db.QueryRowContext(t.Context(), `SELECT COUNT(*), COUNT(DISTINCT event_id), COALESCE(SUM(total_tokens), 0)
		FROM session_event_log WHERE session_id = ?`, sessionID).Scan(&count, &distinct, &tokens)
	require.NoError(t, err)
	return count, distinct, tokens
}

func TestRealDorisSessionLogSchema(t *testing.T) {
	db, loader := realDoris(t)
	sessionID := uuid.NewString()
	traceID := uuid.NewString()
	longText := strings.Repeat("全文🙂", 100_000)
	eventTime := time.Date(2026, time.December, 10, 8, 0, 0, 123_456_789, time.UTC)
	first := realSessionEvent(sessionID, traceID, 1, eventTime, 0)
	first.Content = longText
	first.RequestJSON = `{"content":` + strconv.Quote(longText) + `}`
	first.DurationMS = nil
	first.TTFTMS = new(int64(25))
	first.InputTokens = new(int64(100))
	first.OutputTokens = new(int64(0))
	first.CacheReadTokens = nil
	second := realSessionEvent(sessionID, traceID, 2, eventTime.Add(24*time.Hour), 32)

	for index, label := range []string{"real-schema-" + uuid.NewString(), "real-schema-duplicate-" + uuid.NewString()} {
		events := []model.SessionLogEvent{first, second}
		if index == 1 {
			events = []model.SessionLogEvent{first}
		}
		require.NoError(t, loader.StreamLoad(t.Context(), label, events))
	}

	rows, err := db.QueryContext(t.Context(), `SELECT event_time, content, duration_ms, output_tokens, cache_read_tokens
		FROM session_event_log WHERE session_id = ? ORDER BY event_time`, sessionID)
	require.NoError(t, err)
	defer rows.Close()
	require.True(t, rows.Next())
	var gotTime time.Time
	var gotContent sql.NullString
	var duration, output, cache sql.NullInt64
	require.NoError(t, rows.Scan(&gotTime, &gotContent, &duration, &output, &cache))
	assert.Equal(t, time.Date(2026, time.December, 10, 16, 0, 0, 123_000_000, time.UTC), gotTime)
	assert.True(t, gotContent.Valid)
	assert.Equal(t, longText, gotContent.String)
	assert.False(t, duration.Valid)
	assert.True(t, output.Valid)
	assert.Zero(t, output.Int64)
	assert.False(t, cache.Valid)
	require.True(t, rows.Next())
	require.NoError(t, rows.Scan(&gotTime, &gotContent, &duration, &output, &cache))
	assert.Equal(t, time.Date(2026, time.December, 11, 16, 0, 0, 123_000_000, time.UTC), gotTime)
	assert.False(t, gotContent.Valid)
	assert.False(t, duration.Valid)
	assert.False(t, output.Valid)
	assert.False(t, cache.Valid)
	assert.False(t, rows.Next())
	require.NoError(t, rows.Err())
	count, distinct, tokens := realSessionStats(t, db, sessionID)
	assert.EqualValues(t, 2, count)
	assert.EqualValues(t, 2, distinct)
	assert.EqualValues(t, 14, tokens)

	partitionRows, err := db.QueryContext(t.Context(), "SHOW PARTITIONS FROM session_event_log")
	require.NoError(t, err)
	defer partitionRows.Close()
	columns, err := partitionRows.Columns()
	require.NoError(t, err)
	var partitions strings.Builder
	for partitionRows.Next() {
		raw := make([]sql.RawBytes, len(columns))
		dest := make([]any, len(columns))
		for i := range raw {
			dest[i] = &raw[i]
		}
		require.NoError(t, partitionRows.Scan(dest...))
		for _, value := range raw {
			partitions.Write(value)
			partitions.WriteByte(' ')
		}
		partitions.WriteByte('\n')
	}
	require.NoError(t, partitionRows.Err())
	assert.Contains(t, partitions.String(), "2026-12-10")
	assert.Contains(t, partitions.String(), "2026-12-11")
	t.Logf("schema verification: rows=2 distinct=2 tokens=14 content_bytes=%d partitions=\n%s", len(longText), partitions.String())
}

func realDocker(t *testing.T, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	require.NoError(t, err, "docker %v: %s", args, output)
}

func waitRealBackendAlive(t *testing.T, db *sql.DB) {
	t.Helper()
	require.Eventually(t, func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		rows, err := db.QueryContext(ctx, "SHOW BACKENDS")
		if err != nil {
			return false
		}
		defer rows.Close()
		columns, err := rows.Columns()
		if err != nil {
			return false
		}
		aliveColumn := slices.Index(columns, "Alive")
		if aliveColumn < 0 {
			return false
		}
		for rows.Next() {
			raw := make([]sql.RawBytes, len(columns))
			dest := make([]any, len(columns))
			for i := range raw {
				dest[i] = &raw[i]
			}
			if rows.Scan(dest...) == nil && strings.EqualFold(string(raw[aliveColumn]), "true") {
				return true
			}
		}
		return false
	}, 90*time.Second, time.Second)
}

func TestRealDorisSessionLogOutageAndDuplicateImport(t *testing.T) {
	container := os.Getenv("DORIS_TEST_BE_CONTAINER")
	if container == "" {
		t.Skip("DORIS_TEST_BE_CONTAINER is required for the real outage test")
	}
	db, loader := realDoris(t)
	store := realSessionLogRedis(t)
	prepareRealSessionLogStream(t, store)
	realDocker(t, "stop", "--time", "5", container)
	t.Cleanup(func() { realDocker(t, "start", container) })

	sessionID := uuid.NewString()
	traceID := uuid.NewString()
	now := time.Now().UTC()
	events := make([]model.SessionLogEvent, 12)
	for i := range events {
		events[i] = realSessionEvent(sessionID, traceID, uint64(i+1), now.Add(time.Duration(i)*time.Millisecond), 2048)
	}
	pushRealSessionEvents(t, store, events)
	flusher := sessionlog.NewDorisFlusher(store, loader, "real-outage", nil)
	flusher.Start()
	defer flusher.Close()
	require.Eventually(t, func() bool { return flusher.Stats().FlushFailures >= 2 }, 25*time.Second, 100*time.Millisecond)
	pending, err := store.SessionLogPendingCount(t.Context(), sessionlog.DorisConsumerGroup)
	require.NoError(t, err)
	assert.EqualValues(t, len(events), pending)

	realDocker(t, "start", container)
	waitRealBackendAlive(t, db)
	waitRealSessionQueueEmpty(t, store, 90*time.Second)
	count, distinct, tokens := realSessionStats(t, db, sessionID)
	assert.EqualValues(t, len(events), count)
	assert.EqualValues(t, len(events), distinct)
	assert.EqualValues(t, 7*len(events), tokens)

	// Re-enqueue the identical event identities under new Redis IDs and labels.
	pushRealSessionEvents(t, store, events)
	waitRealSessionQueueEmpty(t, store, 90*time.Second)
	count, distinct, tokens = realSessionStats(t, db, sessionID)
	assert.EqualValues(t, len(events), count)
	assert.EqualValues(t, len(events), distinct)
	assert.EqualValues(t, 7*len(events), tokens)
	t.Logf("outage and duplicate verification: redis_deliveries=%d doris_rows=%d tokens=%d", 2*len(events), count, tokens)
}

func TestRealDorisSessionLogConsumerRestartAndPermanentError(t *testing.T) {
	db, loader := realDoris(t)
	store := realSessionLogRedis(t)
	prepareRealSessionLogStream(t, store)
	sessionID := uuid.NewString()
	traceID := uuid.NewString()
	now := time.Now().UTC()
	events := make([]model.SessionLogEvent, 4)
	for i := range events {
		events[i] = realSessionEvent(sessionID, traceID, uint64(i+1), now.Add(time.Duration(i)*time.Millisecond), 1024)
	}
	pushRealSessionEvents(t, store, events)
	claimed, err := store.ReadSessionLogNew(t.Context(), sessionlog.DorisConsumerGroup, "crashed-real-consumer", len(events))
	require.NoError(t, err)
	require.Len(t, claimed, len(events))
	pending, err := store.SessionLogPendingCount(t.Context(), sessionlog.DorisConsumerGroup)
	require.NoError(t, err)
	require.EqualValues(t, len(events), pending)

	// Production generates a new consumer name after restart, so recovery must
	// pass through the real 30-second XAUTOCLAIM path.
	started := time.Now()
	flusher := sessionlog.NewDorisFlusher(store, loader, "restarted-real-consumer", nil)
	flusher.Start()
	waitRealSessionQueueEmpty(t, store, 75*time.Second)
	recovery := time.Since(started)
	flusher.Close()
	count, distinct, _ := realSessionStats(t, db, sessionID)
	assert.EqualValues(t, len(events), count)
	assert.EqualValues(t, len(events), distinct)
	assert.GreaterOrEqual(t, recovery, 25*time.Second)

	_, err = db.ExecContext(t.Context(), "ALTER TABLE session_event_log RENAME session_event_log_blocked")
	require.NoError(t, err)
	renamed := true
	t.Cleanup(func() {
		if renamed {
			_, _ = db.ExecContext(context.Background(), "ALTER TABLE session_event_log_blocked RENAME session_event_log")
		}
	})
	poisonSession := uuid.NewString()
	poison := realSessionEvent(poisonSession, uuid.NewString(), 1, time.Now().UTC(), 4096)
	pushRealSessionEvents(t, store, []model.SessionLogEvent{poison})
	permanentFlusher := sessionlog.NewDorisFlusher(store, loader, "real-permanent-error", nil)
	permanentFlusher.Start()
	defer permanentFlusher.Close()
	require.Eventually(t, func() bool { return permanentFlusher.Stats().FlushFailures >= 2 }, 25*time.Second, 100*time.Millisecond)
	pending, err = store.SessionLogPendingCount(t.Context(), sessionlog.DorisConsumerGroup)
	require.NoError(t, err)
	assert.EqualValues(t, 1, pending)

	_, err = db.ExecContext(t.Context(), "ALTER TABLE session_event_log_blocked RENAME session_event_log")
	require.NoError(t, err)
	renamed = false
	waitRealSessionQueueEmpty(t, store, 30*time.Second)
	count, distinct, _ = realSessionStats(t, db, poisonSession)
	assert.EqualValues(t, 1, count)
	assert.EqualValues(t, 1, distinct)
	t.Logf("consumer recovery=%s; permanent table error kept one pending entry through repeated failures", recovery)
}

type realLoadRecord struct {
	label    string
	events   int
	bytes    int
	started  time.Time
	duration time.Duration
}

type recordingRealLoader struct {
	loader        *dorisstore.StreamLoader
	injectUnknown bool
	unknown       atomic.Bool
	mu            sync.Mutex
	records       []realLoadRecord
}

func (l *recordingRealLoader) StreamLoad(ctx context.Context, label string, events []model.SessionLogEvent) error {
	record := realLoadRecord{label: label, events: len(events), started: time.Now()}
	for _, event := range events {
		raw, err := json.Marshal(event)
		if err != nil {
			return err
		}
		record.bytes += len(raw)
	}
	err := l.loader.StreamLoad(ctx, label, events)
	record.duration = time.Since(record.started)
	l.mu.Lock()
	l.records = append(l.records, record)
	l.mu.Unlock()
	if err == nil && l.injectUnknown && l.unknown.CompareAndSwap(false, true) {
		return &dorisstore.StreamLoadError{
			Kind: dorisstore.StreamLoadFailureUnknown, Label: label,
			Status: "InjectedAfterCommit", Message: "real load succeeded; client outcome hidden",
		}
	}
	return err
}

func (l *recordingRealLoader) CloseIdleConnections() { l.loader.CloseIdleConnections() }

func (l *recordingRealLoader) snapshot() []realLoadRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.records)
}

func TestRealDorisSessionLogUnknownResultRetry(t *testing.T) {
	db, realLoader := realDoris(t)
	store := realSessionLogRedis(t)
	prepareRealSessionLogStream(t, store)
	loader := &recordingRealLoader{loader: realLoader, injectUnknown: true}
	sessionID := uuid.NewString()
	traceID := uuid.NewString()
	now := time.Now().UTC()
	events := []model.SessionLogEvent{
		realSessionEvent(sessionID, traceID, 1, now, 1024),
		realSessionEvent(sessionID, traceID, 2, now.Add(time.Millisecond), 2048),
	}
	pushRealSessionEvents(t, store, events)
	flusher := sessionlog.NewDorisFlusher(store, loader, "real-unknown-result", nil)
	flusher.Start()
	defer flusher.Close()
	waitRealSessionQueueEmpty(t, store, 30*time.Second)
	count, distinct, tokens := realSessionStats(t, db, sessionID)
	assert.EqualValues(t, 2, count)
	assert.EqualValues(t, 2, distinct)
	assert.EqualValues(t, 14, tokens)
	records := loader.snapshot()
	require.NotEmpty(t, records)
	for _, record := range records {
		assert.Equal(t, records[0].label, record.label, "immediate retries must keep the stable label")
	}
	t.Logf("unknown-result verification: loads=%d rows=%d distinct=%d tokens=%d", len(records), count, distinct, tokens)
}

func TestRealDorisSessionLogFullTextPressure(t *testing.T) {
	db, realLoader := realDoris(t)
	store := realSessionLogRedis(t)
	prepareRealSessionLogStream(t, store)
	loader := &recordingRealLoader{loader: realLoader}
	notify := make(chan struct{}, 1)
	flusher := sessionlog.NewDorisFlusher(store, loader, "real-full-text-pressure", notify)
	flusher.Start()
	defer flusher.Close()

	sessionID := uuid.NewString()
	traceID := uuid.NewString()
	now := time.Now().UTC()
	var allEvents []model.SessionLogEvent
	appendEvents := func(count, size int) []model.SessionLogEvent {
		events := make([]model.SessionLogEvent, count)
		for i := range events {
			seq := uint64(len(allEvents) + 1)
			events[i] = realSessionEvent(sessionID, traceID, seq, now.Add(time.Duration(len(allEvents))*time.Millisecond), size)
			allEvents = append(allEvents, events[i])
		}
		return events
	}

	wallStart := time.Now()
	pushRealSessionEvents(t, store, appendEvents(8, 4096))
	waitRealSessionQueueEmpty(t, store, 30*time.Second)
	timerRecords := loader.snapshot()
	require.Len(t, timerRecords, 1)
	assert.GreaterOrEqual(t, timerRecords[0].started.Sub(wallStart), 4*time.Second)
	assert.Less(t, timerRecords[0].started.Sub(wallStart), 15*time.Second)

	pushRealSessionEvents(t, store, appendEvents(500, 2048))
	countStart := time.Now()
	notify <- struct{}{}
	waitRealSessionQueueEmpty(t, store, 60*time.Second)
	allRecords := loader.snapshot()
	countRecords := allRecords[len(timerRecords):]
	require.Len(t, countRecords, 1)
	assert.Equal(t, 500, countRecords[0].events)
	assert.Less(t, countRecords[0].started.Sub(countStart), 4*time.Second)

	pushRealSessionEvents(t, store, appendEvents(20, 4<<20))
	large := realSessionEvent(sessionID, traceID, uint64(len(allEvents)+1), now.Add(time.Duration(len(allEvents))*time.Millisecond), 0)
	large.EventType = model.SessionLogEventToolResult
	large.ToolName = "read_file"
	large.ToolCallID = uuid.NewString()
	large.ToolOutput = strings.Repeat("x", (32<<20)+1)
	allEvents = append(allEvents, large)
	pushRealSessionEvents(t, store, []model.SessionLogEvent{large})
	notify <- struct{}{} // Below 500 entries: the five-second ticker owns this phase.
	waitRealSessionQueueEmpty(t, store, 180*time.Second)

	records := loader.snapshot()
	byteRecords := records[1+len(countRecords):]
	require.NotEmpty(t, byteRecords)
	foundOversizeSingle := false
	for _, record := range byteRecords {
		if record.events > 1 {
			assert.LessOrEqual(t, record.bytes, 32<<20)
		}
		if record.events == 1 && record.bytes > 32<<20 {
			foundOversizeSingle = true
		}
	}
	assert.True(t, foundOversizeSingle, "one event above 32 MiB must be sent alone")
	count, distinct, tokens := realSessionStats(t, db, sessionID)
	assert.EqualValues(t, len(allEvents), count)
	assert.EqualValues(t, len(allEvents), distinct)
	assert.EqualValues(t, 7*len(allEvents), tokens)
	var storedLargeBytes int64
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT LENGTH(tool_output) FROM session_event_log
		WHERE session_id = ? AND event_id = ?`, sessionID, large.EventID).Scan(&storedLargeBytes))
	assert.EqualValues(t, (32<<20)+1, storedLargeBytes)

	totalBytes := 0
	for _, event := range allEvents {
		raw, err := json.Marshal(event)
		require.NoError(t, err)
		totalBytes += len(raw)
	}
	elapsed := time.Since(wallStart)
	var loadTime time.Duration
	batchSummary := make([]string, len(records))
	for i, record := range records {
		loadTime += record.duration
		batchSummary[i] = fmt.Sprintf("%d events/%.2f MiB/%s", record.events, float64(record.bytes)/(1<<20), record.duration.Round(time.Millisecond))
	}
	t.Logf("full-text pressure: events=%d payload=%.2f MiB wall=%s events/s=%.1f payload_MiB/s=%.1f sum_load=%s",
		len(allEvents), float64(totalBytes)/(1<<20), elapsed.Round(time.Millisecond), float64(len(allEvents))/elapsed.Seconds(), float64(totalBytes)/(1<<20)/elapsed.Seconds(), loadTime.Round(time.Millisecond))
	t.Logf("full-text batches: %s", strings.Join(batchSummary, "; "))
	t.Logf("triggers: timer=%s count_trigger=%s byte_batches=%d oversize_single=%t rows=%d distinct=%d tokens=%d",
		timerRecords[0].started.Sub(wallStart).Round(time.Millisecond), countRecords[0].started.Sub(countStart).Round(time.Millisecond), len(byteRecords), foundOversizeSingle, count, distinct, tokens)
}
