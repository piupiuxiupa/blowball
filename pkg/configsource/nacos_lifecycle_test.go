package configsource

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lush/blowball/pkg/configsource/configsourcetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestLoadNacosClosesInFlightReconnect(t *testing.T) {
	baseline := goleak.IgnoreCurrent()
	t.Cleanup(func() { goleak.VerifyNone(t, baseline) })
	clearBootstrapEnv(t)
	server := configsourcetest.NewServer(t, "startup config")
	stopped, release := server.HoldReconnectDuringQuery()
	t.Cleanup(release)
	t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
	t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", server.Address())
	t.Setenv("BLOWBALL_NACOS_DATA_ID", uuid.NewString()+".yaml")
	t.Setenv("BLOWBALL_NACOS_TIMEOUT", "2s")
	content, _, err := Load("unused.yaml", "blowball-api.yaml")
	require.NoError(t, err)
	assert.Equal(t, "startup config", string(content))
	assert.Len(t, server.Queries(), 1)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Error("Load returned while a reconnect still owns a live server-check request")
	}
	release()
	assert.Zero(t, server.ActiveStreams(), "no startup SDK transport may survive Load")
}
