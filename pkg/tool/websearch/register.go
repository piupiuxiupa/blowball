package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/tool"
)

const (
	Name                   = "web_search"
	maxQueryRunes          = 2000
	maxAnswerBytes         = 100 << 10
	maxTotalSources        = 50
	maxSourceURLBytes      = 4096
	answerTruncationMarker = "\n\n[answer truncated]"
)

var searchSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "query": {
      "type": "string",
      "description": "A non-empty internet search question (1-2000 characters after trimming)."
    }
  },
  "required": ["query"],
  "additionalProperties": false
}`)

type searchArgs struct {
	Query string `json:"query"`
}

// Register adds web_search only when enabled. Agent authorization remains the
// registry's existing agents.*.tools filtering.
func Register(registry *tool.Registry, cfg config.WebSearchConfig, client SearchClient) error {
	if !cfg.Enabled {
		return nil
	}
	if client == nil {
		return fmt.Errorf("web_search: search client is nil")
	}
	return registry.Register(&tool.ToolSpec{
		Name: Name,
		Description: "Search the internet for a natural-language question and return `{answer, searches, search_count}`. " +
			"`answer` is the synthesized final answer; each `searches` entry contains the provider's actual query and returned source URLs, " +
			"and `search_count` reports actual completed searches. Sources are discovered but not independently verified. " +
			"If cite_sources is available and you need a verified webpage citation, call webfetch on the selected URL in the current turn before using it.",
		ParametersJSON: searchSchema,
		Execute: func(ctx context.Context, raw json.RawMessage) (any, error) {
			args, err := parseSearchArgs(raw)
			if err != nil {
				return nil, err
			}
			response, err := client.Search(ctx, cfg.Model, args.Query)
			if err != nil {
				return nil, fmt.Errorf("web_search: %w", err)
			}
			normalized, err := NormalizeResponse(response)
			if err != nil {
				return nil, err
			}
			return normalized, nil
		},
	})
}

func parseSearchArgs(raw json.RawMessage) (searchArgs, error) {
	var args searchArgs
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&args); err != nil {
		return searchArgs{}, fmt.Errorf("web_search: parse args: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return searchArgs{}, fmt.Errorf("web_search: parse args: multiple JSON values")
		}
		return searchArgs{}, fmt.Errorf("web_search: parse args: %w", err)
	}
	args.Query = strings.TrimSpace(args.Query)
	if args.Query == "" {
		return searchArgs{}, fmt.Errorf("web_search: query must be non-empty")
	}
	if utf8.RuneCountInString(args.Query) > maxQueryRunes {
		return searchArgs{}, fmt.Errorf("web_search: query exceeds %d runes", maxQueryRunes)
	}
	return args, nil
}

// NormalizeResponse validates the success contract and applies deterministic
// answer/source bounds without changing the number of actual searches.
func NormalizeResponse(response SearchResponse) (SearchResponse, error) {
	if len(response.Searches) == 0 || response.SearchCount == 0 {
		return SearchResponse{}, fmt.Errorf("web_search: provider returned no completed search")
	}
	if response.SearchCount != len(response.Searches) {
		return SearchResponse{}, fmt.Errorf("web_search: search_count %d does not match %d search entries", response.SearchCount, len(response.Searches))
	}
	if strings.TrimSpace(response.Answer) == "" {
		return SearchResponse{}, fmt.Errorf("web_search: provider returned an empty final answer")
	}

	normalized := SearchResponse{
		Answer:      response.Answer,
		Searches:    make([]Search, len(response.Searches)),
		SearchCount: response.SearchCount,
	}
	if len(normalized.Answer) > maxAnswerBytes {
		normalized.Answer = truncateAnswer(normalized.Answer)
	}
	totalSources := 0
	for i, search := range response.Searches {
		if strings.TrimSpace(search.Query) == "" {
			return SearchResponse{}, fmt.Errorf("web_search: completed search %d has an empty actual query", i)
		}
		normalized.Searches[i].Query = search.Query
		normalized.Searches[i].Sources = make([]string, 0, len(search.Sources))
		seen := make(map[string]struct{}, len(search.Sources))
		for _, source := range search.Sources {
			if totalSources >= maxTotalSources {
				break
			}
			if !validSourceURL(source) {
				continue
			}
			if _, duplicate := seen[source]; duplicate {
				continue
			}
			seen[source] = struct{}{}
			normalized.Searches[i].Sources = append(normalized.Searches[i].Sources, source)
			totalSources++
		}
	}
	return normalized, nil
}

func truncateAnswer(answer string) string {
	limit := maxAnswerBytes - len(answerTruncationMarker)
	for limit > 0 && !utf8.RuneStart(answer[limit]) {
		limit--
	}
	return answer[:limit] + answerTruncationMarker
}

func validSourceURL(raw string) bool {
	if raw == "" || len(raw) > maxSourceURLBytes {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil || !parsed.IsAbs() || parsed.Host == "" || parsed.User != nil {
		return false
	}
	return strings.EqualFold(parsed.Scheme, "http") || strings.EqualFold(parsed.Scheme, "https")
}
