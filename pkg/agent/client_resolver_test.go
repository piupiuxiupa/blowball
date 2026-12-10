package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/modelcatalog/modelcatalogtest"
	"github.com/lush/blowball/pkg/stream"
)

type gatewayRequest struct {
	authorization string
	path          string
	model         string
	body          []byte
	err           error
}

type testGateway struct {
	server   *httptest.Server
	requests chan gatewayRequest
	attempts atomic.Int64
}

func newTestGateway(t *testing.T, respond func(http.ResponseWriter, int)) *testGateway {
	t.Helper()
	g := &testGateway{requests: make(chan gatewayRequest, 8)}
	g.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Model string `json:"model"`
		}
		body, readErr := io.ReadAll(r.Body)
		err := json.Unmarshal(body, &payload)
		if readErr != nil {
			err = readErr
		}
		g.requests <- gatewayRequest{
			authorization: r.Header.Get("Authorization"), path: r.URL.Path, model: payload.Model, body: body, err: err,
		}
		if err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		respond(w, int(g.attempts.Add(1)))
	}))
	t.Cleanup(g.server.Close)
	return g
}

func (g *testGateway) nextRequest(t *testing.T) gatewayRequest {
	t.Helper()
	select {
	case req := <-g.requests:
		return req
	case <-time.After(time.Second):
		t.Fatal("gateway did not receive a request")
		return gatewayRequest{}
	}
}

func (g *testGateway) callCount() int {
	return int(g.attempts.Load())
}

func writeGatewaySuccess(w http.ResponseWriter, _ int) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = w.Write([]byte(sseSuccessBody))
}

func observeResolverLogs(t *testing.T) *observer.ObservedLogs {
	t.Helper()
	core, logs := observer.New(zap.DebugLevel)
	previous := logger.L()
	logger.SetDefault(zap.New(core))
	t.Cleanup(func() { logger.SetDefault(previous) })
	return logs
}

func assertResolverSecretsAbsent(t *testing.T, logs *observer.ObservedLogs, sink *fakeCaptureSink, secrets ...string) {
	t.Helper()
	for _, entry := range logs.All() {
		for _, secret := range secrets {
			assert.NotContains(t, entry.Message, secret)
			for _, field := range entry.Context {
				assert.NotContains(t, field.String, secret)
			}
		}
	}
	for _, rec := range sink.snapshot() {
		for _, secret := range secrets {
			assert.NotContains(t, rec.Raw, secret)
		}
	}
}

// fakeTokenStore is a mutable in-memory UserLLMTokenStore.
type fakeTokenStore struct {
	mu     sync.Mutex
	tokens map[string]string
	err    error
	calls  int
}

func (f *fakeTokenStore) UserLLMToken(_ context.Context, userID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	return f.tokens[userID], nil
}

func (f *fakeTokenStore) set(userID, token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tokens == nil {
		f.tokens = make(map[string]string)
	}
	f.tokens[userID] = token
}

func (f *fakeTokenStore) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// recordingFactory captures every resolved client config and routes calls to a
// dedicated fake so tests can distinguish model/user clients from fallback.
type recordingFactory struct {
	mu      sync.Mutex
	keys    []string
	configs []config.OpenAIConfig
	sinks   []RawCaptureSink
	calls   int
	fake    *fakeLLMClient
}

func (r *recordingFactory) build(cfg config.OpenAIConfig, sink RawCaptureSink) LLMClient {
	r.mu.Lock()
	r.keys = append(r.keys, cfg.APIKey)
	r.configs = append(r.configs, cfg)
	r.sinks = append(r.sinks, sink)
	r.calls++
	r.mu.Unlock()
	return r.fake
}

func (r *recordingFactory) apiKeys() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.keys...)
}

func (r *recordingFactory) resolved() ([]config.OpenAIConfig, []RawCaptureSink) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]config.OpenAIConfig(nil), r.configs...), append([]RawCaptureSink(nil), r.sinks...)
}

func userCtx(userID string) context.Context {
	return WithUserID(context.Background(), userID)
}

func connectionTestSnapshot(t *testing.T) modelcatalog.Snapshot {
	t.Helper()
	snapshot, err := modelcatalog.NewSnapshot([]modelcatalog.Entry{
		{
			Name: "dedicated", Display: "ordinary", MaxContextTokens: 1000, MaxCompletionTokens: 100,
			BaseURL: "https://dedicated.models.test/v1", APIKey: "sk-dedicated",
		},
		{
			Name: "other-dedicated", Display: "Other", MaxContextTokens: 1000, MaxCompletionTokens: 100,
			BaseURL: "https://other.models.test/v1", APIKey: "sk-other",
		},
		{Name: "ordinary", Display: "Ordinary", MaxContextTokens: 1000, MaxCompletionTokens: 100},
	}, modelcatalog.Settings{})
	require.NoError(t, err)
	return snapshot
}

