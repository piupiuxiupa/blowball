package agent

import (
	"context"
	"strings"
	"sync"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/stream"
)

// fakeLLMClient implements LLMClient for tests. Each call to StreamChat pops
// the next prepared response off responses (FIFO), invokes onToken for each
// token in that response, and records the request so tests can assert on
// Tools / Messages. A panic is raised if a test exhausts responses without
// adding enough — that is always a test-authoring bug.
type fakeLLMClient struct {
	mu        sync.Mutex
	responses []fakeResponse
	calls     []LLMRequest
	// followUpResponses scripts the end-of-turn follow-up pass and
	// followUpCalls records only those pass requests (see StreamChat).
	followUpResponses []fakeResponse
	followUpCalls     []LLMRequest
}

type fakeResponse struct {
	content          string
	reasoningContent string
	tokens           []string // streamed token-by-token via onToken
	reasoningTokens  []string // streamed reasoning token-by-token via onReasoning
	finishReason     string
	toolCalls        []ToolCall
	usage            Usage
	err              error // if non-nil, StreamChat returns this without emitting
}

func newFake(responses ...fakeResponse) *fakeLLMClient {
	return &fakeLLMClient{responses: responses}
}

// withFollowUpResponses queues scripted responses consumed by the end-of-turn
// follow-up pass only. Returns the client for chaining.
func (f *fakeLLMClient) withFollowUpResponses(responses ...fakeResponse) *fakeLLMClient {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.followUpResponses = append(f.followUpResponses, responses...)
	return f
}

// isFollowUpPass reports whether req is the end-of-turn follow-up pass: the
// only request that offers suggest_follow_ups.
func isFollowUpPass(req LLMRequest) bool {
	return strings.Contains(string(req.Tools), SuggestFollowUpsTool)
}

// streamFollowUpPass serves the follow-up pass from its own queue. A test that
// scripted nothing gets a model that offered no suggestions, and the pass is
// never recorded in calls — so the call-count and last-request assertions of
// tests that do not care about suggestions keep describing the main loop.
func (f *fakeLLMClient) streamFollowUpPass(_ context.Context, req LLMRequest) (LLMResponse, error) {
	f.mu.Lock()
	f.followUpCalls = append(f.followUpCalls, req)
	resp := fakeResponse{finishReason: "stop"}
	if len(f.followUpResponses) > 0 {
		resp = f.followUpResponses[0]
		f.followUpResponses = f.followUpResponses[1:]
	}
	f.mu.Unlock()
	return LLMResponse{
		FinishReason: resp.finishReason,
		Content:      resp.content,
		ToolCalls:    resp.toolCalls,
		Usage:        resp.usage,
	}, resp.err
}

func (f *fakeLLMClient) StreamChat(ctx context.Context, req LLMRequest, onToken func(string) error, onReasoning func(string) error) (LLMResponse, error) {
	if isFollowUpPass(req) {
		return f.streamFollowUpPass(ctx, req)
	}
	f.mu.Lock()
	if len(f.responses) == 0 {
		f.mu.Unlock()
		panic("fakeLLMClient: no responses queued; test forgot to enqueue one")
	}
	resp := f.responses[0]
	f.responses = f.responses[1:]
	f.calls = append(f.calls, req)
	f.mu.Unlock()

	if resp.err != nil {
		// Mirror the real client's failure shape: a mid-stream failure has
		// already delivered the deltas received before the break, so any
		// queued tokens stream through onToken BEFORE the error surfaces; the
		// response carries whatever the (partial) stream produced — including
		// usage — so round-retry tests can assert real-spend folding on
		// failed attempts.
		for _, tok := range resp.tokens {
			if err := ctx.Err(); err != nil {
				return LLMResponse{FinishReason: resp.finishReason, Content: resp.content, ReasoningContent: resp.reasoningContent, ToolCalls: resp.toolCalls, Usage: resp.usage}, err
			}
			if onToken != nil {
				if err := onToken(tok); err != nil {
					return LLMResponse{FinishReason: resp.finishReason, Content: resp.content, ReasoningContent: resp.reasoningContent, ToolCalls: resp.toolCalls, Usage: resp.usage}, err
				}
			}
		}
		return LLMResponse{FinishReason: resp.finishReason, Content: resp.content, ReasoningContent: resp.reasoningContent, ToolCalls: resp.toolCalls, Usage: resp.usage}, resp.err
	}

	for _, tok := range resp.tokens {
		if err := ctx.Err(); err != nil {
			return LLMResponse{FinishReason: resp.finishReason, Content: resp.content, ReasoningContent: resp.reasoningContent, ToolCalls: resp.toolCalls, Usage: resp.usage}, err
		}
		if onToken != nil {
			if err := onToken(tok); err != nil {
				return LLMResponse{FinishReason: resp.finishReason, Content: resp.content, ReasoningContent: resp.reasoningContent, ToolCalls: resp.toolCalls, Usage: resp.usage}, err
			}
		}
	}

	for _, tok := range resp.reasoningTokens {
		if err := ctx.Err(); err != nil {
			return LLMResponse{FinishReason: resp.finishReason, Content: resp.content, ReasoningContent: resp.reasoningContent, ToolCalls: resp.toolCalls, Usage: resp.usage}, err
		}
		if onReasoning != nil {
			if err := onReasoning(tok); err != nil {
				return LLMResponse{FinishReason: resp.finishReason, Content: resp.content, ReasoningContent: resp.reasoningContent, ToolCalls: resp.toolCalls, Usage: resp.usage}, err
			}
		}
	}

	return LLMResponse{
		FinishReason:     resp.finishReason,
		Content:          resp.content,
		ReasoningContent: resp.reasoningContent,
		ToolCalls:        resp.toolCalls,
		Usage:            resp.usage,
	}, nil
}

