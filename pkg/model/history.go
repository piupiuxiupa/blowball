package model

import "time"

// HistoryListFilter carries validated, UTC-normalized history list inputs.
// TimeField is a symbolic allow-list value; stores translate it to a fixed SQL
// column rather than interpolating request text.
type HistoryListFilter struct {
	TimeField string
	StartTime *time.Time
	EndTime   *time.Time
	Limit     int
	Offset    int
}