func TestClientResolver_ModelConnectionPrecedesUserToken(t *testing.T) {
	tests := []struct {
		name      string
		userID    string
		userToken string
		storeErr  error
		nilStore  bool
	}{
		{name: "configured user token", userID: "user-1", userToken: "sk-user-token"},
		{name: "no configured token", userID: "user-1"},
		{name: "no user identity"},
		{name: "token store error", userID: "user-1", storeErr: errors.New("token store unavailable")},
		{name: "nil token store", userID: "user-1", nilStore: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &fakeTokenStore{err: tt.storeErr}
			if tt.userToken != "" {
				store.set(tt.userID, tt.userToken)
			}
			var tokens UserLLMTokenStore = store
			if tt.nilStore {
				tokens = nil
			}
			fallback := newFake(fakeResponse{content: "from fallback"})
			factory := &recordingFactory{fake: newFake(fakeResponse{content: "from model"})}
			sink := &fakeCaptureSink{}
			cfg := config.OpenAIConfig{
				APIKey: "sk-global", BaseURL: "https://global.models.test/v1",
				StreamIdleTimeout: 23 * time.Second, AnyOutputSchema: true,
			}
			r := NewClientResolver(fallback, cfg, sink, tokens, connectionTestSnapshot(t))
			r.SetClientFactory(factory.build)
			ctx := context.Background()
			if tt.userID != "" {
				ctx = userCtx(tt.userID)
			}

			resp, err := r.StreamChat(ctx, LLMRequest{Model: "dedicated"}, nil, nil)
			require.NoError(t, err)
			assert.Equal(t, "from model", resp.Content)
			configs, sinks := factory.resolved()
			require.Len(t, configs, 1)
			assert.Equal(t, config.OpenAIConfig{
				BaseURL: "https://dedicated.models.test/v1", APIKey: "sk-dedicated", Protocol: modelcatalog.ProtocolChatCompletions,
				StreamIdleTimeout: 23 * time.Second, AnyOutputSchema: true,
			}, configs[0])
			require.Len(t, sinks, 1)
			assert.Same(t, sink, sinks[0])
			assert.Zero(t, store.callCount(), "dedicated models must not query user tokens")
			assert.Empty(t, fallback.calls)
		})
	}
}

func TestClientResolver_ModelConnectionsAreIsolatedByEntryName(t *testing.T) {
	tokens := &fakeTokenStore{}
	tokens.set("user-1", "sk-user-token")
	fallback := newFake(fakeResponse{content: "from fallback"})
	factory := &recordingFactory{fake: newFake(
		fakeResponse{content: "dedicated"}, fakeResponse{content: "ordinary"}, fakeResponse{content: "other"},
	)}
	cfg := config.OpenAIConfig{APIKey: "sk-global", BaseURL: "https://global.models.test/v1"}
	r := NewClientResolver(fallback, cfg, nil, tokens, connectionTestSnapshot(t))
	r.SetClientFactory(factory.build)

	for _, model := range []string{"dedicated", "ordinary", "other-dedicated"} {
		_, err := r.StreamChat(userCtx("user-1"), LLMRequest{Model: model}, nil, nil)
		require.NoError(t, err)
	}
	configs, _ := factory.resolved()
	require.Len(t, configs, 3)
	assert.Equal(t, "https://dedicated.models.test/v1", configs[0].BaseURL)
	assert.Equal(t, "sk-dedicated", configs[0].APIKey)
	assert.Equal(t, "https://global.models.test/v1", configs[1].BaseURL, "dedicated entry display=ordinary must not capture the ordinary model")
	assert.Equal(t, "sk-user-token", configs[1].APIKey)
	assert.Equal(t, "https://other.models.test/v1", configs[2].BaseURL)
	assert.Equal(t, "sk-other", configs[2].APIKey)
	assert.Equal(t, 1, tokens.callCount(), "only the ordinary model should resolve a user token")
	assert.Empty(t, fallback.calls)
}

