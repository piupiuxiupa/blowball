package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseConfigPreservesFileSemantics(t *testing.T) {
	t.Setenv("PARSE_CONFIG_JWT", "parse-test-secret")
	t.Setenv("PARSE_CONFIG_UNSET", "temporary")
	require.NoError(t, os.Unsetenv("PARSE_CONFIG_UNSET"))
	for _, tt := range []struct {
		name string
		role Role
		body string
	}{
		{name: "api", role: RoleAPI, body: minimalAPIYAML},
		{name: "agent", role: RoleAgent, body: minimalAgentYAML},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := strings.Replace(tt.body, "super-secret", "${PARSE_CONFIG_JWT}", 1)
			body = strings.Replace(body, "127.0.0.1:6379", "${PARSE_CONFIG_UNSET:127.0.0.1:6380}", 1)
			cfg, err := Parse([]byte(body), "nacos:public/BLOWBALL/test.yaml", tt.role)
			require.NoError(t, err)
			assert.Equal(t, "parse-test-secret", cfg.JWT.Secret)
			assert.Equal(t, "127.0.0.1:6380", cfg.Redis.Addr)
			assert.Equal(t, "json", cfg.Logging.Format)
			assert.Equal(t, []string{"stderr", "file"}, cfg.Logging.Output)
			assert.Equal(t, "gpt-4o-mini", cfg.DefaultModelName())

			fromFile, err := Load(writeTempYAML(t, body), tt.role)
			require.NoError(t, err)
			assert.Equal(t, fromFile, cfg)
		})
	}
}

func TestParseConfigErrorsIdentifySource(t *testing.T) {
	const source = "nacos:namespace-test/BLOWBALL/blowball-api.yaml"
	for _, tt := range []struct {
		name string
		role Role
		body string
		want string
	}{
		{name: "invalid YAML", role: RoleAPI, body: "mysql: [", want: "parse config"},
		{name: "unknown key", role: RoleAPI, body: minimalAPIYAML + "typo_section: true\n", want: "typo_section"},
		{name: "foreign section", role: RoleAPI, body: minimalAPIYAML + "agents: {}\n", want: "agents is an agent-service"},
		{name: "agent rejects api section", role: RoleAgent, body: minimalAgentYAML + "auth: {}\n", want: "auth is an api-service"},
		{name: "required secret", role: RoleAPI, body: strings.Replace(minimalAPIYAML, "super-secret", "", 1), want: "jwt.secret must be non-empty"},
		{name: "unknown role", role: Role("all"), body: minimalAPIYAML, want: "unknown service role"},
		{name: "removed field", role: RoleAgent, body: strings.Replace(minimalAgentYAML, "openai:\n", "openai:\n  model: legacy\n", 1), want: "openai.model was removed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Parse([]byte(tt.body), source, tt.role)
			require.Error(t, err)
			assert.Nil(t, cfg)
			assert.Contains(t, err.Error(), source)
			assert.Contains(t, err.Error(), tt.want)
			assert.NotContains(t, err.Error(), "super-secret")
			assert.NotContains(t, err.Error(), "user:pass@")
			assert.NotContains(t, err.Error(), tt.body)
		})
	}
}

func TestParseConfigErrorsDoNotEchoValues(t *testing.T) {
	t.Setenv("PARSE_SECRET_VALUE", "MAY_LEAK_SECRET_expanded_value")
	for _, tt := range []struct {
		name string
		body string
	}{
		{name: "scalar in place of jwt mapping", body: strings.Replace(minimalAPIYAML, "jwt:\n  secret: \"super-secret\"\n  expire: 7d", "jwt: MAY_LEAK_SECRET_raw_value", 1)},
		{name: "explicit invalid YAML tag", body: strings.Replace(minimalAPIYAML, "\"super-secret\"", "!!int MAY_LEAK_SECRET_raw_value", 1)},
		{name: "expanded invalid logging enum", body: minimalAPIYAML + "logging:\n  format: ${PARSE_SECRET_VALUE}\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.body), "nacos:public/BLOWBALL/test.yaml", RoleAPI)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "nacos:public/BLOWBALL/test.yaml")
			assert.NotContains(t, err.Error(), "MAY_LEA", "even truncated value excerpts are sensitive")
		})
	}
}

func TestParseConfigMultilineErrorsDoNotEchoSecrets(t *testing.T) {
	t.Setenv("PARSE_MULTILINE_SECRET", "MAY_LEAK_SECRET_expanded_value")
	const body = "mysql:\n  dsn: !!int |-\n    prefix`${PARSE_MULTILINE_SECRET}\n    suffix\n"
	for _, role := range []Role{RoleAPI, RoleAgent} {
		t.Run(string(role), func(t *testing.T) {
			_, err := Parse([]byte(body), "nacos:public/BLOWBALL/test.yaml", role)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "nacos:public/BLOWBALL/test.yaml")
			assert.Contains(t, err.Error(), "yaml:")
			for cause := err; cause != nil; cause = errors.Unwrap(cause) {
				assert.NotContains(t, cause.Error(), "MAY_LEA")
			}
		})
	}
}

func TestParseConfigAnchorErrorsDoNotEchoSecrets(t *testing.T) {
	t.Setenv("PARSE_ANCHOR_SECRET", "*MAY_LEAK_ANCHOR_SECRET")
	for _, tt := range []struct {
		name string
		body string
	}{
		{name: "literal alias", body: strings.Replace(minimalAPIYAML, "\"super-secret\"", "*MAY_LEAK_ANCHOR_SECRET", 1)},
		{name: "alias contains quote", body: strings.Replace(minimalAPIYAML, "\"super-secret\"", "*anchor'MAY_LEAK_ANCHOR_SECRET", 1)},
		{name: "expanded unquoted secret", body: strings.Replace(minimalAPIYAML, "\"super-secret\"", "${PARSE_ANCHOR_SECRET}", 1)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.body), "nacos:public/BLOWBALL/test.yaml", RoleAPI)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "yaml:")
			assert.Contains(t, err.Error(), "nacos:public/BLOWBALL/test.yaml")
			for cause := err; cause != nil; cause = errors.Unwrap(cause) {
				assert.NotContains(t, cause.Error(), "MAY_LEAK")
			}
		})
	}
}

func TestLoadConfigKeepsReadAndValidationErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.yaml")
	_, err := Load(path, RoleAPI)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read config")
	assert.Contains(t, err.Error(), path)
	assert.ErrorIs(t, err, os.ErrNotExist)

	_, err = Load(path, Role("all"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown service role")
	assert.NotErrorIs(t, err, os.ErrNotExist, "role is checked before file I/O")

	_, err = Load(writeTempYAML(t, strings.Replace(minimalAPIYAML, "super-secret", "", 1)), RoleAPI)
	require.EqualError(t, err, "config validation error: jwt.secret must be non-empty")
}
