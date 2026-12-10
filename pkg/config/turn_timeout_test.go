package config

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func loadWithMaxTurnDuration(t *testing.T, raw string) (*Config, error) {
	t.Helper()
	base := fmt.Sprintf(validBaseYAML, "")
	if raw != "" {
		base += "\nmessages:\n  max_turn_duration: " + raw + "\n"
	}
	return Load(writeTempYAML(t, base), RoleAgent)
}

func TestMessagesConfig_MaxTurnDuration(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want time.Duration
	}{
		{name: "unset defaults to two hours", raw: "", want: 2 * time.Hour},
		{name: "explicit positive duration", raw: "45m", want: 45 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := loadWithMaxTurnDuration(t, tc.raw)
			if err != nil {
				t.Fatalf("Load returned error: %v", err)
			}
			if got := cfg.Messages.MaxTurnDurationValue(); got != tc.want {
				t.Fatalf("Messages.MaxTurnDurationValue() = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestMessagesConfig_MaxTurnDurationRejectsNonPositive(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{name: "zero", raw: "0s"},
		{name: "negative", raw: "-1s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadWithMaxTurnDuration(t, tc.raw)
			if err == nil {
				t.Fatalf("Load accepted messages.max_turn_duration=%s", tc.raw)
			}
			if !strings.Contains(err.Error(), "messages.max_turn_duration") || !strings.Contains(err.Error(), "positive") {
				t.Fatalf("error %q does not explain the positive-duration requirement", err)
			}
		})
	}
}

func TestMessagesConfig_MaxTurnDurationIsAgentOnly(t *testing.T) {
	_, err := Load(writeTempYAML(t, `
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "super-secret"
messages:
  max_turn_duration: 2h
`), RoleAPI)
	if err == nil {
		t.Fatal("API role accepted the agent-only messages.max_turn_duration")
	}
	if !strings.Contains(err.Error(), "messages.max_turn_duration") || !strings.Contains(err.Error(), "agent-service") {
		t.Fatalf("error %q does not identify the agent-only field", err)
	}
}