func TestClientResolver_ActualGatewaysUseModelConnectionPrecedence(t *testing.T) {
	logs := observeResolverLogs(t)
	sink := &fakeCaptureSink{}
	global := newTestGateway(t, writeGatewaySuccess)
	dedicated := newTestGateway(t, writeGatewaySuccess)
	snapshot, err := modelcatalog.NewSnapshot([]modelcatalog.Entry{
		{
			Name: "dedicated", Display: "Dedicated", MaxContextTokens: 1000, MaxCompletionTokens: 100,
			BaseURL: dedicated.server.URL + "/v1", APIKey: "sk-dedicated-http",
		},
		{Name: "ordinary", Display: "Ordinary", MaxContextTokens: 1000, MaxCompletionTokens: 100},
	}, modelcatalog.Settings{})
	require.NoError(t, err)
	tokens := &fakeTokenStore{}
	tokens.set("user-1", "sk-user-http")
	cfg := config.OpenAIConfig{BaseURL: global.server.URL + "/gateway", APIKey: "sk-global-http"}
	resolver := NewClientResolver(NewOpenAIClientWithSink(cfg, sink), cfg, sink, tokens, snapshot)

	_, err = resolver.StreamChat(userCtx("user-1"), LLMRequest{Model: "dedicated"}, nil, nil)
	require.NoError(t, err)
	dedicatedReq := dedicated.nextRequest(t)
	require.NoError(t, dedicatedReq.err)
	assert.Equal(t, "/v1/chat/completions", dedicatedReq.path)
	assert.Equal(t, "Bearer sk-dedicated-http", dedicatedReq.authorization)
	assert.Equal(t, "dedicated", dedicatedReq.model)
	assert.Zero(t, global.callCount())
	assert.Zero(t, tokens.callCount())

	_, err = resolver.StreamChat(userCtx("user-1"), LLMRequest{Model: "ordinary"}, nil, nil)
	require.NoError(t, err)
	globalReq := global.nextRequest(t)
	require.NoError(t, globalReq.err)
	assert.Equal(t, "/gateway/chat/completions", globalReq.path)
	assert.Equal(t, "Bearer sk-user-http", globalReq.authorization)
	assert.Equal(t, "ordinary", globalReq.model)
	assert.Equal(t, 1, dedicated.callCount())
	assert.Equal(t, 1, tokens.callCount())
	require.NotEmpty(t, logs.All())
	require.NotEmpty(t, sink.snapshot())
	assertResolverSecretsAbsent(t, logs, sink,
		"sk-dedicated-http", "sk-user-http", "sk-global-http", "Authorization", "OpenAIConfig")
}

func TestClientResolver_DedicatedGatewayFailuresNeverCrossConnections(t *testing.T) {
	tests := []struct {
		name         string
		respond      func(http.ResponseWriter, int)
		wantErr      bool
		wantAttempts int
	}{
		{
			name: "authentication failure is terminal",
			respond: func(w http.ResponseWriter, _ int) {
				http.Error(w, `{"error":{"message":"invalid dedicated key"}}`, http.StatusUnauthorized)
			},
			wantErr: true, wantAttempts: 1,
		},
		{
			name: "transient failure retries the same gateway",
			respond: func(w http.ResponseWriter, attempt int) {
				if attempt == 1 {
					http.Error(w, `{"error":{"message":"temporary upstream failure"}}`, http.StatusInternalServerError)
					return
				}
				writeGatewaySuccess(w, attempt)
			},
			wantAttempts: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := observeResolverLogs(t)
			sink := &fakeCaptureSink{}
			dedicated := newTestGateway(t, tt.respond)
			global := newTestGateway(t, writeGatewaySuccess)
			snapshot, err := modelcatalog.NewSnapshot([]modelcatalog.Entry{{
				Name: "dedicated", Display: "Dedicated", MaxContextTokens: 1000, MaxCompletionTokens: 100,
				BaseURL: dedicated.server.URL + "/v1", APIKey: "sk-dedicated-retry",
			}}, modelcatalog.Settings{})
			require.NoError(t, err)
			tokens := &fakeTokenStore{}
			tokens.set("user-1", "sk-user-must-not-leak")
			cfg := config.OpenAIConfig{BaseURL: global.server.URL + "/v1", APIKey: "sk-global-must-not-be-used"}
			resolver := NewClientResolver(NewOpenAIClientWithSink(cfg, sink), cfg, sink, tokens, snapshot)
			hub := stream.NewHub(16)
			defer hub.Close()

			_, _, err = streamChatWithRetry(
				userCtx("user-1"), resolver, hub, "test", LLMRequest{Model: "dedicated"},
				config.AgentRetryConfig{Enabled: true, MaxAttempts: 2, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond},
				nil, nil,
			)
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.wantAttempts, dedicated.callCount())
			assert.Zero(t, global.callCount(), "failures must never fall back to the global gateway")
			assert.Zero(t, tokens.callCount(), "failures must never fall back to the user token")
			for range dedicated.callCount() {
				req := dedicated.nextRequest(t)
				require.NoError(t, req.err)
				assert.Equal(t, "Bearer sk-dedicated-retry", req.authorization)
				assert.Equal(t, "dedicated", req.model)
			}
			require.NotEmpty(t, logs.All())
			require.NotEmpty(t, sink.snapshot())
			assertResolverSecretsAbsent(t, logs, sink,
				"sk-dedicated-retry", "sk-user-must-not-leak", "sk-global-must-not-be-used", "Authorization", "OpenAIConfig")
		})
	}
}

