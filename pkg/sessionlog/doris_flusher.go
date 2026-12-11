package sessionlog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/lush/blowball/pkg/flush"
	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/model"
)

const (
	// DorisStreamName is the Redis Streams buffer for session audit events.
	DorisStreamName = "session_log:events"
	// DorisConsumerGroup is shared by all agent replicas writing Doris.
	DorisConsumerGroup = "session-log-doris-writers"
	dorisFlushInterval = 5 * time.Second
	dorisBatchEvents   = 500
	dorisBatchBytes    = 32 << 20
	dorisDrainTimeout  = 3 * time.Second
	dorisClaimIdle     = 30 * time.Second
)

// StreamEntry is one Redis stream record. Event is decoded at the adapter so
// the flusher can reject malformed records without acknowledging them.
type StreamEntry struct {
	ID    string
	Raw   []byte
	Event model.SessionLogEvent
}

// DorisStreamBuffer is the Redis Streams port used by DorisFlusher.
type DorisStreamBuffer interface {
	EnsureSessionLogGroup(ctx context.Context, group string) error
	ReadSessionLogPending(ctx context.Context, group, consumer string, count int) ([]StreamEntry, error)
	ClaimSessionLogPending(ctx context.Context, group, consumer string, minIdle time.Duration, count int) ([]StreamEntry, error)
	ReadSessionLogNew(ctx context.Context, group, consumer string, count int) ([]StreamEntry, error)
	AckSessionLogs(ctx context.Context, group string, ids []string) error
	SessionLogQueueLen(ctx context.Context) (int64, error)
	SessionLogQueueBytes(ctx context.Context, count int) (int64, error)
}

// DorisEventLoader is the single-batch Stream Load port.
type DorisEventLoader interface {
	StreamLoad(ctx context.Context, label string, events []model.SessionLogEvent) error
}

// DorisFlusherStats exposes the current delivery and failure counters.
type DorisFlusherStats struct {
	PendingEntries     int64
	FlushFailures      uint64
	AcknowledgedEvents uint64
}

// DorisFlusher reliably moves Redis stream entries into Doris in batches.
type DorisFlusher struct {
	buffer   DorisStreamBuffer
	loader   DorisEventLoader
	consumer string
	pump     *flush.Pump

	maxBatchEvents int
	maxBatchBytes  int
	claimIdle      time.Duration

	flushFailures      atomic.Uint64
	acknowledgedEvents atomic.Uint64
}

// NewDorisFlusher constructs a consumer. notify optionally shares the producer
// wakeup channel with the common flush pump.
func NewDorisFlusher(buffer DorisStreamBuffer, loader DorisEventLoader, consumer string, notify chan struct{}) *DorisFlusher {
	if consumer == "" {
		consumer = uuid.NewString()
	}
	f := &DorisFlusher{
		buffer: buffer, loader: loader, consumer: consumer,
		maxBatchEvents: dorisBatchEvents, maxBatchBytes: dorisBatchBytes, claimIdle: dorisClaimIdle,
	}
	f.pump = flush.New(flush.Params{
		Name: "sessionlog-doris", Interval: dorisFlushInterval, BatchSize: dorisBatchEvents,
		DrainTimeout: dorisDrainTimeout, QueueLen: buffer.SessionLogQueueLen,
		Flush: f.flush, Notify: notify, ShouldFlush: f.shouldFlush,
	})
	return f
}

func (f *DorisFlusher) shouldFlush(ctx context.Context) (bool, error) {
	count, err := f.buffer.SessionLogQueueLen(ctx)
	if err != nil {
		return false, err
	}
	if count >= int64(f.maxBatchEvents) {
		return true, nil
	}
	if count == 0 {
		return false, nil
	}
	bytes, err := f.buffer.SessionLogQueueBytes(ctx, f.maxBatchEvents)
	if err != nil {
		return false, err
	}
	return bytes >= int64(f.maxBatchBytes), nil
}

// Start launches the single consumer loop owned by this process.
func (f *DorisFlusher) Start() { f.pump.Start() }

