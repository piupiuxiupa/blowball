package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/middleware"
	"github.com/lush/blowball/pkg/trace"
)

// GetContextUsage handles GET /api/v1/sessions/:session_id/context-usage. It
// validates ownership before reading the latest durable turn usage, without
// consulting active-run claims or caches.
func (h *SessionHandler) GetContextUsage(c *gin.Context) {
	userID := middleware.UserIDFromCtx(c)
	sessionID := c.Param("session_id")
	ctx := trace.WithContext(c.Request.Context(), middleware.TraceIDFromCtx(c))
	log := logger.FromContext(ctx).With(
		zap.String("op", "handler.session_context_usage"),
		zap.String("session_id", sessionID),
		zap.String("user_id", userID))

	sess, err := h.sessSvc.GetSessionByID(ctx, sessionID)
	if err != nil {
		log.Error("session lookup failed", zap.Error(err))
		c.JSON(http.StatusInternalServerError, errorBody("INTERNAL", "session lookup failed"))
		return
	}
	if sess == nil || sess.UserID != userID {
		c.JSON(http.StatusNotFound, errorBody("NOT_FOUND", "session not found"))
		return
	}
	usage, err := h.sessSvc.GetContextUsage(ctx, sessionID)
	if err != nil {
		log.Error("context usage lookup failed", zap.Error(err))
		c.JSON(http.StatusInternalServerError, errorBody("INTERNAL", "context usage lookup failed"))
		return
	}
	c.JSON(http.StatusOK, usage)
}
