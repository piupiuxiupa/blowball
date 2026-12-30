package modelselect

import (
	"slices"
	"strconv"
	"strings"

	"github.com/lush/blowball/pkg/agent"
	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/modelcatalog"
	"go.uber.org/zap"
)

// Config carries the deployment's model-catalog state into the
// streaming handler (per-request-model-selection, dual-axis form of
// model-effort-v2): it resolves every chat request's `model`/`reasoning_effort`
// pair into the turn's (model, effort) — always, since the catalog is
// mandatory — and fixes the per-turn compaction threshold and the model name
// recorded in run meta and turn_usage. Build it with NewConfig
// at wiring time; the zero value carries no catalog and rejects every request
// (resolution cannot find the default entry), which only hand-built tests can
// produce.
type Config struct {
	// Catalog is the fixed startup snapshot's ordered entry list.
	Catalog []modelcatalog.Entry
	// Default is the default model name (snapshot default / ordered first
	// entry) — the model axis's fallback.
	Default string
	// DefaultEffort is the deployment-level default reasoning effort
	// (snapshot default effort, normalized to "none" when unset) —
	// the effort axis's fallback.
	DefaultEffort string
	// AnyOutputSchema includes the shared API/Agent validation flag and any
	// private agent output_schema (also supporting hand-built configs). A
	// turn resolving to effort != none conflicts with structured output
	// (reasoning models do not support it) and is rejected with 400 rather
	// than silently degrading — the runtime twin of the config-level
	// default-effort × output_schema load check.
	AnyOutputSchema bool
}

// NewConfig derives resolver state from the fixed startup snapshot and the
// shared structured-output flag. It never reads YAML, MySQL, Redis, or a gateway.
func NewConfig(snapshot modelcatalog.Snapshot, anyOutputSchema bool) Config {
	defaultEffort := strings.TrimSpace(snapshot.DefaultReasoningEffort)
	if defaultEffort == "" {
		defaultEffort = "none"
	}
	return Config{
		Catalog:         snapshot.Entries,
		Default:         snapshot.DefaultModel,
		DefaultEffort:   defaultEffort,
		AnyOutputSchema: anyOutputSchema,
	}
}

// Selection is the resolution result of one chat request's model
// parameters (model-effort-v2's two independent axes). It is ALWAYS fully
// resolved — there is no "parameters absent" zero state anymore; a
// parameter-less request resolves to the default entry + deployment default
// effort.
type Selection struct {
	// Model is the resolved catalog entry's name (request `model` or the
	// default entry).
	Model string
	// Thinking is the resolved entry's wire-family marker (a copy of
	// entry.Thinking): true → every LLM call of the turn sends
	// reasoning_effort (literal none included) plus max_completion_tokens;
	// false → no reasoning_effort, max_tokens.
	Thinking bool
	// Vision is the resolved entry's image-capability marker (a copy of
	// entry.Vision, add-image-attachments): a request carrying attachment ids
	// that resolves here is rejected with 400 MODEL_NOT_VISION when false.
	Vision bool
	// Effort is the effective effort level: for thinking entries the
	// explicit request value, else the model-level default, else the
	// deployment default, always within the entry's supported set; clamped to
	// "none" on non-thinking entries.
	Effort string
	// MaxContextTokens is the resolved entry's context window (the turn's
	// compaction threshold).
	MaxContextTokens int
	// MaxCompletionTokens is the resolved entry's output-token quota
	// (per-model-completion-budget): shared by every LLM call of the turn's
	// three agents (wrap-up rounds included).
	MaxCompletionTokens int
	// LengthContinue is the resolved entry's finish_reason=length
	// continuation policy: zero when the entry does not configure the
	// sub-block (continuation off for that model).
	LengthContinue modelcatalog.LengthContinue
}

// Override renders the selection as the agent-layer turn config. The value is
// always non-zero — Build injects it into every agent of the turn.
func (s Selection) Override() agent.ModelOverride {
	return agent.ModelOverride{
		Model:               s.Model,
		Thinking:            s.Thinking,
		ReasoningEffort:     s.Effort,
		MaxContextTokens:    s.MaxContextTokens,
		MaxCompletionTokens: s.MaxCompletionTokens,
		LengthContinue:      s.LengthContinue,
	}
}

