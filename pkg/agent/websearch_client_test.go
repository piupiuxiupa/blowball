package agent

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/modelcatalog/modelcatalogtest"
	"github.com/lush/blowball/pkg/tool/skill"
	"github.com/lush/blowball/pkg/tool/websearch"
)

type fakeSearchLLMClient struct {
	*fakeLLMClient
	response websearch.SearchResponse
	err      error
	calls    int
	model    string
	query    string
	userID   string
}

func (f *fakeSearchLLMClient) Search(ctx context.Context, model, query string) (websearch.SearchResponse, error) {
	f.calls++
	f.model = model
	f.query = query
	f.userID = skill.UserIDFromContext(ctx)
	if f.err != nil {
		return websearch.SearchResponse{}, f.err
	}
	return f.response, nil
}

func validFakeSearchResponse(query string) websearch.SearchResponse {
	return websearch.SearchResponse{
		Answer:      "search answer",
		Searches:    []websearch.Search{{Query: query, Sources: []string{}}},
		SearchCount: 1,
	}
}

func TestNewWebSearchClient_ValidatesCatalogProtocol(t *testing.T) {
	const (
		entryURL   = "https://dedicated.models.test/v1?credential=url-secret"
		entryKey   = "sk-entry-secret"
		globalURL  = "https://global.models.test/v1?credential=global-url-secret"
		globalKey  = "sk-global-secret"
		missingErr = "tools.web_search.model"
	)
	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{
		{
			Name: "responses-model", Display: "Responses", MaxContextTokens: 1000, MaxCompletionTokens: 100,
			Protocol: modelcatalog.ProtocolResponses, BaseURL: entryURL, APIKey: entryKey,
		},
		{
			Name: "chat-model", Display: "Chat", MaxContextTokens: 1000, MaxCompletionTokens: 100,
			Protocol: modelcatalog.ProtocolChatCompletions, BaseURL: entryURL, APIKey: entryKey,
		},
		{Name: "inherited-model", Display: "Inherited", MaxContextTokens: 1000, MaxCompletionTokens: 100},
	}, modelcatalog.Settings{})

	for _, tt := range []struct {
		name            string
		model           string
		globalProtocol  string
		wantErr         string
		wantErrContains bool
	}{
		{name: "missing model", model: "", wantErr: missingErr, wantErrContains: true},
		{name: "unknown model", model: "unknown", wantErr: "not found", wantErrContains: true},
		{name: "chat override", model: "chat-model", globalProtocol: modelcatalog.ProtocolResponses, wantErr: "capability", wantErrContains: true},
		{name: "inherited chat", model: "inherited-model", globalProtocol: modelcatalog.ProtocolChatCompletions, wantErr: "capability", wantErrContains: true},
		{name: "responses override", model: "responses-model", globalProtocol: modelcatalog.ProtocolChatCompletions},
		{name: "inherited responses", model: "inherited-model", globalProtocol: modelcatalog.ProtocolResponses},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resolver := NewClientResolver(newFake(), config.OpenAIConfig{
				BaseURL: globalURL, APIKey: globalKey, Protocol: tt.globalProtocol,
			}, nil, nil, snapshot)
			client, err := NewWebSearchClient(resolver, snapshot, config.WebSearchConfig{Enabled: true, Model: tt.model})
			if tt.wantErrContains {
				require.Error(t, err)
				assert.ErrorContains(t, err, tt.wantErr)
				assert.Nil(t, client)
				for _, secret := range []string{entryURL, entryKey, globalURL, globalKey, "url-secret", "global-url-secret"} {
					assert.NotContains(t, err.Error(), secret)
				}
				return
			}
			require.NoError(t, err)
			assert.Same(t, resolver, client)
		})
	}
}

