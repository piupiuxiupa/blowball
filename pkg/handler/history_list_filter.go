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
	timeField, start, end, ok := parseTimeFilter(c, defaultTimeField, allowedTimeFields...)
	if !ok {
		return model.HistoryListFilter{}, false
	}
	return model.HistoryListFilter{
		TimeField: timeField,
		StartTime: start,
		EndTime:   end,
		Limit:     limit,
		Offset:    offset,
	}, true
}

func parseTimeFilter(c *gin.Context, defaultTimeField string, allowedTimeFields ...string) (string, *time.Time, *time.Time, bool) {
	timeField := strings.TrimSpace(c.Query("time_field"))
	if timeField == "" {
		timeField = defaultTimeField
	}
	if !slices.Contains(allowedTimeFields, timeField) {
		c.JSON(http.StatusBadRequest, errorBody(rpcx.CodeInvalidTimeField, "unsupported time_field"))
		return "", nil, nil, false
	}

	var startTime, endTime *time.Time
	for _, bound := range []struct {
		name   string
		target **time.Time
	}{
		{name: "start_time", target: &startTime},
		{name: "end_time", target: &endTime},
	} {
		raw := c.Query(bound.name)
		if raw == "" {
			continue
		}
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			c.JSON(http.StatusBadRequest, errorBody(rpcx.CodeInvalidTimeRange, bound.name+" must be RFC3339"))
			return "", nil, nil, false
		}
		*bound.target = new(parsed.UTC())
	}
	if startTime != nil && endTime != nil && !startTime.Before(*endTime) {
		c.JSON(http.StatusBadRequest, errorBody(rpcx.CodeInvalidTimeRange, "start_time must be before end_time"))
		return "", nil, nil, false
	}
	return timeField, startTime, endTime, true
}

func parseResultViewedFilter(c *gin.Context) (model.ResultViewedFilter, bool) {
	filter, err := model.ParseResultViewedFilter(c.Query("result_viewed"))
	if err != nil {
		c.JSON(http.StatusBadRequest, errorBody("INVALID_RESULT_VIEWED", "result_viewed must be true, false or null"))
		return "", false
	}
	return filter, true
}
