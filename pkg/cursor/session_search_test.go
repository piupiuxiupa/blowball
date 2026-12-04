package cursor

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionSearchCursor_RoundTripPreservesPrecision(t *testing.T) {
	want := SessionSearchCursor{
		Version:    SessionSearchCursorVersion,
		QueryHash:  SessionSearchQueryHash("季度报告"),
		UpdateTime: time.Date(2026, time.December, 3, 14, 15, 16, 123456789, time.UTC),
		SessionID:  "session-1",
	}
	token, err := EncodeSessionSearch(want)
	require.NoError(t, err)
	assert.NotEmpty(t, token)
	assert.NotContains(t, token, "session-1", "cursor must be opaque")

	got, err := DecodeSessionSearch(token, " 季度报告 ")
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestSessionSearchCursor_EmptyTokenIsFirstPage(t *testing.T) {
	got, err := DecodeSessionSearch("", "report")
	require.NoError(t, err)
	assert.Equal(t, SessionSearchCursor{}, got)
}

func TestSessionSearchCursor_RejectsAnotherQuery(t *testing.T) {
	token, err := EncodeSessionSearch(SessionSearchCursor{
		Version:    SessionSearchCursorVersion,
		QueryHash:  SessionSearchQueryHash("query-a"),
		UpdateTime: time.Unix(100, 0).UTC(),
		SessionID:  "session-1",
	})
	require.NoError(t, err)

	_, err = DecodeSessionSearch(token, "query-b")
	assert.ErrorIs(t, err, ErrInvalidSessionSearchCursor)
}

func TestSessionSearchCursor_RejectsMalformedValues(t *testing.T) {
	validTime := time.Unix(100, 123000000).UTC().Format(time.RFC3339Nano)
	tests := []struct {
		name  string
		token string
	}{
		{name: "bad base64", token: "!!!"},
		{name: "bad json", token: base64.RawURLEncoding.EncodeToString([]byte("not json"))},
		{name: "bad version", token: base64.RawURLEncoding.EncodeToString([]byte(`{"v":2,"q":"` + SessionSearchQueryHash("report") + `","update_time":"` + validTime + `","session_id":"s-1"}`))},
		{name: "missing query hash", token: base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"update_time":"` + validTime + `","session_id":"s-1"}`))},
		{name: "missing session", token: base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"q":"` + SessionSearchQueryHash("report") + `","update_time":"` + validTime + `"}`))},
		{name: "zero time", token: base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"q":"` + SessionSearchQueryHash("report") + `","update_time":"0001-01-01T00:00:00Z","session_id":"s-1"}`))},
		{name: "invalid time", token: base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"q":"` + SessionSearchQueryHash("report") + `","update_time":"not-a-time","session_id":"s-1"}`))},
		{name: "unknown field", token: base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"q":"` + SessionSearchQueryHash("report") + `","update_time":"` + validTime + `","session_id":"s-1","extra":true}`))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := DecodeSessionSearch(tt.token, "report")
			assert.ErrorIs(t, err, ErrInvalidSessionSearchCursor)
		})
	}
}
