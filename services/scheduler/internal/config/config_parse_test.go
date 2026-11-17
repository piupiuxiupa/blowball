package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParsePreservesFileSemantics(t *testing.T) {
	t.Setenv("TEST_SCHEDULER_DSN", "parse:secret@tcp(db:3306)/scheduler")
	cfg, err := Parse([]byte(baseConfig), "nacos:public/BLOWBALL/blowball-scheduler.yaml")
	require.NoError(t, err)
	assert.Equal(t, "parse:secret@tcp(db:3306)/scheduler", cfg.MySQL.DSN)
	assert.Equal(t, ":9091", cfg.RPC.Listen)
	assert.Equal(t, "info", cfg.Logging.Level)
	assert.Equal(t, "console", cfg.Logging.Format)
	assert.Equal(t, []string{"stdout"}, cfg.Logging.Output)
	enabled, poll, maxRun, lease, backoff, concurrent, attempts, scan, maxInput := cfg.Scheduler.Values()
	assert.True(t, enabled)
	assert.Equal(t, 5*time.Second, poll)
	assert.Equal(t, 10*time.Minute, maxRun)
	assert.Equal(t, 30*time.Second, lease)
	assert.Equal(t, time.Second, backoff)
	assert.Equal(t, 4, concurrent)
	assert.Equal(t, 3, attempts)
	assert.Equal(t, 100, scan)
	assert.Equal(t, 5000, maxInput)

	fromFile, err := Load(writeConfig(t, baseConfig))
	require.NoError(t, err)
	assert.Equal(t, fromFile, cfg)
}

func TestParseErrorsIdentifySource(t *testing.T) {
	const source = "nacos:public/BLOWBALL/blowball-scheduler.yaml"
	for _, tt := range []struct {
		name string
		body string
		want string
	}{
		{name: "invalid YAML", body: "mysql: [", want: "parse"},
		{name: "unknown section", body: plaintextConfig + "agent: {}\n", want: "agent"},
		{name: "unknown nested key", body: plaintextConfig + "  poll_intervall: 5s\n", want: "poll_intervall"},
		{name: "nonpositive bound", body: plaintextConfig + "  max_concurrent: 0\n", want: "max_concurrent must be positive"},
		{name: "required DSN", body: strings.Replace(plaintextConfig, "user:pass@tcp(127.0.0.1:3306)/db", "", 1), want: "mysql.dsn is required"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Parse([]byte(tt.body), source)
			require.Error(t, err)
			assert.Nil(t, cfg)
			assert.Contains(t, err.Error(), source)
			assert.Contains(t, err.Error(), tt.want)
			assert.NotContains(t, err.Error(), "user:pass@")
			assert.NotContains(t, err.Error(), "scheduler_config_test_token")
		})
	}
}

func TestParseErrorsDoNotEchoValues(t *testing.T) {
	t.Setenv("SCHEDULER_PARSE_SECRET", "MAY_LEAK_SECRET_expanded_value")
	for _, tt := range []struct {
		name string
		body string
	}{
		{name: "wrong mysql shape", body: strings.Replace(plaintextConfig, "mysql:\n  dsn: \"user:pass@tcp(127.0.0.1:3306)/db\"", "mysql: MAY_LEAK_SECRET_raw_value", 1)},
		{name: "expanded invalid bound", body: plaintextConfig + "  max_concurrent: ${SCHEDULER_PARSE_SECRET}\n"},
		{name: "explicit invalid YAML tag", body: strings.Replace(plaintextConfig, "\"user:pass@tcp(127.0.0.1:3306)/db\"", "!!int MAY_LEAK_SECRET_raw_value", 1)},
		{name: "multiline value with embedded backtick", body: "mysql:\n  dsn: !!int |-\n    prefix`MAY_LEAK_SECRET_raw_value\n    suffix\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.body), "nacos:public/BLOWBALL/test.yaml")
			require.Error(t, err)
			assert.Contains(t, err.Error(), "nacos:public/BLOWBALL/test.yaml")
			assert.NotContains(t, err.Error(), "MAY_LEA", "even truncated value excerpts are sensitive")
		})
	}
}

func TestParseAnchorErrorsDoNotEchoSecrets(t *testing.T) {
	t.Setenv("SCHEDULER_ANCHOR_SECRET", "*MAY_LEAK_ANCHOR_SECRET")
	for _, tt := range []struct {
		name string
		body string
	}{
		{name: "literal alias", body: strings.Replace(plaintextConfig, "\"user:pass@tcp(127.0.0.1:3306)/db\"", "*MAY_LEAK_ANCHOR_SECRET", 1)},
		{name: "alias contains quote", body: strings.Replace(plaintextConfig, "\"user:pass@tcp(127.0.0.1:3306)/db\"", "*anchor'MAY_LEAK_ANCHOR_SECRET", 1)},
		{name: "expanded unquoted secret", body: plaintextConfig + "  max_concurrent: ${SCHEDULER_ANCHOR_SECRET}\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.body), "nacos:public/BLOWBALL/test.yaml")
			require.Error(t, err)
			assert.Contains(t, err.Error(), "nacos:public/BLOWBALL/test.yaml")
			for cause := err; cause != nil; cause = errors.Unwrap(cause) {
				assert.NotContains(t, cause.Error(), "MAY_LEAK")
			}
		})
	}
}

func TestLoadRejectsUnknownFields(t *testing.T) {
	for _, body := range []string{
		plaintextConfig + "unknown_section: true\n",
		plaintextConfig + "  scan_batchh: 10\n",
	} {
		_, err := Load(writeConfig(t, body))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "field")
	}
}

func TestLoadKeepsReadAndValidationErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.yaml")
	_, err := Load(path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scheduler config: read "+path)
	assert.ErrorIs(t, err, os.ErrNotExist)

	_, err = Load(writeConfig(t, strings.Replace(plaintextConfig, "user:pass@tcp(127.0.0.1:3306)/db", "", 1)))
	require.EqualError(t, err, "scheduler config: mysql.dsn is required")
}
