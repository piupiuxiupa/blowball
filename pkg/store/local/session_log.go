// Package local contains local-filesystem persistence adapters.
package local

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/lush/blowball/pkg/flush"
	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/model"
)

var (
	// ErrInvalidSessionLogID indicates an ID that is not a canonical UUID path segment.
	ErrInvalidSessionLogID = errors.New("local session log: invalid UUID identity")
	// ErrSessionLogQueueFull protects the turn path from an unbounded pending queue.
	ErrSessionLogQueueFull = errors.New("local session log: pending queue is full")
	// ErrSessionLogWriterClosed rejects events that can no longer be drained.
	ErrSessionLogWriterClosed = errors.New("local session log: writer is closed")
)

const (
	localSessionLogInterval       = 5 * time.Second
	localSessionLogBatchEvents    = 500
	localSessionLogBatchBytes     = 32 << 20
	localSessionLogDrainTimeout   = 3 * time.Second
	localSessionLogMaxEvents      = 1000
	localSessionLogMaxPendingByte = 64 << 20
)

type sessionLogWrite struct {
	path string
	data []byte
}

// SessionLogWriterStats exposes local queue and failure observability without
// adding an external metrics dependency.
type SessionLogWriterStats struct {
	PendingEvents int
	PendingBytes  int
	FailedEvents  uint64
	FlushFailures uint64
}

// SessionLogWriter appends permanent JSONL turn files under
// <data-dir>/logs/sessions. It is safe for concurrent producers.
type SessionLogWriter struct {
	root   string
	notify chan struct{}
	pump   *flush.Pump

	mu               sync.Mutex
	pending          []sessionLogWrite
	pendingBytes     int
	closed           bool
	maxPendingEvents int
	maxPendingBytes  int

	failedEvents  atomic.Uint64
	flushFailures atomic.Uint64
	closeOnce     sync.Once
}

// NewSessionLogWriter creates a writer. Call Start for periodic flushing and
// always call Close; Close without Start still performs the bounded final drain.
func NewSessionLogWriter(dataDir string) (*SessionLogWriter, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, fmt.Errorf("local session log: data directory must be non-empty")
	}
	root := filepath.Join(dataDir, "logs", "sessions")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("local session log: create root: %w", err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return nil, fmt.Errorf("local session log: secure root: %w", err)
	}
	w := &SessionLogWriter{
		root:             root,
		notify:           make(chan struct{}, 1),
		maxPendingEvents: localSessionLogMaxEvents,
		maxPendingBytes:  localSessionLogMaxPendingByte,
	}
	w.pump = flush.New(flush.Params{
		Name:         "sessionlog-local",
		Interval:     localSessionLogInterval,
		BatchSize:    localSessionLogBatchEvents,
		DrainTimeout: localSessionLogDrainTimeout,
		QueueLen:     w.queueLen,
		Flush:        w.flush,
		Notify:       w.notify,
	})
	return w, nil
}

// Start launches the shared flush loop. Starting twice is a no-op.
func (w *SessionLogWriter) Start() {
	if w != nil {
		w.pump.Start()
	}
}

// Append validates and queues one complete JSONL event without filesystem I/O.
func (w *SessionLogWriter) Append(ctx context.Context, event model.SessionLogEvent) error {
	if w == nil {
		return ErrSessionLogWriterClosed
	}
	if err := event.Validate(); err != nil {
		return err
	}
	path, err := w.eventPath(event)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("local session log: encode event: %w", err)
	}
	raw = append(raw, '\n')
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return ErrSessionLogWriterClosed
	}
	// A single event larger than the byte budget is allowed into an otherwise
	// empty queue: full-text capture must not turn a size threshold into truncation.
	if len(w.pending) >= w.maxPendingEvents ||
		(len(w.pending) > 0 && w.pendingBytes+len(raw) > w.maxPendingBytes) {
		w.mu.Unlock()
		return ErrSessionLogQueueFull
	}
	w.pending = append(w.pending, sessionLogWrite{path: path, data: raw})
	w.pendingBytes += len(raw)
	w.mu.Unlock()

	select {
	case w.notify <- struct{}{}:
	default:
	}
	return nil
}

