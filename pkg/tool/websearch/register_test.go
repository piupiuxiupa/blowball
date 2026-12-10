package websearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/tool"
)

type fakeSearchClient struct {
	response SearchResponse
	err      error
	calls    int
	model    string
	query    string
}

func (f *fakeSearchClient) Search(_ context.Context, model, query string) (SearchResponse, error) {
	f.calls++
	f.model = model
	f.query = query
	if f.err != nil {
		return SearchResponse{}, f.err
	}
	return f.response, nil
}

func enabledTestConfig() config.WebSearchConfig {
	return config.WebSearchConfig{Enabled: true, Model: "search-model"}
}

func registeredSpec(t *testing.T, client SearchClient) *tool.ToolSpec {
	t.Helper()
	registry := tool.NewRegistry()
	require.NoError(t, Register(registry, enabledTestConfig(), client))
	spec, ok := registry.Get(Name)
	require.True(t, ok)
	return spec
}

func TestRegister_EnabledControlsRegistration(t *testing.T) {
	registry := tool.NewRegistry()
	require.NoError(t, Register(registry, config.WebSearchConfig{}, nil))
	_, ok := registry.Get(Name)
	assert.False(t, ok, "disabled web_search must stay unregistered")

	require.Error(t, Register(registry, enabledTestConfig(), nil))
	_, ok = registry.Get(Name)
	assert.False(t, ok)

	spec := registeredSpec(t, &fakeSearchClient{})
	assert.Equal(t, Name, spec.Name)
	assert.Contains(t, spec.Description, "internet")
	assert.Contains(t, spec.Description, "sources")
	assert.Contains(t, spec.Description, "webfetch")

	var schema map[string]any
	require.NoError(t, json.Unmarshal(spec.ParametersJSON, &schema))
	assert.Equal(t, false, schema["additionalProperties"])
	assert.Equal(t, []any{"query"}, schema["required"])
	properties, ok := schema["properties"].(map[string]any)
	require.True(t, ok)
	assert.Len(t, properties, 1)
	assert.Contains(t, properties, "query")
}

