package config

import (
	"fmt"
	"net/url"
	"strings"
)

const (
	// SessionLoggingBackendLocal stores permanent turn JSONL files on local disk.
	SessionLoggingBackendLocal = "local"
	// SessionLoggingBackendDoris buffers events in Redis Streams before Stream Load.
	SessionLoggingBackendDoris = "doris"
)

// SessionLoggingConfig selects the session audit backend. It is agent-only;
// the ordinary logging section continues to configure zap application logs.
type SessionLoggingConfig struct {
	Backend string                `yaml:"backend"`
	Doris   DorisSessionLogConfig `yaml:"doris"`
}

// DorisSessionLogConfig configures Stream Load against Doris 4.1.0. The table
// name is the fixed session_event_log contract, not a configurable identifier.
type DorisSessionLogConfig struct {
	Endpoint string `yaml:"endpoint"`
	Database string `yaml:"database"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
}

func (s *SessionLoggingConfig) applyDefaults() {
	s.Backend = strings.ToLower(strings.TrimSpace(s.Backend))
	if s.Backend == "" {
		s.Backend = SessionLoggingBackendLocal
	}
}

func (s SessionLoggingConfig) validate() error {
	switch s.Backend {
	case SessionLoggingBackendLocal:
		return nil
	case SessionLoggingBackendDoris:
		if err := validateDorisSessionLogEndpoint(s.Doris.Endpoint); err != nil {
			return fmt.Errorf("session_logging.doris.endpoint: %w", err)
		}
		for _, field := range []struct {
			name  string
			value string
		}{
			{name: "database", value: s.Doris.Database},
			{name: "username", value: s.Doris.Username},
			{name: "password", value: s.Doris.Password},
		} {
			if strings.TrimSpace(field.value) == "" {
				return fmt.Errorf("session_logging.doris.%s must be non-empty when backend is doris", field.name)
			}
		}
		return nil
	default:
		return fmt.Errorf("session_logging.backend must be %q or %q", SessionLoggingBackendLocal, SessionLoggingBackendDoris)
	}
}

func validateDorisSessionLogEndpoint(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("must be non-empty when backend is doris")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("must be a valid FE HTTP(S) URL")
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("must be an FE HTTP(S) URL without credentials, query, or fragment")
	}
	return nil
}
