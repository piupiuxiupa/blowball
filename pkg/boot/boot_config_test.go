package boot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/configsource/configsourcetest"
	"github.com/lush/blowball/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const startupAPIConfig = `
server:
  port: 9090
mysql:
  dsn: "startup:test@tcp(127.0.0.1:3306)/test"
redis:
  addr: 127.0.0.1:6379
jwt:
  secret: "${STARTUP_TEST_JWT}"
openai:
  models:
    - name: test-model
      max_context_tokens: 128000
      max_completion_tokens: 8192
`

func disableNacos(t *testing.T) {
	t.Helper()
	t.Setenv("BLOWBALL_NACOS_ENABLED", "")
	t.Setenv("BLOWBALL_NACOS_DATA_ID", "")
	t.Setenv("BLOWBALL_NACOS_NAMESPACE_ID", "")
	t.Setenv("BLOWBALL_NACOS_GROUP", "")
}

func TestLoadConfigUsesSharedSource(t *testing.T) {
	for _, role := range []config.Role{config.RoleAPI, config.RoleAgent} {
		t.Run(string(role), func(t *testing.T) {
			disableNacos(t)
			t.Setenv("STARTUP_TEST_JWT", "MAY_LEAK_SECRET_startup_jwt")
			body := startupAPIConfig
			if role == config.RoleAgent {
				body = strings.Replace(body, "  port: 9090", "  agent_port: 9091", 1)
				body = strings.Replace(body, "openai:\n", "openai:\n  api_key: startup-test-key\n", 1)
			}
			server := configsourcetest.NewServer(t, body)
			t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
			t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", server.Address())
			cfg, source, err := LoadConfig("missing-local.yaml", role)
			require.NoError(t, err)
			assert.Equal(t, "MAY_LEAK_SECRET_startup_jwt", cfg.JWT.Secret)
			assert.Equal(t, "test-model", cfg.DefaultModelName())
			assert.Equal(t, "nacos:public/BLOWBALL/blowball-"+string(role)+".yaml", source)
			assert.Equal(t, []configsourcetest.Request{{DataID: "blowball-" + string(role) + ".yaml", Group: "BLOWBALL"}}, server.Queries())
		})
	}
}

func TestLoadConfigRedactsExpandedCompositeMapKey(t *testing.T) {
	for _, role := range []config.Role{config.RoleAPI, config.RoleAgent} {
		t.Run(string(role), func(t *testing.T) {
			for _, name := range []string{
				"BLOWBALL_NACOS_ENABLED", "BLOWBALL_NACOS_SERVER_ADDR",
				"BLOWBALL_NACOS_SCHEME", "BLOWBALL_NACOS_CONTEXT_PATH",
				"BLOWBALL_NACOS_NAMESPACE_ID", "BLOWBALL_NACOS_GROUP",
				"BLOWBALL_NACOS_DATA_ID", "BLOWBALL_NACOS_USERNAME",
				"BLOWBALL_NACOS_PASSWORD", "BLOWBALL_NACOS_TIMEOUT",
			} {
				t.Setenv(name, "")
			}
			const secret = "1234567890123456"
			t.Setenv("STARTUP_TEST_NUMERIC_SECRET", secret)
			server := configsourcetest.NewServer(t, "mysql:\n  dsn:\n    ? [${STARTUP_TEST_NUMERIC_SECRET}]\n    : ignored\n")
			t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
			t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", server.Address())
			t.Setenv("BLOWBALL_NACOS_TIMEOUT", "1s")

			cfg, source, err := LoadConfig("missing-local.yaml", role)
			require.Error(t, err)
			assert.Nil(t, cfg)
			assert.Contains(t, err.Error(), source)
			assert.Contains(t, err.Error(), "invalid map key: [redacted]")
			assert.NotContains(t, err.Error(), secret)
			assert.NotContains(t, err.Error(), "STARTUP_TEST_NUMERIC_SECRET")
			assert.Len(t, server.Queries(), 1)
			assert.Zero(t, server.ActiveStreams())
		})
	}
}

func TestLoadConfigLocalCompatibility(t *testing.T) {
	disableNacos(t)
	t.Setenv("STARTUP_TEST_JWT", "test-jwt")
	path := filepath.Join(t.TempDir(), "api.yaml")
	require.NoError(t, os.WriteFile(path, []byte(startupAPIConfig), 0o600))
	cfg, source, err := LoadConfig(path, config.RoleAPI)
	require.NoError(t, err)
	assert.Equal(t, path, source)
	assert.Equal(t, 9090, cfg.Server.Port)
	assert.Equal(t, "test-jwt", cfg.JWT.Secret)
}

func TestSetupConfigFailureDoesNotInitializeRuntime(t *testing.T) {
	for _, tt := range []struct {
		name string
		body string
		want string
	}{
		{name: "empty remote config", want: "empty content"},
		{name: "invalid YAML", body: "mysql: [", want: "parse config"},
		{name: "foreign role section", body: startupAPIConfig + "agents: {}\n", want: "agents is an agent-service"},
		{name: "invalid required field", body: strings.Replace(startupAPIConfig, "${STARTUP_TEST_JWT}", "", 1), want: "jwt.secret must be non-empty"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			disableNacos(t)
			t.Setenv("STARTUP_TEST_JWT", "MAY_LEAK_SECRET_startup_jwt")
			server := configsourcetest.NewServer(t, tt.body)
			t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
			t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", server.Address())
			dataRoot := t.TempDir()
			path := filepath.Join(t.TempDir(), "valid-local.yaml")
			require.NoError(t, os.WriteFile(path, []byte(startupAPIConfig), 0o600))
			previous := logger.L()
			marker := zap.NewNop()
			logger.SetDefault(marker)
			t.Cleanup(func() { logger.SetDefault(previous) })
			rt, err := Setup(path, dataRoot, "api")
			require.Error(t, err)
			assert.Nil(t, rt)
			assert.Contains(t, err.Error(), "nacos:public/BLOWBALL/blowball-api.yaml")
			assert.Contains(t, err.Error(), tt.want)
			assert.NotContains(t, err.Error(), "MAY_LEAK")
			assert.NotContains(t, err.Error(), path)
			entries, err := os.ReadDir(dataRoot)
			require.NoError(t, err)
			assert.Empty(t, entries, "no logs/stores/runtime directories before valid configuration")
			assert.Same(t, marker, logger.L(), "business logger must not be initialized")
			assert.Len(t, server.Queries(), 1)
		})
	}
}

func TestSetupInvalidBootstrapDoesNotInitializeRuntime(t *testing.T) {
	disableNacos(t)
	t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
	t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", "")
	dataRoot := t.TempDir()
	rt, err := Setup("missing-local.yaml", dataRoot, "agent")
	require.Error(t, err)
	assert.Nil(t, rt)
	assert.Contains(t, err.Error(), "BLOWBALL_NACOS_SERVER_ADDR")
	assert.NotErrorIs(t, err, os.ErrNotExist)
	entries, err := os.ReadDir(dataRoot)
	require.NoError(t, err)
	assert.Empty(t, entries)
}
