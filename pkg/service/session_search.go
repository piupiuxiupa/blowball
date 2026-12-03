package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/model"
)

const sessionContentSearchTimeout = 5 * time.Second

// ErrSessionContentSearchUnavailable marks a bounded search that exceeded its
// deadline or was canceled. The HTTP layer maps it to 503 SEARCH_UNAVAILABLE.
var ErrSessionContentSearchUnavailable = errors.New("session content search unavailable")

// SearchSessionContent validates every input before touching MySQL, binds the
// keyset cursor to the normalized query, and applies the fixed DB deadline.
func (s *SessionService) SearchSessionContent(ctx context.Context, userID string, request model.SessionContentSearchRequest) (model.SessionContentSearchResponse, error) {
	query, err := model.NormalizeSessionContentSearchQuery(request.Query)
	if err != nil {
		return model.SessionContentSearchResponse{}, err
	}
	limit, err := model.NormalizeSessionContentSearchLimit(request.Limit)
	if err != nil {
		return model.SessionContentSearchResponse{}, err
	}
	decoded, err := cursor.DecodeSessionSearch(request.Cursor, query)
	if err != nil {
		return model.SessionContentSearchResponse{}, err
	}

	params := model.SessionContentSearchParams{Query: query, Limit: limit}
	if request.Cursor != "" {
		params.AfterUpdateTime = decoded.UpdateTime
		params.AfterSessionID = decoded.SessionID
	}

	searchCtx, cancel := context.WithTimeout(ctx, sessionContentSearchTimeout)
	defer cancel()
	rows, next, err := s.mysql.SearchSessionContent(searchCtx, userID, params)
	if err == nil && searchCtx.Err() != nil {
		err = searchCtx.Err()
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || ctx.Err() != nil {
			return model.SessionContentSearchResponse{}, fmt.Errorf("%w: %w", ErrSessionContentSearchUnavailable, err)
		}
		return model.SessionContentSearchResponse{}, fmt.Errorf("session.content_search: %w", err)
	}
	if rows == nil {
		rows = make([]model.SessionContentSearchResult, 0)
	}
	return model.SessionContentSearchResponse{
		Sessions:   rows,
		Limit:      limit,
		NextCursor: next,
	}, nil
}