// Close stops new reads and performs a bounded final drain. Unconfirmed entries
// deliberately remain pending in Redis for this or another consumer.
func (f *DorisFlusher) Close() {
	if f == nil {
		return
	}
	f.pump.Close()
	if closer, ok := f.loader.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
	if pending, err := f.buffer.SessionLogQueueLen(context.Background()); err == nil && pending > 0 {
		logger.L().Warn("Doris session log flusher closed with pending entries",
			zap.String("op", "sessionlog.doris.close"), zap.Int64("pending_entries", pending))
	}
}

// Stats returns counters and the current Redis queue depth.
func (f *DorisFlusher) Stats() DorisFlusherStats {
	if f == nil {
		return DorisFlusherStats{}
	}
	pending, err := f.buffer.SessionLogQueueLen(context.Background())
	if err != nil {
		pending = -1
	}
	return DorisFlusherStats{
		PendingEntries: pending, FlushFailures: f.flushFailures.Load(), AcknowledgedEvents: f.acknowledgedEvents.Load(),
	}
}

func (f *DorisFlusher) flush(ctx context.Context) error {
	if err := f.buffer.EnsureSessionLogGroup(ctx, DorisConsumerGroup); err != nil {
		return f.fail("ensure_group", "", err)
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		pending, err := f.buffer.ReadSessionLogPending(ctx, DorisConsumerGroup, f.consumer, f.maxBatchEvents)
		if err != nil {
			return f.fail("read_pending", "", err)
		}
		if len(pending) > 0 {
			if err := f.writeEntries(ctx, pending); err != nil {
				return err
			}
			continue
		}

		claimed, err := f.buffer.ClaimSessionLogPending(ctx, DorisConsumerGroup, f.consumer, f.claimIdle, f.maxBatchEvents)
		if err != nil {
			return f.fail("claim_pending", "", err)
		}
		if len(claimed) > 0 {
			if err := f.writeEntries(ctx, claimed); err != nil {
				return err
			}
			continue
		}

		fresh, err := f.buffer.ReadSessionLogNew(ctx, DorisConsumerGroup, f.consumer, f.maxBatchEvents)
		if err != nil {
			return f.fail("read_new", "", err)
		}
		if len(fresh) == 0 {
			return nil
		}
		if err := f.writeEntries(ctx, fresh); err != nil {
			return err
		}
	}
}

func (f *DorisFlusher) writeEntries(ctx context.Context, entries []StreamEntry) error {
	for len(entries) > 0 {
		count := 0
		bytes := 0
		for count < len(entries) && count < f.maxBatchEvents {
			next := len(entries[count].Raw)
			if count > 0 && bytes+next > f.maxBatchBytes {
				break
			}
			bytes += next
			count++
		}
		batch := entries[:count]
		label := stableDorisBatchLabel(batch)
		events := make([]model.SessionLogEvent, len(batch))
		ids := make([]string, len(batch))
		for i, entry := range batch {
			event := entry.Event
			if event.EventID == "" && len(entry.Raw) > 0 {
				if err := json.Unmarshal(entry.Raw, &event); err != nil {
					return f.fail("decode", label, err)
				}
			}
			if err := event.Validate(); err != nil {
				return f.fail("validate", label, err)
			}
			events[i] = event
			ids[i] = entry.ID
		}
		if err := f.loader.StreamLoad(ctx, label, events); err != nil {
			return f.fail("stream_load", label, err)
		}
		if err := f.buffer.AckSessionLogs(ctx, DorisConsumerGroup, ids); err != nil {
			return f.fail("ack", label, err)
		}
		f.acknowledgedEvents.Add(uint64(len(batch)))
		entries = entries[count:]
	}
	return nil
}

func stableDorisBatchLabel(batch []StreamEntry) string {
	digest := sha256.New()
	for _, entry := range batch {
		_, _ = digest.Write([]byte(entry.ID))
		_, _ = digest.Write([]byte{0})
	}
	return "sessionlog-" + hex.EncodeToString(digest.Sum(nil))[:32]
}

func (f *DorisFlusher) fail(stage, label string, err error) error {
	f.flushFailures.Add(1)
	logger.L().Error("Doris session log flush failed; records remain unacknowledged",
		zap.String("op", "sessionlog.doris.flush"), zap.String("stage", stage),
		zap.String("label", label), zap.Uint64("flush_failures", f.flushFailures.Load()), zap.Error(err))
	return fmt.Errorf("sessionlog doris %s: %w", stage, err)
}
