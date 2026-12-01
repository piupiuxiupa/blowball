package config

import (
	"fmt"
	"testing"
	"time"
)

func TestViewImageConfig_ResolveDefaults(t *testing.T) {
	got := ViewImageConfig{
		MaxImageBytes:   -1,
		MaxOutputTokens: -1,
		Timeout:         -time.Second,
	}.Resolve()
	if got.MaxImageBytes != DefaultViewImageMaxImageBytes ||
		got.MaxOutputTokens != DefaultViewImageMaxOutputToken ||
		got.Timeout != DefaultViewImageTimeout {
		t.Fatalf("Resolve() = %+v, want all documented defaults", got)
	}
}

func TestViewImageConfig_ResolveKeepsExplicitValues(t *testing.T) {
	got := ViewImageConfig{
		MaxImageBytes:   4096,
		MaxOutputTokens: 512,
		Timeout:         5 * time.Second,
	}.Resolve()
	if got.MaxImageBytes != 4096 || got.MaxOutputTokens != 512 || got.Timeout != 5*time.Second {
		t.Fatalf("Resolve() = %+v, want explicit values preserved", got)
	}
}

func TestLoad_ViewImageDefersModelReferencesToSnapshotValidation(t *testing.T) {
	for _, tt := range []struct {
		name  string
		block string
	}{
		{name: "enabled without model", block: "      enabled: true\n"},
		{name: "enabled with unknown model", block: "      enabled: true\n      model: missing-model\n"},
		{name: "disabled with unknown model", block: "      enabled: false\n      model: missing-model\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			yaml := fmt.Sprintf(validBaseYAML, "") + "\ntools:\n  xizhi:\n    view_image:\n" + tt.block
			if _, err := Load(writeTempYAML(t, yaml), RoleAgent); err != nil {
				t.Fatalf("config load must defer catalog reference validation: %v", err)
			}
		})
	}
}
