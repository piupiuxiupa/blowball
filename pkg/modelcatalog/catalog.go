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
//
// ReasoningEfforts lists the effort values a thinking model supports in
// canonical order; non-thinking models always carry an empty slice.
// DefaultReasoningEffort is the effective model default: non-nil for thinking
// models (model-level default, else the deployment default) and nil (JSON null)
// for non-thinking models. Before NewSnapshot validates an entry it treats a
// non-nil pointer as the raw optional model-level default.
type Entry struct {
	Name                   string         `json:"name"`
	Display                string         `json:"display"`
	BaseURL                string         `json:"-"`
	APIKey                 string         `json:"-"`
	Protocol               string         `json:"-"`
	MaxContextTokens       int            `json:"max_context_tokens"`
	MaxCompletionTokens    int            `json:"max_completion_tokens"`
	Thinking               bool           `json:"thinking"`
	Vision                 bool           `json:"vision"`
	ReasoningEfforts       []string       `json:"reasoning_efforts"`
	DefaultReasoningEffort *string        `json:"default_reasoning_effort"`
	LengthContinue         LengthContinue `json:"length_continue"`
	SortOrder              int            `json:"sort_order"`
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

	defaultEffort := settings.DefaultReasoningEffort
	if strings.TrimSpace(defaultEffort) == "" {
		defaultEffort = "none"
	}
	if !validEfforts[defaultEffort] {
		return Snapshot{}, fmt.Errorf("%w: model_catalog_settings.default_reasoning_effort %q must be none, low, medium, high, xhigh or max", ErrInvalidSnapshot, defaultEffort)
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

		modelDefault := normalizeOptionalEffort(entry.DefaultReasoningEffort)
		if entry.Thinking {
			if len(entry.ReasoningEfforts) == 0 {
				return Snapshot{}, fmt.Errorf("%w: model_catalog_entries[%d].reasoning_efforts for %q must be non-empty when thinking is true", ErrInvalidSnapshot, i, entry.Name)
			}
			supported := make(map[string]bool, len(entry.ReasoningEfforts))
			for _, effort := range entry.ReasoningEfforts {
				if !validEfforts[effort] {
					return Snapshot{}, fmt.Errorf("%w: model_catalog_entries[%d].reasoning_efforts for %q contains invalid effort %q (must be none, low, medium, high, xhigh or max)", ErrInvalidSnapshot, i, entry.Name, effort)
				}
				if supported[effort] {
					return Snapshot{}, fmt.Errorf("%w: model_catalog_entries[%d].reasoning_efforts for %q contains duplicate effort %q", ErrInvalidSnapshot, i, entry.Name, effort)
				}
				supported[effort] = true
			}
			normalized := make([]string, 0, len(supported))
			for _, effort := range reasoningEffortOrder {
				if supported[effort] {
					normalized = append(normalized, effort)
				}
			}
			effective := defaultEffort
			if modelDefault != nil {
				if !validEfforts[*modelDefault] {
					return Snapshot{}, fmt.Errorf("%w: model_catalog_entries[%d].default_reasoning_effort for %q must be none, low, medium, high, xhigh or max", ErrInvalidSnapshot, i, entry.Name)
				}
				if !supported[*modelDefault] {
					return Snapshot{}, fmt.Errorf("%w: model_catalog_entries[%d].default_reasoning_effort %q for %q is not in its reasoning_efforts", ErrInvalidSnapshot, i, *modelDefault, entry.Name)
				}
				effective = *modelDefault
			} else if !supported[effective] {
				return Snapshot{}, fmt.Errorf("%w: effective default_reasoning_effort %q for %q is not in its reasoning_efforts", ErrInvalidSnapshot, effective, entry.Name)
			}
			ordered[i].ReasoningEfforts = normalized
			value := effective
			ordered[i].DefaultReasoningEffort = &value
		} else {
			if len(entry.ReasoningEfforts) != 0 {
				return Snapshot{}, fmt.Errorf("%w: model_catalog_entries[%d].reasoning_efforts for %q must be empty when thinking is false", ErrInvalidSnapshot, i, entry.Name)
			}
			if modelDefault != nil {
				return Snapshot{}, fmt.Errorf("%w: model_catalog_entries[%d].default_reasoning_effort for %q must be empty when thinking is false", ErrInvalidSnapshot, i, entry.Name)
			}
			ordered[i].ReasoningEfforts = []string{}
			ordered[i].DefaultReasoningEffort = nil
		}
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

// reasoningEffortOrder is the closed set of reasoning-effort values in
// canonical order.
var reasoningEffortOrder = [...]string{"none", "low", "medium", "high", "xhigh", "max"}

var validEfforts = func() map[string]bool {
	valid := make(map[string]bool, len(reasoningEffortOrder))
	for _, effort := range reasoningEffortOrder {
		valid[effort] = true
	}
	return valid
}()

// AllReasoningEfforts returns a copy of the closed effort set in canonical
// order.
func AllReasoningEfforts() []string {
	return slices.Clone(reasoningEffortOrder[:])
}

// IsValidReasoningEffort reports whether value is in the closed effort set.
func IsValidReasoningEffort(value string) bool {
	return validEfforts[value]
}

func normalizeOptionalEffort(value *string) *string {
	if value == nil || *value == "" {
		return nil
	}
	return value
}
