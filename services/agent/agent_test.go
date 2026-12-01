package agentserver

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lush/blowball/pkg/boot"
	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/model"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/modelcatalog/modelcatalogtest"
	"github.com/lush/blowball/pkg/store/mysql"
)

func TestScheduledTurnServicesUseScheduledTableGroup(t *testing.T) {
	snapshot := modelcatalogtest.New(t, []modelcatalog.Entry{
		{Name: "test-model", Display: "Test Model", MaxContextTokens: 128000, MaxCompletionTokens: 4096},
	}, modelcatalog.Settings{TitleModel: "title-model"})
	rt := &boot.Runtime{Cfg: &config.Config{}, MySQLStore: &mysql.Store{}, ModelCatalog: snapshot}
	services := newScheduledTurnServices(rt, nil, snapshot.TitleModel, 128000)

	require.NotNil(t, services.Sessions)
	require.NotNil(t, services.Messages)
	require.NotNil(t, services.Titles)
	require.NotNil(t, services.Compaction)
	require.NotNil(t, services.Snapshots)
	assert.Equal(t, 128000, services.Compaction.FallbackMaxContext())

	snapshots, ok := services.Snapshots.(*mysql.SessionStore)
	require.True(t, ok)
	assert.Equal(t, model.SessionSourceScheduled, snapshots.Source())
}
