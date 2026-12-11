package agent

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/openai/openai-go/v3/responses"
)

// responsesStreamState aggregates only emitted deltas into user-visible content;
// terminal response output supplements function-call metadata without duplicating
// text already delivered to callbacks.
type responsesStreamState struct {
	content        strings.Builder
	reasoning      strings.Builder
	usage          Usage
	usagePresent   bool
	calls          responsesCallStitcher
	terminal       responses.Response
	terminalIn     string
	responseID     string
	created        int64
	onToken        func(string) error
	onReason       func(string) error
	callbackErr    error
	refusalEmitted map[string]bool
}

func newResponsesStreamState(onToken, onReasoning func(string) error) *responsesStreamState {
	return &responsesStreamState{
		calls:          newResponsesCallStitcher(),
		onToken:        onToken,
		onReason:       onReasoning,
		refusalEmitted: make(map[string]bool),
	}
}

// ingest accepts one Responses SSE event. done is true for a completed or
// incomplete terminal response; failed and protocol error events return errors.
func (s *responsesStreamState) ingest(event responses.ResponseStreamEventUnion) (done bool, err error) {
	if event.Response.ID != "" {
		s.responseID = event.Response.ID
		s.created = int64(event.Response.CreatedAt)
	}
	switch event.Type {
	case "response.output_text.delta":
		if err := s.emitContent(event.Delta); err != nil {
			return false, err
		}
	case "response.refusal.delta":
		if event.Delta == "" {
			return false, nil
		}
		if err := s.emitContent(event.Delta); err != nil {
			return false, err
		}
		s.refusalEmitted[responsesContentKey(event.ItemID, event.OutputIndex, event.ContentIndex)] = true
	case "response.refusal.done":
		key := responsesContentKey(event.ItemID, event.OutputIndex, event.ContentIndex)
		if !s.refusalEmitted[key] {
			if err := s.emitContent(event.Refusal); err != nil {
				return false, err
			}
		}
		s.refusalEmitted[key] = true
	case "response.reasoning_text.delta":
		if event.Delta == "" {
			return false, nil
		}
		s.reasoning.WriteString(event.Delta)
		if s.onReason != nil {
			if err := s.onReason(event.Delta); err != nil {
				s.callbackErr = err
				return false, err
			}
		}
	case "response.output_item.added", "response.output_item.done":
		s.calls.ingestItem(event.OutputIndex, event.Item, event.Type == "response.output_item.done")
	case "response.function_call_arguments.delta":
		s.calls.ingestDelta(event.ItemID, event.OutputIndex, event.Delta)
	case "response.function_call_arguments.done":
		s.calls.finishArguments(event.ItemID, event.OutputIndex, event.Name, event.Arguments)
	case "response.completed", "response.incomplete", "response.failed":
		s.terminal = event.Response
		s.terminalIn = event.Type
		s.usage = responsesUsage(event.Response.Usage)
		s.usagePresent = event.Response.Usage.JSON.InputTokens.Valid() ||
			event.Response.Usage.JSON.OutputTokens.Valid() || event.Response.Usage.JSON.TotalTokens.Valid()
		for outputIndex, item := range event.Response.Output {
			s.calls.ingestItem(int64(outputIndex), item, true)
			if event.Type == "response.failed" || item.Type != "message" {
				continue
			}
			for contentIndex, content := range item.Content {
				if content.Type != "refusal" {
					continue
				}
				key := responsesContentKey(item.ID, int64(outputIndex), int64(contentIndex))
				if s.refusalEmitted[key] {
					continue
				}
				if err := s.emitContent(content.Refusal); err != nil {
					return false, err
				}
				s.refusalEmitted[key] = true
			}
		}
		if event.Type == "response.failed" {
			responseErr := event.Response.Error
			if responseErr.Message == "" {
				responseErr.Message = "unknown provider error"
			}
			if responseErr.Code != "" {
				return false, fmt.Errorf("responses client: response failed: %s: %s", responseErr.Code, responseErr.Message)
			}
			return false, fmt.Errorf("responses client: response failed: %s", responseErr.Message)
		}
		return true, nil
	case "error":
		message := event.Message
		if message == "" {
			message = "unknown stream error"
		}
		if event.Code != "" {
			return false, fmt.Errorf("responses client: stream error %s: %s", event.Code, message)
		}
		return false, fmt.Errorf("responses client: stream error: %s", message)
	}
	return false, nil
}

