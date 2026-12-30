package modelcatalog

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewSnapshotSortsAndAppliesFallbacks(t *testing.T) {
	entries := []Entry{
		{Name: "zeta", Display: "Zeta", MaxContextTokens: 1000, MaxCompletionTokens: 100, SortOrder: 20},
		{Name: "beta", Display: "Beta", MaxContextTokens: 1000, MaxCompletionTokens: 100, SortOrder: 20},
		{Name: "alpha", Display: "Alpha", MaxContextTokens: 1000, MaxCompletionTokens: 100, SortOrder: -10},
	}

	snapshot, err := NewSnapshot(entries, Settings{})
	require.NoError(t, err)

	assert.Equal(t, []string{"alpha", "beta", "zeta"}, entryNames(snapshot.Entries))
	assert.Equal(t, "alpha", snapshot.DefaultModel)
	assert.Equal(t, "none", snapshot.DefaultReasoningEffort)
	assert.Equal(t, "alpha", snapshot.TitleModel)

	// The constructor owns its ordered copy; later fixture mutation cannot
	// rewrite a live process snapshot through the input slice.
	entries[0].Name = "mutated"
	assert.Equal(t, "zeta", snapshot.Entries[2].Name)
}

func TestNewSnapshotAcceptsExplicitSettingsAndExternalTitleModel(t *testing.T) {
	snapshot, err := NewSnapshot([]Entry{
		{Name: "alpha", Display: "Alpha", MaxContextTokens: 1000, MaxCompletionTokens: 100},
		{Name: "beta", Display: "Beta", MaxContextTokens: 2000, MaxCompletionTokens: 200, Thinking: true, Vision: true, ReasoningEfforts: AllReasoningEfforts()},
	}, Settings{
		DefaultModel:           "beta",
		DefaultReasoningEffort: "high",
		TitleModel:             "title-only-gateway-model",
	})
	require.NoError(t, err)

	assert.Equal(t, "beta", snapshot.DefaultModel)
	assert.Equal(t, "high", snapshot.DefaultReasoningEffort)
	assert.Equal(t, "title-only-gateway-model", snapshot.TitleModel)
	entry, ok := snapshot.FindEntry("beta")
	require.True(t, ok)
	assert.Equal(t, 2000, entry.MaxContextTokens)
	assert.True(t, entry.Thinking)
	assert.True(t, entry.Vision)
	require.NotNil(t, entry.DefaultReasoningEffort)
	assert.Equal(t, "high", *entry.DefaultReasoningEffort)
	_, ok = snapshot.FindEntry("title-only-gateway-model")
	assert.False(t, ok)
}

func TestNewSnapshotNormalizesLengthContinuation(t *testing.T) {
	tests := []struct {
		name          string
		continueWith  LengthContinue
		expectedStep  int
		expectedTries int
	}{
		{name: "both zero disable continuation"},
		{name: "zero retry count uses default", continueWith: LengthContinue{ExpandStep: 4096}, expectedStep: 4096, expectedTries: 3},
		{name: "zero expand step uses default", continueWith: LengthContinue{MaxRetries: 2}, expectedStep: 8192, expectedTries: 2},
		{name: "explicit pair is retained", continueWith: LengthContinue{ExpandStep: 16384, MaxRetries: 1}, expectedStep: 16384, expectedTries: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snapshot, err := NewSnapshot([]Entry{{
				Name:                "model",
				Display:             "Model",
				MaxContextTokens:    1000,
				MaxCompletionTokens: 100,
				LengthContinue:      tt.continueWith,
			}}, Settings{})
			require.NoError(t, err)
			assert.Equal(t, tt.expectedStep, snapshot.Entries[0].LengthContinue.ExpandStep)
			assert.Equal(t, tt.expectedTries, snapshot.Entries[0].LengthContinue.MaxRetries)
			assert.Equal(t, tt.expectedStep > 0 || tt.expectedTries > 0,
				snapshot.Entries[0].LengthContinue.Enabled())
		})
	}
}

