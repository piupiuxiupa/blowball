package redis

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/modelcatalog/modelcatalogtest"
)

func TestPublishModelCatalogOverwritesWithoutTTL(t *testing.T) {
	store, mr := newTestStore(t, time.Hour)
	ctx := t.Context()
	require.NoError(t, store.client.Set(ctx, ModelCatalogSnapshotKey,
		`{"entries":[{"name":"old"}],"default_model":"old","api_key":"sk-secret","dsn":"root:super-secret@tcp/db"}`, time.Minute).Err())

	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{{
		Name:                "gpt-5",
		Display:             "GPT 5",
		BaseURL:             "https://snapshot.models.test/v1",
		APIKey:              "sk-model-snapshot-secret",
		Protocol:            modelcatalog.ProtocolResponses,
		MaxContextTokens:    400000,
		MaxCompletionTokens: 16384,
		Thinking:            true,
		Vision:              true,
		ReasoningEfforts:    modelcatalog.AllReasoningEfforts(),
		LengthContinue:      modelcatalog.LengthContinue{ExpandStep: 4096, MaxRetries: 2},
		SortOrder:           7,
	}}, modelcatalog.Settings{
		DefaultModel:           "gpt-5",
		DefaultReasoningEffort: "low",
		TitleModel:             "title-only",
	})
	require.NoError(t, store.PublishModelCatalog(ctx, snapshot))

	ttl, err := store.client.TTL(ctx, ModelCatalogSnapshotKey).Result()
	require.NoError(t, err)
	assert.Equal(t, time.Duration(-1), ttl)
	payload, err := mr.Get(ModelCatalogSnapshotKey)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"entries":[{
			"name":"gpt-5",
			"display":"GPT 5",
			"max_context_tokens":400000,
			"max_completion_tokens":16384,
			"thinking":true,
			"vision":true,
			"reasoning_efforts":["none","low","medium","high","xhigh","max"],
			"default_reasoning_effort":"low",
			"length_continue":{"expand_step":4096,"max_retries":2},
			"sort_order":7
		}],
		"default_model":"gpt-5",
		"default_reasoning_effort":"low",
		"title_model":"title-only"
	}`, payload)
	assert.NotContains(t, payload, "api_key")
	assert.NotContains(t, payload, "base_url")
	assert.NotContains(t, payload, "protocol")
	assert.NotContains(t, payload, modelcatalog.ProtocolResponses)
	assert.NotContains(t, payload, "https://snapshot.models.test/v1")
	assert.NotContains(t, payload, "sk-model-snapshot-secret")
	assert.NotContains(t, payload, "password")
	assert.NotContains(t, payload, "dsn")
	assert.NotContains(t, payload, "sk-secret")
	assert.NotContains(t, payload, "super-secret")
}

func TestPublishModelCatalogSetErrorPropagatesAndPreservesOldValue(t *testing.T) {
	store, mr := newTestStore(t, time.Hour)
	ctx := t.Context()
	require.NoError(t, mr.Set(ModelCatalogSnapshotKey, "previous-generation"))
	mr.SetError("MASTERDOWN catalog writes unavailable")

	err := store.PublishModelCatalog(ctx, modelcatalogtest.Snapshot(t))
	require.Error(t, err)
	assert.ErrorContains(t, err, "publish model catalog")
	assert.ErrorContains(t, err, "MASTERDOWN")

	mr.SetError("")
	payload, getErr := mr.Get(ModelCatalogSnapshotKey)
	require.NoError(t, getErr)
	assert.Equal(t, "previous-generation", payload)
}
