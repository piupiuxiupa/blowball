package agent

import (
	"context"
	"errors"
	"time"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/sessionlog"
)

// toolAudit brackets one actual tool dispatch. It records the final rendered
// tool content, not the zap preview, and uses the preserved cause for status.
type toolAudit struct {
	recorder *sessionlog.Recorder
	agent    string
	call     ToolCall
	start    time.Time
}

func beginToolAudit(ctx context.Context, agentName string, call ToolCall) toolAudit {
	start := time.Now()
	audit := toolAudit{recorder: sessionlog.FromContext(ctx), agent: agentName, call: call, start: start}
	if audit.recorder != nil {
		audit.recorder.Record(ctx, model.SessionLogEvent{
			EventType: model.SessionLogEventToolCall, EventTime: start, Agent: agentName,
			ToolCallID: call.ID, ToolName: call.Function.Name, ToolInputJSON: call.Function.Arguments,
			StartTime: sessionLogTime(start),
		})
	}
	return audit
}

func (a toolAudit) finish(ctx context.Context, result toolResult) {
	if a.recorder == nil {
		return
	}
	end := time.Now()
	status := model.SessionLogStatusCompleted
	switch {
	case errors.Is(result.cause, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
		status = model.SessionLogStatusTimeout
	case errors.Is(result.cause, context.Canceled) || errors.Is(ctx.Err(), context.Canceled):
		status = model.SessionLogStatusCancelled
	case result.isError:
		status = model.SessionLogStatusFailed
	}
	event := model.SessionLogEvent{
		EventType: model.SessionLogEventToolResult, EventTime: end, Agent: a.agent,
		ToolCallID: a.call.ID, ToolName: a.call.Function.Name, ToolOutput: result.content,
		RequestStatus: status, StartTime: sessionLogTime(a.start), EndTime: sessionLogTime(end),
		DurationMS: new(end.Sub(a.start).Milliseconds()),
	}
	if result.isError {
		event.ErrorMessage = result.content
	}
	a.recorder.Record(ctx, event)
}
