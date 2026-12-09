// Package service implements blowball's business logic. SessionService owns
// the Redis-first write-behind message persistence and session lifecycle;
// MessageService owns the Redis → MySQL fallback read chain (with a
// write-behind drain in between); TitleService owns async title generation.
//
// Each service depends on small store interfaces defined in this file rather
// than importing the concrete store types. This keeps the services testable
// with in-memory fakes and lets the store packages evolve without churn here.
package service

import (
	"context"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/mysql"
)

// MySQLStore is the subset of the persistent store that SessionService /
// MessageService / TitleService call. It is satisfied by *mysql.Store.
type MySQLStore interface {
	CreateSession(ctx context.Context, sess model.Session) error
	GetSessionByID(ctx context.Context, sessionID string) (*model.Session, error)
	DeleteSession(ctx context.Context, sessionID string) error
	UpdateSessionTime(ctx context.Context, sessionID string) error
	// UpdateSessionTurnSelection overwrites the session's read-only mirror of
	// its most recently started turn's raw request selection (see
	// SessionService.RecordTurnSelection); empty values are stored as NULL.
	UpdateSessionTurnSelection(ctx context.Context, sessionID string, sel model.TurnSelection) error
	ListSessionsWithTitle(ctx context.Context, userID string, filter model.HistoryListFilter) ([]mysql.SessionWithTitle, int64, error)
	SearchSessionContent(ctx context.Context, userID string, params model.SessionContentSearchParams) ([]model.SessionContentSearchResult, string, error)
	UpsertTitle(ctx context.Context, t model.Title) error
	UpsertTitleManual(ctx context.Context, t model.Title) error
	GetTitle(ctx context.Context, sessionID string) (*model.Title, error)
	// AppendMessages batch-inserts rows with INSERT IGNORE semantics on the
	// UNIQUE client_msg_id — the SaveMessagesBatch fallback direct-write path
	// relies on the same idempotency the background flusher does.
	AppendMessages(ctx context.Context, msgs []model.Message) ([]int64, error)
	// AppendFinalBatch writes one round batch (final message rows + tool
	// calls) in a single transaction (refactor-message-storage).
	AppendFinalBatch(ctx context.Context, msgs []model.Message, calls []model.ToolCall) error
	// ListToolCalls returns the session's tool interactions in (turn, round)
	// order — the join input for final-row reconstruction and the history DTO.
	ListToolCalls(ctx context.Context, sessionID string) ([]model.ToolCall, error)
	ListMessages(ctx context.Context, sessionID string) ([]model.Message, error)
	// ListMessagesPaged returns one cursor page in the selected sub-agent
	// content view (model.SubagentContentFull/Placeholder); the placeholder
	// view is filtered before pagination inside the store.
	ListMessagesPaged(ctx context.Context, sessionID, cursor string, pageSize int, order, subagentContent string) ([]model.Message, string, error)
	SaveTurnUsage(ctx context.Context, tu model.TurnUsage) error
	LatestTurnUsage(ctx context.Context, sessionID string) (*model.TurnUsage, error)
	// Compaction storage (context-compaction capability): append-only
	// compaction records, the sessions.context_compacted stitching gate, and
	// the latest turn's end-of-turn context size for the turn-start
	// preventive check.
	InsertCompaction(ctx context.Context, rec model.ContextCompaction) error
	LatestCompaction(ctx context.Context, sessionID string) (*model.ContextCompaction, error)
	UpdateSessionCompacted(ctx context.Context, sessionID string) error
	LatestContextTokens(ctx context.Context, sessionID string) (int, error)
}

// RedisStore is the subset of the cache layer that SessionService /
// MessageService call. It is satisfied by *redis.Store.
type RedisStore interface {
	// AppendMessagesCache is the read-cache append: one pipeline pushing the
	// batch onto msgs:{session_id} (TTL refreshed). Cache-only by design
	// (refactor-message-storage retired the ingest queue).
	AppendMessagesCache(ctx context.Context, sessionID string, raws [][]byte) error
	GetMessages(ctx context.Context, sessionID string) ([][]byte, error)
	SetMessages(ctx context.Context, sessionID string, raws [][]byte) error
	ClearMessages(ctx context.Context, sessionID string) error
	DelSessionCache(ctx context.Context, sessionID string) error
	// Compaction cache (context-compaction capability): the
	// compaction:{session_id} hot copy of the latest compaction record. Set
	// overwrites whole-key on each new compaction; session deletion clears
	// the key via DelSessionCache.
	SetCompactionCache(ctx context.Context, sessionID string, data []byte) error
	GetCompactionCache(ctx context.Context, sessionID string) ([]byte, error)
	DelCompactionCache(ctx context.Context, sessionID string) error
}

// FSStore is the subset of the file-system store the services call. The
// Redis-first persistence change removed the session-file warm tier
// entirely; the FS store's remaining duty is the per-user directory layout
// (workspace/ and the reserved .blowball/skills/ namespace) that
// CreateSession ensures. It is satisfied by *fs.Store.
type FSStore interface {
	EnsureUserDirs(ctx context.Context, userID string) error
	UserWorkspace(userID string) string
}

// SessionDeps bundles the store dependencies every service in this package
// needs. Handlers / bootstrap construct one of these and hand it to
// NewSessionService, NewMessageService and NewTitleService.
type SessionDeps struct {
	MySQL MySQLStore
	Redis RedisStore
	FS    FSStore
}
