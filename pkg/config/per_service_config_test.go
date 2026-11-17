package config

import (
	"strings"
	"testing"
)

// minimalAgentYAML / minimalAPIYAML are the smallest configs that load under
// their respective roles (split-service-configs per-service-config spec):
// every section they carry is owned by that role.
const minimalAgentYAML = `
server:
  agent_port: 9091
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
redis:
  addr: 127.0.0.1:6379
jwt:
  secret: "super-secret"
  expire: 7d
`

const minimalAPIYAML = `
server:
  port: 9090
openai:
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
redis:
  addr: 127.0.0.1:6379
auth:
  password_required: true
jwt:
  secret: "super-secret"
  expire: 7d
`

func TestLoadRoleSharedOutputSchema(t *testing.T) {
	for _, tt := range []struct {
		name    string
		role    Role
		openai  string
		agents  string
		wantErr string
	}{
		{name: "api enabled", role: RoleAPI, openai: "  any_output_schema: true\n"},
		{name: "api disabled", role: RoleAPI, openai: "  any_output_schema: false\n"},
		{name: "api omitted", role: RoleAPI},
		{name: "api rejects reasoning default", role: RoleAPI, openai: "  any_output_schema: true\n  default_reasoning_effort: high\n", wantErr: "openai.any_output_schema conflicts with openai.default_reasoning_effort"},
		{name: "api still rejects private schema", role: RoleAPI, openai: "  any_output_schema: true\n", agents: "  confucius:\n    output_schema: '{}'\n", wantErr: "agents is an agent-service"},
		{name: "agent root schema", role: RoleAgent, openai: "  any_output_schema: true\n", agents: "  confucius:\n    output_schema: '{}'\n"},
		{name: "agent subagent schema", role: RoleAgent, openai: "  any_output_schema: true\n", agents: "  subagent:\n    output_schema: '{}'\n"},
		{name: "agent missing mirror", role: RoleAgent, agents: "  confucius:\n    output_schema: '{}'\n", wantErr: "openai.any_output_schema must match"},
		{name: "agent false mirror", role: RoleAgent, openai: "  any_output_schema: false\n", agents: "  subagent:\n    output_schema: '{}'\n", wantErr: "openai.any_output_schema must match"},
		{name: "agent true without schema", role: RoleAgent, openai: "  any_output_schema: true\n", wantErr: "openai.any_output_schema must match"},
		{name: "agent whitespace schema", role: RoleAgent, openai: "  any_output_schema: false\n", agents: "  confucius:\n    output_schema: '   '\n"},
		{name: "invalid flag type", role: RoleAPI, openai: "  any_output_schema: not-a-bool\n", wantErr: "bool"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := minimalAgentYAML
			if tt.role == RoleAPI {
				body = minimalAPIYAML
			}
			body = strings.Replace(body, "openai:\n", "openai:\n"+tt.openai, 1)
			body = strings.Replace(body, "      max_context_tokens:", "      thinking: true\n      max_context_tokens:", 1)
			if tt.agents != "" {
				body += "agents:\n" + tt.agents
			}
			for _, source := range []string{"file", "nacos"} {
				t.Run(source, func(t *testing.T) {
					var err error
					if source == "file" {
						_, err = Load(writeTempYAML(t, body), tt.role)
					} else {
						_, err = Parse([]byte(body), "nacos:public/BLOWBALL/test.yaml", tt.role)
					}
					if tt.wantErr != "" {
						if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
							t.Fatalf("want error containing %q, got %v", tt.wantErr, err)
						}
					} else if err != nil {
						t.Fatal(err)
					}
				})
			}
		})
	}
}

