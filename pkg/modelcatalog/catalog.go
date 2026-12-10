// Package modelcatalog defines the validated, process-local model snapshot.
// It is deliberately independent of YAML, MySQL, Redis, and gateway clients.
package modelcatalog

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrInvalidSnapshot marks a catalog or settings validation failure.
var ErrInvalidSnapshot = errors.New("model catalog: invalid snapshot")

const (
	// ProtocolChatCompletions selects the OpenAI Chat Completions wire protocol.
	ProtocolChatCompletions = "chat_completions"
	// ProtocolResponses selects the OpenAI Responses wire protocol.
	ProtocolResponses = "responses"
)

// LengthContinue configures finish_reason=length continuation for one entry.
// Both zero fields disable continuation. When either field is non-zero, a zero
// sibling receives its documented default during snapshot construction.
type LengthContinue struct {
	ExpandStep int `json:"expand_step"`
	MaxRetries int `json:"max_retries"`
}

// Enabled reports whether continuation is enabled for the entry.
func (l LengthContinue) Enabled() bool {
	return l.ExpandStep != 0 || l.MaxRetries != 0
}

// Resolve returns the effective continuation pair, or zeros when disabled.
func (l LengthContinue) Resolve() (expandStep, maxRetries int) {
	if !l.Enabled() {
		return 0, 0
	}
	if l.ExpandStep == 0 {
		l.ExpandStep = 8192
	}
	if l.MaxRetries == 0 {
		l.MaxRetries = 3
	}
	return l.ExpandStep, l.MaxRetries
}

// Entry is one selectable gateway model. BaseURL and APIKey form an optional
// per-model connection and are deliberately excluded from published JSON.
// Protocol is an optional operational override; empty inherits the Agent default.
// SortOrder is operational metadata and is not part of the public /models response.
type Entry struct {
	Name                string         `json:"name"`
	Display             string         `json:"display"`
	BaseURL             string         `json:"-"`
	APIKey              string         `json:"-"`
	Protocol            string         `json:"-"`
	MaxContextTokens    int            `json:"max_context_tokens"`
	MaxCompletionTokens int            `json:"max_completion_tokens"`
	Thinking            bool           `json:"thinking"`
	Vision              bool           `json:"vision"`
	LengthContinue      LengthContinue `json:"length_continue"`
	SortOrder           int            `json:"sort_order"`
}

// Settings contains the raw singleton settings loaded from MySQL. Empty values
// are resolved by NewSnapshot.
type Settings struct {
	DefaultModel           string `json:"default_model"`
	DefaultReasoningEffort string `json:"default_reasoning_effort"`
	TitleModel             string `json:"title_model"`
}

// Snapshot is one fully validated, immutable-by-convention model generation.
// Entries is ordered by sort_order,name; the three settings fields are resolved
// rather than raw database values. Callers must not mutate Entries.
type Snapshot struct {
	Entries                []Entry `json:"entries"`
	DefaultModel           string  `json:"default_model"`
	DefaultReasoningEffort string  `json:"default_reasoning_effort"`
	TitleModel             string  `json:"title_model"`
}

