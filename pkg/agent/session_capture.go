package agent

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/sessionlog"
)

// sessionCapture owns the audit side of one protocol-specific LLM call. The
// existing raw sink remains a separate legacy consumer until service wiring is
// migrated; both observe the same as-sent and stitched payloads.
type sessionCapture struct {
	ctx         context.Context
	recorder    *sessionlog.Recorder
	agent       string
	req         LLMRequest
	protocol    string
	options     sessionlog.TurnOptions
	configJSON  string
	start       time.Time
	firstOutput time.Time
}

func newSessionCapture(ctx context.Context, req LLMRequest, protocol string, start time.Time, idleTimeout time.Duration) (context.Context, *sessionCapture) {
	recorder := sessionlog.FromContext(ctx)
	if recorder == nil {
		return ctx, nil
	}
	ctx, _ = sessionlog.BeginLLMCall(ctx, "")
	agentName := AgentNameFromContext(ctx)
	if agentName == "" {
		agentName = "unknown"
	}
	options := sessionlog.TurnOptionsFromContext(ctx)
	options.StreamIdleTimeout = idleTimeout
	return ctx, &sessionCapture{
		ctx: ctx, recorder: recorder, agent: agentName, req: req, protocol: protocol,
		options: options, configJSON: sessionCallConfigJSON(req, options), start: start,
	}
}

// request records the exact wire payload before the provider stream starts.
func (c *sessionCapture) request(raw string) {
	if c == nil {
		return
	}
	event := c.baseEvent(model.SessionLogEventLLMRequest, c.start)
	event.RequestJSON = raw
	event.StartTime = sessionLogTime(c.start)
	c.recorder.Record(c.ctx, event)
}

// response records a normal, partial, cancelled, or length-limited aggregate.
func (c *sessionCapture) response(resp LLMResponse, raw string, status model.SessionLogRequestStatus, usagePresent bool) {
	if c == nil {
		return
	}
	end := time.Now()
	event := c.baseEvent(model.SessionLogEventLLMResponse, end)
	event.RequestStatus = status
	event.FinishReason = resp.FinishReason
	event.ResponseJSON = raw
	event.Content = resp.Content
	event.ToolCallCount = new(len(resp.ToolCalls))
	c.applyTerminalMetrics(&event, resp.Usage, usagePresent, end)
	c.recorder.Record(c.ctx, event)
}

// error records a provider/protocol/watchdog failure with its unabridged body.
func (c *sessionCapture) error(callErr error, finishReason string, usage Usage, usagePresent bool, responseJSON string) {
	if c == nil {
		return
	}
	httpStatus, raw := rawCaptureErrorDetails(callErr)
	end := time.Now()
	event := c.baseEvent(model.SessionLogEventLLMError, end)
	event.RequestStatus = model.SessionLogStatusFailed
	if errors.Is(callErr, ErrStreamIdleTimeout) || errors.Is(callErr, context.DeadlineExceeded) {
		event.RequestStatus = model.SessionLogStatusTimeout
	} else if errors.Is(callErr, context.Canceled) {
		event.RequestStatus = model.SessionLogStatusCancelled
	}
	event.FinishReason = finishReason
	event.ResponseJSON = responseJSON
	event.HTTPStatus = new(httpStatus)
	event.ErrorMessage = raw
	event.ToolCallCount = new(0)
	c.applyTerminalMetrics(&event, usage, usagePresent, end)
	c.recorder.Record(c.ctx, event)
}

func (c *sessionCapture) markOutput() {
	if c != nil && c.firstOutput.IsZero() {
		c.firstOutput = time.Now()
	}
}

func (c *sessionCapture) baseEvent(eventType model.SessionLogEventType, eventTime time.Time) model.SessionLogEvent {
	return model.SessionLogEvent{
		EventType: eventType, EventTime: eventTime, Agent: c.agent,
		Model: c.req.Model, Protocol: c.protocol, ReasoningEffort: c.req.ReasoningEffort,
		OutputFormat: c.options.OutputFormat, ConfigJSON: c.configJSON,
	}
}

