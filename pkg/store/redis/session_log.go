package redis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/sessionlog"
)

// PushSessionLog appends one complete event without TTL or MAXLEN trimming.
func (s *Store) PushSessionLog(ctx context.Context, event model.SessionLogEvent) error {
	raw, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("session log encode: %w", err)
	}
	logCmd(ctx, "session_log.xadd", sessionlog.DorisStreamName)
	return s.client.XAdd(ctx, &redis.XAddArgs{
		Stream: sessionlog.DorisStreamName,
		Values: map[string]any{"event": raw},
	}).Err()
}

// EnsureSessionLogGroup creates the durable stream and group at its beginning.
// Repeated calls are safe and never reset the group's delivery position.
func (s *Store) EnsureSessionLogGroup(ctx context.Context, group string) error {
	logCmd(ctx, "session_log.group_create", sessionlog.DorisStreamName)
	err := s.client.XGroupCreateMkStream(ctx, sessionlog.DorisStreamName, group, "0").Err()
	if err != nil && strings.Contains(err.Error(), "BUSYGROUP") {
		return nil
	}
	return err
}

// ReadSessionLogPending returns this consumer's existing pending entries.
func (s *Store) ReadSessionLogPending(ctx context.Context, group, consumer string, count int) ([]sessionlog.StreamEntry, error) {
	return s.readSessionLogs(ctx, group, consumer, "0", count)
}

// ReadSessionLogNew claims up to count entries never delivered to the group.
func (s *Store) ReadSessionLogNew(ctx context.Context, group, consumer string, count int) ([]sessionlog.StreamEntry, error) {
	return s.readSessionLogs(ctx, group, consumer, ">", count)
}

func (s *Store) readSessionLogs(ctx context.Context, group, consumer, id string, count int) ([]sessionlog.StreamEntry, error) {
	if count <= 0 {
		return nil, fmt.Errorf("session log read count must be positive")
	}
	logCmd(ctx, "session_log.xreadgroup", sessionlog.DorisStreamName)
	streams, err := s.client.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group: group, Consumer: consumer, Streams: []string{sessionlog.DorisStreamName, id},
		Count: int64(count),
		// Negative Block omits BLOCK entirely; zero would send BLOCK 0 and wait forever.
		Block: -1,
	}).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var entries []sessionlog.StreamEntry
	for _, stream := range streams {
		decoded, err := decodeSessionLogMessages(stream.Messages)
		if err != nil {
			return nil, err
		}
		entries = append(entries, decoded...)
	}
	return entries, nil
}

// ClaimSessionLogPending takes over other consumers' pending entries whose idle
// time reaches minIdle. Returned entries are now owned by consumer.
func (s *Store) ClaimSessionLogPending(ctx context.Context, group, consumer string, minIdle time.Duration, count int) ([]sessionlog.StreamEntry, error) {
	if count <= 0 {
		return nil, fmt.Errorf("session log claim count must be positive")
	}
	logCmd(ctx, "session_log.xautoclaim", sessionlog.DorisStreamName)
	messages, _, err := s.client.XAutoClaim(ctx, &redis.XAutoClaimArgs{
		Stream: sessionlog.DorisStreamName, Group: group, Consumer: consumer,
		MinIdle: minIdle, Start: "0", Count: int64(count),
	}).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeSessionLogMessages(messages)
}

func decodeSessionLogMessages(messages []redis.XMessage) ([]sessionlog.StreamEntry, error) {
	entries := make([]sessionlog.StreamEntry, 0, len(messages))
	for _, message := range messages {
		value, ok := message.Values["event"]
		if !ok {
			return nil, fmt.Errorf("session log entry %s has no event field", message.ID)
		}
		var raw []byte
		switch value := value.(type) {
		case string:
			raw = []byte(value)
		case []byte:
			raw = append([]byte(nil), value...)
		default:
			return nil, fmt.Errorf("session log entry %s has non-string event field", message.ID)
		}
		var event model.SessionLogEvent
		if err := json.Unmarshal(raw, &event); err != nil {
			return nil, fmt.Errorf("session log entry %s decode: %w", message.ID, err)
		}
		entries = append(entries, sessionlog.StreamEntry{ID: message.ID, Raw: raw, Event: event})
	}
	return entries, nil
}

// AckSessionLogs acknowledges and removes entries only after the caller has
// confirmed the Doris write. MULTI/EXEC keeps the two commands together.
func (s *Store) AckSessionLogs(ctx context.Context, group string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	logCmd(ctx, "session_log.ack_delete", sessionlog.DorisStreamName)
	pipe := s.client.TxPipeline()
	pipe.XAck(ctx, sessionlog.DorisStreamName, group, ids...)
	pipe.XDel(ctx, sessionlog.DorisStreamName, ids...)
	_, err := pipe.Exec(ctx)
	return err
}

// SessionLogQueueLen reports entries still present in Redis, including pending.
func (s *Store) SessionLogQueueLen(ctx context.Context) (int64, error) {
	logCmd(ctx, "session_log.xlen", sessionlog.DorisStreamName)
	return s.client.XLen(ctx, sessionlog.DorisStreamName).Result()
}

var sessionLogQueueBytesScript = redis.NewScript(`
local entries = redis.call("XRANGE", KEYS[1], "-", "+", "COUNT", ARGV[1])
local bytes = 0
for _, entry in ipairs(entries) do
    local values = entry[2]
    for i = 1, #values, 2 do
        if values[i] == "event" then
            bytes = bytes + string.len(values[i + 1])
        end
    end
end
return bytes
`)

// SessionLogQueueBytes sums full event payloads in up to count buffered entries.
// The script returns only the total, keeping large audit payloads off this path.
func (s *Store) SessionLogQueueBytes(ctx context.Context, count int) (int64, error) {
	if count <= 0 {
		return 0, fmt.Errorf("session log queue byte count must be positive")
	}
	logCmd(ctx, "session_log.queue_bytes", sessionlog.DorisStreamName)
	return sessionLogQueueBytesScript.Run(ctx, s.client, []string{sessionlog.DorisStreamName}, count).Int64()
}

// SessionLogPendingCount reports the group's current pending entry count.
func (s *Store) SessionLogPendingCount(ctx context.Context, group string) (int64, error) {
	logCmd(ctx, "session_log.xpending", sessionlog.DorisStreamName)
	pending, err := s.client.XPending(ctx, sessionlog.DorisStreamName, group).Result()
	if err != nil {
		return 0, err
	}
	return pending.Count, nil
}
