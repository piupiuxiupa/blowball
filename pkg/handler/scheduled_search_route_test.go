package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/jwt"
	"github.com/lush/blowball/pkg/middleware"
)

func TestScheduledSearchRoutes_StaticAuthenticatedAndNotDetail(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const secret = "scheduled-search-route-secret"
	deps := stubRouteDeps()
	deps.AuthMW = middleware.AuthMiddleware(secret)

	var calls []string
	deps.ScheduledTaskSearch = func(c *gin.Context) { calls = append(calls, "task-search"); c.Status(http.StatusOK) }
	deps.ScheduledTaskGet = func(c *gin.Context) { calls = append(calls, "task-get:"+c.Param("task_id")); c.Status(http.StatusOK) }
	deps.ScheduledSessionSearch = func(c *gin.Context) { calls = append(calls, "session-search"); c.Status(http.StatusOK) }
	deps.ScheduledSessionGet = func(c *gin.Context) { calls = append(calls, "session-get:"+c.Param("session_id")); c.Status(http.StatusOK) }

	r := gin.New()
	RegisterAPIRoutes(r, deps)

	unauthorized := httptest.NewRecorder()
	r.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, "/api/v1/scheduled-tasks/search?q=report", nil))
	assert.Equal(t, http.StatusUnauthorized, unauthorized.Code)
	assert.Empty(t, calls)

	token, err := jwt.Sign(secret, "user-a", time.Hour)
	require.NoError(t, err)

	for _, tc := range []struct {
		path string
		want string
	}{
		{"/api/v1/scheduled-tasks/search?q=report", "task-search"},
		{"/api/v1/scheduled-tasks/task-1", "task-get:task-1"},
		{"/api/v1/scheduled-sessions/search?q=report&scope=title", "session-search"},
		{"/api/v1/scheduled-sessions/ss-1", "session-get:ss-1"},
	} {
		calls = nil
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code, tc.path)
		assert.Equal(t, []string{tc.want}, calls, tc.path)
	}
}

func TestScheduledSearchRoutes_AgentPartition404(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterAgentRoutes(r, stubRouteDeps())
	for _, path := range []string{
		"/api/v1/scheduled-tasks/search?q=report",
		"/api/v1/scheduled-sessions/search?q=report&scope=title",
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusNotFound, w.Code, path)
	}
}