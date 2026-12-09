package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/lush/blowball/pkg/stream"
)

const (
	// ClarificationTool ends an interactive root turn with a structured question.
	ClarificationTool = "clarification"
	// SuggestFollowUpsTool records follow-up questions for an interactive root turn.
	SuggestFollowUpsTool = "suggest_follow_ups"

	ClarificationDescription    = "End the current interactive turn with a structured question when material ambiguity prevents safe progress and a wrong guess would waste real work or cause an unwanted result. Provide 2-4 distinct answer options. This must be the only tool call in the assistant response; do not combine it with other work. The user answers in a new message."
	SuggestFollowUpsDescription = "Record 1-3 concise, relevant follow-up questions the user might ask next. Call it exactly once, in the SAME response as your complete final answer: write the whole answer first, then emit suggest_follow_ups as the ONLY tool call of that response. That call ends the turn, so nothing may follow it. The latest valid call replaces earlier suggestions. Do not use it when clarification is needed or the turn is ending in an error."
)

const clarificationArgsSchemaJSON = `{
  "type": "object",
  "properties": {
    "question": {
      "type": "string",
      "minLength": 1,
      "maxLength": 500,
      "description": "The specific ambiguity the user needs to resolve."
    },
    "options": {
      "type": "array",
      "minItems": 2,
      "maxItems": 4,
      "uniqueItems": true,
      "items": {"type": "string", "minLength": 1, "maxLength": 200},
      "description": "Two to four distinct answer choices."
    }
  },
  "required": ["question", "options"],
  "additionalProperties": false
}`

const suggestFollowUpsArgsSchemaJSON = `{
  "type": "object",
  "properties": {
    "questions": {
      "type": "array",
      "minItems": 1,
      "maxItems": 3,
      "items": {"type": "string", "minLength": 1, "maxLength": 200},
      "description": "One to three relevant next questions; duplicates are removed."
    }
  },
  "required": ["questions"],
  "additionalProperties": false
}`

var (
	clarificationArgsSchema    = []byte(clarificationArgsSchemaJSON)
	suggestFollowUpsArgsSchema = []byte(suggestFollowUpsArgsSchemaJSON)
)

// ClarificationSchema returns the strict clarification argument schema.
func ClarificationSchema() []byte { return append([]byte(nil), clarificationArgsSchema...) }

// SuggestFollowUpsSchema returns the strict suggest_follow_ups argument schema.
func SuggestFollowUpsSchema() []byte { return append([]byte(nil), suggestFollowUpsArgsSchema...) }

type clarificationArgs struct {
	Question string   `json:"question"`
	Options  []string `json:"options"`
}

type suggestFollowUpsArgs struct {
	Questions []string `json:"questions"`
}

func parseClarificationArgs(raw string) (clarificationArgs, error) {
	var args clarificationArgs
	if err := decodeStrictInteractionArgs(raw, &args); err != nil {
		return clarificationArgs{}, fmt.Errorf("clarification: %w", err)
	}
	question := strings.TrimSpace(args.Question)
	if question == "" {
		return clarificationArgs{}, errors.New("clarification: question must not be empty")
	}
	if utf8.RuneCountInString(question) > 500 {
		return clarificationArgs{}, errors.New("clarification: question exceeds 500 characters")
	}
	if len(args.Options) < 2 || len(args.Options) > 4 {
		return clarificationArgs{}, errors.New("clarification: options must contain 2-4 items")
	}
	options := make([]string, len(args.Options))
	seen := make(map[string]struct{}, len(args.Options))
	for i, rawOption := range args.Options {
		option := strings.TrimSpace(rawOption)
		if option == "" {
			return clarificationArgs{}, fmt.Errorf("clarification: option %d must not be empty", i+1)
		}
		if utf8.RuneCountInString(option) > 200 {
			return clarificationArgs{}, fmt.Errorf("clarification: option %d exceeds 200 characters", i+1)
		}
		if _, exists := seen[option]; exists {
			return clarificationArgs{}, fmt.Errorf("clarification: option %d duplicates an earlier option", i+1)
		}
		seen[option] = struct{}{}
		options[i] = option
	}
	return clarificationArgs{Question: question, Options: options}, nil
}