func (s *responsesStreamState) emitContent(text string) error {
	if text == "" {
		return nil
	}
	s.content.WriteString(text)
	if s.onToken != nil {
		if err := s.onToken(text); err != nil {
			s.callbackErr = err
			return err
		}
	}
	return nil
}

func responsesUsage(usage responses.ResponseUsage) Usage {
	out := Usage{
		PromptTokens:     int(usage.InputTokens),
		CompletionTokens: int(usage.OutputTokens),
		TotalTokens:      int(usage.TotalTokens),
		ReasoningTokens:  int(usage.OutputTokensDetails.ReasoningTokens),
	}
	if usage.InputTokensDetails.JSON.CachedTokens.Valid() {
		out.CacheReadTokens = new(int(usage.InputTokensDetails.CachedTokens))
	}
	return out
}

// response returns the current aggregate. includeIncompleteCalls is used for
// length continuation, whose existing triage needs truncated argument strings.
func (s *responsesStreamState) response(finish string, includeIncompleteCalls bool) LLMResponse {
	return LLMResponse{
		FinishReason:     finish,
		Content:          s.content.String(),
		ReasoningContent: s.reasoning.String(),
		ToolCalls:        s.calls.list(includeIncompleteCalls),
		Usage:            s.usage,
	}
}

type responsesFunctionCall struct {
	itemID    string
	callID    string
	name      string
	arguments strings.Builder
	done      bool
}

type responsesCallStitcher struct {
	byItem map[string]*responsesFunctionCall
	order  []string
}

func newResponsesCallStitcher() responsesCallStitcher {
	return responsesCallStitcher{byItem: make(map[string]*responsesFunctionCall)}
}

func responsesCallKey(itemID string, outputIndex int64) string {
	if itemID != "" {
		return "id:" + itemID
	}
	return "index:" + strconv.FormatInt(outputIndex, 10)
}

func responsesContentKey(itemID string, outputIndex, contentIndex int64) string {
	return responsesCallKey(itemID, outputIndex) + ":content:" + strconv.FormatInt(contentIndex, 10)
}

func (s *responsesCallStitcher) item(itemID string, outputIndex int64) *responsesFunctionCall {
	key := responsesCallKey(itemID, outputIndex)
	call, ok := s.byItem[key]
	if ok {
		return call
	}
	call = &responsesFunctionCall{itemID: itemID}
	s.byItem[key] = call
	s.order = append(s.order, key)
	return call
}

func (s *responsesCallStitcher) ingestItem(outputIndex int64, item responses.ResponseOutputItemUnion, done bool) {
	if item.Type != "function_call" {
		return
	}
	function := item.AsFunctionCall()
	call := s.item(function.ID, outputIndex)
	if call.itemID == "" {
		call.itemID = function.ID
	}
	if function.CallID != "" {
		call.callID = function.CallID
	}
	if function.Name != "" {
		call.name = function.Name
	}
	if function.Arguments != "" || call.arguments.Len() == 0 {
		call.arguments.Reset()
		call.arguments.WriteString(function.Arguments)
	}
	call.done = call.done || done
}

func (s *responsesCallStitcher) ingestDelta(itemID string, outputIndex int64, delta string) {
	s.item(itemID, outputIndex).arguments.WriteString(delta)
}

func (s *responsesCallStitcher) finishArguments(itemID string, outputIndex int64, name, arguments string) {
	call := s.item(itemID, outputIndex)
	if name != "" {
		call.name = name
	}
	if arguments != "" || call.arguments.Len() == 0 {
		call.arguments.Reset()
		call.arguments.WriteString(arguments)
	}
	call.done = true
}

func (s *responsesCallStitcher) list(includeIncomplete bool) []ToolCall {
	calls := make([]ToolCall, 0, len(s.order))
	for _, key := range s.order {
		call := s.byItem[key]
		if !includeIncomplete && !call.done {
			continue
		}
		calls = append(calls, ToolCall{
			ID:       call.callID,
			Function: ToolCallFunction{Name: call.name, Arguments: call.arguments.String()},
		})
	}
	return calls
}

func validateResponsesToolCalls(calls []ToolCall) error {
	for i, call := range calls {
		if call.ID == "" {
			return fmt.Errorf("responses client: function call %d is missing call_id", i)
		}
		if call.Function.Name == "" {
			return fmt.Errorf("responses client: function call %d is missing name", i)
		}
	}
	return nil
}
