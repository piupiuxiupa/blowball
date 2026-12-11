package config

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSessionLoggingDefaultsLocal(t *testing.T) {
	cfg, err := Parse([]byte(minimalAgentYAML), "agent.yaml", RoleAgent)
	require.NoError(t, err)
	assert.Equal(t, SessionLoggingBackendLocal, cfg.SessionLogging.Backend)
}

func TestSessionLoggingDorisConfig(t *testing.T) {
	body := minimalAgentYAML + `
session_logging:
  backend: doris
  doris:
    endpoint: https://doris.example.com:8030
    database: blowball_observability
    username: ${TEST_DORIS_USER}
    password: ${TEST_DORIS_PASSWORD}
`
	t.Setenv("TEST_DORIS_USER", "session_writer")
	t.Setenv("TEST_DORIS_PASSWORD", "secret-value")

	cfg, err := Parse([]byte(body), "agent.yaml", RoleAgent)
	require.NoError(t, err)
	assert.Equal(t, SessionLoggingBackendDoris, cfg.SessionLogging.Backend)
	assert.Equal(t, "https://doris.example.com:8030", cfg.SessionLogging.Doris.Endpoint)
	assert.Equal(t, "blowball_observability", cfg.SessionLogging.Doris.Database)
	assert.Equal(t, "session_writer", cfg.SessionLogging.Doris.Username)
	assert.Equal(t, "secret-value", cfg.SessionLogging.Doris.Password)
}

func TestSessionLoggingRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name    string
		backend string
		doris   string
		wantErr string
	}{
		{name: "unknown backend", backend: "mysql", wantErr: "session_logging.backend"},
		{name: "endpoint", backend: "doris", doris: "    database: db\n    username: user\n    password: pass\n", wantErr: "session_logging.doris.endpoint"},
		{name: "endpoint scheme", backend: "doris", doris: "    endpoint: ftp://doris:8030\n    database: db\n    username: user\n    password: pass\n", wantErr: "session_logging.doris.endpoint"},
		{name: "database", backend: "doris", doris: "    endpoint: http://doris:8030\n    username: user\n    password: pass\n", wantErr: "session_logging.doris.database"},
		{name: "username", backend: "doris", doris: "    endpoint: http://doris:8030\n    database: db\n    password: pass\n", wantErr: "session_logging.doris.username"},
		{name: "password", backend: "doris", doris: "    endpoint: http://doris:8030\n    database: db\n    username: user\n", wantErr: "session_logging.doris.password"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := minimalAgentYAML + "session_logging:\n  backend: " + tt.backend + "\n"
			if tt.doris != "" {
				body += "  doris:\n" + tt.doris
			}
			_, err := Parse([]byte(body), "agent.yaml", RoleAgent)
			assert.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestSessionLoggingErrorDoesNotEchoPassword(t *testing.T) {
	body := minimalAgentYAML + `
session_logging:
  backend: doris
  doris:
    database: db
    username: user
    password: highly-sensitive-password
`
	_, err := Parse([]byte(body), "agent.yaml", RoleAgent)
	require.Error(t, err)
	assert.False(t, strings.Contains(err.Error(), "highly-sensitive-password"), err)
}

func TestSessionLoggingIsAgentOnly(t *testing.T) {
	_, err := Parse([]byte(minimalAPIYAML+"session_logging:\n  backend: local\n"), "api.yaml", RoleAPI)
	assert.ErrorContains(t, err, "session_logging is an agent-service")
}
