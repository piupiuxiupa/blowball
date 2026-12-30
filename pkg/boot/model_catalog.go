package boot

import (
	"context"
	"fmt"
	"strings"

	"go.uber.org/zap"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/modelcatalog"
)

type modelCatalogLoader interface {
	LoadModelCatalog(context.Context) (modelcatalog.Snapshot, error)
}

type modelCatalogPublisher interface {
	PublishModelCatalog(context.Context, modelcatalog.Snapshot) error
}

// initModelCatalog is the startup fence for model consumers. Runtime assignment
// is deliberately last: a failed read, cross-check, or Redis SET leaves the
// process without a ready snapshot.
func initModelCatalog(ctx context.Context, rt *Runtime, loader modelCatalogLoader, publisher modelCatalogPublisher) error {
	snapshot, err := loader.LoadModelCatalog(ctx)
	if err != nil {
		return fmt.Errorf("load model catalog snapshot: %w", err)
	}
	if err := validateModelCatalogSnapshot(rt.Cfg, config.Role(rt.Role), snapshot); err != nil {
		return fmt.Errorf("validate model catalog snapshot: %w", err)
	}
	if err := publisher.PublishModelCatalog(ctx, snapshot); err != nil {
		return fmt.Errorf("publish startup model catalog: %w", err)
	}
	rt.ModelCatalog = snapshot
	rt.Log.Info("model catalog snapshot ready",
		zap.Int("entries", len(snapshot.Entries)),
		zap.String("default_model", snapshot.DefaultModel),
		zap.String("default_reasoning_effort", snapshot.DefaultReasoningEffort),
		zap.String("title_model", snapshot.TitleModel))
	return nil
}

// validateModelCatalogSnapshot performs the checks that need both YAML and the
// validated MySQL snapshot. Config.Parse retains the pure-YAML schema-flag
// consistency check; this function owns all catalog/default-effort crossings.
func validateModelCatalogSnapshot(cfg *config.Config, role config.Role, snapshot modelcatalog.Snapshot) error {
	if model, effort, conflict := conflictingThinkingDefault(snapshot); conflict {
		suffix := reasoningDefaultConflictSuffix(snapshot, model, effort)
		if cfg.OpenAI.AnyOutputSchema {
			return fmt.Errorf("openai.any_output_schema conflicts with %s (structured output and reasoning are mutually exclusive)", suffix)
		}
		if role == config.RoleAgent {
			for _, agent := range []struct {
				name   string
				schema string
			}{
				{name: "confucius", schema: cfg.Agents.Confucius.OutputSchema},
				{name: "subagent", schema: cfg.Agents.Subagent.OutputSchema},
			} {
				if strings.TrimSpace(agent.schema) != "" {
					return fmt.Errorf("agents.%s.output_schema conflicts with %s (structured output and reasoning are mutually exclusive)", agent.name, suffix)
				}
			}
		}
	}
	if role != config.RoleAgent {
		return nil
	}

	if view := cfg.Tools.Xizhi.ViewImage; view.Enabled {
		name := strings.TrimSpace(view.Model)
		if name == "" {
			return fmt.Errorf("tools.xizhi.view_image.model is required when enabled and must reference model_catalog_entries")
		}
		if _, ok := snapshot.FindEntry(name); !ok {
			return fmt.Errorf("tools.xizhi.view_image.model %q is not present in model_catalog_entries startup snapshot", name)
		}
	}
	if digest := cfg.Tools.Webfetch.Digest; digest.Enabled {
		if name := strings.TrimSpace(digest.Model); name != "" {
			if _, ok := snapshot.FindEntry(name); !ok {
				return fmt.Errorf("tools.webfetch.digest.model %q is not present in model_catalog_entries startup snapshot", name)
			}
		}
	}
	return nil
}

// conflictingThinkingDefault reports the first thinking catalog entry whose
// effective default reasoning effort is not none. Structured output cannot be
// combined with such a default because a parameter-less turn would necessarily
// resolve to a reasoning call.
func conflictingThinkingDefault(snapshot modelcatalog.Snapshot) (string, string, bool) {
	for _, entry := range snapshot.Entries {
		if !entry.Thinking || entry.DefaultReasoningEffort == nil {
			continue
		}
		if effort := *entry.DefaultReasoningEffort; effort != "none" {
			return entry.Name, effort, true
		}
	}
	return "", "", false
}

func reasoningDefaultConflictSuffix(snapshot modelcatalog.Snapshot, model, effort string) string {
	if snapshot.DefaultReasoningEffort != "none" {
		return fmt.Sprintf("model %q effective default_reasoning_effort %q (model_catalog_settings.default_reasoning_effort %q)", model, effort, snapshot.DefaultReasoningEffort)
	}
	return fmt.Sprintf("model %q effective default_reasoning_effort %q (model_catalog_entries.default_reasoning_effort)", model, effort)
}