// TestLoadRoleExclusiveSections pins the per-service ownership matrix: a
// foreign section (or sub-key) fails load with a pointed error naming the
// owning service.
func TestLoadRoleExclusiveSections(t *testing.T) {
	tests := []struct {
		name    string
		role    Role
		extra   string
		wantErr string
	}{
		{
			name:    "api rejects agents",
			role:    RoleAPI,
			extra:   "agents:\n  confucius:\n    name: Confucius\n",
			wantErr: "agents is an agent-service (blowball-agent) config section",
		},
		{
			name:    "api rejects tools",
			role:    RoleAPI,
			extra:   "tools:\n  webfetch:\n    enabled: true\n",
			wantErr: "tools is an agent-service (blowball-agent) config section",
		},
		{
			name:    "api rejects mcp",
			role:    RoleAPI,
			extra:   "mcp:\n  servers: []\n",
			wantErr: "mcp is an agent-service (blowball-agent) config section",
		},
		{
			name:    "api rejects memory",
			role:    RoleAPI,
			extra:   "memory:\n  enabled: true\n",
			wantErr: "memory is an agent-service (blowball-agent) config section",
		},
		{
			name:    "api rejects scheduled_runtime",
			role:    RoleAPI,
			extra:   "scheduled_runtime:\n  max_concurrent: 2\n",
			wantErr: "scheduled_runtime is an agent-service (blowball-agent) config section",
		},
		{
			name:    "api rejects mcp_market",
			role:    RoleAPI,
			extra:   "mcp_market:\n  url: http://127.0.0.1:2/\n",
			wantErr: "mcp_market is an agent-service (blowball-agent) config section",
		},
		{
			name:    "api rejects server.agent_port",
			role:    RoleAPI,
			extra:   "server:\n  port: 9090\n  agent_port: 9091\n",
			wantErr: "server.agent_port belongs to the agent service's config",
		},
		{
			name:    "api rejects openai.api_key",
			role:    RoleAPI,
			extra:   "openai:\n  api_key: sk-test\n",
			wantErr: "openai.api_key is an agent-service (blowball-agent) config field",
		},
		{
			name:    "api rejects openai.title_model",
			role:    RoleAPI,
			extra:   "openai:\n  title_model: gpt-4o-mini\n",
			wantErr: "openai.title_model is an agent-service (blowball-agent) config field",
		},
		{
			name:    "api rejects messages.max_input_tokens",
			role:    RoleAPI,
			extra:   "messages:\n  max_input_tokens: 5000\n",
			wantErr: "messages.max_input_tokens is an agent-service (blowball-agent) config field",
		},
		{
			name:    "api rejects messages.queue.max_depth",
			role:    RoleAPI,
			extra:   "messages:\n  queue:\n    enabled: true\n    max_depth: 8\n",
			wantErr: "messages.queue.max_depth is an agent-service (blowball-agent) config field",
		},
		{
			name:    "api rejects artifact.max_snapshot_bytes",
			role:    RoleAPI,
			extra:   "artifact:\n  max_snapshot_bytes: 1024\n",
			wantErr: "artifact.max_snapshot_bytes is an agent-service (blowball-agent) config field",
		},
		{
			name:    "agent rejects auth",
			role:    RoleAgent,
			extra:   "auth:\n  password_required: true\n",
			wantErr: "auth is an api-service (blowball-api) config section",
		},
		{
			name:    "agent rejects onlyoffice",
			role:    RoleAgent,
			extra:   "onlyoffice:\n  secret: s\n",
			wantErr: "onlyoffice is an api-service (blowball-api) config section",
		},
		{
			name:    "agent rejects server.port",
			role:    RoleAgent,
			extra:   "server:\n  port: 9090\n  agent_port: 9091\n",
			wantErr: "server.port belongs to the api service's config",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := minimalAgentYAML
			if tt.role == RoleAPI {
				base = minimalAPIYAML
			}
			// The listener and openai cases patch the base block in place (a
			// second `server:`/`openai:` mapping would duplicate keys);
			// everything else appends.
			body := base + tt.extra
			switch tt.name {
			case "api rejects server.agent_port":
				body = strings.Replace(minimalAPIYAML, "  port: 9090\n", "  port: 9090\n  agent_port: 9091\n", 1)
			case "agent rejects server.port":
				body = strings.Replace(minimalAgentYAML, "  agent_port: 9091\n", "  port: 9090\n  agent_port: 9091\n", 1)
			case "api rejects openai.api_key":
				body = strings.Replace(minimalAPIYAML, "openai:\n", "openai:\n  api_key: sk-test\n", 1)
			case "api rejects openai.title_model":
				body = strings.Replace(minimalAPIYAML, "openai:\n", "openai:\n  title_model: gpt-4o-mini\n", 1)
			}
			_, err := Load(writeTempYAML(t, body), tt.role)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("want error containing %q, got %v", tt.wantErr, err)
			}
		})
	}
}

