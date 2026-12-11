package handler

import (
	"context"
	"time"

	"go.uber.org/zap"

	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/model"
	turnexec "github.com/lush/blowball/pkg/turn"
)

type runResult = turnexec.Result

type startedTurn struct {
	resultCh <-chan runResult
	turnDone <-chan struct{}
	aborted  error
}

// turnRequest remains the HTTP/queue adapter's resolved request shape.
type turnRequest struct {
	sessionID        string
	userID           string
	traceID          string
	content          string
	outputFormat     turnexec.OutputFormat
	citeSources      bool
	attachments      []model.MessageAttachmentRef
	sel              modelSelection
	requestedModel   string
	requestedEffort  string
	rawToken         string
	userMsgTime      time.Time
	contextCompacted bool
	metaCreatedAt    time.Time
	fromQueue        bool
}

var errShutdownDuringStartup = turnexec.ErrShutdownDuringStartup

func (h *MessageStreamHandler) startTurn(ctx context.Context, req *turnRequest) *startedTurn {
	executor := h.turns.WithServices(h.sessSvc, h.msgSvc, h.titleSvc, h.compSvc, h.memSvc, h.orch)
	started, err := executor.Start(ctx, &turnexec.Request{
		SessionID:        req.sessionID,
		UserID:           req.userID,
		RunID:            req.traceID,
		Content:          req.content,
		OutputFormat:     req.outputFormat,
		CiteSources:      req.citeSources,
		Attachments:      req.attachments,
		Selection:        req.sel.turnSelection(),
		RawToken:         req.rawToken,
		UserMsgTime:      req.userMsgTime,
		ContextCompacted: req.contextCompacted,
		MetaCreatedAt:    req.metaCreatedAt,
		FromQueue:        req.fromQueue,
		BeforeRun: func(ctx context.Context) {
			h.recordTurnSelection(ctx, req)
		},
	})
	if err != nil {
		return &startedTurn{aborted: err}
	}
	return &startedTurn{resultCh: started.ResultCh, turnDone: started.TurnDone}
}

// recordTurnSelection mirrors the started turn's raw request selection onto
// the session row (session-turn-selection). It runs only for turns that
// actually started, synchronously on the starting goroutine, so a session's
// writes stay ordered behind its run claim. The mirror is display state:
// a failure is logged and the turn proceeds. The write is detached from the
// request's cancellation so a client disconnect right after sending cannot
// skip it.
func (h *MessageStreamHandler) recordTurnSelection(ctx context.Context, req *turnRequest) {
	if err := h.sessSvc.RecordTurnSelection(context.WithoutCancel(ctx), req.sessionID, model.TurnSelection{
		Model:           req.requestedModel,
		ReasoningEffort: req.requestedEffort,
		OutputFormat:    string(req.outputFormat),
		CiteSources:     req.citeSources,
	}); err != nil {
		logger.FromContext(ctx).Warn("record turn selection failed; turn unaffected",
			zap.String("op", "handler.start_turn"),
			zap.String("run_id", req.traceID),
			zap.Error(err))
	}
}

func (s modelSelection) turnSelection() turnexec.Selection {
	return turnexec.Selection{
		Model:               s.Model,
		Thinking:            s.Thinking,
		Vision:              s.Vision,
		Effort:              s.Effort,
		MaxContextTokens:    s.MaxContextTokens,
		MaxCompletionTokens: s.MaxCompletionTokens,
		LengthContinue:      s.LengthContinue,
	}
}
