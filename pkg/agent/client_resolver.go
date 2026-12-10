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

// ClientResolver first selects the catalog entry's protocol override (or the
// Agent-wide default), then selects a model-specific connection before applying
// the requesting user's credential to models without one (user-llm-token).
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
	protocols   map[string]string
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
	protocols := make(map[string]string, len(snapshot.Entries))
	for _, entry := range snapshot.Entries {
		protocols[entry.Name] = entry.Protocol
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
		protocols:   protocols,
		newClient: func(cfg config.OpenAIConfig, sink RawCaptureSink) LLMClient {
			if cfg.Protocol == modelcatalog.ProtocolResponses {
				return NewResponsesClientWithSink(cfg, sink)
			}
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

// protocolFor resolves the catalog override before the deployment default.
func (r *ClientResolver) protocolFor(model string) string {
	if r == nil {
		return modelcatalog.ProtocolChatCompletions
	}
	protocol := r.cfg.Protocol
	if protocol == "" {
		protocol = modelcatalog.ProtocolChatCompletions
	}
	if override := r.protocols[model]; override != "" {
		protocol = override
	}
	return protocol
}

// resolve picks the protocol and connection for one call. A model connection is
// authoritative and short-circuits token resolution so no existing credential
// can cross URLs. The historical fallback is the global Chat Completions client;
// Responses calls always construct a protocol-matching client instead.
func (r *ClientResolver) resolve(ctx context.Context, model string) (LLMClient, error) {
	protocol := r.protocolFor(model)
	if r != nil {
		if connection, ok := r.connections[model]; ok {
			cfg := r.cfg
			cfg.BaseURL = connection.baseURL
			cfg.APIKey = connection.apiKey
			cfg.Protocol = protocol
			return r.newClient(cfg, r.sink), nil
		}
	}
	sharedClient := func() LLMClient {
		if protocol == modelcatalog.ProtocolChatCompletions {
			return r.fallback
		}
		cfg := r.cfg
		cfg.Protocol = protocol
		return r.newClient(cfg, r.sink)
	}
	if r == nil || r.tokens == nil {
		return sharedClient(), nil
	}
	userID := skill.UserIDFromContext(ctx)
	if userID == "" {
		return sharedClient(), nil
	}
	token, err := r.tokens.UserLLMToken(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("agent: resolve llm token for user: %w", err)
	}
	if token == "" {
		return sharedClient(), nil
	}
	cfg := r.cfg
	cfg.APIKey = token
	cfg.Protocol = protocol
	return r.newClient(cfg, r.sink), nil
}
