package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/lush/blowball/pkg/cursor"
	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/middleware"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/service"
	"github.com/lush/blowball/pkg/trace"
)

// SearchSessionContent handles GET /api/v1/sessions/search.
func (h *SessionHandler) SearchSessionContent(c *gin.Context) {
	userID := middleware.UserIDFromCtx(c)
	tid := middleware.TraceIDFromCtx(c)
	ctx := trace.WithContext(c.Request.Context(), tid)

	limit := 0
	if raw, present := c.GetQuery("limit"); present {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > model.MaxSessionContentSearchLimit {
			c.JSON(http.StatusBadRequest, errorBody("INVALID_SEARCH_LIMIT", "limit must be between 1 and 100"))
			return
		}
		limit = parsed
	}

	response, err := h.sessSvc.SearchSessionContent(ctx, userID, model.SessionContentSearchRequest{
		Query:  c.Query("q"),
		Limit:  limit,
		Cursor: c.Query("cursor"),
	})
	if err != nil {
		h.writeSessionContentSearchError(c, ctx, err)
		return
	}
	c.JSON(http.StatusOK, response)
}

func (h *SessionHandler) writeSessionContentSearchError(c *gin.Context, ctx context.Context, err error) {
	switch {
	case errors.Is(err, model.ErrInvalidSessionContentSearchQuery):
		c.JSON(http.StatusBadRequest, errorBody("INVALID_SEARCH_QUERY", "q must contain between 2 and 100 runes"))
	case errors.Is(err, model.ErrInvalidSessionContentSearchLimit):
		c.JSON(http.StatusBadRequest, errorBody("INVALID_SEARCH_LIMIT", "limit must be between 1 and 100"))
	case errors.Is(err, cursor.ErrInvalidSessionSearchCursor):
		c.JSON(http.StatusBadRequest, errorBody("INVALID_SEARCH_CURSOR", "invalid cursor"))
	case errors.Is(err, service.ErrSessionContentSearchUnavailable):
		logger.FromContext(ctx).Error("session content search unavailable",
			zap.String("op", "handler.search_session_content"),
			zap.String("user_id", middleware.UserIDFromCtx(c)),
			zap.Error(err))
		c.JSON(http.StatusServiceUnavailable, errorBody("SEARCH_UNAVAILABLE", "search unavailable"))
	default:
		logger.FromContext(ctx).Error("session content search failed",
			zap.String("op", "handler.search_session_content"),
			zap.String("user_id", middleware.UserIDFromCtx(c)),
			zap.Error(err))
		c.JSON(http.StatusInternalServerError, errorBody("INTERNAL", "search sessions failed"))
	}
}