func TestClientResolver_ConfiguredTokenUsesUserClient(t *testing.T) {
	tokens := &fakeTokenStore{}
	tokens.set("user-1", "sk-user-token")
	fallback := newFake(fakeResponse{content: "from fallback"})
	factory := &recordingFactory{fake: newFake(fakeResponse{content: "from user client"})}
	cfg := config.OpenAIConfig{APIKey: "sk-global", BaseURL: "https://gw.example"}

	r := NewClientResolver(fallback, cfg, nil, tokens, modelcatalog.Snapshot{})
	r.SetClientFactory(factory.build)

	resp, err := r.StreamChat(userCtx("user-1"), LLMRequest{Model: "gpt-5"}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "from user client", resp.Content)
	assert.Equal(t, []string{"sk-user-token"}, factory.apiKeys(), "the per-user client must be built from the user's token")
	assert.Empty(t, fallback.calls, "the fallback client must not be consulted")

	// Only the credential axis changes; base_url and the rest of the config
	// ride through verbatim (asserted via a second factory capture).
	var gotBaseURL string
	r.SetClientFactory(func(c config.OpenAIConfig, _ RawCaptureSink) LLMClient {
		gotBaseURL = c.BaseURL
		return newFake(fakeResponse{content: "x"})
	})
	_, err = r.StreamChat(userCtx("user-1"), LLMRequest{Model: "gpt-5"}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "https://gw.example", gotBaseURL)
}

func TestClientResolver_UnconfiguredFallsBackToGlobalClient(t *testing.T) {
	tokens := &fakeTokenStore{} // no token for anyone
	fallback := newFake(fakeResponse{content: "from fallback"}, fakeResponse{content: "from fallback"})
	factory := &recordingFactory{fake: newFake(fakeResponse{content: "from user client"})}

	r := NewClientResolver(fallback, config.OpenAIConfig{APIKey: "sk-global"}, nil, tokens, modelcatalog.Snapshot{})
	r.SetClientFactory(factory.build)

	resp, err := r.StreamChat(userCtx("user-unset"), LLMRequest{Model: "gpt-5"}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "from fallback", resp.Content)
	assert.Empty(t, factory.apiKeys(), "no per-user client may be built without a stored token")

	// No user identity in ctx (e.g. a context that never passed through
	// Handle) behaves exactly like an unconfigured user.
	resp, err = r.StreamChat(context.Background(), LLMRequest{Model: "gpt-5"}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "from fallback", resp.Content)
}

func TestClientResolver_TokenUpdateTakesEffectOnNextCall(t *testing.T) {
	tokens := &fakeTokenStore{}
	tokens.set("user-1", "sk-first")
	factory := &recordingFactory{fake: newFake(fakeResponse{content: "x"}, fakeResponse{content: "x"})}
	r := NewClientResolver(newFake(fakeResponse{content: "y"}), config.OpenAIConfig{}, nil, tokens, modelcatalog.Snapshot{})
	r.SetClientFactory(factory.build)

	_, err := r.StreamChat(userCtx("user-1"), LLMRequest{Model: "gpt-5"}, nil, nil)
	require.NoError(t, err)
	tokens.set("user-1", "sk-second")
	_, err = r.StreamChat(userCtx("user-1"), LLMRequest{Model: "gpt-5"}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"sk-first", "sk-second"}, factory.apiKeys())

	// Deleting the token (empty string) routes back to the fallback.
	fallback := newFake(fakeResponse{content: "from fallback"})
	r = NewClientResolver(fallback, config.OpenAIConfig{}, nil, tokens, modelcatalog.Snapshot{})
	r.SetClientFactory(factory.build)
	tokens.set("user-1", "")
	resp, err := r.StreamChat(userCtx("user-1"), LLMRequest{Model: "gpt-5"}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "from fallback", resp.Content)
}