// NewSnapshot validates and copies entries, applies stable ordering and default
// settings, and normalizes enabled continuation blocks.
func NewSnapshot(entries []Entry, settings Settings) (Snapshot, error) {
	if len(entries) == 0 {
		return Snapshot{}, fmt.Errorf("%w: model_catalog_entries must contain at least one entry", ErrInvalidSnapshot)
	}

	ordered := slices.Clone(entries)
	seen := make(map[string]struct{}, len(ordered))
	for i, entry := range ordered {
		if strings.TrimSpace(entry.Name) == "" {
			return Snapshot{}, fmt.Errorf("%w: model_catalog_entries[%d].name must be non-empty", ErrInvalidSnapshot, i)
		}
		if _, duplicate := seen[entry.Name]; duplicate {
			return Snapshot{}, fmt.Errorf("%w: model_catalog_entries[%d].name is a duplicate of %q", ErrInvalidSnapshot, i, entry.Name)
		}
		seen[entry.Name] = struct{}{}
		if strings.TrimSpace(entry.Display) == "" {
			return Snapshot{}, fmt.Errorf("%w: model_catalog_entries[%d].display for %q must be non-empty", ErrInvalidSnapshot, i, entry.Name)
		}
		baseURL := strings.TrimSpace(entry.BaseURL)
		apiKey := strings.TrimSpace(entry.APIKey)
		if baseURL == "" && apiKey != "" {
			return Snapshot{}, fmt.Errorf("%w: model_catalog_entries[%d].base_url for %q must be non-empty when api_key is configured", ErrInvalidSnapshot, i, entry.Name)
		}
		if apiKey == "" && baseURL != "" {
			return Snapshot{}, fmt.Errorf("%w: model_catalog_entries[%d].api_key for %q must be non-empty when base_url is configured", ErrInvalidSnapshot, i, entry.Name)
		}
		ordered[i].BaseURL = baseURL
		ordered[i].APIKey = apiKey
		protocol := strings.TrimSpace(entry.Protocol)
		switch protocol {
		case "", ProtocolChatCompletions, ProtocolResponses:
		default:
			return Snapshot{}, fmt.Errorf("%w: model_catalog_entries[%d].protocol for %q must be chat_completions or responses", ErrInvalidSnapshot, i, entry.Name)
		}
		ordered[i].Protocol = protocol
		if entry.MaxContextTokens <= 0 {
			return Snapshot{}, fmt.Errorf("%w: model_catalog_entries[%d].max_context_tokens for %q must be positive", ErrInvalidSnapshot, i, entry.Name)
		}
		if entry.MaxCompletionTokens <= 0 {
			return Snapshot{}, fmt.Errorf("%w: model_catalog_entries[%d].max_completion_tokens for %q must be positive", ErrInvalidSnapshot, i, entry.Name)
		}
		if entry.LengthContinue.ExpandStep < 0 || entry.LengthContinue.MaxRetries < 0 {
			return Snapshot{}, fmt.Errorf("%w: model_catalog_entries[%d].length_continue for %q must be non-negative", ErrInvalidSnapshot, i, entry.Name)
		}
		ordered[i].LengthContinue.ExpandStep, ordered[i].LengthContinue.MaxRetries = entry.LengthContinue.Resolve()
	}

	slices.SortFunc(ordered, func(a, b Entry) int {
		if byOrder := cmp.Compare(a.SortOrder, b.SortOrder); byOrder != 0 {
			return byOrder
		}
		return strings.Compare(a.Name, b.Name)
	})

	defaultModel := settings.DefaultModel
	if defaultModel == "" {
		defaultModel = ordered[0].Name
	}
	if _, exists := seen[defaultModel]; !exists {
		return Snapshot{}, fmt.Errorf("%w: model_catalog_settings.default_model %q is not a catalog entry", ErrInvalidSnapshot, defaultModel)
	}
	defaultEffort := settings.DefaultReasoningEffort
	if strings.TrimSpace(defaultEffort) == "" {
		defaultEffort = "none"
	}
	if !validEfforts[defaultEffort] {
		return Snapshot{}, fmt.Errorf("%w: model_catalog_settings.default_reasoning_effort %q must be none, low, medium, high, xhigh or max", ErrInvalidSnapshot, defaultEffort)
	}
	titleModel := settings.TitleModel
	if strings.TrimSpace(titleModel) == "" {
		titleModel = defaultModel
	}

	return Snapshot{
		Entries:                ordered,
		DefaultModel:           defaultModel,
		DefaultReasoningEffort: defaultEffort,
		TitleModel:             titleModel,
	}, nil
}

// FindEntry returns a copy of the named catalog entry.
func (s Snapshot) FindEntry(name string) (Entry, bool) {
	for _, entry := range s.Entries {
		if entry.Name == name {
			return entry, true
		}
	}
	return Entry{}, false
}

var validEfforts = map[string]bool{
	"none":   true,
	"low":    true,
	"medium": true,
	"high":   true,
	"xhigh":  true,
	"max":    true,
}