func (f *fakeLLMClient) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// request returns the i-th main-loop request (0-based).
func (f *fakeLLMClient) request(i int) LLMRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[i]
}

// followUpRequests returns every follow-up pass request observed so far.
func (f *fakeLLMClient) followUpRequests() []LLMRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]LLMRequest(nil), f.followUpCalls...)
}

func (f *fakeLLMClient) lastRequest() LLMRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return LLMRequest{}
	}
	return f.calls[len(f.calls)-1]
}

// fakeAgent is a stand-in Agent for sub-agent dispatch tests. It records its
// invocations and emits a deterministic token stream + lifecycle events so
// tests can verify that the parent loop wired sub-agent events through the hub.
type fakeAgent struct {
	name        string
	prompt      string
	content     string
	tokens      []string
	usage       Usage
	err         error
	retryPolicy config.AgentRetryConfig
	// hitCap makes LastRunHitCap report that the fake hit its round cap, for
	// sub-agent cap-propagation tests.
	hitCap bool
	mu     sync.Mutex
	calls  []fakeAgentCall
}

type fakeAgentCall struct {
	messages []Message
}

func (a *fakeAgent) Name() string         { return a.name }
func (a *fakeAgent) SystemPrompt() string { return a.prompt }

// retryPolicy lets tests configure the fake's retry behavior; defaults to a
// disabled policy so existing tests are unaffected.
func (a *fakeAgent) RetryPolicy() config.AgentRetryConfig { return a.retryPolicy }

// LastRunHitCap implements RoundCapTracker so cap-propagation tests can make a
// fake sub-agent report that it hit its max_rounds cap.
func (a *fakeAgent) LastRunHitCap() bool { return a.hitCap }

func (a *fakeAgent) Run(ctx context.Context, messages []Message, hub stream.EventHub) (string, Usage, *TurnBreakdown, error) {
	a.mu.Lock()
	a.calls = append(a.calls, fakeAgentCall{messages: append([]Message{}, messages...)})
	a.mu.Unlock()

	if !hub.SendCtx(ctx, stream.AgentStartEvent(a.name)) {
		return "", Usage{}, nil, ctx.Err()
	}
	if a.err != nil {
		hub.SendCtx(ctx, stream.AgentErrorEvent(a.name, a.err.Error(), "agent_failed"))
		hub.SendCtx(ctx, stream.AgentEndEvent(a.name))
		return "", Usage{}, nil, a.err
	}
	for _, t := range a.tokens {
		if err := ctx.Err(); err != nil {
			return "", Usage{}, nil, err
		}
		if !hub.SendCtx(ctx, stream.TokenEvent(a.name, t)) {
			return "", Usage{}, nil, ctx.Err()
		}
	}
	if !hub.SendCtx(ctx, stream.AgentEndEvent(a.name)) {
		return "", Usage{}, nil, ctx.Err()
	}
	return a.content, a.usage, nil, nil
}

func (a *fakeAgent) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.calls)
}