func TestClientResolver_ConfiguredTokenFailureDoesNotFallback(t *testing.T) {
	tokens := &fakeTokenStore{}
	tokens.set("user-1", "sk-invalid-user-token")
	fallback := newFake(fakeResponse{content: "from fallback"})
	factory := &recordingFactory{fake: newFake(fakeResponse{err: errors.New("401 unauthorized")})}
	r := NewClientResolver(fallback, config.OpenAIConfig{APIKey: "sk-global"}, nil, tokens, modelcatalog.Snapshot{})
	r.SetClientFactory(factory.build)

	_, err := r.StreamChat(userCtx("user-1"), LLMRequest{Model: "gpt-5"}, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unauthorized")
	assert.Empty(t, fallback.calls, "an authenticated user-token failure must never retry against the global key")
}

func TestClientResolver_ConfiguredTokenNeverAppearsInRawCapture(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseSuccessBody))
	}))
	defer srv.Close()
	const userToken = "sk-raw-capture-secret"
	tokens := &fakeTokenStore{}
	tokens.set("user-1", userToken)
	sink := &fakeCaptureSink{}
	resolver := NewClientResolver(newFake(), config.OpenAIConfig{BaseURL: srv.URL}, sink, tokens, modelcatalog.Snapshot{})
	resolver.SetClientFactory(func(cfg config.OpenAIConfig, sink RawCaptureSink) LLMClient {
		return NewOpenAIClientWithSink(cfg, sink)
	})

	_, err := resolver.StreamChat(userCtx("user-1"), LLMRequest{Model: "gpt-test"}, nil, nil)
	require.NoError(t, err)
	for _, rec := range sink.snapshot() {
		assert.NotContains(t, rec.Raw, userToken, "raw request/response capture must never include the credential")
	}
}

func TestClientResolver_StoreErrorFailsExplicitly(t *testing.T) {
	tokens := &fakeTokenStore{err: errors.New("mysql down")}
	fallback := newFake(fakeResponse{content: "from fallback"})
	r := NewClientResolver(fallback, config.OpenAIConfig{}, nil, tokens, modelcatalog.Snapshot{})

	_, err := r.StreamChat(userCtx("user-1"), LLMRequest{Model: "gpt-5"}, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "resolve llm token")
	assert.Empty(t, fallback.calls, "a credential-store error must never silently fall back to the global key")
}

func TestClientResolver_NilTokenStoreUsesFallback(t *testing.T) {
	fallback := newFake(fakeResponse{content: "from fallback"})
	r := NewClientResolver(fallback, config.OpenAIConfig{}, nil, nil, modelcatalog.Snapshot{})
	resp, err := r.StreamChat(userCtx("user-1"), LLMRequest{Model: "gpt-5"}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "from fallback", resp.Content)
}

func TestClientResolver_ProtocolClientFactory(t *testing.T) {
	resolver := NewClientResolver(newFake(), config.OpenAIConfig{}, nil, nil, modelcatalog.Snapshot{})
	chat := resolver.newClient(config.OpenAIConfig{Protocol: modelcatalog.ProtocolChatCompletions}, nil)
	responsesClient := resolver.newClient(config.OpenAIConfig{Protocol: modelcatalog.ProtocolResponses}, nil)
	assert.IsType(t, &OpenAIClient{}, chat)
	assert.IsType(t, &ResponsesClient{}, responsesClient)
}