func TestNewSnapshotNormalizesProtocol(t *testing.T) {
	tests := []struct {
		name     string
		protocol string
		expected string
	}{
		{name: "empty has no override"},
		{name: "whitespace has no override", protocol: " \t\n"},
		{name: "chat completions", protocol: " chat_completions ", expected: ProtocolChatCompletions},
		{name: "responses", protocol: " responses ", expected: ProtocolResponses},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snapshot, err := NewSnapshot([]Entry{{
				Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100,
				Protocol: tt.protocol,
			}}, Settings{})
			require.NoError(t, err)
			assert.Equal(t, tt.expected, snapshot.Entries[0].Protocol)
		})
	}
}

func TestNewSnapshotRejectsProtocolWithoutExposingConnection(t *testing.T) {
	_, err := NewSnapshot([]Entry{{
		Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100,
		Protocol: "anthropic", BaseURL: "https://private.models.test/v1", APIKey: "sk-private",
	}}, Settings{})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalidSnapshot)
	assert.ErrorContains(t, err, "model")
	assert.ErrorContains(t, err, "protocol")
	assert.NotContains(t, err.Error(), "https://private.models.test/v1")
	assert.NotContains(t, err.Error(), "sk-private")
}

func TestNewSnapshotNormalizesConnectionPair(t *testing.T) {
	tests := []struct {
		name        string
		baseURL     string
		apiKey      string
		wantBaseURL string
		wantAPIKey  string
	}{
		{name: "empty pair uses ordinary connection"},
		{name: "whitespace-only pair uses ordinary connection", baseURL: " \t\n", apiKey: "  "},
		{
			name: "complete pair is trimmed", baseURL: " https://models.example.test/v1 \n", apiKey: " sk-model-secret \t",
			wantBaseURL: "https://models.example.test/v1", wantAPIKey: "sk-model-secret",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snapshot, err := NewSnapshot([]Entry{{
				Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100,
				BaseURL: tt.baseURL, APIKey: tt.apiKey,
			}}, Settings{})
			require.NoError(t, err)
			assert.Equal(t, tt.wantBaseURL, snapshot.Entries[0].BaseURL)
			assert.Equal(t, tt.wantAPIKey, snapshot.Entries[0].APIKey)
		})
	}
}

func TestNewSnapshotRejectsHalfConfiguredConnection(t *testing.T) {
	tests := []struct {
		name      string
		baseURL   string
		apiKey    string
		wantField string
		forbidden string
	}{
		{name: "missing base URL", baseURL: " \t", apiKey: "sk-model-secret", wantField: "base_url", forbidden: "sk-model-secret"},
		{name: "missing API key", baseURL: "https://models.example.test/v1", wantField: "api_key", forbidden: "https://models.example.test/v1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewSnapshot([]Entry{{
				Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100,
				BaseURL: tt.baseURL, APIKey: tt.apiKey,
			}}, Settings{})
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrInvalidSnapshot)
			assert.ErrorContains(t, err, "model")
			assert.ErrorContains(t, err, tt.wantField)
			assert.NotContains(t, err.Error(), tt.forbidden)
		})
	}
}

func TestNewSnapshotRejectsBlankDisplay(t *testing.T) {
	for _, display := range []string{"", " \t\n"} {
		t.Run("display "+strconv.Quote(display), func(t *testing.T) {
			_, err := NewSnapshot([]Entry{{
				Name: "model", Display: display, MaxContextTokens: 1000, MaxCompletionTokens: 100,
			}}, Settings{})
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrInvalidSnapshot)
			assert.ErrorContains(t, err, "display")
		})
	}
}

func TestNewSnapshotDisplayDoesNotDefineIdentityOrOrder(t *testing.T) {
	snapshot, err := NewSnapshot([]Entry{
		{Name: "zeta", Display: "Shared label", MaxContextTokens: 1000, MaxCompletionTokens: 100, SortOrder: 20},
		{Name: "beta", Display: "Shared label", MaxContextTokens: 1000, MaxCompletionTokens: 100, SortOrder: 20},
	}, Settings{})
	require.NoError(t, err)

	assert.Equal(t, []string{"beta", "zeta"}, entryNames(snapshot.Entries))
	assert.Equal(t, "Shared label", snapshot.Entries[0].Display)
	_, ok := snapshot.FindEntry("Shared label")
	assert.False(t, ok, "display labels are not catalog lookup keys")
}

