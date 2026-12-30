package model

import (
	"errors"
	"time"
)

// ErrInvalidResultViewed reports an unsupported result_viewed query value.
var ErrInvalidResultViewed = errors.New("invalid result_viewed")

// ResultViewedFilter is the tri-state result-viewed filter. The zero value
// (Any) omits the predicate; True/False/Null compare the session's nullable
// result_viewed state exactly.
type ResultViewedFilter string

const (
	ResultViewedAny   ResultViewedFilter = ""
	ResultViewedTrue  ResultViewedFilter = "true"
	ResultViewedFalse ResultViewedFilter = "false"
	ResultViewedNull  ResultViewedFilter = "null"
)

// ParseResultViewedFilter parses the optional query value. Empty means no
// state filter; only exact true, false and null are accepted.
func ParseResultViewedFilter(raw string) (ResultViewedFilter, error) {
	switch ResultViewedFilter(raw) {
	case ResultViewedAny, ResultViewedTrue, ResultViewedFalse, ResultViewedNull:
		return ResultViewedFilter(raw), nil
	default:
		return "", ErrInvalidResultViewed
	}
}

// HistoryListFilter carries validated, UTC-normalized history list inputs.
// TimeField is a symbolic allow-list value; stores translate it to a fixed SQL
// column rather than interpolating request text.
type HistoryListFilter struct {
	TimeField    string
	StartTime    *time.Time
	EndTime      *time.Time
	ResultViewed ResultViewedFilter
	Limit        int
	Offset       int
}