func TestClientResolver_SearchConnectionAndTokenRules(t *testing.T) {
	for _, tt := range []struct {
		name          string
		dedicated     bool
		userToken     string
		wantBaseURL   string
		wantAPIKey    string
		wantTokenCall int
	}{
		{
			name: "dedicated connection precedes user token", dedicated: true, userToken: "sk-user",
			wantBaseURL: "https://dedicated.models.test/v1", wantAPIKey: "sk-dedicated", wantTokenCall: 0,
		},
		{
			name: "shared connection uses user token", userToken: "sk-user",
			wantBaseURL: "https://global.models.test/v1", wantAPIKey: "sk-user", wantTokenCall: 1,
		},
		{
			name:        "shared connection falls back to global key",
			wantBaseURL: "https://global.models.test/v1", wantAPIKey: "sk-global", wantTokenCall: 1,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			entry := modelcatalog.Entry{
				Name: "search-model", Display: "Search", MaxContextTokens: 1000, MaxCompletionTokens: 100,
				Protocol: modelcatalog.ProtocolResponses,
			}
			if tt.dedicated {
				entry.BaseURL = "https://dedicated.models.test/v1"
				entry.APIKey = "sk-dedicated"
			}
			snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{entry}, modelcatalog.Settings{})
			tokens := &fakeTokenStore{}
			if tt.userToken != "" {
				tokens.set("user-1", tt.userToken)
			}
			cfg := config.OpenAIConfig{
				BaseURL: "https://global.models.test/v1", APIKey: "sk-global", Protocol: modelcatalog.ProtocolChatCompletions,
			}
			sink := &fakeCaptureSink{}
			fallback := newFake()
			resolver := NewClientResolver(fallback, cfg, sink, tokens, snapshot)
			search := &fakeSearchLLMClient{fakeLLMClient: newFake(), response: validFakeSearchResponse("trimmed query")}
			var factoryConfigs []config.OpenAIConfig
			var factorySinks []RawCaptureSink
			resolver.SetClientFactory(func(cfg config.OpenAIConfig, sink RawCaptureSink) LLMClient {
				factoryConfigs = append(factoryConfigs, cfg)
				factorySinks = append(factorySinks, sink)
				return search
			})

			resp, err := resolver.Search(userCtx("user-1"), "search-model", "trimmed query")
			require.NoError(t, err)
			assert.Equal(t, "search answer", resp.Answer)
			assert.Equal(t, 1, search.calls)
			assert.Equal(t, "search-model", search.model)
			assert.Equal(t, "trimmed query", search.query)
			assert.Equal(t, "user-1", search.userID)
			require.Len(t, factoryConfigs, 1)
			assert.Equal(t, tt.wantBaseURL, factoryConfigs[0].BaseURL)
			assert.Equal(t, tt.wantAPIKey, factoryConfigs[0].APIKey)
			assert.Equal(t, modelcatalog.ProtocolResponses, factoryConfigs[0].Protocol)
			assert.Equal(t, []RawCaptureSink{sink}, factorySinks)
			assert.Equal(t, tt.wantTokenCall, tokens.callCount())
			assert.Empty(t, fallback.calls)
		})
	}
}

func TestClientResolver_SearchRejectsNonResponsesWithoutFallback(t *testing.T) {
	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{{
		Name: "chat-search", Display: "Chat", MaxContextTokens: 1000, MaxCompletionTokens: 100,
		Protocol: modelcatalog.ProtocolChatCompletions, BaseURL: "https://dedicated.models.test/v1", APIKey: "sk-dedicated",
	}}, modelcatalog.Settings{})
	tokens := &fakeTokenStore{}
	tokens.set("user-1", "sk-user")
	fallback := newFake()
	resolver := NewClientResolver(fallback, config.OpenAIConfig{Protocol: modelcatalog.ProtocolResponses}, nil, tokens, snapshot)
	factoryCalls := 0
	resolver.SetClientFactory(func(config.OpenAIConfig, RawCaptureSink) LLMClient {
		factoryCalls++
		return &fakeSearchLLMClient{fakeLLMClient: newFake()}
	})

	_, err := resolver.Search(userCtx("user-1"), "chat-search", "query")
	require.Error(t, err)
	assert.ErrorContains(t, err, "capability")
	assert.ErrorContains(t, err, modelcatalog.ProtocolResponses)
	assert.Zero(t, factoryCalls)
	assert.Zero(t, tokens.callCount())
	assert.Empty(t, fallback.calls)
}

func TestClientResolver_SearchRequiresClientCapability(t *testing.T) {
	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{{
		Name: "search-model", Display: "Search", MaxContextTokens: 1000, MaxCompletionTokens: 100,
		Protocol: modelcatalog.ProtocolResponses,
	}}, modelcatalog.Settings{})
	fallback := newFake()
	resolver := NewClientResolver(fallback, config.OpenAIConfig{}, nil, nil, snapshot)
	resolver.SetClientFactory(func(config.OpenAIConfig, RawCaptureSink) LLMClient { return newFake() })

	_, err := resolver.Search(t.Context(), "search-model", "query")
	require.Error(t, err)
	assert.ErrorContains(t, err, "capability")
	assert.Empty(t, fallback.calls)
}

func TestClientResolver_SearchErrorDoesNotFallBack(t *testing.T) {
	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{{
		Name: "search-model", Display: "Search", MaxContextTokens: 1000, MaxCompletionTokens: 100,
		Protocol: modelcatalog.ProtocolResponses,
	}}, modelcatalog.Settings{})
	fallback := newFake()
	resolver := NewClientResolver(fallback, config.OpenAIConfig{}, nil, nil, snapshot)
	searchErr := errors.New("search gateway failed")
	search := &fakeSearchLLMClient{fakeLLMClient: newFake(), err: searchErr}
	resolver.SetClientFactory(func(config.OpenAIConfig, RawCaptureSink) LLMClient { return search })

	_, err := resolver.Search(t.Context(), "search-model", "query")
	assert.ErrorIs(t, err, searchErr)
	assert.Equal(t, 1, search.calls)
	assert.Empty(t, fallback.calls)
}
