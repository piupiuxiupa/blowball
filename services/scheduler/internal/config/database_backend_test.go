package config

import (
	"strings"
	"testing"
)

func TestSchedulerDatabaseBackendDefaultsToMySQL(t *testing.T) {
	cfg, err := Load(writeConfig(t, plaintextConfig))
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	backend, err := cfg.Database.BackendValue()
	if err != nil || backend != "mysql" {
		t.Fatalf("backend = %q err=%v, want mysql", backend, err)
	}
}

func TestSchedulerDatabaseBackendPostgres(t *testing.T) {
	body := strings.Replace(plaintextConfig, `mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
`, `database:
  backend: postgres
postgres:
  dsn: "postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"
`, 1)
	cfg, err := Load(writeConfig(t, body))
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	backend, err := cfg.Database.BackendValue()
	if err != nil || backend != "postgres" {
		t.Fatalf("backend = %q err=%v, want postgres", backend, err)
	}
}

func TestSchedulerDatabaseBackendPostgresRequiresDSN(t *testing.T) {
	body := strings.Replace(plaintextConfig, `mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
`, `database:
  backend: postgres
`, 1)
	_, err := Load(writeConfig(t, body))
	if err == nil || !strings.Contains(err.Error(), "postgres.dsn is required") {
		t.Fatalf("expected postgres.dsn error, got %v", err)
	}
}

func TestSchedulerDatabaseBackendRejectsUnknown(t *testing.T) {
	body := strings.Replace(plaintextConfig, `mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
`, `database:
  backend: sqlite
`, 1)
	_, err := Load(writeConfig(t, body))
	if err == nil || !strings.Contains(err.Error(), "database.backend") {
		t.Fatalf("expected database.backend error, got %v", err)
	}
}
