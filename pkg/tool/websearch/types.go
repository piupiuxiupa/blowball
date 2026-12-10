// Package websearch exposes the local web_search tool without depending on the
// agent package that implements its model-backed search client.
package websearch

import "context"

// SearchClient executes one stateless search against the selected catalog model.
type SearchClient interface {
	Search(ctx context.Context, model, query string) (SearchResponse, error)
}

// Search is one completed provider search call and its returned source URLs.
type Search struct {
	Query   string   `json:"query"`
	Sources []string `json:"sources"`
}

// SearchResponse is the normalized result returned by web_search.
type SearchResponse struct {
	Answer      string   `json:"answer"`
	Searches    []Search `json:"searches"`
	SearchCount int      `json:"search_count"`
}
