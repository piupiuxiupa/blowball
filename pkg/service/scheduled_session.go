package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/store/mysql"
	"go.uber.org/zap"
)

// ErrScheduledSessionNotFound collapses a missing, cross-user, or
// wrong-source scheduled session into one API-safe 404.
var ErrScheduledSessionNotFound = errors.New("scheduled session not found")

// ErrScheduledSessionActive reports that a scheduled session may still be
// executing (running or uncertain), so it must not be deleted before a stop
// proof exists.
var ErrScheduledSessionActive = errors.New("scheduled session execution may still be running")

// ErrScheduledSessionResultNotApplicable reports that the task session exists
// but result_viewed is NULL, so the final result cannot be acknowledged.
var ErrScheduledSessionResultNotApplicable = errors.New("scheduled session result view not applicable")

// ScheduledSessionStore is the narrow, source-bound persistence surface for
// task conversations. It is satisfied only by a SessionStore bound to the
// scheduled table group — never by the raw interactive store.
type ScheduledSessionStore interface {
	// Source pins the store's table group; the constructor rejects anything
	// other than SessionSourceScheduled.
	Source() model.SessionSource
	CreateScheduledSession(ctx context.Context, sess model.Session) (*model.Session, error)
	GetScheduledSessionByID(ctx context.Context, sessionID string) (*model.Session, error)
	ListScheduledSessions(ctx context.Context, userID, taskID string, filter model.HistoryListFilter) ([]mysql.SessionWithTitle, int64, error)
	SearchScheduledSessions(ctx context.Context, userID string, params model.ScheduledSessionSearchParams) ([]model.ScheduledSessionSearchResult, int64, string, error)
	DeleteSession(ctx context.Context, sessionID string) error
	MarkScheduledSessionResultViewed(ctx context.Context, userID, sessionID string) (bool, error)
	ListMessagesPaged(ctx context.Context, sessionID, cursorStr string, pageSize int, order, subagentContent string) ([]model.Message, string, error)
	ListToolCalls(ctx context.Context, sessionID string) ([]model.ToolCall, error)
	GetTitle(ctx context.Context, sessionID string) (*model.Title, error)
}

// ScheduledSessionSummary is the list DTO for a task execution session.
type ScheduledSessionSummary struct {
	SessionID        string              `json:"session_id"`
	Title            string              `json:"title"`
	TaskID           string              `json:"task_id"`
	OccurrenceID     string              `json:"occurrence_id"`
	RunID            string              `json:"run_id"`
	ContextCompacted bool                `json:"context_compacted"`
	ResultViewed     *bool               `json:"result_viewed"`
	Source           model.SessionSource `json:"session_source"`
	UpdateTime       time.Time           `json:"update_time"`
	CreateTime       time.Time           `json:"create_time"`
}

// ScheduledSessionDetail is the single-session read model.
type ScheduledSessionDetail struct {
	Session model.Session `json:"session"`
	Title   string        `json:"title"`
}

// ScheduledSessions owns the only public entry point to the scheduled table
// group. Every read validates owner and source before touching cache or rows,
// and no method falls back to the ordinary session tables.
type ScheduledSessions struct {
	store ScheduledSessionStore
	redis RedisStore
	// deletionGuard reports the authoritative reason a session may still be
	// executing. Nil (unwired) leaves deletion guarded only by row state.
	deletionGuard func(ctx context.Context, sessionID string) (string, error)
	// onDeleted clears source-specific cache keys (e.g. runtime status) after
	// the database delete.
	onDeleted func(ctx context.Context, sessionID string)
}

// NewScheduledSessions wires the task-session read/write service. store must be
// a session store bound to the scheduled table group; wiring the interactive
// store here is a programming error and panics at startup rather than risking
// a cross-table read.
func NewScheduledSessions(store ScheduledSessionStore, redis RedisStore) *ScheduledSessions {
	if store.Source() != model.SessionSourceScheduled {
		panic(fmt.Sprintf("service.NewScheduledSessions: store source %q is not scheduled", store.Source()))
	}
	return &ScheduledSessions{store: store, redis: redis}
}

// WithDeletionGuard registers the execution-fact check used by Delete.
func (s *ScheduledSessions) WithDeletionGuard(fn func(ctx context.Context, sessionID string) (string, error)) *ScheduledSessions {
	s.deletionGuard = fn
	return s
}

// WithDeletedHook registers post-delete cache cleanup (runtime status log).
func (s *ScheduledSessions) WithDeletedHook(fn func(ctx context.Context, sessionID string)) *ScheduledSessions {
	s.onDeleted = fn
	return s
}