// applyTerminalMetrics is shared by both protocol clients. Its explicit end
// parameter keeps the arithmetic deterministic under unit test.
func (c *sessionCapture) applyTerminalMetrics(event *model.SessionLogEvent, usage Usage, usagePresent bool, end time.Time) {
	// Compute durations before UTC truncation strips the monotonic clock reading.
	duration := end.Sub(c.start)
	var generation time.Duration
	if !c.firstOutput.IsZero() {
		generation = end.Sub(c.firstOutput)
	}
	start := c.start.UTC().Truncate(time.Millisecond)
	end = end.UTC().Truncate(time.Millisecond)
	event.StartTime = new(start)
	event.EndTime = new(end)
	event.DurationMS = new(duration.Milliseconds())
	if !c.firstOutput.IsZero() {
		first := c.firstOutput.UTC().Truncate(time.Millisecond)
		event.FirstOutputTime = new(first)
		event.TTFTMS = new(c.firstOutput.Sub(c.start).Milliseconds())
		event.GenerationMS = new(generation.Milliseconds())
		if usagePresent && generation.Milliseconds() > 0 {
			event.TokensPerSecond = new(float64(usage.CompletionTokens) / (float64(generation.Milliseconds()) / 1000))
		}
	}

	complete := usagePresent && usage.CacheReadTokens != nil
	event.UsageComplete = new(complete)
	if usagePresent {
		event.InputTokens = new(int64(usage.PromptTokens))
		event.OutputTokens = new(int64(usage.CompletionTokens))
		event.TotalTokens = new(int64(usage.TotalTokens))
		if usage.ReasoningTokens > 0 {
			event.ReasoningTokens = new(int64(usage.ReasoningTokens))
		}
	}
	if usage.CacheReadTokens != nil {
		event.CacheReadTokens = new(int64(*usage.CacheReadTokens))
	}
}

func sessionLogTime(value time.Time) *time.Time {
	value = value.UTC().Truncate(time.Millisecond)
	return new(value)
}

func sessionCallConfigJSON(req LLMRequest, options sessionlog.TurnOptions) string {
	config := map[string]any{
		"thinking":               req.Thinking,
		"stream_idle_timeout_ms": options.StreamIdleTimeout.Milliseconds(),
		"cite_sources":           options.CiteSources,
	}
	if options.MaxContextTokens > 0 {
		config["max_context_tokens"] = options.MaxContextTokens
	}
	if options.OutputFormat != "" {
		config["output_format"] = options.OutputFormat
	}
	if options.MaxTurnDuration > 0 {
		config["max_turn_duration_ms"] = options.MaxTurnDuration.Milliseconds()
	}
	if options.Retry != nil {
		retry := options.Retry
		config["retry"] = map[string]any{
			"enabled":            retry.Enabled,
			"max_attempts":       retry.MaxAttempts,
			"initial_backoff_ms": retry.InitialBackoff.Milliseconds(),
			"max_backoff_ms":     retry.MaxBackoff.Milliseconds(),
			"budget_tokens":      retry.BudgetTokens,
		}
	}
	if req.MaxCompletionTokens > 0 {
		config["max_completion_tokens"] = req.MaxCompletionTokens
	}
	if req.ReasoningEffort != "" {
		config["reasoning_effort"] = req.ReasoningEffort
	}
	if len(req.ResponseFormat) > 0 {
		config["response_format"] = req.ResponseFormat
	}
	if names := sessionCallToolNames(req.Tools); len(names) > 0 {
		config["tool_names"] = names
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

func sessionCallToolNames(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	var tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if err := json.Unmarshal(raw, &tools); err != nil {
		return nil
	}
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		if tool.Function.Name != "" {
			names = append(names, tool.Function.Name)
		}
	}
	return names
}