func TestNewSnapshotRejectsInvalidInput(t *testing.T) {
	valid := Entry{Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100}
	tests := []struct {
		name     string
		entries  []Entry
		settings Settings
		want     string
	}{
		{name: "empty catalog", want: "at least one"},
		{name: "empty name", entries: []Entry{{Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100}}, want: "name"},
		{name: "whitespace name", entries: []Entry{{Name: "  ", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100}}, want: "name"},
		{name: "duplicate name", entries: []Entry{valid, valid}, want: "duplicate"},
		{name: "zero context quota", entries: []Entry{{Name: "model", Display: "Model", MaxCompletionTokens: 100}}, want: "max_context_tokens"},
		{name: "negative context quota", entries: []Entry{{Name: "model", Display: "Model", MaxContextTokens: -1, MaxCompletionTokens: 100}}, want: "max_context_tokens"},
		{name: "zero completion quota", entries: []Entry{{Name: "model", Display: "Model", MaxContextTokens: 1000}}, want: "max_completion_tokens"},
		{name: "negative completion quota", entries: []Entry{{Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: -1}}, want: "max_completion_tokens"},
		{name: "negative continuation step", entries: []Entry{{Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100, LengthContinue: LengthContinue{ExpandStep: -1}}}, want: "length_continue"},
		{name: "negative continuation retries", entries: []Entry{{Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100, LengthContinue: LengthContinue{MaxRetries: -1}}}, want: "length_continue"},
		{name: "invalid protocol", entries: []Entry{{Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100, Protocol: "anthropic"}}, want: "protocol"},
		{name: "unknown default model", entries: []Entry{valid}, settings: Settings{DefaultModel: "missing"}, want: "default_model"},
		{name: "invalid default effort", entries: []Entry{valid}, settings: Settings{DefaultReasoningEffort: "ultra"}, want: "default_reasoning_effort"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewSnapshot(tt.entries, tt.settings)
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrInvalidSnapshot)
			assert.ErrorContains(t, err, tt.want)
		})
	}
}

func TestNewSnapshotResolvesPerModelEffortOptionsAndDefaults(t *testing.T) {
	medium := "medium"
	snapshot, err := NewSnapshot([]Entry{
		{
			Name: "no-none", Display: "No None", MaxContextTokens: 1000, MaxCompletionTokens: 100,
			Thinking: true, ReasoningEfforts: []string{"high", "medium"}, DefaultReasoningEffort: &medium,
		},
		{
			Name: "falls-back", Display: "Falls Back", MaxContextTokens: 1000, MaxCompletionTokens: 100,
			Thinking: true, ReasoningEfforts: []string{"high", "none", "low"},
		},
		{Name: "plain", Display: "Plain", MaxContextTokens: 1000, MaxCompletionTokens: 100},
	}, Settings{DefaultReasoningEffort: "low"})
	require.NoError(t, err)

	noNone, ok := snapshot.FindEntry("no-none")
	require.True(t, ok)
	assert.Equal(t, []string{"medium", "high"}, noNone.ReasoningEfforts, "supported set is canonicalized")
	require.NotNil(t, noNone.DefaultReasoningEffort)
	assert.Equal(t, "medium", *noNone.DefaultReasoningEffort, "model default overrides deployment default")

	fallsBack, ok := snapshot.FindEntry("falls-back")
	require.True(t, ok)
	assert.Equal(t, []string{"none", "low", "high"}, fallsBack.ReasoningEfforts)
	require.NotNil(t, fallsBack.DefaultReasoningEffort)
	assert.Equal(t, "low", *fallsBack.DefaultReasoningEffort, "unset model default falls back to deployment default")

	plain, ok := snapshot.FindEntry("plain")
	require.True(t, ok)
	assert.NotNil(t, plain.ReasoningEfforts)
	assert.Empty(t, plain.ReasoningEfforts)
	assert.Nil(t, plain.DefaultReasoningEffort, "non-thinking models expose null effective default")
}

func TestNewSnapshotModelDefaultNoneOverridesDeploymentDefault(t *testing.T) {
	none := "none"
	snapshot, err := NewSnapshot([]Entry{{
		Name: "no-reasoning-default", Display: "No Default", MaxContextTokens: 1000, MaxCompletionTokens: 100,
		Thinking: true, ReasoningEfforts: []string{"none", "high"}, DefaultReasoningEffort: &none,
	}}, Settings{DefaultReasoningEffort: "high"})
	require.NoError(t, err)
	entry, ok := snapshot.FindEntry("no-reasoning-default")
	require.True(t, ok)
	require.NotNil(t, entry.DefaultReasoningEffort)
	assert.Equal(t, "none", *entry.DefaultReasoningEffort)
}

