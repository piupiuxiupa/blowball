package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/logger"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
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
	if c.sink != nil {
		callID, seq = newRawCall()
		raw, captureErr := captureResponsesRequestJSON(built)
		if captureErr != nil {
			logger.FromContext(ctx).Warn("raw capture: render responses request failed; skipping request row", zap.Error(captureErr))
		} else {
			captureRaw(ctx, c.sink, callID, seq, 0, rawKindRequest, req.Model, "", 0, 0, string(raw))
		}
	}

	state := newResponsesStreamState(onToken, onReasoning)
	captureResponse := func(resp LLMResponse) {
		if c.sink == nil || callID == "" {
			return
		}
		if raw, marshalErr := json.Marshal(stitchedCompletion(state.responseID, state.created, req.Model, resp)); marshalErr == nil {
			captureRaw(ctx, c.sink, callID, seq, 1, rawKindResponse, req.Model, resp.FinishReason, 0, time.Since(start), string(raw))
		}
	}
	capturePartial := func(finish string) {
		captureResponse(state.response(finish, true))
	}
	captureError := func(callErr error) {
		if c.sink == nil || callID == "" {
			return
		}
		status, raw := rawCaptureErrorDetails(callErr)
		captureRaw(ctx, c.sink, callID, seq, 1, rawKindError, req.Model, "", status, time.Since(start), raw)
	}

	watchdog := newStreamIdleGuard(ctx, c.streamIdleTimeout)
	defer watchdog.stop()
	stream := c.client.Responses.NewStreaming(watchdog.ctx, built.params)
	defer stream.Close()
	frames := 0

	for stream.Next() {
		if err := ctx.Err(); err != nil {
			capturePartial("")
			return state.response("", true), err
		}
		frames++
		watchdog.kick()
		done, err := state.ingest(stream.Current())
		if err != nil {
			if state.callbackErr != nil {
				capturePartial("")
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
				capturePartial("")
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
			capturePartial("")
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
		captureResponse(resp)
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
		capturePartial("length")
		logLLMResponse(ctx, resp)
		return resp, nil
	default:
		err := fmt.Errorf("responses client: unsupported terminal event %q", state.terminalIn)
		captureError(err)
		return state.response("", true), err
	}
}