// Resolve applies per-request model selection to one chat request:
//
//	model  = request.model || default catalog entry
//	effort = request.reasoning_effort
//	         || entry model-level default
//	         || deployment default
//
//	model    unknown to the catalog                 → 400 INVALID_MODEL
//	effort   outside none|low|medium|high|xhigh|max → 400 INVALID_EFFORT
//	thinking entry effort outside its supported set → 400 INVALID_EFFORT
//	non-thinking explicit effort != none            → 400 INVALID_EFFORT
//	non-thinking deployment/model default != none   → clamped to none + WARN
//	any output_schema agent + resolved effort != none → 400 INVALID_EFFORT
//
// The returned error code/message are empty on success.
func Resolve(msc Config, model, effort string) (Selection, string, string) {
	model = strings.TrimSpace(model)
	effort = strings.TrimSpace(effort)

	// Model axis: the named model, or the default entry when the request
	// carried none.
	name := model
	if name == "" {
		name = msc.Default
	}
	entry, ok := FindEntry(msc.Catalog, name)
	if !ok {
		return Selection{}, "INVALID_MODEL", "unknown model " + strconv.Quote(name) + ": not in model_catalog_entries startup snapshot"
	}

	// Effort axis: explicit request > model-level default > deployment
	// default, constrained by the entry's thinking capability and supported
	// set. An explicit unsupported value on a thinking entry is a client
	// error (never silently downgraded). On a non-thinking entry an explicit
	// non-none value is rejected; a default landing there is a config-level
	// mismatch — clamp it to none and WARN so the turn still runs.
	effective := effort
	if entry.Thinking {
		if effective == "" {
			if entry.DefaultReasoningEffort != nil && *entry.DefaultReasoningEffort != "" {
				effective = *entry.DefaultReasoningEffort
			} else {
				effective = msc.DefaultEffort
			}
		}
		if !modelcatalog.IsValidReasoningEffort(effective) {
			return Selection{}, "INVALID_EFFORT", "invalid reasoning_effort " + strconv.Quote(effective) + " (must be none, low, medium, high, xhigh or max)"
		}
		if !slices.Contains(entry.ReasoningEfforts, effective) {
			return Selection{}, "INVALID_EFFORT", "model " + strconv.Quote(entry.Name) + " does not support reasoning_effort " + strconv.Quote(effective)
		}
	} else {
		if effective == "" {
			effective = msc.DefaultEffort
			if !modelcatalog.IsValidReasoningEffort(effective) {
				return Selection{}, "INVALID_EFFORT", "invalid reasoning_effort " + strconv.Quote(effective) + " (must be none, low, medium, high, xhigh or max)"
			}
			if effective != "none" {
				logger.L().Warn("default reasoning_effort clamped to none on a non-thinking catalog entry",
					zap.String("op", "handler.resolve_model_selection"),
					zap.String("model", entry.Name),
					zap.String("default_reasoning_effort", msc.DefaultEffort))
				effective = "none"
			}
		} else {
			if !modelcatalog.IsValidReasoningEffort(effective) {
				return Selection{}, "INVALID_EFFORT", "invalid reasoning_effort " + strconv.Quote(effective) + " (must be none, low, medium, high, xhigh or max)"
			}
			if effective != "none" {
				return Selection{}, "INVALID_EFFORT", "model " + strconv.Quote(entry.Name) + " does not support reasoning; only reasoning_effort none is allowed"
			}
		}
	}

	// Structured-output conflict: an output_schema agent cannot run a
	// reasoning turn (config-level gate); fail fast instead of degrading.
	if msc.AnyOutputSchema && effective != "none" {
		return Selection{}, "INVALID_EFFORT", "reasoning_effort " + strconv.Quote(effective) + " conflicts with a configured agent output_schema (reasoning models do not support structured output)"
	}

	return Selection{
		Model:               entry.Name,
		Thinking:            entry.Thinking,
		Vision:              entry.Vision,
		Effort:              effective,
		MaxContextTokens:    entry.MaxContextTokens,
		MaxCompletionTokens: entry.MaxCompletionTokens,
		LengthContinue:      entry.LengthContinue,
	}, "", ""
}

// FindEntry resolves a name against the catalog.
func FindEntry(catalog []modelcatalog.Entry, name string) (modelcatalog.Entry, bool) {
	for _, e := range catalog {
		if e.Name == name {
			return e, true
		}
	}
	return modelcatalog.Entry{}, false
}
