package configsource

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var bootstrapEnv = []string{
	"BLOWBALL_NACOS_ENABLED", "BLOWBALL_NACOS_SERVER_ADDR", "BLOWBALL_NACOS_SCHEME",
	"BLOWBALL_NACOS_CONTEXT_PATH", "BLOWBALL_NACOS_NAMESPACE_ID", "BLOWBALL_NACOS_GROUP",
	"BLOWBALL_NACOS_DATA_ID", "BLOWBALL_NACOS_USERNAME", "BLOWBALL_NACOS_PASSWORD", "BLOWBALL_NACOS_TIMEOUT",
}

func clearBootstrapEnv(t *testing.T) {
	t.Helper()
	for _, key := range bootstrapEnv {
		t.Setenv(key, "")
	}
}

func TestBootstrapFromEnvSelectsLocal(t *testing.T) {
	for _, enabled := range []string{"", "false"} {
		t.Run("enabled="+enabled, func(t *testing.T) {
			clearBootstrapEnv(t)
			t.Setenv("BLOWBALL_NACOS_ENABLED", enabled)
			t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", "not a valid server")
			t.Setenv("BLOWBALL_NACOS_TIMEOUT", "invalid")
			cfg, err := bootstrapFromEnv("blowball-api.yaml")
			require.NoError(t, err)
			assert.False(t, cfg.enabled)
		})
	}
}

func TestBootstrapFromEnvDefaults(t *testing.T) {
	clearBootstrapEnv(t)
	t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
	t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", "nacos.example.invalid:8848")
	cfg, err := bootstrapFromEnv("blowball-agent.yaml")
	require.NoError(t, err)
	assert.True(t, cfg.enabled)
	assert.Equal(t, "nacos.example.invalid", cfg.host)
	assert.Equal(t, uint64(8848), cfg.port)
	assert.Equal(t, "http", cfg.scheme)
	assert.Equal(t, "/nacos", cfg.contextPath)
	assert.Empty(t, cfg.namespaceID)
	assert.Equal(t, "BLOWBALL", cfg.group)
	assert.Equal(t, "blowball-agent.yaml", cfg.dataID)
	assert.Equal(t, 10*time.Second, cfg.timeout)
	assert.Empty(t, cfg.username)
	assert.Empty(t, cfg.password)
	assert.Equal(t, "nacos:public/BLOWBALL/blowball-agent.yaml", cfg.description())
}

func TestBootstrapFromEnvOverrides(t *testing.T) {
	clearBootstrapEnv(t)
	for key, value := range map[string]string{
		"BLOWBALL_NACOS_ENABLED":      "true",
		"BLOWBALL_NACOS_SERVER_ADDR":  "[::1]:8848",
		"BLOWBALL_NACOS_SCHEME":       "https",
		"BLOWBALL_NACOS_CONTEXT_PATH": "/custom-nacos",
		"BLOWBALL_NACOS_NAMESPACE_ID": "namespace-test",
		"BLOWBALL_NACOS_GROUP":        "group-test",
		"BLOWBALL_NACOS_DATA_ID":      "custom.yaml",
		"BLOWBALL_NACOS_USERNAME":     "MAY_LEAK_USER",
		"BLOWBALL_NACOS_PASSWORD":     "MAY_LEAK_PASSWORD",
		"BLOWBALL_NACOS_TIMEOUT":      "2.5s",
	} {
		t.Setenv(key, value)
	}
	cfg, err := bootstrapFromEnv("blowball-api.yaml")
	require.NoError(t, err)
	assert.Equal(t, "::1", cfg.host)
	assert.Equal(t, uint64(8848), cfg.port)
	assert.Equal(t, "https", cfg.scheme)
	assert.Equal(t, "/custom-nacos", cfg.contextPath)
	assert.Equal(t, "namespace-test", cfg.namespaceID)
	assert.Equal(t, "group-test", cfg.group)
	assert.Equal(t, "custom.yaml", cfg.dataID)
	assert.Equal(t, 2500*time.Millisecond, cfg.timeout)
	assert.Equal(t, "MAY_LEAK_USER", cfg.username)
	assert.Equal(t, "MAY_LEAK_PASSWORD", cfg.password)
	assert.Equal(t, "nacos:namespace-test/group-test/custom.yaml", cfg.description())
	assert.NotContains(t, cfg.description(), "MAY_LEAK")
}

