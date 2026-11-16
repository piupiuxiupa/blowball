package apiserver

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lush/blowball/pkg/configsource/configsourcetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRunSeedUsesNacosAPIConfiguration(t *testing.T) {
	t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
	t.Setenv("BLOWBALL_NACOS_DATA_ID", "")
	t.Setenv("BLOWBALL_NACOS_GROUP", "")
	t.Setenv("BLOWBALL_NACOS_NAMESPACE_ID", "")
	server := configsourcetest.NewServer(t, "jwt:\n  secret: MAY_LEAK_SECRET_seed\n")
	t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", server.Address())
	err := RunSeed("blowball-api", []string{"-f", "missing-local.yaml", "--username", "seed-test", "--password", "test-password", "--cost", "4"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mysql.dsn must be non-empty")
	assert.Contains(t, err.Error(), "nacos:public/BLOWBALL/blowball-api.yaml")
	assert.NotContains(t, err.Error(), "MAY_LEAK")
	assert.NotContains(t, err.Error(), "missing-local.yaml")
	assert.Equal(t, []configsourcetest.Request{{DataID: "blowball-api.yaml", Group: "BLOWBALL"}}, server.Queries())
}

func TestRunSeedKeepsLocalFileSelection(t *testing.T) {
	t.Setenv("BLOWBALL_NACOS_ENABLED", "false")
	path := filepath.Join(t.TempDir(), "api.yaml")
	require.NoError(t, os.WriteFile(path, []byte("jwt:\n  secret: seed-test\n"), 0o600))
	err := RunSeed("blowball-api", []string{"-f", path, "--username", "seed-test", "--password", "test-password", "--cost", "4"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mysql.dsn must be non-empty")
	assert.Contains(t, err.Error(), path)
}

func TestRunSeedNacosFailureDoesNotUseLocalConfig(t *testing.T) {
	t.Setenv("BLOWBALL_NACOS_ENABLED", "true")
	t.Setenv("BLOWBALL_NACOS_DATA_ID", "")
	t.Setenv("BLOWBALL_NACOS_GROUP", "")
	t.Setenv("BLOWBALL_NACOS_NAMESPACE_ID", "")
	server := configsourcetest.NewServer(t, "")
	t.Setenv("BLOWBALL_NACOS_SERVER_ADDR", server.Address())
	path := filepath.Join(t.TempDir(), "api.yaml")
	require.NoError(t, os.WriteFile(path, []byte("jwt:\n  secret: seed-test\n"), 0o600))
	err := RunSeed("blowball-api", []string{"-f", path, "--username", "seed-test", "--password", "test-password", "--cost", "4"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty content")
	assert.NotContains(t, err.Error(), path)
}

func TestRunSeedDryRunDoesNotLoadConfiguration(t *testing.T) {
	t.Setenv("BLOWBALL_NACOS_ENABLED", "not-a-boolean")
	err := RunSeed("blowball-api", []string{"-f", "missing-local.yaml", "--username", "seed-test", "--password", "test-password", "--cost", "4", "--dry-run"})
	require.NoError(t, err)
}
