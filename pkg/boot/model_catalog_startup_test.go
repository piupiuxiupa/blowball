package boot

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/modelcatalog/modelcatalogtest"
)

func TestInitModelCatalogSuccessOrderAndLocalValue(t *testing.T) {
	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{{
		Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100,
		BaseURL: "https://startup.models.test/v1", APIKey: "sk-model-startup-secret",
	}}, modelcatalog.Settings{})
	calls := []string{}
	loader := &fakeCatalogLoader{snapshot: snapshot, calls: &calls}
	publisher := &fakeCatalogPublisher{publishedExternally: true, calls: &calls}
	core, logs := observer.New(zap.InfoLevel)
	rt := &Runtime{
		Cfg: &config.Config{
			OpenAI: config.OpenAIConfig{APIKey: "sk-global-secret"},
			MySQL:  config.MySQLConfig{DSN: "root:dsn-secret@tcp(10.0.0.8:3306)/private_db"},
		},
		Role: string(config.RoleAgent),
		Log:  zap.New(core),
	}

	require.NoError(t, initModelCatalog(t.Context(), rt, loader, publisher))
	assert.Equal(t, []string{"load", "publish"}, calls)
	assert.Equal(t, snapshot, publisher.snapshot)
	assert.Equal(t, snapshot, rt.ModelCatalog)
	assert.Equal(t, "external-redis-value", publisher.externalValue)

	for _, entry := range logs.All() {
		assert.NotContains(t, entry.Message, "sk-global-secret")
		assert.NotContains(t, entry.Message, "sk-model-startup-secret")
		assert.NotContains(t, entry.Message, "dsn-secret")
		for _, field := range entry.Context {
			assert.NotContains(t, field.String, "sk-global-secret")
			assert.NotContains(t, field.String, "sk-model-startup-secret")
			assert.NotContains(t, field.String, "dsn-secret")
		}
	}
}

func TestInitModelCatalogFailuresDoNotBecomeReady(t *testing.T) {
	valid := modelcatalogtest.Snapshot(t)
	high := modelcatalogtest.New(t, []modelcatalog.Entry{{
		Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100, Thinking: true, ReasoningEfforts: modelcatalog.AllReasoningEfforts(),
	}}, modelcatalog.Settings{DefaultReasoningEffort: "high"})
	_, halfConnectionErr := modelcatalog.NewSnapshot([]modelcatalog.Entry{{
		Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100, APIKey: "sk-half-secret",
	}}, modelcatalog.Settings{})
	require.Error(t, halfConnectionErr)
	_, invalidProtocolErr := modelcatalog.NewSnapshot([]modelcatalog.Entry{{
		Name: "model", Display: "Model", MaxContextTokens: 1000, MaxCompletionTokens: 100, Protocol: "anthropic",
	}}, modelcatalog.Settings{})
	require.Error(t, invalidProtocolErr)
	tests := []struct {
		name          string
		snapshot      modelcatalog.Snapshot
		loadErr       error
		publishErr    error
		anySchema     bool
		wantPublisher bool
		wantErr       string
	}{
		{name: "database read", snapshot: valid, loadErr: errors.New("read failed"), wantErr: "read failed"},
		{name: "invalid half-configured connection", snapshot: valid, loadErr: halfConnectionErr, wantErr: "base_url"},
		{name: "invalid protocol", snapshot: valid, loadErr: invalidProtocolErr, wantErr: "protocol"},
		{name: "role cross validation", snapshot: high, anySchema: true, wantErr: "any_output_schema"},
		{name: "redis publication", snapshot: valid, publishErr: errors.New("set failed"), wantPublisher: true, wantErr: "set failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			loader := &fakeCatalogLoader{snapshot: tt.snapshot, err: tt.loadErr}
			publisher := &fakeCatalogPublisher{err: tt.publishErr}
			rt := &Runtime{
				Cfg:  &config.Config{OpenAI: config.OpenAIConfig{AnyOutputSchema: tt.anySchema}},
				Role: string(config.RoleAPI),
				Log:  zap.NewNop(),
			}
			err := initModelCatalog(t.Context(), rt, loader, publisher)
			require.Error(t, err)
			assert.ErrorContains(t, err, tt.wantErr)
			assert.Equal(t, tt.wantPublisher, publisher.called)
			assert.Equal(t, modelcatalog.Snapshot{}, rt.ModelCatalog)
		})
	}
}

type fakeCatalogLoader struct {
	snapshot modelcatalog.Snapshot
	err      error
	called   bool
	calls    *[]string
}

func (f *fakeCatalogLoader) LoadModelCatalog(context.Context) (modelcatalog.Snapshot, error) {
	f.called = true
	if f.calls != nil {
		*f.calls = append(*f.calls, "load")
	}
	return f.snapshot, f.err
}

type fakeCatalogPublisher struct {
	snapshot            modelcatalog.Snapshot
	err                 error
	called              bool
	publishedExternally bool
	externalValue       string
	calls               *[]string
}

func (f *fakeCatalogPublisher) PublishModelCatalog(_ context.Context, snapshot modelcatalog.Snapshot) error {
	f.called = true
	if f.calls != nil {
		*f.calls = append(*f.calls, "publish")
	}
	if f.err != nil {
		return f.err
	}
	f.snapshot = snapshot
	if f.publishedExternally {
		f.externalValue = "external-redis-value"
	}
	return nil
}