func TestNewSnapshotRejectsInvalidPerModelEffortConfiguration(t *testing.T) {
	invalidDefault := "ultra"
	unsupportedDefault := "xhigh"
	strPtr := func(v string) *string { return &v }

	tests := []struct {
		name     string
		entries  []Entry
		settings Settings
		want     string
		model    string
	}{
		{
			name:    "thinking empty supported set",
			entries: []Entry{{Name: "no-efforts", Display: "No Efforts", MaxContextTokens: 1000, MaxCompletionTokens: 100, Thinking: true}},
			want:    "reasoning_efforts", model: "no-efforts",
		},
		{
			name: "invalid supported effort",
			entries: []Entry{{Name: "bad-effort", Display: "Bad", MaxContextTokens: 1000, MaxCompletionTokens: 100,
				Thinking: true, ReasoningEfforts: []string{"none", "ultra"}}},
			want: "invalid effort", model: "bad-effort",
		},
		{
			name: "duplicate supported effort",
			entries: []Entry{{Name: "dup-effort", Display: "Dup", MaxContextTokens: 1000, MaxCompletionTokens: 100,
				Thinking: true, ReasoningEfforts: []string{"none", "none"}}},
			want: "duplicate effort", model: "dup-effort",
		},
		{
			name: "invalid model default",
			entries: []Entry{{Name: "bad-default", Display: "Bad", MaxContextTokens: 1000, MaxCompletionTokens: 100,
				Thinking: true, ReasoningEfforts: []string{"none"}, DefaultReasoningEffort: &invalidDefault}},
			want: "default_reasoning_effort", model: "bad-default",
		},
		{
			name: "model default outside supported set",
			entries: []Entry{{Name: "unsupported-default", Display: "Unsupported", MaxContextTokens: 1000, MaxCompletionTokens: 100,
				Thinking: true, ReasoningEfforts: []string{"none", "high"}, DefaultReasoningEffort: &unsupportedDefault}},
			want: "not in its reasoning_efforts", model: "unsupported-default",
		},
		{
			name: "deployment default outside supported set",
			entries: []Entry{{Name: "no-fallback", Display: "No Fallback", MaxContextTokens: 1000, MaxCompletionTokens: 100,
				Thinking: true, ReasoningEfforts: []string{"high"}}},
			settings: Settings{DefaultReasoningEffort: "none"},
			want:     "not in its reasoning_efforts", model: "no-fallback",
		},
		{
			name: "deployment default unsupported without model default",
			entries: []Entry{{Name: "unsupported-fallback", Display: "Unsupported Fallback", MaxContextTokens: 1000, MaxCompletionTokens: 100,
				Thinking: true, ReasoningEfforts: []string{"low"}}},
			settings: Settings{DefaultReasoningEffort: "high"},
			want:     "not in its reasoning_efforts", model: "unsupported-fallback",
		},
		{
			name: "non-thinking with supported efforts",
			entries: []Entry{{Name: "non-thinking-efforts", Display: "Non Thinking", MaxContextTokens: 1000, MaxCompletionTokens: 100,
				ReasoningEfforts: []string{"none"}}},
			want: "must be empty", model: "non-thinking-efforts",
		},
		{
			name: "non-thinking with model default",
			entries: []Entry{{Name: "non-thinking-default", Display: "Non Thinking", MaxContextTokens: 1000, MaxCompletionTokens: 100,
				DefaultReasoningEffort: strPtr("none")}},
			want: "must be empty", model: "non-thinking-default",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewSnapshot(tt.entries, tt.settings)
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrInvalidSnapshot)
			assert.ErrorContains(t, err, tt.want)
			assert.ErrorContains(t, err, tt.model)
		})
	}
}

func TestAllReasoningEffortsReturnsCopy(t *testing.T) {
	values := AllReasoningEfforts()
	assert.Equal(t, []string{"none", "low", "medium", "high", "xhigh", "max"}, values)
	values[0] = "mutated"
	assert.Equal(t, "none", AllReasoningEfforts()[0])
}

func entryNames(entries []Entry) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name)
	}
	return names
}