func TestWebSearch_RejectsInvalidArgumentsWithoutSearch(t *testing.T) {
	client := &fakeSearchClient{}
	spec := registeredSpec(t, client)
	for _, tt := range []struct {
		name string
		args string
	}{
		{name: "empty payload", args: ""},
		{name: "missing query", args: `{}`},
		{name: "blank query", args: `{"query":" \n\t"}`},
		{name: "wrong query type", args: `{"query":42}`},
		{name: "unknown field", args: `{"query":"valid","max_results":3}`},
		{name: "trailing JSON", args: `{"query":"valid"} {}`},
		{name: "too many runes", args: `{"query":"` + strings.Repeat("界", 2001) + `"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result, err := spec.Execute(t.Context(), json.RawMessage(tt.args))
			require.Error(t, err)
			assert.Nil(t, result)
			assert.ErrorContains(t, err, "web_search")
		})
	}
	assert.Zero(t, client.calls, "invalid arguments must not reach the search provider")
}

func TestWebSearch_TrimsQueryAndPreservesOrdinaryResult(t *testing.T) {
	client := &fakeSearchClient{response: SearchResponse{
		Answer: "answer",
		Searches: []Search{
			{Query: "actual query", Sources: []string{"https://example.com/a"}},
			{Query: "second query", Sources: []string{}},
		},
		SearchCount: 2,
	}}
	spec := registeredSpec(t, client)
	result, err := spec.Execute(t.Context(), json.RawMessage(`{"query":"  current events  "}`))
	require.NoError(t, err)
	assert.Equal(t, 1, client.calls)
	assert.Equal(t, "search-model", client.model)
	assert.Equal(t, "current events", client.query)
	assert.Equal(t, SearchResponse{
		Answer: "answer",
		Searches: []Search{
			{Query: "actual query", Sources: []string{"https://example.com/a"}},
			{Query: "second query", Sources: []string{}},
		},
		SearchCount: 2,
	}, result)
}

func TestWebSearch_TruncatesAnswerAtUTF8Boundary(t *testing.T) {
	contentLimit := maxAnswerBytes - len(answerTruncationMarker)
	answer := strings.Repeat("a", contentLimit-1) + "界" + strings.Repeat("suffix", 4)
	client := &fakeSearchClient{response: SearchResponse{
		Answer: answer, Searches: []Search{{Query: "q", Sources: []string{}}}, SearchCount: 1,
	}}
	spec := registeredSpec(t, client)

	result, err := spec.Execute(t.Context(), json.RawMessage(`{"query":"q"}`))
	require.NoError(t, err)
	got := result.(SearchResponse).Answer
	assert.LessOrEqual(t, len(got), maxAnswerBytes)
	assert.True(t, utf8.ValidString(got))
	assert.True(t, strings.HasSuffix(got, answerTruncationMarker))
	assert.NotContains(t, got, "suffix")
	assert.NotContains(t, got, string(utf8.RuneError))
}

func TestWebSearch_FiltersDeduplicatesAndCapsSources(t *testing.T) {
	userinfoURL := "https://user:secret@example.com/private"
	tooLongURL := "https://example.com/" + strings.Repeat("x", maxSourceURLBytes)
	secondSources := make([]string, 0, 55)
	for i := range 55 {
		secondSources = append(secondSources, fmt.Sprintf("https://example.com/%02d", i))
	}
	client := &fakeSearchClient{response: SearchResponse{
		Answer: "answer",
		Searches: []Search{
			{Query: "first", Sources: []string{
				"https://example.com/a", "https://example.com/a", userinfoURL,
				"file:///etc/passwd", "/relative", "not a url", tooLongURL,
			}},
			{Query: "second", Sources: secondSources},
			{Query: "third", Sources: []string{"https://example.com/never-after-global-cap"}},
		},
		SearchCount: 3,
	}}
	spec := registeredSpec(t, client)

	result, err := spec.Execute(t.Context(), json.RawMessage(`{"query":"q"}`))
	require.NoError(t, err)
	got := result.(SearchResponse)
	assert.Equal(t, 3, got.SearchCount, "source pruning must not change actual search_count")
	require.Len(t, got.Searches, 3)
	assert.Equal(t, []string{"https://example.com/a"}, got.Searches[0].Sources)
	assert.Len(t, got.Searches[1].Sources, maxTotalSources-1)
	assert.Equal(t, "https://example.com/00", got.Searches[1].Sources[0])
	assert.NotNil(t, got.Searches[2].Sources)
	assert.Empty(t, got.Searches[2].Sources)
	total := 0
	for _, search := range got.Searches {
		total += len(search.Sources)
		for _, source := range search.Sources {
			assert.LessOrEqual(t, len(source), maxSourceURLBytes)
			assert.True(t, strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://"))
			assert.NotContains(t, source, "user:secret")
		}
	}
	assert.Equal(t, maxTotalSources, total)
	encoded, err := json.Marshal(got)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), userinfoURL)
	assert.NotContains(t, string(encoded), "file:///")
}

func TestWebSearch_RejectsUnsuccessfulOrMalformedResponses(t *testing.T) {
	for _, tt := range []struct {
		name     string
		response SearchResponse
		wantErr  string
	}{
		{name: "no completed search", response: SearchResponse{Answer: "answer"}, wantErr: "no completed search"},
		{name: "empty answer", response: SearchResponse{
			Searches: []Search{{Query: "q", Sources: []string{}}}, SearchCount: 1,
		}, wantErr: "answer"},
		{name: "whitespace answer", response: SearchResponse{
			Answer: " \n", Searches: []Search{{Query: "q", Sources: []string{}}}, SearchCount: 1,
		}, wantErr: "answer"},
		{name: "count mismatch", response: SearchResponse{
			Answer: "answer", Searches: []Search{{Query: "q", Sources: []string{}}}, SearchCount: 2,
		}, wantErr: "search_count"},
		{name: "empty actual query", response: SearchResponse{
			Answer: "answer", Searches: []Search{{Query: " \n", Sources: []string{}}}, SearchCount: 1,
		}, wantErr: "query"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			spec := registeredSpec(t, &fakeSearchClient{response: tt.response})
			result, err := spec.Execute(t.Context(), json.RawMessage(`{"query":"q"}`))
			require.Error(t, err)
			assert.Nil(t, result)
			assert.ErrorContains(t, err, tt.wantErr)
		})
	}

	searchErr := errors.New("provider failed")
	spec := registeredSpec(t, &fakeSearchClient{err: searchErr})
	result, err := spec.Execute(t.Context(), json.RawMessage(`{"query":"q"}`))
	assert.Nil(t, result)
	assert.ErrorIs(t, err, searchErr)
}