// TestLoadRoleSharedSectionsAllowed pins the both-services section set: the
// same shared block loads under either role.
func TestLoadRoleSharedSectionsAllowed(t *testing.T) {
	shared := `
scheduled_tasks:
  enabled: false
scheduled_resources:
  max_files: 10
skill_market:
  url: http://127.0.0.1:3/
storage:
  workspace:
    backend: local
artifact:
  version_service_url: http://127.0.0.1:8088/
messages:
  queue:
    enabled: true
`
	for _, role := range []Role{RoleAPI, RoleAgent} {
		base := minimalAgentYAML
		if role == RoleAPI {
			base = minimalAPIYAML
		}
		if _, err := Load(writeTempYAML(t, base+shared), role); err != nil {
			t.Fatalf("role %s: shared sections should load: %v", role, err)
		}
	}
}

// TestLoadStrictUnknownKeys pins the strict-decode contract: unknown keys
// (typos) fail load instead of being silently ignored.
func TestLoadStrictUnknownKeys(t *testing.T) {
	t.Run("typo top-level section", func(t *testing.T) {
		body := strings.Replace(minimalAgentYAML, "mysql:", "mysqll:", 1)
		_, err := Load(writeTempYAML(t, body), RoleAgent)
		if err == nil || !strings.Contains(err.Error(), "mysqll") {
			t.Fatalf("want unknown-field error naming mysqll, got %v", err)
		}
	})
	t.Run("typo sub-key", func(t *testing.T) {
		body := strings.Replace(minimalAgentYAML, "  secret:", "  secrett:", 1)
		_, err := Load(writeTempYAML(t, body), RoleAgent)
		if err == nil || !strings.Contains(err.Error(), "secrett") {
			t.Fatalf("want unknown-field error naming secrett, got %v", err)
		}
	})
}

// TestLoadRemovedVersionServiceURL pins the migration-pointer rejection of
// the old onlyoffice.version_service_url key under both roles.
func TestLoadRemovedVersionServiceURL(t *testing.T) {
	for _, role := range []Role{RoleAPI, RoleAgent} {
		base := minimalAPIYAML
		if role == RoleAgent {
			base = minimalAgentYAML
		}
		body := strings.Replace(base, "auth:", "onlyoffice:\n  version_service_url: http://127.0.0.1:8088/\nauth:", 1)
		if role == RoleAgent {
			body = base + "onlyoffice:\n  version_service_url: http://127.0.0.1:8088/\n"
		}
		_, err := Load(writeTempYAML(t, body), role)
		if err == nil || !strings.Contains(err.Error(), "artifact.version_service_url") {
			t.Fatalf("role %s: want migration error pointing at artifact.version_service_url, got %v", role, err)
		}
	}
}

// TestLoadRoleUnknownRole rejects any role outside the two services.
func TestLoadRoleUnknownRole(t *testing.T) {
	if _, err := Load(writeTempYAML(t, minimalAgentYAML), Role("all")); err == nil ||
		!strings.Contains(err.Error(), `unknown service role "all"`) {
		t.Fatalf("want unknown-role error, got %v", err)
	}
}

// TestLoadMinimalConfigsLoad pins that each minimal per-service config loads
// cleanly under its own role (and its listener default resolves).
func TestLoadMinimalConfigsLoad(t *testing.T) {
	cfg, err := Load(writeTempYAML(t, minimalAPIYAML), RoleAPI)
	if err != nil {
		t.Fatalf("api minimal config should load: %v", err)
	}
	if cfg.Server.Port != 9090 {
		t.Fatalf("Server.Port = %d, want 9090", cfg.Server.Port)
	}
	cfg, err = Load(writeTempYAML(t, minimalAgentYAML), RoleAgent)
	if err != nil {
		t.Fatalf("agent minimal config should load: %v", err)
	}
	if cfg.Server.AgentPort != 9091 {
		t.Fatalf("Server.AgentPort = %d, want 9091", cfg.Server.AgentPort)
	}
}
