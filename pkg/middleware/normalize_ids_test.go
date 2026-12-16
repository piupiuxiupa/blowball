package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestNormalizeIDPathParams(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(NormalizeIDPathParams())
	var sessionID, taskID, other string
	r.GET("/sessions/:session_id/tasks/:task_id/other/:other", func(c *gin.Context) {
		sessionID = c.Param("session_id")
		taskID = c.Param("task_id")
		other = c.Param("other")
		c.Status(http.StatusOK)
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/sessions/ABCDEF12-0000-7000-8000-000000000001/tasks/TASK-UPPER/other/KeepCase", nil)
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "abcdef12-0000-7000-8000-000000000001", sessionID)
	assert.Equal(t, "task-upper", taskID)
	assert.Equal(t, "KeepCase", other)
}
