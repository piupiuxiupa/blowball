package middleware

import (
	"strings"

	"github.com/gin-gonic/gin"
)

// IDPathParams are the path parameter names that identify database rows. ID
// columns are normalized to lowercase at the API boundary so lookups are
// case-insensitive on MySQL (case-insensitive collation) and PostgreSQL
// (case-sensitive text) alike.
var IDPathParams = map[string]struct{}{
	"session_id":        {},
	"task_id":           {},
	"attachment_id":     {},
	"agent_instance_id": {},
	"run_id":            {},
	"vid":               {},
	"occurrence_id":     {},
	"source_session_id": {},
	"version_id":        {},
	"message_id":        {},
}

// NormalizeIDPathParams lowercases path parameters that carry database IDs.
func NormalizeIDPathParams() gin.HandlerFunc {
	return func(c *gin.Context) {
		for i := range c.Params {
			if _, ok := IDPathParams[c.Params[i].Key]; ok {
				c.Params[i].Value = strings.ToLower(c.Params[i].Value)
			}
		}
		c.Next()
	}
}
