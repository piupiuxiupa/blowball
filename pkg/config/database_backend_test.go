package config

import (
	"strings"
	"testing"
)

const databaseBackendBase = `
jwt:
  secret: "ok"
agents:
  confucius: {name: Confucius}
`

func TestDatabaseBackendDefaultsToMySQL(t *testing.T) {
	path := writeTempYAML(t, databaseBackendBase+`
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
`)
	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	backend, err := cfg.Database.BackendValue()
	if err != nil {
		t.Fatalf("BackendValue error: %v", err)
	}
	if backend != DatabaseBackendMySQL {
		t.Fatalf("backend = %q, want mysql", backend)
	}
}

func TestDatabaseBackendPostgresAllowsMySQLForRollback(t *testing.T) {
	path := writeTempYAML(t, databaseBackendBase+`
database:
  backend: postgres
postgres:
  dsn: "postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
`)
	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	backend, err := cfg.Database.BackendValue()
	if err != nil || backend != DatabaseBackendPostgres {
		t.Fatalf("backend = %q err=%v, want postgres", backend, err)
	}
}

func TestDatabaseBackendPostgresRequiresDSN(t *testing.T) {
	path := writeTempYAML(t, databaseBackendBase+`
database:
  backend: postgres
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
`)
	_, err := Load(path, RoleAgent)
	if err == nil || !strings.Contains(err.Error(), "postgres.dsn") {
		t.Fatalf("expected postgres.dsn validation error, got %v", err)
	}
}

func TestDatabaseBackendPostgresDoesNotRequireMySQLDSN(t *testing.T) {
	path := writeTempYAML(t, databaseBackendBase+`
database:
  backend: postgres
postgres:
  dsn: "postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"
`)
	if _, err := Load(path, RoleAgent); err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
}

func TestDatabaseBackendRejectsUnknown(t *testing.T) {
	path := writeTempYAML(t, databaseBackendBase+`
database:
  backend: sqlite
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
`)
	_, err := Load(path, RoleAgent)
	if err == nil || !strings.Contains(err.Error(), "database.backend") || !strings.Contains(err.Error(), "only mysql or postgres") {
		t.Fatalf("expected database.backend validation error, got %v", err)
	}
}

func TestDatabaseBackendMySQLRequiresMySQLDSN(t *testing.T) {
	path := writeTempYAML(t, databaseBackendBase+`
database:
  backend: mysql
postgres:
  dsn: "postgres://user:pass@127.0.0.1:5432/db?sslmode=disable"
`)
	_, err := Load(path, RoleAgent)
	if err == nil || !strings.Contains(err.Error(), "mysql.dsn") {
		t.Fatalf("expected mysql.dsn validation error, got %v", err)
	}
}