// Stats returns a consistent queue snapshot and the current failure counters.
func (w *SessionLogWriter) Stats() SessionLogWriterStats {
	if w == nil {
		return SessionLogWriterStats{}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return SessionLogWriterStats{
		PendingEvents: len(w.pending),
		PendingBytes:  w.pendingBytes,
		FailedEvents:  w.failedEvents.Load(),
		FlushFailures: w.flushFailures.Load(),
	}
}

// Close rejects new events and performs one bounded final drain. Unwritten
// pending events remain visible in Stats and are reported through zap.
func (w *SessionLogWriter) Close() {
	if w == nil {
		return
	}
	w.closeOnce.Do(func() {
		w.mu.Lock()
		w.closed = true
		w.mu.Unlock()
		w.pump.Close()
		if stats := w.Stats(); stats.PendingEvents > 0 {
			logger.L().Warn("local session log closed with pending events",
				zap.String("op", "sessionlog.local.close"),
				zap.Int("pending_events", stats.PendingEvents),
				zap.Int("pending_bytes", stats.PendingBytes))
		}
	})
}

func (w *SessionLogWriter) queueLen(context.Context) (int64, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return int64(len(w.pending)), nil
}

func (w *SessionLogWriter) eventPath(event model.SessionLogEvent) (string, error) {
	ids := make([]string, 3)
	for i, value := range []string{event.UserID, event.SessionID, event.TraceID} {
		id, err := uuid.Parse(value)
		if err == nil && id.String() == strings.ToLower(value) {
			ids[i] = id.String()
			continue
		}
		if !safeSessionLogSegment(value) {
			return "", fmt.Errorf("%w: field %d", ErrInvalidSessionLogID, i)
		}
		ids[i] = value
	}
	return filepath.Join(w.root, ids[0], ids[1], ids[2]+".jsonl"), nil
}

func safeSessionLogSegment(value string) bool {
	if value == "" || value == "." || value == ".." {
		return false
	}
	for _, r := range value {
		if r == '-' || r == '_' || r == '.' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

func (w *SessionLogWriter) flush(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		batch, ok := w.popBatch()
		if !ok {
			return nil
		}
		if err := appendSessionLogBatch(ctx, batch); err != nil {
			w.failedEvents.Add(uint64(len(batch)))
			w.flushFailures.Add(1)
			logger.L().Error("local session log flush failed; dropping attempted batch",
				zap.String("op", "sessionlog.local.flush"),
				zap.Int("events", len(batch)),
				zap.Uint64("failed_events", w.failedEvents.Load()),
				zap.Uint64("flush_failures", w.flushFailures.Load()),
				zap.Error(err))
			return err
		}
	}
}

func (w *SessionLogWriter) popBatch() ([]sessionLogWrite, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.pending) == 0 {
		return nil, false
	}
	count, size := 0, 0
	for count < len(w.pending) && count < localSessionLogBatchEvents {
		next := len(w.pending[count].data)
		if count > 0 && size+next > localSessionLogBatchBytes {
			break
		}
		size += next
		count++
	}
	batch := slices.Clone(w.pending[:count])
	copy(w.pending, w.pending[count:])
	clear(w.pending[len(w.pending)-count:])
	w.pending = w.pending[:len(w.pending)-count]
	w.pendingBytes -= size
	return batch, true
}

func appendSessionLogBatch(ctx context.Context, batch []sessionLogWrite) error {
	type fileBatch struct {
		path  string
		lines [][]byte
	}
	groups := make([]fileBatch, 0)
	byPath := make(map[string]int)
	for _, item := range batch {
		index, ok := byPath[item.path]
		if !ok {
			index = len(groups)
			byPath[item.path] = index
			groups = append(groups, fileBatch{path: item.path})
		}
		groups[index].lines = append(groups[index].lines, item.data)
	}

	var errs []error
	for _, group := range groups {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := appendSessionLogLines(group.path, group.lines); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", group.path, err))
		}
	}
	return errors.Join(errs...)
}

func appendSessionLogLines(path string, lines [][]byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return err
	}
	originalSize := info.Size()
	payload := bytes.Join(lines, nil)
	n, writeErr := file.Write(payload)
	if writeErr == nil && n != len(payload) {
		writeErr = io.ErrShortWrite
	}
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if writeErr != nil {
		// Keep the JSONL invariant after a partial append where the filesystem
		// supports truncation; the write error is still returned and counted.
		_ = file.Truncate(originalSize)
		_ = file.Close()
		return writeErr
	}
	return file.Close()
}
