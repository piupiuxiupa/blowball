package handler

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/lush/blowball/pkg/logger"
)

func TestSearchSessionContent_TimeoutLogIncludesTraceID(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	previous := logger.L()
	logger.SetDefault(zap.New(core))
	t.Cleanup(func() { logger.SetDefault(previous) })

	m := &handlerFakeMySQL{searchSessionContentErr: context.DeadlineExceeded}
	w := driveSessionSearch(newSessionSearchTestRouter(m), "/api/v1/sessions/search?q=report")
	require.Equal(t, 503, w.Code)
	entries := logs.FilterMessage("session content search unavailable").TakeAll()
	require.Len(t, entries, 1)
	fields := map[string]string{}
	for _, field := range entries[0].Context {
		if field.Type == zapcore.StringType {
			fields[field.Key] = field.String
		}
	}
	assert.Equal(t, "trace-search", fields["trace_id"])
	assert.Equal(t, "handler.search_session_content", fields["op"])
}
