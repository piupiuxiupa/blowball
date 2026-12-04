package agent

import (
	"context"
	"fmt"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/tool/skill"
)

// UserLLMTokenStore reads a user's configured LLM gateway token
// (user-llm-token capability). It returns "" when the user has no token
// configured — the resolver then falls back to the deployment-global
// openai.api_key client. Any non-nil error is a hard failure: the resolver
// must never silently swap credentials.
type UserLLMTokenStore interface {
	UserLLMToken(ctx context.Context, userID string) (string, error)
}

// ClientResolver selects a model-specific connection first, then applies the
// requesting user's credential to models without one (user-llm-token).
//
// The userID is read from the call context — Orchestrator.Handle injects it
// for the whole turn (so Confucius, sub-agents, webfetch digestion and the
// mid-turn compaction round hook all inherit it), and the streaming handler
// injects it for the title-generation and turn-start compaction paths.
//
// Resolution semantics:
//   - a complete connection on the requested catalog model → that model's
//     base_url and api_key, without reading or mixing in user/global credentials;
//   - otherwise, no user identity in ctx, no token store, or no configured token
//     → the fallback (global openai.api_key) client, preserving prior behavior;
//   - otherwise, configured token → a client built from the global base_url and
//     the user's token;
//   - ordinary-model token-store error → explicit failure, never a global-key retry.
//
// Tokens are resolved per call (one indexed primary-key read per LLM round —
// negligible next to the multi-second completion it precedes) so an update or
// delete takes effect on subsequent calls even across api/agent role
// processes sharing one MySQL. Model connections instead stay fixed to the
// startup snapshot. Constructed clients are stateless configuration shells.
type ClientResolver struct {
	fallback    LLMClient
	cfg         config.OpenAIConfig
	sink        RawCaptureSink
	tokens      UserLLMTokenStore
	connections map[string]modelConnection
	// newClient builds model-specific and per-user clients. Production defaults
	// to NewOpenAIClientWithSink; tests use SetClientFactory to observe config.
	newClient func(config.OpenAIConfig, RawCaptureSink) LLMClient
}

type modelConnection struct {
	baseURL string
	apiKey  string
}

// NewClientResolver wraps fallback (the process-global openai.api_key client)
// with startup-snapshot model connections and per-user token resolution. A nil
// tokens store disables only user-token resolution; model connections still apply.
func NewClientResolver(fallback LLMClient, cfg config.OpenAIConfig, sink RawCaptureSink, tokens UserLLMTokenStore, snapshot modelcatalog.Snapshot) *ClientResolver {
	connections := make(map[string]modelConnection)
	for _, entry := range snapshot.Entries {
		if entry.BaseURL == "" || entry.APIKey == "" {
			continue
		}
		connections[entry.Name] = modelConnection{baseURL: entry.BaseURL, apiKey: entry.APIKey}
	}
	return &ClientResolver{
		fallback:    fallback,
		cfg:         cfg,
		sink:        sink,
		tokens:      tokens,
		connections: connections,
		newClient: func(cfg config.OpenAIConfig, sink RawCaptureSink) LLMClient {
			return NewOpenAIClientWithSink(cfg, sink)
		},
	}
}

// SetClientFactory overrides model-specific and per-user client construction.
// Tests use it to observe resolved config instead of dialing a real gateway;
// production never calls it.
func (r *ClientResolver) SetClientFactory(f func(config.OpenAIConfig, RawCaptureSink) LLMClient) {
	if r != nil && f != nil {
		r.newClient = f
	}
}

// StreamChat implements LLMClient. It resolves the connection for req.Model,
// then delegates. Resolution errors surface through the existing call-error and
// retry channels, never through a silent switch to another connection.
func (r *ClientResolver) StreamChat(ctx context.Context, req LLMRequest, onToken func(string) error, onReasoning func(string) error) (LLMResponse, error) {
	client, err := r.resolve(ctx, req.Model)
	if err != nil {
		return LLMResponse{}, err
	}
	return client.StreamChat(ctx, req, onToken, onReasoning)
}

// resolve picks the client for one call. A model connection is authoritative
// and short-circuits token resolution so no existing credential can cross URLs.
func (r *ClientResolver) resolve(ctx context.Context, model string) (LLMClient, error) {
	if r != nil {
		if connection, ok := r.connections[model]; ok {
			cfg := r.cfg
			cfg.BaseURL = connection.baseURL
			cfg.APIKey = connection.apiKey
			return r.newClient(cfg, r.sink), nil
		}
	}
	if r == nil || r.tokens == nil {
		return r.fallback, nil
	}
	userID := skill.UserIDFromContext(ctx)
	if userID == "" {
		return r.fallback, nil
	}
	token, err := r.tokens.UserLLMToken(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("agent: resolve llm token for user: %w", err)
	}
	if token == "" {
		return r.fallback, nil
	}
	cfg := r.cfg
	cfg.APIKey = token
	return r.newClient(cfg, r.sink), nil
}