func TestClientResolver_ProtocolAndConnectionCombinations(t *testing.T) {
	protocols := []string{modelcatalog.ProtocolChatCompletions, modelcatalog.ProtocolResponses}
	for _, globalProtocol := range protocols {
		for _, entryProtocol := range []string{"", modelcatalog.ProtocolChatCompletions, modelcatalog.ProtocolResponses} {
			for _, dedicated := range []bool{false, true} {
				for _, userToken := range []bool{false, true} {
					name := fmt.Sprintf("global=%s entry=%q dedicated=%t token=%t", globalProtocol, entryProtocol, dedicated, userToken)
					t.Run(name, func(t *testing.T) {
						expectedProtocol := entryProtocol
						if expectedProtocol == "" {
							expectedProtocol = globalProtocol
						}
						entry := modelcatalog.Entry{
							Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100,
							Protocol: entryProtocol,
						}
						if dedicated {
							entry.BaseURL = "https://dedicated.models.test/v1"
							entry.APIKey = "sk-dedicated"
						}
						snapshot, err := modelcatalog.NewSnapshot([]modelcatalog.Entry{entry}, modelcatalog.Settings{})
						require.NoError(t, err)
						tokens := &fakeTokenStore{}
						if userToken {
							tokens.set("user-1", "sk-user")
						}
						fallback := newFake(fakeResponse{content: "fallback"})
						factory := &recordingFactory{fake: newFake(fakeResponse{content: "constructed"})}
						cfg := config.OpenAIConfig{
							BaseURL: "https://global.models.test/v1", APIKey: "sk-global", Protocol: globalProtocol,
						}
						resolver := NewClientResolver(fallback, cfg, nil, tokens, snapshot)
						resolver.SetClientFactory(factory.build)

						resp, err := resolver.StreamChat(userCtx("user-1"), LLMRequest{Model: "model"}, nil, nil)
						require.NoError(t, err)
						constructed := dedicated || userToken || expectedProtocol == modelcatalog.ProtocolResponses
						configs, _ := factory.resolved()
						if !constructed {
							assert.Equal(t, "fallback", resp.Content)
							assert.Empty(t, configs)
							assert.Equal(t, 1, tokens.callCount())
							return
						}
						assert.Equal(t, "constructed", resp.Content)
						require.Len(t, configs, 1)
						assert.Equal(t, expectedProtocol, configs[0].Protocol)
						switch {
						case dedicated:
							assert.Equal(t, "https://dedicated.models.test/v1", configs[0].BaseURL)
							assert.Equal(t, "sk-dedicated", configs[0].APIKey)
							assert.Zero(t, tokens.callCount())
						case userToken:
							assert.Equal(t, "https://global.models.test/v1", configs[0].BaseURL)
							assert.Equal(t, "sk-user", configs[0].APIKey)
							assert.Equal(t, 1, tokens.callCount())
						default:
							assert.Equal(t, "https://global.models.test/v1", configs[0].BaseURL)
							assert.Equal(t, "sk-global", configs[0].APIKey)
							assert.Equal(t, 1, tokens.callCount())
						}
					})
				}
			}
		}
	}
}

func TestClientResolver_OutOfCatalogModelUsesGlobalProtocol(t *testing.T) {
	factory := &recordingFactory{fake: newFake(fakeResponse{content: "responses"})}
	fallback := newFake(fakeResponse{content: "chat"})
	resolver := NewClientResolver(fallback, config.OpenAIConfig{
		BaseURL: "https://global.models.test/v1", APIKey: "sk-global", Protocol: modelcatalog.ProtocolResponses,
	}, nil, nil, modelcatalog.Snapshot{})
	resolver.SetClientFactory(factory.build)

	resp, err := resolver.StreamChat(t.Context(), LLMRequest{Model: "title-only"}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "responses", resp.Content)
	configs, _ := factory.resolved()
	require.Len(t, configs, 1)
	assert.Equal(t, modelcatalog.ProtocolResponses, configs[0].Protocol)
	assert.Equal(t, "https://global.models.test/v1", configs[0].BaseURL)
	assert.Equal(t, "sk-global", configs[0].APIKey)
	assert.Empty(t, fallback.calls)
}

func TestClientResolver_ResponsesFailureDoesNotCrossProtocol(t *testing.T) {
	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{{
		Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100,
		Protocol: modelcatalog.ProtocolResponses,
	}}, modelcatalog.Settings{})
	fallback := newFake(fakeResponse{content: "chat"})
	factory := &recordingFactory{fake: newFake(fakeResponse{err: errors.New("responses endpoint failed")})}
	resolver := NewClientResolver(fallback, config.OpenAIConfig{APIKey: "sk-global"}, nil, nil, snapshot)
	resolver.SetClientFactory(factory.build)

	_, err := resolver.StreamChat(t.Context(), LLMRequest{Model: "model"}, nil, nil)
	require.Error(t, err)
	assert.ErrorContains(t, err, "responses endpoint failed")
	configs, _ := factory.resolved()
	require.Len(t, configs, 1)
	assert.Equal(t, modelcatalog.ProtocolResponses, configs[0].Protocol)
	assert.Empty(t, fallback.calls)
}
