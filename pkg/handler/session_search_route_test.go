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

func TestSessionContentSearchRoute_StaticAuthenticatedAndNotDetail(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const secret = "session-search-route-secret"
	deps := stubRouteDeps()
	deps.AuthMW = middleware.AuthMiddleware(secret)
	searchCalled := false
	detailCalled := false
	deps.SessionContentSearch = func(c *gin.Context) {
		searchCalled = true
		c.JSON(http.StatusOK, gin.H{"sessions": []any{}})
	}
	deps.SessionGet = func(c *gin.Context) {
		detailCalled = true
		c.Status(http.StatusInternalServerError)
	}
	r := gin.New()
	RegisterAPIRoutes(r, deps)

	unauthorized := httptest.NewRecorder()
	r.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodGet, "/api/v1/sessions/search?q=report", nil))
	assert.Equal(t, http.StatusUnauthorized, unauthorized.Code)
	assert.False(t, searchCalled)
	assert.False(t, detailCalled)

	token, err := jwt.Sign(secret, "user-a", time.Hour)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/sessions/search?q=report", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	authorized := httptest.NewRecorder()
	r.ServeHTTP(authorized, req)
	assert.Equal(t, http.StatusOK, authorized.Code)
	assert.True(t, searchCalled)
	assert.False(t, detailCalled, "static search must not be treated as session_id=search")
}

func TestSessionContentSearchRoute_AgentPartition404(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterAgentRoutes(r, stubRouteDeps())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/sessions/search?q=report", nil))
	assert.Equal(t, http.StatusNotFound, w.Code)
}