// Create idempotently creates the occurrence's session.
func (s *ScheduledSessions) Create(ctx context.Context, sess model.Session) (*model.Session, error) {
	return s.store.CreateScheduledSession(ctx, sess)
}

// Get returns the session when it exists and belongs to userID; otherwise
// (nil, nil). No existence or ownership detail is disclosed.
func (s *ScheduledSessions) Get(ctx context.Context, userID, sessionID string) (*model.Session, error) {
	sess, err := s.store.GetScheduledSessionByID(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if sess == nil || sess.UserID != userID {
		return nil, nil
	}
	return sess, nil
}

// GetDetail returns the session plus its title.
func (s *ScheduledSessions) GetDetail(ctx context.Context, userID, sessionID string) (*ScheduledSessionDetail, error) {
	sess, err := s.Get(ctx, userID, sessionID)
	if err != nil || sess == nil {
		return nil, err
	}
	detail := &ScheduledSessionDetail{Session: *sess}
	title, terr := s.store.GetTitle(ctx, sessionID)
	if terr != nil {
		logger.FromContext(ctx).Warn("scheduled session title read failed; returning empty title",
			zap.String("op", "scheduled_session.get_detail"),
			zap.String("session_id", sessionID),
			zap.Error(terr))
	} else if title != nil {
		detail.Title = title.Title
	}
	return detail, nil
}

// List returns one owner/task/time-filtered page and its exact total count.
func (s *ScheduledSessions) List(ctx context.Context, userID, taskID string, filter model.HistoryListFilter) ([]ScheduledSessionSummary, int64, error) {
	rows, count, err := s.store.ListScheduledSessions(ctx, userID, taskID, filter)
	if err != nil {
		return nil, 0, err
	}
	out := make([]ScheduledSessionSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, ScheduledSessionSummary{
			SessionID:        r.SessionID,
			Title:            r.Title,
			TaskID:           r.TaskID,
			OccurrenceID:     r.OccurrenceID,
			RunID:            r.RunID,
			ContextCompacted: r.ContextCompacted,
			ResultViewed:     r.ResultViewed,
			Source:           model.SessionSourceScheduled,
			UpdateTime:       r.UpdateTime,
			CreateTime:       r.CreateTime,
		})
	}
	return out, count, nil
}

// Search validates the scope/query/cursor inputs, then runs one source-bound
// scheduled title or content search with the fixed storage deadline. It never
// reads Redis and never falls back to the ordinary session tables.
func (s *ScheduledSessions) Search(ctx context.Context, userID string, request model.ScheduledSessionSearchRequest) (model.ScheduledSessionSearchResponse, error) {
	query, err := model.NormalizeScheduledSearchQuery(request.Query)
	if err != nil {
		return model.ScheduledSessionSearchResponse{}, err
	}
	scope, err := model.NormalizeScheduledSessionSearchScope(request.Scope)
	if err != nil {
		return model.ScheduledSessionSearchResponse{}, err
	}
	limit, err := model.NormalizeScheduledSearchLimit(request.Limit)
	if err != nil {
		return model.ScheduledSessionSearchResponse{}, err
	}
	taskID := model.NormalizeScheduledSessionSearchTaskID(request.TaskID)
	timeField, err := model.NormalizeScheduledSessionSearchTimeField(request.TimeField)
	if err != nil {
		return model.ScheduledSessionSearchResponse{}, err
	}
	start := normalizeUTCTime(request.StartTime)
	end := normalizeUTCTime(request.EndTime)
	if err := model.ValidateScheduledSessionSearchTimeRange(start, end); err != nil {
		return model.ScheduledSessionSearchResponse{}, err
	}
	resultViewed, err := model.ParseResultViewedFilter(string(request.ResultViewed))
	if err != nil {
		return model.ScheduledSessionSearchResponse{}, err
	}
	filter := cursor.ScheduledSessionSearchFilter{
		TimeField: timeField, StartTime: start, EndTime: end, ResultViewed: resultViewed,
	}
	decoded, err := cursor.DecodeScheduledSessionSearch(request.Cursor, query, string(scope), taskID, filter)
	if err != nil {
		return model.ScheduledSessionSearchResponse{}, err
	}

	params := model.ScheduledSessionSearchParams{
		Query: query, Scope: scope, TaskID: taskID,
		TimeField: timeField, StartTime: start, EndTime: end, ResultViewed: resultViewed,
		Limit: limit,
	}
	if request.Cursor != "" {
		params.AfterUpdateTime = decoded.UpdateTime
		params.AfterSessionID = decoded.SessionID
	}

	searchCtx, cancel := context.WithTimeout(ctx, model.ScheduledSearchTimeout)
	defer cancel()
	rows, count, next, err := s.store.SearchScheduledSessions(searchCtx, userID, params)
	if err == nil && searchCtx.Err() != nil {
		err = searchCtx.Err()
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return model.ScheduledSessionSearchResponse{}, fmt.Errorf("%w: %w", model.ErrScheduledSearchUnavailable, err)
		}
		return model.ScheduledSessionSearchResponse{}, fmt.Errorf("scheduled_session.search: %w", err)
	}
	if rows == nil {
		rows = make([]model.ScheduledSessionSearchResult, 0)
	}
	return model.ScheduledSessionSearchResponse{
		Sessions:   rows,
		Count:      count,
		Limit:      limit,
		NextCursor: next,
	}, nil
}

func normalizeUTCTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	utc := t.UTC()
	return &utc
}

// SessionExists reports whether a scheduled session row still exists (the
// history "content deleted" annotation). It does not disclose owner details.
func (s *ScheduledSessions) SessionExists(ctx context.Context, sessionID string) (bool, error) {
	sess, err := s.store.GetScheduledSessionByID(ctx, sessionID)
	if err != nil {
		return false, err
	}
	return sess != nil, nil
}

// Messages returns one cursor page of a scheduled session's history after an
// owner/source check. A foreign or ordinary session ID reads as not found.
func (s *ScheduledSessions) Messages(ctx context.Context, userID, sessionID, cursorStr string, pageSize int, order, subagentContent string) ([]model.Message, string, error) {
	sess, err := s.Get(ctx, userID, sessionID)
	if err != nil {
		return nil, "", err
	}
	if sess == nil {
		return nil, "", ErrScheduledSessionNotFound
	}
	return s.store.ListMessagesPaged(ctx, sessionID, cursorStr, pageSize, order, subagentContent)
}

// ToolCalls returns a scheduled session's tool interactions after the same
// owner/source check.
func (s *ScheduledSessions) ToolCalls(ctx context.Context, userID, sessionID string) ([]model.ToolCall, error) {
	sess, err := s.Get(ctx, userID, sessionID)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		return nil, ErrScheduledSessionNotFound
	}
	return s.store.ListToolCalls(ctx, sessionID)
}

// MarkResultViewed acknowledges a displayed final result for one owned live
// task session. A missing/foreign/ordinary session maps to not found, NULL
// result_viewed maps to ErrScheduledSessionResultNotApplicable, and false/true
// both acknowledge successfully.
func (s *ScheduledSessions) MarkResultViewed(ctx context.Context, userID, sessionID string) error {
	acknowledged, err := s.store.MarkScheduledSessionResultViewed(ctx, userID, sessionID)
	if errors.Is(err, mysql.ErrScheduledResultViewNotApplicable) {
		return ErrScheduledSessionResultNotApplicable
	}
	if err != nil {
		return fmt.Errorf("scheduled session mark viewed: %w", err)
	}
	if !acknowledged {
		return ErrScheduledSessionNotFound
	}
	return nil
}

// Delete archives and purges one owner's stopped scheduled session. A session
// that may still be executing is rejected with ErrScheduledSessionActive.
func (s *ScheduledSessions) Delete(ctx context.Context, userID, sessionID string) error {
	sess, err := s.Get(ctx, userID, sessionID)
	if err != nil {
		return err
	}
	if sess == nil {
		return ErrScheduledSessionNotFound
	}
	if s.deletionGuard != nil {
		reason, gerr := s.deletionGuard(ctx, sessionID)
		if gerr != nil {
			return fmt.Errorf("scheduled session delete: execution fact read: %w", gerr)
		}
		if reason != "" {
			return fmt.Errorf("%w: %s", ErrScheduledSessionActive, reason)
		}
	}
	if err := s.store.DeleteSession(ctx, sessionID); err != nil {
		return fmt.Errorf("scheduled session delete: %w", err)
	}
	if s.redis != nil {
		if err := s.redis.ClearMessages(ctx, sessionID); err != nil {
			logger.FromContext(ctx).Warn("scheduled msgs cache clear failed; key expires on TTL",
				zap.String("op", "scheduled_session.delete"),
				zap.String("session_id", sessionID),
				zap.Error(err))
		}
		if err := s.redis.DelCompactionCache(ctx, sessionID); err != nil {
			logger.FromContext(ctx).Warn("scheduled compaction cache clear failed; key expires on TTL",
				zap.String("op", "scheduled_session.delete"),
				zap.String("session_id", sessionID),
				zap.Error(err))
		}
	}
	if s.onDeleted != nil {
		s.onDeleted(ctx, sessionID)
	}
	return nil
}
