package config

import (
	"fmt"
	"testing"
	"time"
)

func TestWebfetchDigestConfig_ResolveDefaults(t *testing.T) {
	got := WebfetchDigestConfig{
		ThresholdBytes:     -1,
		SingleShotMaxBytes: -1,
		ChunkBytes:         -1,
		MaxChunks:          -1,
		Concurrency:        -1,
		Timeout:            -time.Second,
		ChunkOutputTokens:  -1,
		FinalOutputTokens:  -1,
	}.Resolve()

	if got.ThresholdBytes != DefaultWebfetchDigestThresholdBytes ||
		got.SingleShotMaxBytes != DefaultWebfetchDigestSingleShotMaxBytes ||
		got.ChunkBytes != DefaultWebfetchDigestChunkBytes ||
		got.MaxChunks != DefaultWebfetchDigestMaxChunks ||
		got.Concurrency != DefaultWebfetchDigestConcurrency ||
		got.Timeout != DefaultWebfetchDigestTimeout ||
		got.ChunkOutputTokens != DefaultWebfetchDigestChunkTokens ||
		got.FinalOutputTokens != DefaultWebfetchDigestFinalTokens {
		t.Fatalf("Resolve() = %+v, want all documented defaults", got)
	}
}

func TestWebfetchDigestConfig_ResolveKeepsSingleShotAboveThreshold(t *testing.T) {
	got := WebfetchDigestConfig{ThresholdBytes: 300 << 10}.Resolve()
	if got.SingleShotMaxBytes <= got.ThresholdBytes {
		t.Fatalf("SingleShotMaxBytes = %d, want > ThresholdBytes %d", got.SingleShotMaxBytes, got.ThresholdBytes)
	}
}

func TestLoad_WebfetchDigestDefersModelReferencesToSnapshotValidation(t *testing.T) {
	yaml := fmt.Sprintf(validBaseYAML, "") + `
tools:
  webfetch:
    enabled: true
    digest:
      enabled: true
      model: missing-model
`
	if _, err := Load(writeTempYAML(t, yaml), RoleAgent); err != nil {
		t.Fatalf("config load must defer catalog reference validation: %v", err)
	}
}
