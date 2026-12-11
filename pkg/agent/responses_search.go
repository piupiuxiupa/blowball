package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/responses"
	"github.com/openai/openai-go/v3/shared"
	"go.uber.org/zap"

	"github.com/lush/blowball/pkg/logger"
	sessionmodel "github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/sessionlog"
	"github.com/lush/blowball/pkg/tool/websearch"
)

const responsesSearchInstructions = "Search the web for the user's query and answer using actual search results. Return only the final synthesized answer; do not invent sources."

type rawSearchResponse struct {
	ID          string             `json:"id,omitempty"`
	Object      string             `json:"object"`
	Status      string             `json:"status"`
	Model       string             `json:"model"`
	Answer      string             `json:"answer,omitempty"`
	Searches    []websearch.Search `json:"searches,omitempty"`
	SearchCount int                `json:"search_count,omitzero"`
	Usage       *rawCaptureUsage   `json:"usage,omitempty"`
	Error       string             `json:"error,omitempty"`
}

// Search performs one independent Responses-native web search. No main-session
// messages, callbacks, response IDs, or provider conversation state are used.
func (c *ResponsesClient) Search(ctx context.Context, model, query string) (websearch.SearchResponse, error) {
	if c == nil {
		return websearch.SearchResponse{}, fmt.Errorf("responses client: nil receiver")
	}
	ctx = WithAgentName(ctx, websearch.Name)
	ctx = sessionlog.WithAgent(ctx, websearch.Name)
	input := responses.ResponseInputItemParamOfInputMessage(
		responses.ResponseInputMessageContentListParam{responses.ResponseInputContentParamOfInputText(query)},
		"user",
	)
	input.OfInputMessage.Type = "message"
	params := responses.ResponseNewParams{
		Model:           shared.ResponsesModel(model),
		Instructions:    openai.String(responsesSearchInstructions),
		Input:           responses.ResponseNewParamsInputUnion{OfInputItemList: responses.ResponseInputParam{input}},
		Tools:           []responses.ToolUnionParam{responses.ToolParamOfWebSearch(responses.WebSearchToolTypeWebSearch)},
		Store:           openai.Bool(false),
		Include:         []responses.ResponseIncludable{responses.ResponseIncludableWebSearchCallActionSources},
		MaxOutputTokens: openai.Int(4096),
		MaxToolCalls:    openai.Int(1),
	}

	var callID string
	var seq int
	start := time.Now()
	ctx, session := newSessionCapture(ctx, LLMRequest{Model: model, MaxCompletionTokens: 4096}, "responses", start, c.streamIdleTimeout)
	if c.sink != nil || session != nil {
		if c.sink != nil {
			callID, seq = newRawCall()
		}
		raw, err := captureResponsesSearchRequestJSON(params)
		if err != nil {
			logger.FromContext(ctx).Warn("raw capture: render responses search request failed; skipping request row", zap.Error(err))
		} else {
			captureRaw(ctx, c.sink, callID, seq, 0, rawKindRequest, model, "", 0, 0, string(raw))
			session.request(string(raw))
		}
	}

	state := newResponsesStreamState(nil, nil)
	captureError := func(callErr error) {
		if c.sink != nil && callID != "" {
			status, raw := rawCaptureErrorDetails(callErr)
			captureRaw(ctx, c.sink, callID, seq, 1, rawKindError, model, "", status, time.Since(start), raw)
		}
		session.error(callErr, "", state.usage, state.usagePresent, "")
	}
	capturePartial := func() {
		captureSearchResponse(ctx, c.sink, session, callID, seq, model, "incomplete", websearch.SearchResponse{}, state, time.Since(start), "", sessionmodel.SessionLogStatusCancelled, nil)
	}
	captureTerminalError := func(callErr error) {
		response, err := aggregateResponsesSearch(state.terminal)
		if err != nil {
			response = websearch.SearchResponse{SearchCount: completedResponsesSearchCount(state.terminal)}
		}
		status := strings.TrimPrefix(state.terminalIn, "response.")
		captureSearchResponse(ctx, c.sink, session, callID, seq, model, status, response, state, time.Since(start), "", sessionmodel.SessionLogStatusFailed, callErr)
	}

	watchdog := newStreamIdleGuard(ctx, c.streamIdleTimeout)
	defer watchdog.stop()
	stream := c.client.Responses.NewStreaming(watchdog.ctx, params)
	defer stream.Close()
	frames := 0

	for stream.Next() {
		if err := ctx.Err(); err != nil {
			capturePartial()
			return websearch.SearchResponse{}, err
		}
		frames++
		watchdog.kick()
		current := stream.Current()
		if responsesEventHasOutput(current) {
			session.markOutput()
		}
		done, err := state.ingest(current)
		if err != nil {
			if state.terminalIn != "" {
				captureTerminalError(err)
			} else {
				captureError(err)
			}
			return websearch.SearchResponse{}, err
		}
		if done {
			break
		}
	}
	if state.terminalIn == "" {
		if err := stream.Err(); err != nil && err != io.EOF {
			if ctxErr := ctx.Err(); ctxErr != nil {
				capturePartial()
				return websearch.SearchResponse{}, ctxErr
			}
			if watchdog.fired.Load() {
				idleErr := fmt.Errorf("%w: no frame for %s (frames=%d, model=%s)",
					ErrStreamIdleTimeout, c.streamIdleTimeout, frames, model)
				logger.FromContext(ctx).Warn("Responses search stream idle timeout: stalled stream aborted",
					zap.String("event", "llm_stream_idle_timeout"),
					zap.String("agent", websearch.Name),
					zap.String("model", model),
					zap.Int("frames", frames),
					zap.Duration("idle", c.streamIdleTimeout),
					zap.Duration("elapsed", time.Since(start)))
				captureError(idleErr)
				return websearch.SearchResponse{}, idleErr
			}
			wrapped := fmt.Errorf("responses client: search stream: %w", err)
			captureError(wrapped)
			return websearch.SearchResponse{}, wrapped
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			capturePartial()
			return websearch.SearchResponse{}, ctxErr
		}
		err := fmt.Errorf("responses client: search stream ended without a terminal response")
		captureError(err)
		return websearch.SearchResponse{}, err
	}
	if state.terminalIn != "response.completed" {
		err := fmt.Errorf("responses client: search response %s", strings.TrimPrefix(state.terminalIn, "response."))
		captureTerminalError(err)
		return websearch.SearchResponse{}, err
	}

	response, err := aggregateResponsesSearch(state.terminal)
	if err != nil {
		captureTerminalError(err)
		return websearch.SearchResponse{}, err
	}
	captureSearchResponse(ctx, c.sink, session, callID, seq, model, "completed", response, state, time.Since(start), "stop", sessionmodel.SessionLogStatusCompleted, nil)
	return response, nil
}

