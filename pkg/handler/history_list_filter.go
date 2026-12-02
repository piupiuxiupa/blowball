package handler

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/rpcx"
)

func parseHistoryListFilter(c *gin.Context, defaultTimeField string, allowedTimeFields ...string) (model.HistoryListFilter, bool) {
	limit, offset, ok := scheduledTaskPagination(c)
	if !ok {
		return model.HistoryListFilter{}, false
	}

	timeField := strings.TrimSpace(c.Query("time_field"))
	if timeField == "" {
		timeField = defaultTimeField
	}
	if !slices.Contains(allowedTimeFields, timeField) {
		c.JSON(http.StatusBadRequest, errorBody(rpcx.CodeInvalidTimeField, "unsupported time_field"))
		return model.HistoryListFilter{}, false
	}

	filter := model.HistoryListFilter{TimeField: timeField, Limit: limit, Offset: offset}
	for _, bound := range []struct {
		name   string
		target **time.Time
	}{
		{name: "start_time", target: &filter.StartTime},
		{name: "end_time", target: &filter.EndTime},
	} {
		raw := c.Query(bound.name)
		if raw == "" {
			continue
		}
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			c.JSON(http.StatusBadRequest, errorBody(rpcx.CodeInvalidTimeRange, bound.name+" must be RFC3339"))
			return model.HistoryListFilter{}, false
		}
		*bound.target = new(parsed.UTC())
	}
	if filter.StartTime != nil && filter.EndTime != nil && !filter.StartTime.Before(*filter.EndTime) {
		c.JSON(http.StatusBadRequest, errorBody(rpcx.CodeInvalidTimeRange, "start_time must be before end_time"))
		return model.HistoryListFilter{}, false
	}
	return filter, true
}