func parseSuggestFollowUpsArgs(raw string) (suggestFollowUpsArgs, error) {
	var args suggestFollowUpsArgs
	if err := decodeStrictInteractionArgs(raw, &args); err != nil {
		return suggestFollowUpsArgs{}, fmt.Errorf("suggest_follow_ups: %w", err)
	}
	if len(args.Questions) == 0 {
		return suggestFollowUpsArgs{}, errors.New("suggest_follow_ups: at least one question is required")
	}
	if len(args.Questions) > 3 {
		return suggestFollowUpsArgs{}, errors.New("suggest_follow_ups: at most 3 questions are allowed")
	}
	questions := make([]string, 0, len(args.Questions))
	seen := make(map[string]struct{}, len(args.Questions))
	for i, rawQuestion := range args.Questions {
		question := strings.TrimSpace(rawQuestion)
		if question == "" {
			return suggestFollowUpsArgs{}, fmt.Errorf("suggest_follow_ups: question %d must not be empty", i+1)
		}
		if utf8.RuneCountInString(question) > 200 {
			return suggestFollowUpsArgs{}, fmt.Errorf("suggest_follow_ups: question %d exceeds 200 characters", i+1)
		}
		if _, exists := seen[question]; exists {
			continue
		}
		seen[question] = struct{}{}
		questions = append(questions, question)
	}
	return suggestFollowUpsArgs{Questions: questions}, nil
}

func decodeStrictInteractionArgs(raw string, target any) error {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return fmt.Errorf("decode arguments: %w", err)
	}
	var trailing json.RawMessage
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("decode arguments: trailing JSON values")
		}
		return fmt.Errorf("decode arguments: trailing content: %w", err)
	}
	return nil
}

func (c *Confucius) dispatchClarificationCall(ctx context.Context, tc ToolCall, hub stream.EventHub, exclusive bool) toolResult {
	if !exclusive {
		return c.emitPreDispatchResult(ctx, hub, tc, toolResult{
			content: "clarification: must be the only tool call in the assistant round",
			isError: true,
		})
	}
	args, err := parseClarificationArgs(tc.Function.Arguments)
	if err != nil {
		return c.emitPreDispatchResult(ctx, hub, tc, toolResult{content: err.Error(), isError: true})
	}
	content, err := json.Marshal(struct {
		Status   string   `json:"status"`
		Question string   `json:"question"`
		Options  []string `json:"options"`
	}{Status: "awaiting_user", Question: args.Question, Options: args.Options})
	if err != nil {
		return c.emitPreDispatchResult(ctx, hub, tc, toolResult{content: err.Error(), isError: true})
	}
	if !hub.SendCtx(ctx, stream.ClarificationEvent(c.Name(), tc.ID, args.Question, args.Options)) {
		return c.emitPreDispatchResult(ctx, hub, tc, toolResult{content: "", isError: true})
	}
	result := c.emitPreDispatchResult(ctx, hub, tc, toolResult{content: string(content)})
	result.awaitingClarification = !result.isError
	return result
}

func (c *Confucius) dispatchSuggestFollowUpsCall(ctx context.Context, tc ToolCall, hub stream.EventHub) toolResult {
	args, err := parseSuggestFollowUpsArgs(tc.Function.Arguments)
	if err != nil {
		return c.emitPreDispatchResult(ctx, hub, tc, toolResult{content: err.Error(), isError: true})
	}
	content, err := json.Marshal(struct {
		Status    string   `json:"status"`
		Questions []string `json:"questions"`
	}{Status: "recorded", Questions: args.Questions})
	if err != nil {
		return c.emitPreDispatchResult(ctx, hub, tc, toolResult{content: err.Error(), isError: true})
	}
	result := c.emitPreDispatchResult(ctx, hub, tc, toolResult{content: string(content)})
	if !result.isError {
		c.followUps = append([]string(nil), args.Questions...)
		c.followUpsCallID = tc.ID
	}
	return result
}

// followUpsCloseTurn reports whether a completed assistant round is the turn's
// closing round: its only tool call is the latest accepted suggest_follow_ups
// call and the response carries real answer text. The closing call ends the
// turn without another model request, so nothing can follow the answer. Every
// other call shape — beside other tools, without answer text, or invalid — is
// only recorded and the loop goes on.
func (c *Confucius) followUpsCloseTurn(resp LLMResponse, answer string) bool {
	if c.followUpsCallID == "" || len(resp.ToolCalls) != 1 {
		return false
	}
	call := resp.ToolCalls[0]
	if call.ID != c.followUpsCallID || call.Function.Name != SuggestFollowUpsTool {
		return false
	}
	return hasAnswerText(answer)
}

// hasAnswerText reports whether answer holds real answer text. Some models
// attach filler-only content (a bare "...") to a tool-call response; that must
// not pass for a final answer.
func hasAnswerText(answer string) bool {
	for _, r := range answer {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}
