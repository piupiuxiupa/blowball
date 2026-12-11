package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/model"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/responses"
	"go.uber.org/zap"
)

// ResponsesClient adapts the OpenAI Responses streaming API to LLMClient. It
// keeps protocol conversion here so agent loops and persistence stay SDK-neutral.
type ResponsesClient struct {
	client            openai.Client
	sink              RawCaptureSink
	streamIdleTimeout time.Duration
}

var _ LLMClient = (*ResponsesClient)(nil)

func NewResponsesClient(cfg config.OpenAIConfig) *ResponsesClient {
	return NewResponsesClientWithSink(cfg, nil)
}

func NewResponsesClientWithSink(cfg config.OpenAIConfig, sink RawCaptureSink) *ResponsesClient {
	opts := []option.RequestOption{option.WithAPIKey(cfg.APIKey)}
	if cfg.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(cfg.BaseURL))
	}
	return &ResponsesClient{
		client: openai.NewClient(opts...), sink: sink, streamIdleTimeout: cfg.StreamIdleTimeout,
	}
}

func (c *ResponsesClient) StreamChat(ctx context.Context, req LLMRequest, onToken func(string) error, onReasoning func(string) error) (LLMResponse, error) {
	if c == nil {
		return LLMResponse{}, fmt.Errorf("responses client: nil receiver")
	}
	built, err := buildResponsesRequest(req)
	if err != nil {
		return LLMResponse{}, err
	}
	logLLMRequest(ctx, req)

	var callID string
	var seq int
	start := time.Now()
	ctx, session := newSessionCapture(ctx, req, "responses", start, c.streamIdleTimeout)
	if c.sink != nil || session != nil {
		if c.sink != nil {
			callID, seq = newRawCall()
		}
		raw, captureErr := captureResponsesRequestJSON(built)
		if captureErr != nil {
			logger.FromContext(ctx).Warn("raw capture: render responses request failed; skipping request row", zap.Error(captureErr))
		} else {
			captureRaw(ctx, c.sink, callID, seq, 0, rawKindRequest, req.Model, "", 0, 0, string(raw))
			session.request(string(raw))
		}
	}

	state := newResponsesStreamState(onToken, onReasoning)
	captureResponse := func(resp LLMResponse, status model.SessionLogRequestStatus) {
		var raw string
		if encoded, marshalErr := json.Marshal(stitchedCompletion(state.responseID, state.created, req.Model, resp)); marshalErr == nil {
			raw = string(encoded)
		}
		if c.sink != nil && callID != "" && raw != "" {
			captureRaw(ctx, c.sink, callID, seq, 1, rawKindResponse, req.Model, resp.FinishReason, 0, time.Since(start), raw)
		}
		session.response(resp, raw, status, state.usagePresent)
	}
	capturePartial := func(finish string, status model.SessionLogRequestStatus) {
		captureResponse(state.response(finish, true), status)
	}
	captureError := func(callErr error) {
		if c.sink != nil && callID != "" {
			status, raw := rawCaptureErrorDetails(callErr)
			captureRaw(ctx, c.sink, callID, seq, 1, rawKindError, req.Model, "", status, time.Since(start), raw)
		}
		session.error(callErr, "", state.usage, state.usagePresent, "")
	}

	watchdog := newStreamIdleGuard(ctx, c.streamIdleTimeout)
	defer watchdog.stop()
	stream := c.client.Responses.NewStreaming(watchdog.ctx, built.params)
	defer stream.Close()
	frames := 0

	for stream.Next() {
		if err := ctx.Err(); err != nil {
			capturePartial("", model.SessionLogStatusCancelled)
			return state.response("", true), err
		}
		frames++
		watchdog.kick()
		current := stream.Current()
		if responsesEventHasOutput(current) {
			session.markOutput()
		}
		done, err := state.ingest(current)
		if err != nil {
			if state.callbackErr != nil {
				capturePartial("", model.SessionLogStatusFailed)
				return state.response("", true), err
			}
			captureError(err)
			return state.response("", true), classifyOpenAIError(err)
		}
		if done {
			break
		}
	}
	if state.terminalIn == "" {
		if err := stream.Err(); err != nil && err != io.EOF {
			if ctxErr := ctx.Err(); ctxErr != nil {
				capturePartial("", model.SessionLogStatusCancelled)
				return state.response("", true), ctxErr
			}
			if watchdog.fired.Load() {
				idleErr := fmt.Errorf("%w: no frame for %s (frames=%d, model=%s)",
					ErrStreamIdleTimeout, c.streamIdleTimeout, frames, req.Model)
				logger.FromContext(ctx).Warn("LLM stream idle timeout: stalled stream aborted",
					zap.String("event", "llm_stream_idle_timeout"),
					zap.String("agent", AgentNameFromContext(ctx)),
					zap.String("model", req.Model),
					zap.Int("frames", frames),
					zap.Duration("idle", c.streamIdleTimeout),
					zap.Duration("elapsed", time.Since(start)))
				captureError(idleErr)
				return state.response("", true), idleErr
			}
			wrapped := fmt.Errorf("responses client: stream: %w", err)
			captureError(wrapped)
			return state.response("", true), classifyOpenAIError(wrapped)
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			capturePartial("", model.SessionLogStatusCancelled)
			return state.response("", true), ctxErr
		}
		err := fmt.Errorf("responses client: stream ended without a terminal response: %w", io.ErrUnexpectedEOF)
		captureError(err)
		return state.response("", true), err
	}

	switch state.terminalIn {
	case "response.completed":
		resp := state.response("", false)
		if err := validateResponsesToolCalls(resp.ToolCalls); err != nil {
			captureError(err)
			return state.response("", true), err
		}
		resp.FinishReason = "stop"
		if len(resp.ToolCalls) > 0 {
			resp.FinishReason = "tool_calls"
		}
		captureResponse(resp, model.SessionLogStatusCompleted)
		logLLMResponse(ctx, resp)
		return resp, nil
	case "response.incomplete":
		if state.terminal.IncompleteDetails.Reason != "max_output_tokens" {
			err := fmt.Errorf("responses client: response incomplete: %s", state.terminal.IncompleteDetails.Reason)
			captureError(err)
			return state.response("", true), classifyOpenAIError(err)
		}
		resp := state.response("length", true)
		if err := validateResponsesToolCalls(resp.ToolCalls); err != nil {
			captureError(err)
			return state.response("", true), err
		}
		capturePartial("length", model.SessionLogStatusCompleted)
		logLLMResponse(ctx, resp)
		return resp, nil
	default:
		err := fmt.Errorf("responses client: unsupported terminal event %q", state.terminalIn)
		captureError(err)
		return state.response("", true), err
	}
}

func responsesEventHasOutput(event responses.ResponseStreamEventUnion) bool {
	switch event.Type {
	case "response.output_text.delta", "response.reasoning_text.delta", "response.refusal.delta", "response.function_call_arguments.delta":
		return event.Delta != ""
	case "response.refusal.done":
		return event.Refusal != ""
	case "response.output_item.added", "response.output_item.done":
		return event.Item.Type == "function_call"
	default:
		return false
	}
}
