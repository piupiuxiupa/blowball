package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/tool/websearch"
)

var _ websearch.SearchClient = (*ClientResolver)(nil)

// NewWebSearchClient validates the enabled tool's fixed startup model and
// returns the resolver-backed adapter used by pkg/tool/websearch.
func NewWebSearchClient(resolver *ClientResolver, snapshot modelcatalog.Snapshot, cfg config.WebSearchConfig) (websearch.SearchClient, error) {
	if strings.TrimSpace(cfg.Model) == "" {
		return nil, fmt.Errorf("agent: tools.web_search.model must be non-empty when web_search is enabled")
	}
	if resolver == nil {
		return nil, fmt.Errorf("agent: web_search client resolver is nil")
	}
	if _, ok := snapshot.FindEntry(cfg.Model); !ok {
		return nil, fmt.Errorf("agent: web_search model %q not found in model_catalog_entries startup snapshot", cfg.Model)
	}
	if protocol := resolver.protocolFor(cfg.Model); protocol != modelcatalog.ProtocolResponses {
		return nil, fmt.Errorf("agent: web_search model %q has %s capability; require %s", cfg.Model, protocol, modelcatalog.ProtocolResponses)
	}
	return resolver, nil
}

// Search resolves the configured model exactly once and invokes only clients
// implementing the Responses search capability. It never falls back to another
// model, protocol, connection, or credential after a failure.
func (r *ClientResolver) Search(ctx context.Context, model, query string) (websearch.SearchResponse, error) {
	if r == nil {
		return websearch.SearchResponse{}, fmt.Errorf("agent: web_search client resolver is nil")
	}
	if protocol := r.protocolFor(model); protocol != modelcatalog.ProtocolResponses {
		return websearch.SearchResponse{}, fmt.Errorf("agent: web_search capability error: model %q resolves to %s, require %s", model, protocol, modelcatalog.ProtocolResponses)
	}
	client, err := r.resolve(ctx, model)
	if err != nil {
		return websearch.SearchResponse{}, err
	}
	searchClient, ok := client.(websearch.SearchClient)
	if !ok {
		return websearch.SearchResponse{}, fmt.Errorf("agent: web_search capability error: responses client for model %q does not implement search", model)
	}
	response, err := searchClient.Search(ctx, model, query)
	if err != nil {
		return websearch.SearchResponse{}, fmt.Errorf("agent: web_search model call: %w", err)
	}
	return response, nil
}
