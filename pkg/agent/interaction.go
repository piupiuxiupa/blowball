package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/sessionlog"
	"github.com/lush/blowball/pkg/stream"
	"go.uber.org/zap"
)

const (
	// ClarificationTool ends an interactive root turn with a structured question.
	ClarificationTool = "clarification"
	// SuggestFollowUpsTool is offered by exactly one request — the temporary
	// end-of-turn pass (see collectFollowUps) — and never by the main loop.
	SuggestFollowUpsTool = "suggest_follow_ups"

	ClarificationDescription    = "End the current interactive turn with a structured question when material ambiguity prevents safe progress and a wrong guess would waste real work or cause an unwanted result. Provide 2-4 distinct answer options. This must be the only tool call in the assistant response; do not combine it with other work. The user answers in a new message."
	SuggestFollowUpsDescription = "Record 1-3 concise follow-up questions the user might ask next about the assistant's answer above."
)

// FollowUpsInstruction is the temporary user message that triggers the
// end-of-turn follow-up pass. It exists only inside that one request: it is
// never streamed, never persisted, and never replayed to the model.
const FollowUpsInstruction = "Suggest 1-3 concise follow-up questions the user would plausibly ask next about your answer above. Call suggest_follow_ups exactly once with them, and write nothing else."

// followUpsTimeout bounds the end-of-turn follow-up pass. Suggestions are a
// best-effort extra: a slow model must never hold the finished answer.
var followUpsTimeout = 30 * time.Second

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

// collectFollowUps runs the turn's follow-up pass: the finished conversation
// plus FollowUpsInstruction is sent with suggest_follow_ups as the only tool,
// and the model's call is harvested. Nothing else survives the pass — its
// tokens are never streamed, its exchange is never persisted, and it never
// enters a later request. A model that answers in text, calls invalidly, or
// fails simply yields no suggestions; only cancellation of the turn itself is
// reported, as the turn's error.
func (c *Confucius) collectFollowUps(ctx context.Context, transcript []Message, answer string, total *Usage, byAgent map[string]Usage) error {
	passCtx, cancel := context.WithTimeout(ctx, followUpsTimeout)
	defer cancel()
	passCtx = sessionlog.WithScope(passCtx, sessionlog.Scope{
		Agent: c.Name(), AgentRunID: "root", Purpose: model.SessionLogPurposeFollowUps,
	})

	messages := make([]Message, 0, len(transcript)+2)
	messages = append(messages, withSystemAudit(ctx, c.cfg.SystemPrompt, transcript)...)
	// The pass must see the answer it suggests for. The transcript normally
	// ends with it; an endpoint that leaves Content empty makes the loop treat
	// the response as empty and append nothing, so the answer is added here.
	if last := len(messages) - 1; last >= 0 && messages[last].Role == "assistant" {
		messages[last].Content = answer
	} else {
		messages = append(messages, Message{Role: "assistant", Content: answer})
	}
	messages = append(messages, Message{Role: "user", Content: FollowUpsInstruction})

	resp, err := c.client.StreamChat(passCtx, LLMRequest{
		Model:               c.turn.Model,
		Messages:            messages,
		Tools:               c.followUpsTools,
		MaxCompletionTokens: c.turn.MaxCompletionTokens,
		Thinking:            c.turn.Thinking,
		ReasoningEffort:     c.turn.ReasoningEffort,
	}, discardDeltas, discardDeltas)
	// The pass is real spend even when it yields nothing.
	total.Add(resp.Usage)
	byAgent[c.Name()] = addUsage(byAgent[c.Name()], resp.Usage)

	log := logger.FromContext(ctx).With(zap.String("op", "agent.follow_ups"))
	if ctxErr := ctx.Err(); ctxErr != nil {
		log.Warn("follow-up pass aborted by turn cancellation", zap.Error(ctxErr))
		return ctxErr
	}
	if err != nil {
		log.Warn("follow-up pass failed; turn completes without suggestions", zap.Error(err))
		return nil
	}
	for _, call := range resp.ToolCalls {
		if call.Function.Name != SuggestFollowUpsTool {
			continue
		}
		args, err := parseSuggestFollowUpsArgs(call.Function.Arguments)
		if err != nil {
			log.Warn("follow-up call rejected; turn completes without suggestions", zap.Error(err))
			return nil
		}
		c.followUps = append([]string(nil), args.Questions...)
		return nil
	}
	return nil
}

// discardDeltas swallows a streamed delta: the pass must never put a token of
// its own on the wire.
func discardDeltas(string) error { return nil }

// hasAnswerText reports whether answer holds real answer text: there is
// nothing to suggest follow-ups for without it, and filler-only content (a bare
// "...") must not pass for a final answer.
func hasAnswerText(answer string) bool {
	for _, r := range answer {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}