func captureResponsesSearchRequestJSON(params responses.ResponseNewParams) ([]byte, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("raw capture: marshal responses search params: %w", err)
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, fmt.Errorf("raw capture: decode responses search params: %w", err)
	}
	// NewStreaming adds this field through a request option after params marshal.
	document["stream"] = json.RawMessage("true")
	return json.Marshal(document)
}

func responsesSearchQuery(action responses.ResponseOutputItemUnionAction) string {
	queries := make([]string, 0, len(action.Queries))
	for _, query := range action.Queries {
		if strings.TrimSpace(query) != "" {
			queries = append(queries, query)
		}
	}
	if len(queries) > 0 {
		return strings.Join(queries, "\n")
	}
	return action.Query
}

func completedResponsesSearchCount(terminal responses.Response) int {
	count := 0
	for _, item := range terminal.Output {
		if item.Type == "web_search_call" && item.Status == "completed" && item.Action.Type == "search" {
			count++
		}
	}
	return count
}

func aggregateResponsesSearch(terminal responses.Response) (websearch.SearchResponse, error) {
	response := websearch.SearchResponse{}
	for _, item := range terminal.Output {
		switch item.Type {
		case "web_search_call":
			if item.Status != "completed" {
				return websearch.SearchResponse{}, fmt.Errorf("responses client: web_search call at output index %d not completed (status %s)", len(response.Searches), item.Status)
			}
			if item.Action.Type != "search" {
				continue
			}
			sources := make([]string, 0, len(item.Action.Sources))
			for _, source := range item.Action.Sources {
				sources = append(sources, source.URL)
			}
			response.Searches = append(response.Searches, websearch.Search{Query: responsesSearchQuery(item.Action), Sources: sources})
		case "message":
			if item.Role != "assistant" {
				continue
			}
			var answer strings.Builder
			for _, content := range item.Content {
				if content.Type == "output_text" {
					answer.WriteString(content.Text)
				}
			}
			if strings.TrimSpace(answer.String()) != "" {
				response.Answer = answer.String()
			}
		}
	}
	response.SearchCount = len(response.Searches)
	return websearch.NormalizeResponse(response)
}

func captureSearchResponse(
	ctx context.Context,
	sink RawCaptureSink,
	session *sessionCapture,
	callID string,
	seq int,
	model, status string,
	response websearch.SearchResponse,
	state *responsesStreamState,
	duration time.Duration,
	finishReason string,
	auditStatus sessionmodel.SessionLogRequestStatus,
	captureErr error,
) {
	if session == nil && (sink == nil || callID == "") {
		return
	}
	raw := rawSearchResponse{
		ID: state.responseID, Object: "response", Status: status, Model: model,
		Answer: response.Answer, Searches: response.Searches, SearchCount: response.SearchCount,
	}
	kind := rawKindResponse
	if captureErr != nil {
		raw.Error = captureErr.Error()
		kind = rawKindError
	}
	if state.usage.TotalTokens > 0 {
		raw.Usage = &rawCaptureUsage{
			PromptTokens: state.usage.PromptTokens, CompletionTokens: state.usage.CompletionTokens,
			TotalTokens: state.usage.TotalTokens, ReasoningTokens: state.usage.ReasoningTokens,
		}
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return
	}
	if captureErr != nil {
		session.error(captureErr, finishReason, state.usage, state.usagePresent, string(encoded))
	} else {
		session.response(LLMResponse{
			FinishReason: finishReason, Content: response.Answer, Usage: state.usage,
		}, string(encoded), auditStatus, state.usagePresent)
	}
	captureRaw(ctx, sink, callID, seq, 1, kind, model, finishReason, 0, duration, string(encoded))
}