func TestBootstrapFromEnvRejectsInvalidValues(t *testing.T) {
	for _, tt := range []struct {
		name  string
		key   string
		value string
	}{
		{name: "invalid boolean", key: "BLOWBALL_NACOS_ENABLED", value: "tru"},
		{name: "missing server", key: "BLOWBALL_NACOS_SERVER_ADDR"},
		{name: "missing port", key: "BLOWBALL_NACOS_SERVER_ADDR", value: "nacos.example.invalid"},
		{name: "url is not host port", key: "BLOWBALL_NACOS_SERVER_ADDR", value: "https://MAY_LEAK_USER:MAY_LEAK_PASSWORD@nacos.example.invalid:8848"},
		{name: "multiple servers", key: "BLOWBALL_NACOS_SERVER_ADDR", value: "a:8848,b:8848"},
		{name: "empty host", key: "BLOWBALL_NACOS_SERVER_ADDR", value: ":8848"},
		{name: "zero port", key: "BLOWBALL_NACOS_SERVER_ADDR", value: "nacos.example.invalid:0"},
		{name: "invalid port", key: "BLOWBALL_NACOS_SERVER_ADDR", value: "nacos.example.invalid:abc"},
		{name: "oversized port", key: "BLOWBALL_NACOS_SERVER_ADDR", value: "nacos.example.invalid:65536"},
		{name: "invalid scheme", key: "BLOWBALL_NACOS_SCHEME", value: "ftp"},
		{name: "invalid timeout", key: "BLOWBALL_NACOS_TIMEOUT", value: "slow"},
		{name: "zero timeout", key: "BLOWBALL_NACOS_TIMEOUT", value: "0s"},
		{name: "negative timeout", key: "BLOWBALL_NACOS_TIMEOUT", value: "-1s"},
		{name: "relative context path", key: "BLOWBALL_NACOS_CONTEXT_PATH", value: "nacos"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearBootstrapEnv(t)
			t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
			t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", "nacos.example.invalid:8848")
			t.Setenv(tt.key, tt.value)
			_, err := bootstrapFromEnv("blowball-api.yaml")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.key)
			assert.NotContains(t, err.Error(), "MAY_LEAK")
		})
	}
}

func TestLoadLocalDoesNotCreateRemoteClient(t *testing.T) {
	for _, enabled := range []string{"", "false"} {
		t.Run("enabled="+enabled, func(t *testing.T) {
			clearBootstrapEnv(t)
			t.Setenv("BLOWBALL_NACOS_ENABLED", enabled)
			path := filepath.Join(t.TempDir(), "api.yaml")
			const body = "mysql:\n  dsn: local-config\n"
			require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
			created := false
			content, source, err := load(path, "blowball-api.yaml", func(bootstrap) (configClient, error) {
				created = true
				return nil, nil
			})
			require.NoError(t, err)
			assert.Equal(t, body, string(content))
			assert.Equal(t, path, source)
			assert.False(t, created)
		})
	}
}

func TestLoadLocalReadError(t *testing.T) {
	clearBootstrapEnv(t)
	path := filepath.Join(t.TempDir(), "missing.yaml")
	content, source, err := Load(path, "blowball-api.yaml")
	require.Error(t, err)
	assert.Nil(t, content)
	assert.Equal(t, path, source)
	assert.Contains(t, err.Error(), path)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestLoadInvalidBootstrapDoesNotReadLocal(t *testing.T) {
	clearBootstrapEnv(t)
	t.Setenv("BLOWBALL_NACOS_ENABLED", "tru")
	created := false
	content, _, err := load("does-not-exist.yaml", "blowball-api.yaml", func(bootstrap) (configClient, error) {
		created = true
		return nil, nil
	})
	require.Error(t, err)
	assert.Nil(t, content)
	assert.Contains(t, err.Error(), "BLOWBALL_NACOS_ENABLED")
	assert.NotErrorIs(t, err, os.ErrNotExist)
	assert.False(t, created)
}

func TestBootstrapDescriptionEscapesControlCharacters(t *testing.T) {
	clearBootstrapEnv(t)
	t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
	t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", "nacos.example.invalid:8848")
	t.Setenv("BLOWBALL_NACOS_DATA_ID", "test\n.yaml")
	cfg, err := bootstrapFromEnv("blowball-api.yaml")
	require.NoError(t, err)
	assert.NotContains(t, cfg.description(), "\n")
	assert.True(t, strings.Contains(cfg.description(), `\n`))
}

// The source loader only needs GetConfig and CloseClient from the external SDK.
var _ configClient = (*fakeConfigClient)(nil)

type fakeConfigClient struct {
	content string
	err     error
	calls   []vo.ConfigParam
	closed  int
	listens int
}

func (f *fakeConfigClient) GetConfig(param vo.ConfigParam) (string, error) {
	f.calls = append(f.calls, param)
	return f.content, f.err
}

func (f *fakeConfigClient) CloseClient() { f.closed++ }

func (f *fakeConfigClient) ListenConfig(vo.ConfigParam) error {
	f.listens++
	return nil
}
