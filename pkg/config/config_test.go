package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// writeTempYAML writes content to a temp file and returns its path.
func writeTempYAML(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write temp yaml: %v", err)
	}
	return path
}

func TestLoad_ValidConfig(t *testing.T) {
	path := writeTempYAML(t, `
server:
  agent_port: 9091
openai:
  api_key: sk-test
  base_url: https://api.openai.com/v1
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
  host: 127.0.0.1
  port: 3306
  user: user
  password: pass
  dbname: db
redis:
  addr: 127.0.0.1:6379
  password: ""
  db: 0
jwt:
  secret: "super-secret"
  expire: 7d
agents:
  confucius:
    name: Confucius
    system_prompt: "you are confucius"
    tools: [chongzhi, liang]
  subagent:
    name: Subagent
    system_prompt: "you are a generic subagent"
    tools: [read_file, write_file]
tools:
  xizhi:
    read: {enabled: true}
    write: {enabled: true}
    modify: {enabled: false}
logging:
  level: info
  format: json
`)

	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	if cfg.Server.AgentPort != 9091 {
		t.Errorf("Server.AgentPort = %d, want 9091", cfg.Server.AgentPort)
	}
	if cfg.JWT.Secret != "super-secret" {
		t.Errorf("JWT.Secret = %q, want %q", cfg.JWT.Secret, "super-secret")
	}
	if cfg.Agents.Confucius.Name != "Confucius" {
		t.Errorf("Agents.Confucius.Name = %q", cfg.Agents.Confucius.Name)
	}
	if len(cfg.Agents.Subagent.Tools) != 2 {
		t.Errorf("Agents.Subagent.Tools len = %d, want 2", len(cfg.Agents.Subagent.Tools))
	}
	if cfg.Tools.Xizhi.Modify.Enabled != false {
		t.Errorf("Tools.Xizhi.Modify.Enabled = true, want false")
	}

	d, err := cfg.JWT.ParseDuration()
	if err != nil {
		t.Fatalf("ParseDuration error: %v", err)
	}
	const day = 24 * time.Hour
	if d != 7*day {
		t.Errorf("JWT duration = %v, want %v", d, 7*day)
	}
}

func TestLoad_DynamicSubagentConfig(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
agents:
  confucius: {name: Confucius}
  subagent:
    name: Subagent
    system_prompt: "generic"
    tools: [read_file]
    max_depth: 2
    max_concurrent: 5
    max_total_per_turn: 9
    max_snapshot_bytes: 2048
    presets:
      reviewer:
        system_prompt: "review"
        tools: [read_file]
`)
	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	got := cfg.Agents.Subagent
	if got.MaxDepth != 2 || got.MaxConcurrent != 5 || got.MaxTotalPerTurn != 9 || got.MaxSnapshotBytes != 2048 {
		t.Fatalf("budgets decoded as depth=%d concurrent=%d total=%d snapshot=%d", got.MaxDepth, got.MaxConcurrent, got.MaxTotalPerTurn, got.MaxSnapshotBytes)
	}
	if len(got.Presets["reviewer"].Tools) != 1 || got.Presets["reviewer"].SystemPrompt != "review" {
		t.Fatalf("preset decoded as %+v", got.Presets["reviewer"])
	}
}

func TestLoad_DynamicSubagentDefaults(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
agents:
  confucius: {name: Confucius}
  subagent: {name: Subagent}
`)
	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	got := cfg.Agents.Subagent
	if got.MaxDepth != 1 || got.MaxConcurrent != 4 || got.MaxTotalPerTurn != 12 || got.MaxSnapshotBytes != 1<<20 {
		t.Fatalf("defaults decoded as depth=%d concurrent=%d total=%d snapshot=%d", got.MaxDepth, got.MaxConcurrent, got.MaxTotalPerTurn, got.MaxSnapshotBytes)
	}
}

func TestLoad_LegacySubagentSectionsRejected(t *testing.T) {
	for _, section := range []string{"chongzhi", "liang"} {
		t.Run(section, func(t *testing.T) {
			path := writeTempYAML(t, fmt.Sprintf(`
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
agents:
  confucius: {name: Confucius}
  subagent: {name: Subagent}
  %s: {name: Legacy}
`, section))
			_, err := Load(path, RoleAgent)
			if err == nil {
				t.Fatal("Load expected legacy section error")
			}
			for _, want := range []string{"agents." + section, "dynamic-subagents", "agents.subagent"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q does not contain %q", err.Error(), want)
				}
			}
		})
	}
}

func TestLoad_SubagentConcurrencyMustExceedDepth(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
agents:
  confucius: {name: Confucius}
  subagent: {name: Subagent, max_depth: 2, max_concurrent: 2}
`)
	_, err := Load(path, RoleAgent)
	if err == nil {
		t.Fatal("Load expected max_concurrent <= max_depth error")
	}
	if !strings.Contains(err.Error(), "must be greater than max_depth") {
		t.Fatalf("error %q does not explain deadlock guard", err)
	}
}

func TestLoad_EnvSubstitution(t *testing.T) {
	t.Setenv("TEST_VAR", "from-env")
	t.Setenv("JWT_SECRET", "env-secret")
	t.Setenv("MYSQL_DSN", "env-user:env-pass@tcp(localhost:3306)/envdb")

	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: ${MYSQL_DSN}
jwt:
  secret: ${JWT_SECRET}
  expire: 1d
agents:
  confucius: {name: Confucius}
  subagent: {name: Subagent}
`)

	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	if cfg.JWT.Secret != "env-secret" {
		t.Errorf("JWT.Secret = %q, want %q", cfg.JWT.Secret, "env-secret")
	}
	if cfg.MySQL.DSN != "env-user:env-pass@tcp(localhost:3306)/envdb" {
		t.Errorf("MySQL.DSN = %q, want env-substituted value", cfg.MySQL.DSN)
	}
}

func TestLoad_EnvSubstitution_WithDefault(t *testing.T) {
	// Ensure TEST_MISSING_VAR is genuinely unset.
	os.Unsetenv("TEST_MISSING_VAR")

	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "${TEST_MISSING_VAR:fallback-dsn}"
jwt:
  secret: "any"
`)

	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.MySQL.DSN != "fallback-dsn" {
		t.Errorf("MySQL.DSN = %q, want %q", cfg.MySQL.DSN, "fallback-dsn")
	}
}

func TestLoad_MissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "does-not-exist.yaml"), RoleAgent)
	if err == nil {
		t.Fatal("Load expected error for missing file, got nil")
	}
}

func TestLoad_InvalidSecret(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: ""
`)

	_, err := Load(path, RoleAgent)
	if err == nil {
		t.Fatal("Load expected validation error for empty jwt.secret, got nil")
	}
}

func TestLoad_InvalidDSN(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: ""
jwt:
  secret: "ok"
`)

	_, err := Load(path, RoleAgent)
	if err == nil {
		t.Fatal("Load expected validation error for empty mysql.dsn, got nil")
	}
}

func TestLoad_MCP_Valid(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
mcp:
  servers:
    - name: remote
      transport: sse
      url: http://localhost:3001/sse
      headers:
        Authorization: Bearer token
      timeout: 10s
      call_timeout: 5s
      reconnect: true
      prefix: remote_
    - name: local
      transport: stdio
      command: ./mcp-server
      args: ["--stdio"]
      env:
        KEY: value
      timeout: 20s
      call_timeout: 15s
`)

	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if len(cfg.MCP.Servers) != 2 {
		t.Fatalf("MCP.Servers len = %d, want 2", len(cfg.MCP.Servers))
	}
	remote := cfg.MCP.Servers[0]
	if remote.Name != "remote" || remote.Transport != "sse" || remote.URL != "http://localhost:3001/sse" {
		t.Errorf("unexpected remote config: %+v", remote)
	}
	if remote.Timeout != 10*time.Second || remote.CallTimeout != 5*time.Second || !remote.Reconnect || remote.Prefix != "remote_" {
		t.Errorf("unexpected remote settings: timeout=%v call_timeout=%v reconnect=%v prefix=%q", remote.Timeout, remote.CallTimeout, remote.Reconnect, remote.Prefix)
	}
	if remote.Headers["Authorization"] != "Bearer token" {
		t.Errorf("remote Authorization header = %q, want %q", remote.Headers["Authorization"], "Bearer token")
	}
	local := cfg.MCP.Servers[1]
	if local.Name != "local" || local.Transport != "stdio" || local.Command != "./mcp-server" {
		t.Errorf("unexpected local config: %+v", local)
	}
	if len(local.Args) != 1 || local.Args[0] != "--stdio" || local.Env["KEY"] != "value" {
		t.Errorf("unexpected local args/env: args=%v env=%v", local.Args, local.Env)
	}
}

func TestLoad_MCP_EnvSubstitution(t *testing.T) {
	t.Setenv("MCP_TOKEN", "secret-token")
	t.Setenv("MCP_CMD", "./env-mcp")

	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
mcp:
  servers:
    - name: sse_server
      transport: sse
      url: http://localhost:3001/sse
      headers:
        Authorization: Bearer ${MCP_TOKEN}
    - name: stdio_server
      transport: stdio
      command: ${MCP_CMD}
      env:
        API_KEY: ${MCP_TOKEN}
`)

	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if len(cfg.MCP.Servers) != 2 {
		t.Fatalf("MCP.Servers len = %d, want 2", len(cfg.MCP.Servers))
	}
	if cfg.MCP.Servers[0].Headers["Authorization"] != "Bearer secret-token" {
		t.Errorf("sse header = %q, want %q", cfg.MCP.Servers[0].Headers["Authorization"], "Bearer secret-token")
	}
	if cfg.MCP.Servers[1].Command != "./env-mcp" {
		t.Errorf("stdio command = %q, want %q", cfg.MCP.Servers[1].Command, "./env-mcp")
	}
	if cfg.MCP.Servers[1].Env["API_KEY"] != "secret-token" {
		t.Errorf("stdio env API_KEY = %q, want %q", cfg.MCP.Servers[1].Env["API_KEY"], "secret-token")
	}
}

func TestLoad_MCP_Invalid(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{
			name: "missing name",
			content: `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
mcp:
  servers:
    - transport: sse
      url: http://localhost:3001/sse
`,
		},
		{
			name: "missing transport",
			content: `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
mcp:
  servers:
    - name: remote
      url: http://localhost:3001/sse
`,
		},
		{
			name: "sse missing url",
			content: `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
mcp:
  servers:
    - name: remote
      transport: sse
`,
		},
		{
			name: "http missing url",
			content: `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
mcp:
  servers:
    - name: remote
      transport: http
`,
		},
		{
			name: "stdio missing command",
			content: `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
mcp:
  servers:
    - name: local
      transport: stdio
`,
		},
		{
			name: "unsupported transport",
			content: `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
mcp:
  servers:
    - name: remote
      transport: websocket
`,
		},
		{
			name: "duplicate name",
			content: `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
mcp:
  servers:
    - name: remote
      transport: sse
      url: http://localhost:3001/sse
    - name: remote
      transport: stdio
      command: ./mcp
`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTempYAML(t, tc.content)
			_, err := Load(path, RoleAgent)
			if err == nil {
				t.Fatalf("Load expected validation error for %q, got nil", tc.name)
			}
		})
	}
}

func TestLoad_AgentMCP_UnknownServer(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
mcp:
  servers:
    - name: remote
      transport: sse
      url: http://localhost:3001/sse
agents:
  confucius:
    name: Confucius
    mcp:
      servers:
        - name: missing
          tools: ["*"]
  subagent: {name: Subagent}
`)
	_, err := Load(path, RoleAgent)
	if err == nil {
		t.Fatal("Load expected validation error for unknown agent MCP server")
	}
}

func TestLoad_AgentMCP_EmptyServerName(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
agents:
  confucius:
    name: Confucius
    mcp:
      servers:
        - name: ""
          tools: ["*"]
  subagent: {name: Subagent}
`)
	_, err := Load(path, RoleAgent)
	if err == nil {
		t.Fatal("Load expected validation error for empty agent MCP server name")
	}
}

func TestConfig_ValidateAgentMCPTools(t *testing.T) {
	cfg := &Config{
		Agents: AgentsConfig{
			Confucius: AgentConfig{
				MCP: AgentMCPConfig{
					Servers: []AgentMCPServerConfig{
						{Name: "remote", Tools: []string{"web_search", "missing"}},
					},
				},
			},
		},
	}
	serverTools := map[string]map[string]struct{}{
		"remote": {"web_search": {}, "fetch_url": {}},
	}
	if err := cfg.ValidateAgentMCPTools(serverTools); err == nil {
		t.Fatal("expected error for unknown tool")
	}

	cfg.Agents.Confucius.MCP.Servers[0].Tools = []string{"web_search", "*"}
	if err := cfg.ValidateAgentMCPTools(serverTools); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// TestLoad_RemovedAgentModelFields: model-effort-v2 removed the per-agent
// model/thinking/reasoning_effort fields; residual keys fail load with an
// error pointing at the replacement configuration (never silently ignored).
func TestLoad_RemovedAgentModelFields(t *testing.T) {
	cases := []struct {
		name        string
		agentBlock  string
		errContains string
	}{
		{
			name:        "residual agent model",
			agentBlock:  "confucius:\n    name: Confucius\n    model: gpt-4o-mini",
			errContains: "agents.confucius.model was removed",
		},
		{
			name:        "residual agent thinking",
			agentBlock:  "confucius:\n    name: Confucius\n    thinking: true",
			errContains: "agents.confucius.thinking was removed",
		},
		{
			name:        "residual agent reasoning_effort",
			agentBlock:  "subagent:\n    name: Subagent\n    reasoning_effort: low",
			errContains: "agents.subagent.reasoning_effort was removed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTempYAML(t, fmt.Sprintf(`
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
agents:
  %s
`, tc.agentBlock))

			_, err := Load(path, RoleAgent)
			if err == nil {
				t.Fatalf("Load expected residual-field error for %q, got nil", tc.name)
			}
			if !strings.Contains(err.Error(), tc.errContains) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.errContains)
			}
		})
	}
}

// TestLoad_RemovedXizhiGlobFilesKey pins the migration signal for the removed
// tools.xizhi.glob_files key (replaced by tools.xizhi.find / xizhi_find): a
// stale config must fail fast instead of being silently ignored.
func TestLoad_RemovedXizhiGlobFilesKey(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
tools:
  xizhi:
    glob_files:
      enabled: true
`)

	_, err := Load(path, RoleAgent)
	if err == nil {
		t.Fatal("Load expected removed-key error for tools.xizhi.glob_files, got nil")
	}
	for _, want := range []string{"tools.xizhi.glob_files was removed", "tools.xizhi.find", "xizhi_find"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %q", err.Error(), want)
		}
	}
}

// TestLoad_XizhiFindToggle pins the tools.xizhi.find switch decode.
func TestLoad_XizhiFindToggle(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
tools:
  xizhi:
    find:
      enabled: true
`)

	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !cfg.Tools.Xizhi.Find.Enabled {
		t.Error("Tools.Xizhi.Find.Enabled = false, want true")
	}
}

func TestLoad_OutputSchemaConfig(t *testing.T) {
	cases := []struct {
		name        string
		openaiExtra string
		agentBlock  string
		wantErr     bool
		errContains string
	}{
		{
			name:        "output_schema with none default is valid",
			openaiExtra: "  any_output_schema: true\n",
			agentBlock:  "subagent:\n    name: Subagent\n    output_schema: '{\"type\":\"object\"}'",
			wantErr:     false,
		},
		{
			name:        "output_schema with non-none default rejected",
			openaiExtra: "  any_output_schema: true\n  default_reasoning_effort: high\n",
			agentBlock:  "subagent:\n    name: Subagent\n    output_schema: '{\"type\":\"object\"}'",
			wantErr:     true,
			errContains: "output_schema conflicts with openai.default_reasoning_effort",
		},
		{
			name:        "invalid JSON output_schema rejected",
			openaiExtra: "  any_output_schema: true\n",
			agentBlock:  "subagent:\n    name: Subagent\n    output_schema: 'not-json'",
			wantErr:     true,
			errContains: "output_schema",
		},
		{
			name:        "retry negative max_attempts rejected",
			agentBlock:  "subagent:\n    name: Subagent\n    retry:\n        enabled: true\n        max_attempts: -1",
			wantErr:     true,
			errContains: "max_attempts",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTempYAML(t, fmt.Sprintf(`
openai:
  api_key: sk-test
%s  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
agents:
  confucius: {name: Confucius}
  %s
`, tc.openaiExtra, tc.agentBlock))

			cfg, err := Load(path, RoleAgent)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("Load expected error for %q, got nil", tc.name)
				}
				if tc.errContains != "" && !strings.Contains(err.Error(), tc.errContains) {
					t.Fatalf("error %q does not contain %q", err.Error(), tc.errContains)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load returned error: %v", err)
			}
			_ = cfg
		})
	}
}

// TestLoad_RetryDefaults verifies the per-agent retry defaults (llm-round-retry):
// all three agents default to retry-enabled with the standard backoff and
// max_attempts=3, and an explicit retry block is respected.
func TestLoad_RetryDefaults(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
agents:
  confucius: {name: Confucius}
  subagent: {name: Subagent}
`)
	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	// All three agents default to retry-enabled with standard backoffs and
	// max_attempts=3 (1 original + 2 retries). Chongzhi's dispatch-level retry
	// safety is carried by the ToolCallTracker gate, not the enabled flag.
	for _, tc := range []struct {
		name  string
		retry AgentRetryConfig
	}{
		{"Confucius", cfg.Agents.Confucius.Retry},
		{"Subagent", cfg.Agents.Subagent.Retry},
	} {
		if !tc.retry.Enabled {
			t.Errorf("%s retry should default to enabled", tc.name)
		}
		if tc.retry.MaxAttempts != defaultRetryMaxAttempts {
			t.Errorf("%s MaxAttempts = %d, want %d", tc.name, tc.retry.MaxAttempts, defaultRetryMaxAttempts)
		}
		if tc.retry.InitialBackoff != defaultRetryInitialBackoff {
			t.Errorf("%s InitialBackoff = %v, want %v", tc.name, tc.retry.InitialBackoff, defaultRetryInitialBackoff)
		}
		if tc.retry.MaxBackoff != defaultRetryMaxBackoff {
			t.Errorf("%s MaxBackoff = %v, want %v", tc.name, tc.retry.MaxBackoff, defaultRetryMaxBackoff)
		}
	}
	if defaultRetryMaxAttempts != 3 {
		t.Errorf("defaultRetryMaxAttempts = %d, want 3", defaultRetryMaxAttempts)
	}
}

// TestLoad_RetryExplicitDisable verifies an explicit retry: {enabled: false}
// block survives the defaults for every agent (the zero-value-override rule
// only fires when the whole block is zero).
func TestLoad_RetryExplicitDisable(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
agents:
  confucius:
    name: Confucius
    retry: {enabled: false}
  subagent:
    name: Subagent
    retry: {enabled: false}
`)
	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	for _, tc := range []struct {
		name  string
		retry AgentRetryConfig
	}{
		{"Confucius", cfg.Agents.Confucius.Retry},
		{"Subagent", cfg.Agents.Subagent.Retry},
	} {
		if tc.retry.Enabled {
			t.Errorf("%s explicit retry.enabled=false must be preserved", tc.name)
		}
		if tc.retry.MaxAttempts != 0 {
			t.Errorf("%s MaxAttempts = %d, want 0 (defaults only apply when enabled)", tc.name, tc.retry.MaxAttempts)
		}
	}
}

func TestLoad_ExecutorConfig(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
tools:
  executor:
    bash:
      enabled: true
      timeout: 45s
      max_output_bytes: 8192
      allowed_env_patterns: ["PATH", "HOME"]
      network: true
`)

	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	bash := cfg.Tools.Executor.Bash
	if !bash.Enabled {
		t.Error("Tools.Executor.Bash.Enabled = false, want true")
	}
	if bash.Timeout != 45*time.Second {
		t.Errorf("Tools.Executor.Bash.Timeout = %v, want 45s", bash.Timeout)
	}
	if bash.MaxOutputBytes != 8192 {
		t.Errorf("Tools.Executor.Bash.MaxOutputBytes = %d, want 8192", bash.MaxOutputBytes)
	}
	if len(bash.AllowedEnvPatterns) != 2 || bash.AllowedEnvPatterns[0] != "PATH" {
		t.Errorf("unexpected bash env patterns: %v", bash.AllowedEnvPatterns)
	}
	if !bash.NetworkEnabled() {
		t.Error("Tools.Executor.Bash.Network = false, want true")
	}
}

// TestLoad_ExecutorEnv pins the executor-tools spec's operator env-literal
// requirement: valid env round-trips, an empty map is a zero-behavior-change,
// and values are subject to the global ${VAR} / ${VAR:default} expansion applied
// to the whole YAML document at load (secrets may reference the host env).
func TestLoad_ExecutorEnv(t *testing.T) {
	t.Run("valid env passes and round-trips", func(t *testing.T) {
		path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
tools:
  executor:
    bash:
      enabled: true
      env:
        PIP_INDEX_URL: "https://pypi.example.com/simple"
        NODE_USE_ENV_PROXY: "1"
`)
		cfg, err := Load(path, RoleAgent)
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		env := cfg.Tools.Executor.Bash.Env
		if got, want := env["PIP_INDEX_URL"], "https://pypi.example.com/simple"; got != want {
			t.Errorf("env[PIP_INDEX_URL] = %q, want %q", got, want)
		}
		if got, want := env["NODE_USE_ENV_PROXY"], "1"; got != want {
			t.Errorf("env[NODE_USE_ENV_PROXY] = %q, want %q", got, want)
		}
	})

	t.Run("empty map is zero behavior change", func(t *testing.T) {
		path := writeTempYAML(t, minimalValidYAML+`
tools:
  executor:
    bash:
      env: {}
`)
		if _, err := Load(path, RoleAgent); err != nil {
			t.Fatalf("Load with empty env map returned error: %v", err)
		}
	})

	t.Run("${VAR} value expands from host environment", func(t *testing.T) {
		t.Setenv("BLOWBALL_TEST_HOST_VAR", "from-host")
		path := writeTempYAML(t, minimalValidYAML+`
tools:
  executor:
    bash:
      env:
        KEY: "${BLOWBALL_TEST_HOST_VAR}"
`)
		cfg, err := Load(path, RoleAgent)
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		if got, want := cfg.Tools.Executor.Bash.Env["KEY"], "from-host"; got != want {
			t.Errorf("env[KEY] = %q, want %q (host var expansion)", got, want)
		}
	})

	t.Run("${VAR:default} value expands with default when unset", func(t *testing.T) {
		os.Unsetenv("BLOWBALL_TEST_UNSET_VAR")
		path := writeTempYAML(t, minimalValidYAML+`
tools:
  executor:
    bash:
      env:
        LOG_LEVEL: "${BLOWBALL_TEST_UNSET_VAR:info}"
`)
		cfg, err := Load(path, RoleAgent)
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		if got, want := cfg.Tools.Executor.Bash.Env["LOG_LEVEL"], "info"; got != want {
			t.Errorf("env[LOG_LEVEL] = %q, want %q (default expansion)", got, want)
		}
	})
}

// TestLoad_ExecutorEnvRejections pins the fail-fast env guards: HOME is a
// reserved key and an invalid key name (space, empty, or digit-led) is rejected
// at config load, in the ParseMounts style.
func TestLoad_ExecutorEnvRejections(t *testing.T) {
	cases := []struct {
		name    string
		entry   string
		wantErr string
	}{
		{"HOME reserved", "HOME: /custom\n", "HOME is reserved"},
		{"key with space", `"bad key": v` + "\n", "invalid key name"},
		{"empty key", `"": v` + "\n", "invalid key name"},
		{"digit-led key", `"1ABC": v` + "\n", "invalid key name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			block := "tools:\n  executor:\n    bash:\n      env:\n        " + tc.entry
			_, err := Load(writeTempYAML(t, minimalValidYAML+block), RoleAgent)
			if err == nil {
				t.Fatalf("Load expected error, got nil")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestLoad_ExecutorConfigDefaults(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
tools:
  executor:
    bash:
      enabled: true
`)

	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	bash := cfg.Tools.Executor.Bash
	if bash.Timeout != 30*time.Second {
		t.Errorf("Tools.Executor.Bash.Timeout default = %v, want 30s", bash.Timeout)
	}
	if bash.MaxOutputBytes != 65536 {
		t.Errorf("Tools.Executor.Bash.MaxOutputBytes default = %d, want 65536", bash.MaxOutputBytes)
	}
	if !bash.NetworkEnabled() {
		t.Error("Tools.Executor.Bash.Network default = false, want true")
	}
	if len(bash.AllowedEnvPatterns) == 0 {
		t.Error("Tools.Executor.Bash.AllowedEnvPatterns should have defaults")
	}
}

// TestLoad_ExecutorConfig_ResidualPythonPipBlocksRejected pins the
// strict-unknown-key contract (split-service-configs): residual
// tools.executor.python / tools.executor.pip blocks (left over after upgrading
// a config that pre-dates the executor slim-down) are no longer silently
// ignored — the strict decode fails naming the unknown field. Python/pip run
// via bash.
func TestLoad_ExecutorConfig_ResidualPythonPipBlocksRejected(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
tools:
  executor:
    bash:
      enabled: true
    python:
      enabled: true
    pip:
      enabled: true
      index_url: https://pypi.tuna.tsinghua.edu.cn/simple
`)

	_, err := Load(path, RoleAgent)
	if err == nil || !strings.Contains(err.Error(), "python") {
		t.Fatalf("expected an unknown-field error naming python, got %v", err)
	}
	// Without the residual blocks the config loads and bash stays enabled.
	path = writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
tools:
  executor:
    bash:
      enabled: true
`)
	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !cfg.Tools.Executor.Bash.Enabled {
		t.Error("bash should remain enabled")
	}
}

func TestConfig_ValidateAgentSkills(t *testing.T) {
	cfg := &Config{
		Agents: AgentsConfig{
			Confucius: AgentConfig{Skills: []string{"coding-style"}},
		},
	}
	hasSkill := func(name, userID string) bool {
		if name == "coding-style" {
			return true
		}
		return false
	}
	if err := cfg.ValidateAgentSkills("", hasSkill); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	cfg.Agents.Confucius.Skills = []string{"unknown"}
	if err := cfg.ValidateAgentSkills("", hasSkill); err == nil {
		t.Fatal("expected error for unknown skill")
	}
}

func TestLoad_LoggingDefaults(t *testing.T) {
	// No logging block at all: defaults must populate.
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
`)

	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	if cfg.Logging.Format != "json" {
		t.Errorf("Logging.Format default = %q, want %q", cfg.Logging.Format, "json")
	}
	if len(cfg.Logging.Output) != 2 || cfg.Logging.Output[0] != "stderr" || cfg.Logging.Output[1] != "file" {
		t.Errorf("Logging.Output default = %v, want [stderr file]", cfg.Logging.Output)
	}
	def := DefaultLogFileConfig()
	if cfg.Logging.File.MaxSizeMB != def.MaxSizeMB {
		t.Errorf("Logging.File.MaxSizeMB default = %d, want %d", cfg.Logging.File.MaxSizeMB, def.MaxSizeMB)
	}
	if cfg.Logging.File.MaxBackups != def.MaxBackups {
		t.Errorf("Logging.File.MaxBackups default = %d, want %d", cfg.Logging.File.MaxBackups, def.MaxBackups)
	}
	if cfg.Logging.File.MaxAgeDays != def.MaxAgeDays {
		t.Errorf("Logging.File.MaxAgeDays default = %d, want %d", cfg.Logging.File.MaxAgeDays, def.MaxAgeDays)
	}
}

func TestLoad_LoggingInvalidFormat(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
logging:
  format: xml
`)

	_, err := Load(path, RoleAgent)
	if err == nil {
		t.Fatal("Load expected validation error for invalid logging.format, got nil")
	}
	if !strings.Contains(err.Error(), "logging.format") {
		t.Errorf("error %q does not mention logging.format", err.Error())
	}
}

func TestLoad_LoggingInvalidOutput(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
logging:
  output: ["syslog"]
`)

	_, err := Load(path, RoleAgent)
	if err == nil {
		t.Fatal("Load expected validation error for invalid logging.output sink, got nil")
	}
	if !strings.Contains(err.Error(), "logging.output") {
		t.Errorf("error %q does not mention logging.output", err.Error())
	}
}

func TestLoad_LoggingExplicitValues(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
logging:
  level: debug
  format: console
  output: ["stdout"]
  file:
    max_size_mb: 5
    max_backups: 2
    max_age_days: 7
    compress: true
`)

	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}

	if cfg.Logging.Format != "console" {
		t.Errorf("Logging.Format = %q, want console", cfg.Logging.Format)
	}
	if len(cfg.Logging.Output) != 1 || cfg.Logging.Output[0] != "stdout" {
		t.Errorf("Logging.Output = %v, want [stdout]", cfg.Logging.Output)
	}
	if cfg.Logging.File.MaxSizeMB != 5 {
		t.Errorf("Logging.File.MaxSizeMB = %d, want 5", cfg.Logging.File.MaxSizeMB)
	}
	if !cfg.Logging.File.Compress {
		t.Error("Logging.File.Compress = false, want true")
	}
}

func TestAuthIsPasswordRequired_DefaultsToTrue(t *testing.T) {
	// Omitting auth.password_required must preserve the password-based default.
	var cfg AuthConfig
	if !cfg.IsPasswordRequired() {
		t.Error("IsPasswordRequired() = false for unset value, want true (default)")
	}

	off := false
	cfg = AuthConfig{PasswordRequired: &off}
	if cfg.IsPasswordRequired() {
		t.Error("IsPasswordRequired() = true for explicit false, want false")
	}

	on := true
	cfg = AuthConfig{PasswordRequired: &on}
	if !cfg.IsPasswordRequired() {
		t.Error("IsPasswordRequired() = false for explicit true, want true")
	}
}

func TestLoad_AuthPasswordRequired(t *testing.T) {
	t.Run("explicit false loads", func(t *testing.T) {
		path := writeTempYAML(t, `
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
  password_required: false
jwt:
  secret: "super-secret"
  expire: 7d
`)
		cfg, err := Load(path, RoleAPI)
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		if cfg.Auth.IsPasswordRequired() {
			t.Fatal("IsPasswordRequired() = true, want false")
		}
	})

	t.Run("omitted defaults to true", func(t *testing.T) {
		path := writeTempYAML(t, `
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
`)
		cfg, err := Load(path, RoleAgent)
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		if !cfg.Auth.IsPasswordRequired() {
			t.Fatal("IsPasswordRequired() = false, want true (default)")
		}
	})
}

func TestLoad_StorageBackendDefault(t *testing.T) {
	// Omitting storage entirely must default to "local" (zero-behavior-change).
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
`)
	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Storage.Workspace.Backend != WorkspaceBackendLocal {
		t.Errorf("Storage.Workspace.Backend = %q, want %q", cfg.Storage.Workspace.Backend, WorkspaceBackendLocal)
	}
	if cfg.Storage.Workspace.IsShared() {
		t.Error("IsShared() = true, want false for default local backend")
	}
}

func TestLoad_StorageBackendShared(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
storage:
  workspace:
    backend: shared
`)
	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Storage.Workspace.Backend != WorkspaceBackendShared {
		t.Errorf("Storage.Workspace.Backend = %q, want %q", cfg.Storage.Workspace.Backend, WorkspaceBackendShared)
	}
	if !cfg.Storage.Workspace.IsShared() {
		t.Error("IsShared() = false, want true")
	}
}

func TestLoad_StorageBackendEnvSubstitution(t *testing.T) {
	// storage.workspace.backend must honor ${VAR} expansion like other fields.
	t.Setenv("WS_BACKEND", "shared")
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
storage:
  workspace:
    backend: ${WS_BACKEND}
`)
	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !cfg.Storage.Workspace.IsShared() {
		t.Errorf("Storage.Workspace.Backend = %q, want shared after expansion", cfg.Storage.Workspace.Backend)
	}
}

func TestLoad_StorageBackendInvalid(t *testing.T) {
	// An unrecognized backend fails fast at load time. "" is NOT in this list:
	// an empty value is valid because it defaults to "local".
	for _, b := range []string{"nfs", "s3", "object-store"} {
		path := writeTempYAML(t, fmt.Sprintf(`
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
storage:
  workspace:
    backend: %q
`, b))
		_, err := Load(path, RoleAgent)
		if err == nil {
			t.Fatalf("Load expected validation error for backend %q, got nil", b)
		}
		if !strings.Contains(err.Error(), "storage.workspace.backend") {
			t.Errorf("error %q does not mention storage.workspace.backend", err.Error())
		}
	}
}

func TestWorkspaceStorageConfig_NormalizesCase(t *testing.T) {
	// Backend is lower-cased on load so "Shared" / "LOCAL" are accepted.
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
storage:
  workspace:
    backend: SHARED
`)
	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !cfg.Storage.Workspace.IsShared() {
		t.Errorf("Storage.Workspace.Backend = %q, want shared after normalization", cfg.Storage.Workspace.Backend)
	}
}

// minimalValidYAML is the smallest config that passes validation; sandbox /
// landlock-focused tests append their own block to it. The openai.models
// catalog is mandatory (model-effort-v2).
const minimalValidYAML = `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
`

func TestLoad_LandlockDefaults(t *testing.T) {
	// Omitting the landlock block reproduces the pre-configurability baseline.
	cfg, err := Load(writeTempYAML(t, minimalValidYAML), RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !cfg.Landlock.IsEnabled() {
		t.Error("Landlock.IsEnabled() = false, want true (default)")
	}
	if got, want := cfg.Landlock.SystemReadOnly, DefaultLandlockSystemReadOnly(); !sliceEq(got, want) {
		t.Errorf("Landlock.SystemReadOnly = %v, want %v", got, want)
	}
	// The landlock baseline includes /proc (process-scope restriction needs it).
	if !containsStr(cfg.Landlock.SystemReadOnly, "/proc") {
		t.Errorf("Landlock.SystemReadOnly = %v, want it to contain /proc", cfg.Landlock.SystemReadOnly)
	}
	if len(cfg.Landlock.ExtraReadWrite) != 0 || len(cfg.Landlock.ExtraReadOnly) != 0 {
		t.Errorf("Landlock extra_* should default to empty, got rw=%v ro=%v", cfg.Landlock.ExtraReadWrite, cfg.Landlock.ExtraReadOnly)
	}
}

func TestLoad_LandlockExplicit(t *testing.T) {
	t.Run("enabled false disables", func(t *testing.T) {
		cfg, err := Load(writeTempYAML(t, minimalValidYAML+`
landlock:
  enabled: false
`), RoleAgent)
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		if cfg.Landlock.IsEnabled() {
			t.Fatal("Landlock.IsEnabled() = true, want false")
		}
	})

	t.Run("extra dirs load", func(t *testing.T) {
		cfg, err := Load(writeTempYAML(t, minimalValidYAML+`
landlock:
  extra_read_write: ["/var/cache/blowball"]
  extra_read_only: ["/opt/data"]
`), RoleAgent)
		if err != nil {
			t.Fatalf("Load returned error: %v", err)
		}
		if got, want := cfg.Landlock.ExtraReadWrite, []string{"/var/cache/blowball"}; !sliceEq(got, want) {
			t.Errorf("ExtraReadWrite = %v, want %v", got, want)
		}
		if got, want := cfg.Landlock.ExtraReadOnly, []string{"/opt/data"}; !sliceEq(got, want) {
			t.Errorf("ExtraReadOnly = %v, want %v", got, want)
		}
	})
}

func TestLoad_LandlockValidation(t *testing.T) {
	cases := []struct {
		name    string
		block   string
		wantErr string
	}{
		{"relative extra_read_write", "landlock:\n  extra_read_write: [\"data/models\"]\n", "absolute"},
		{"relative extra_read_only", "landlock:\n  extra_read_only: [\"rel\"]\n", "absolute"},
		{"relative system_read_only", "landlock:\n  system_read_only: [\"rel\"]\n", "absolute"},
		{"broad extra_read_write", "landlock:\n  extra_read_write: [\"/\"]\n", "too broad"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTempYAML(t, minimalValidYAML+tc.block), RoleAgent)
			if err == nil {
				t.Fatalf("Load expected error, got nil")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestLoad_SandboxDefaults(t *testing.T) {
	// Omitting the sandbox block reproduces the pre-configurability baseline.
	cfg, err := Load(writeTempYAML(t, minimalValidYAML), RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if got, want := cfg.Tools.Executor.Sandbox.SystemReadOnly, DefaultExecutorSystemReadOnly(); !sliceEq(got, want) {
		t.Errorf("Sandbox.SystemReadOnly = %v, want %v", got, want)
	}
	// The executor baseline does NOT include /proc (bwrap synthesizes it).
	if containsStr(cfg.Tools.Executor.Sandbox.SystemReadOnly, "/proc") {
		t.Errorf("Sandbox.SystemReadOnly = %v, must not contain /proc", cfg.Tools.Executor.Sandbox.SystemReadOnly)
	}
}

func TestLoad_SandboxExtraMountsParsed(t *testing.T) {
	cfg, err := Load(writeTempYAML(t, minimalValidYAML+`
tools:
  executor:
    sandbox:
      extra_read_only:
        - "/opt/models"
        - "/srv/datasets:/data"
      extra_read_write:
        - "/srv/cache"
`), RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	ro := cfg.Tools.Executor.Sandbox.ExtraReadOnlyMounts
	if len(ro) != 2 || ro[0] != (MountSpec{Host: "/opt/models", Target: "/opt/models"}) || ro[1] != (MountSpec{Host: "/srv/datasets", Target: "/data"}) {
		t.Errorf("ExtraReadOnlyMounts = %v, want [{/opt/models /opt/models} {/srv/datasets /data}]", ro)
	}
	rw := cfg.Tools.Executor.Sandbox.ExtraReadWriteMounts
	if len(rw) != 1 || rw[0] != (MountSpec{Host: "/srv/cache", Target: "/srv/cache"}) {
		t.Errorf("ExtraReadWriteMounts = %v, want [{/srv/cache /srv/cache}]", rw)
	}
}

func TestLoad_SandboxValidation(t *testing.T) {
	cases := []struct {
		name    string
		block   string
		wantErr string
	}{
		{"broad extra_read_write", "tools:\n  executor:\n    sandbox:\n      extra_read_write: [\"/\"]\n", "too broad"},
		{"relative host", "tools:\n  executor:\n    sandbox:\n      extra_read_only: [\"data/models\"]\n", "absolute"},
		{"empty host:target target", "tools:\n  executor:\n    sandbox:\n      extra_read_only: [\"/opt/models:\"]\n", "empty"},
		{"target conflicts /workspace", "tools:\n  executor:\n    sandbox:\n      extra_read_only: [\"/x:/workspace\"]\n", "conflict"},
		{"target conflicts /home", "tools:\n  executor:\n    sandbox:\n      extra_read_write: [\"/x:/home\"]\n", "conflict"},
		{"target conflicts system baseline", "tools:\n  executor:\n    sandbox:\n      system_read_only: [\"/usr\"]\n      extra_read_only: [\"/x:/usr\"]\n", "conflict"},
		{"relative system_read_only", "tools:\n  executor:\n    sandbox:\n      system_read_only: [\"rel\"]\n", "absolute"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTempYAML(t, minimalValidYAML+tc.block), RoleAgent)
			if err == nil {
				t.Fatalf("Load expected error, got nil")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestParseMounts(t *testing.T) {
	t.Run("host only defaults target to host", func(t *testing.T) {
		got, err := ParseMounts([]string{"/opt/models"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 || got[0] != (MountSpec{Host: "/opt/models", Target: "/opt/models"}) {
			t.Errorf("ParseMounts = %v, want [{/opt/models /opt/models}]", got)
		}
	})
	t.Run("host:target custom target", func(t *testing.T) {
		got, err := ParseMounts([]string{"/srv/datasets:/data"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 1 || got[0] != (MountSpec{Host: "/srv/datasets", Target: "/data"}) {
			t.Errorf("ParseMounts = %v, want [{/srv/datasets /data}]", got)
		}
	})
	t.Run("empty", func(t *testing.T) {
		got, err := ParseMounts(nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("ParseMounts(nil) = %v, want empty", got)
		}
	})
	t.Run("relative host rejected", func(t *testing.T) {
		if _, err := ParseMounts([]string{"data/models"}); err == nil {
			t.Fatal("expected error for relative host, got nil")
		}
	})
	t.Run("empty entry rejected", func(t *testing.T) {
		if _, err := ParseMounts([]string{""}); err == nil {
			t.Fatal("expected error for empty entry, got nil")
		}
	})
	t.Run("empty target rejected", func(t *testing.T) {
		if _, err := ParseMounts([]string{"/opt/models:"}); err == nil {
			t.Fatal("expected error for empty target, got nil")
		}
	})
}

func TestValidateLandlockRW(t *testing.T) {
	if err := ValidateLandlockRW(true, nil, nil); err == nil {
		t.Error("expected error for enabled landlock with no RW dirs")
	}
	if err := ValidateLandlockRW(true, []string{"/d/data", "/d/logs", "/d/skills"}, nil); err != nil {
		t.Errorf("unexpected error with default RW dirs: %v", err)
	}
	if err := ValidateLandlockRW(true, nil, []string{"/extra"}); err != nil {
		t.Errorf("unexpected error with extra RW dir: %v", err)
	}
	// Disabled landlock never errors regardless of the RW set.
	if err := ValidateLandlockRW(false, nil, nil); err != nil {
		t.Errorf("unexpected error for disabled landlock: %v", err)
	}
}

func TestLandlockIsEnabled_DefaultsToTrue(t *testing.T) {
	var l LandlockConfig
	if !l.IsEnabled() {
		t.Error("IsEnabled() = false for unset value, want true (default)")
	}
	off := false
	l = LandlockConfig{Enabled: &off}
	if l.IsEnabled() {
		t.Error("IsEnabled() = true for explicit false, want false")
	}
	on := true
	l = LandlockConfig{Enabled: &on}
	if !l.IsEnabled() {
		t.Error("IsEnabled() = false for explicit true, want true")
	}
}

// sliceEq reports whether two string slices are element-wise equal.
func sliceEq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// containsStr reports whether s contains v.
func containsStr(s []string, v string) bool {
	return slices.Contains(s, v)
}

func TestLoad_MessagesDefaults(t *testing.T) {
	// Omitting the messages block must leave max_input_tokens unset (the
	// pointer stays nil; the resolved limit is the 5000 default).
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
`)
	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	// An unset max_input_tokens resolves to the default 5000 (detection on)
	// while the raw pointer stays nil (the "unset" signal).
	if got := cfg.Messages.MaxInputTokensLimit(); got != 5000 {
		t.Errorf("Messages.MaxInputTokensLimit() = %d, want 5000 (default)", got)
	}
	if cfg.Messages.MaxInputTokens != nil {
		t.Errorf("Messages.MaxInputTokens = %v, want nil when unset", *cfg.Messages.MaxInputTokens)
	}
}

// TestLoad_MessagesFlusherKnobsRejected covers the retired write-behind
// flusher knobs: any residue of messages.flush_interval /
// messages.flush_batch_size fails config load with a migration pointer.
func TestLoad_MessagesFlusherKnobsRejected(t *testing.T) {
	for _, key := range []string{"flush_interval", "flush_batch_size"} {
		t.Run(key, func(t *testing.T) {
			path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
messages:
  `+key+`: 500
`)
			_, err := Load(path, RoleAgent)
			if err == nil {
				t.Fatalf("Load with messages.%s succeeded, want rejection", key)
			}
			if !strings.Contains(err.Error(), "messages."+key) {
				t.Errorf("error %q does not name messages.%s", err, key)
			}
		})
	}
}

// TestLoad_MessagesMaxInputTokens covers the explicit max_input_tokens forms:
// a positive value wins verbatim and an explicit 0 means detection disabled
// (both distinct from unset → default 5000).
func TestLoad_MessagesMaxInputTokens(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		wantLim int
		wantSet bool
	}{
		{
			name: "explicit positive wins",
			yaml: `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
messages:
  max_input_tokens: 20000
`,
			wantLim: 20000,
			wantSet: true,
		},
		{
			name: "explicit zero disables",
			yaml: `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
messages:
  max_input_tokens: 0
`,
			wantLim: 0,
			wantSet: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTempYAML(t, tc.yaml)
			cfg, err := Load(path, RoleAgent)
			if err != nil {
				t.Fatalf("Load returned error: %v", err)
			}
			if got := cfg.Messages.MaxInputTokensLimit(); got != tc.wantLim {
				t.Errorf("MaxInputTokensLimit() = %d, want %d", got, tc.wantLim)
			}
			if (cfg.Messages.MaxInputTokens != nil) != tc.wantSet {
				t.Errorf("MaxInputTokens set = %v, want %v", cfg.Messages.MaxInputTokens != nil, tc.wantSet)
			}
		})
	}
}

func TestLoad_MessagesNegativeRejected(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "negative max_input_tokens",
			yaml: `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
messages:
  max_input_tokens: -1
`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTempYAML(t, tc.yaml)
			if _, err := Load(path, RoleAgent); err == nil {
				t.Fatal("Load accepted a non-positive messages value, want load-time rejection")
			}
		})
	}
}

// TestLoad_MessagesQueue covers the `messages.queue` sub-block
// (session-message-queue): omitted → disabled with the default depth cap
// (byte-for-zero behavior), explicit values win, and any explicit
// non-positive max_depth is rejected at load (unlike max_input_tokens there is
// no "0 = disable" — enabled is the switch).
func TestLoad_MessagesQueue(t *testing.T) {
	cases := []struct {
		name      string
		yaml      string
		wantOn    bool
		wantDepth int
		wantSet   bool
	}{
		{
			name: "omitted block stays disabled",
			yaml: `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
`,
			wantOn:    false,
			wantDepth: 8,
			wantSet:   false,
		},
		{
			name: "enabled with explicit depth",
			yaml: `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
messages:
  queue:
    enabled: true
    max_depth: 3
`,
			wantOn:    true,
			wantDepth: 3,
			wantSet:   true,
		},
		{
			name: "enabled with default depth",
			yaml: `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
messages:
  queue:
    enabled: true
`,
			wantOn:    true,
			wantDepth: 8,
			wantSet:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTempYAML(t, tc.yaml)
			cfg, err := Load(path, RoleAgent)
			if err != nil {
				t.Fatalf("Load returned error: %v", err)
			}
			if cfg.Messages.Queue.Enabled != tc.wantOn {
				t.Errorf("Messages.Queue.Enabled = %v, want %v", cfg.Messages.Queue.Enabled, tc.wantOn)
			}
			if got := cfg.Messages.QueueMaxDepthLimit(); got != tc.wantDepth {
				t.Errorf("QueueMaxDepthLimit() = %d, want %d", got, tc.wantDepth)
			}
			if (cfg.Messages.Queue.MaxDepth != nil) != tc.wantSet {
				t.Errorf("Queue.MaxDepth set = %v, want %v", cfg.Messages.Queue.MaxDepth != nil, tc.wantSet)
			}
		})
	}
}

func TestLoad_MessagesQueueInvalidDepth(t *testing.T) {
	for _, depth := range []string{"0", "-1"} {
		t.Run("max_depth "+depth, func(t *testing.T) {
			path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
messages:
  queue:
    enabled: true
    max_depth: `+depth+`
`)
			if _, err := Load(path, RoleAgent); err == nil {
				t.Fatal("Load accepted a non-positive messages.queue.max_depth, want load-time rejection")
			}
		})
	}
}

// TestLoad_MemoryDisabledByDefault verifies the omitted `memory:` block is a
// no-op: disabled with zero behavior change (cross-session-memory capability).
func TestLoad_MemoryDisabledByDefault(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
`)
	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Memory.Enabled {
		t.Error("memory should default to disabled when the block is omitted")
	}
	// Defaults are filled even for a disabled block so a later enable-flip in
	// config picks up sane values; only Enabled stays off.
	if cfg.Memory.Account != defaultMemoryAccount {
		t.Errorf("Account = %q, want %q", cfg.Memory.Account, defaultMemoryAccount)
	}
	if cfg.Memory.RecallLimit != defaultMemoryRecallLimit {
		t.Errorf("RecallLimit = %d, want %d", cfg.Memory.RecallLimit, defaultMemoryRecallLimit)
	}
}

// TestLoad_MemoryEnabledWithDefaults verifies an enabled minimal block loads
// with the documented defaults.
func TestLoad_MemoryEnabledWithDefaults(t *testing.T) {
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
memory:
  enabled: true
  base_url: http://127.0.0.1:1933
`)
	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !cfg.Memory.Enabled {
		t.Fatal("memory should be enabled")
	}
	want := MemoryConfig{
		Enabled:           true,
		BaseURL:           "http://127.0.0.1:1933",
		Account:           defaultMemoryAccount,
		RecallLimit:       defaultMemoryRecallLimit,
		RecallTokenBudget: defaultMemoryRecallBudget,
		RecallTimeout:     defaultMemoryRecallTimeout,
		CaptureTimeout:    defaultMemoryCaptureTimeout,
		MaxCaptureBytes:   defaultMemoryMaxCaptureBytes,
	}
	if cfg.Memory != want {
		t.Errorf("Memory = %+v, want %+v", cfg.Memory, want)
	}
}

// TestLoad_MemoryRejections collects the enabled-state validation failures:
// missing base_url, non-absolute URL, unsupported scheme, negative knobs.
// A DISABLED block carrying the same stale values must keep loading.
func TestLoad_MemoryRejections(t *testing.T) {
	base := `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
`
	cases := []struct {
		name string
		yaml string
	}{
		{"enabled without base_url", base + `
memory:
  enabled: true
`},
		{"relative base_url", base + `
memory:
  enabled: true
  base_url: 127.0.0.1:1933
`},
		{"unsupported scheme", base + `
memory:
  enabled: true
  base_url: "ftp://127.0.0.1:1933"
`},
		{"negative recall_limit", base + `
memory:
  enabled: true
  base_url: http://127.0.0.1:1933
  recall_limit: -1
`},
		{"negative recall_timeout", base + `
memory:
  enabled: true
  base_url: http://127.0.0.1:1933
  recall_timeout: -1s
`},
		{"negative max_capture_bytes", base + `
memory:
  enabled: true
  base_url: http://127.0.0.1:1933
  max_capture_bytes: -100
`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeTempYAML(t, tc.yaml)
			if _, err := Load(path, RoleAgent); err == nil {
				t.Fatal("Load accepted an invalid memory block, want load-time rejection")
			}
		})
	}

	// The same stale values on a disabled block load fine (validate only
	// guards the enabled state, mirroring the Webfetch default-off precedent).
	path := writeTempYAML(t, base+`
memory:
  enabled: false
  base_url: "not a url"
  recall_limit: -3
`)
	if _, err := Load(path, RoleAgent); err != nil {
		t.Fatalf("Load rejected a disabled memory block: %v", err)
	}
}

// TestLoad_SkillMarketDisabledWhenOmitted verifies the block-omitted and
// empty-url shapes both load as fully OFF with the duration defaults filled.
func TestLoad_SkillMarketDisabledWhenOmitted(t *testing.T) {
	base := `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
`
	for name, extra := range map[string]string{
		"block omitted": "",
		"empty url": `
skill_market:
  url: ""
`,
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := Load(writeTempYAML(t, base+extra), RoleAgent)
			if err != nil {
				t.Fatalf("Load returned error: %v", err)
			}
			if cfg.SkillMarket.IsEnabled() {
				t.Error("skill_market should be disabled")
			}
			// Duration defaults fill even for a disabled block (the memory
			// precedent) so a later enable-flip picks up sane values.
			if cfg.SkillMarket.Timeout != defaultSkillMarketTimeout {
				t.Errorf("Timeout = %s, want %s", cfg.SkillMarket.Timeout, defaultSkillMarketTimeout)
			}
			if cfg.SkillMarket.CacheTTL != defaultSkillMarketCacheTTL {
				t.Errorf("CacheTTL = %s, want %s", cfg.SkillMarket.CacheTTL, defaultSkillMarketCacheTTL)
			}
		})
	}
}

// TestLoad_SkillMarketEnabled verifies an enabled block loads with explicit
// values and, separately, with the documented defaults.
func TestLoad_SkillMarketEnabled(t *testing.T) {
	base := `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
skill_market:
  url: http://market.internal:8090/api/v1/skills
`
	cfg, err := Load(writeTempYAML(t, base), RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !cfg.SkillMarket.IsEnabled() {
		t.Fatal("skill_market should be enabled by a non-empty url")
	}
	want := SkillMarketConfig{
		URL:      "http://market.internal:8090/api/v1/skills",
		Timeout:  defaultSkillMarketTimeout,
		CacheTTL: defaultSkillMarketCacheTTL,
	}
	if cfg.SkillMarket != want {
		t.Errorf("SkillMarket = %+v, want %+v", cfg.SkillMarket, want)
	}

	// Explicit durations survive (no default override).
	path := writeTempYAML(t, base+"  timeout: 2s\n  cache_ttl: 5m\n")
	cfg, err = Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load with explicit durations returned error: %v", err)
	}
	if cfg.SkillMarket.Timeout != 2*time.Second || cfg.SkillMarket.CacheTTL != 5*time.Minute {
		t.Errorf("explicit durations = %s/%s, want 2s/5m", cfg.SkillMarket.Timeout, cfg.SkillMarket.CacheTTL)
	}
}

// TestLoad_SkillMarketEnvSubstitution verifies ${VAR} expansion on url.
func TestLoad_SkillMarketEnvSubstitution(t *testing.T) {
	t.Setenv("MARKET_URL", "http://from-env:9990/skills")
	path := writeTempYAML(t, `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
skill_market:
  url: "${MARKET_URL}"
`)
	cfg, err := Load(path, RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.SkillMarket.URL != "http://from-env:9990/skills" {
		t.Errorf("url = %q, want the MARKET_URL env value", cfg.SkillMarket.URL)
	}
}

// TestLoad_SkillMarketRejections collects the enabled-state validation
// failures: non-absolute url, unsupported scheme, negative durations. A block
// WITHOUT a url carrying the same stale values must keep loading.
func TestLoad_SkillMarketRejections(t *testing.T) {
	base := `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
`
	cases := []struct {
		name string
		yaml string
	}{
		{"relative url", base + `
skill_market:
  url: "market.internal:8090/skills"
`},
		{"unsupported scheme", base + `
skill_market:
  url: "ftp://market.internal/skills"
`},
		{"negative timeout", base + `
skill_market:
  url: http://market.internal:8090/skills
  timeout: -1s
`},
		{"negative cache_ttl", base + `
skill_market:
  url: http://market.internal:8090/skills
  cache_ttl: -5s
`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Load(writeTempYAML(t, tc.yaml), RoleAgent); err == nil {
				t.Fatal("Load accepted an invalid skill_market block, want load-time rejection")
			}
		})
	}

	// A disabled block (no url) carries stale sibling values without failing
	// the load — validate guards only the enabled state.
	path := writeTempYAML(t, base+`
skill_market:
  url: ""
  timeout: -1s
`)
	if _, err := Load(path, RoleAgent); err != nil {
		t.Fatalf("Load rejected a disabled skill_market block: %v", err)
	}
}

// TestLoad_MCPMarketDisabledWhenOmitted verifies the mcp-market block-omitted
// and url-empty states are fully off with default durations applied.
func TestLoad_MCPMarketDisabledWhenOmitted(t *testing.T) {
	base := `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
`

	for name, extra := range map[string]string{
		"block omitted": "",
		"empty url":     "\nmcp_market:\n  url: \"\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := Load(writeTempYAML(t, base+extra), RoleAgent)
			if err != nil {
				t.Fatalf("Load returned error: %v", err)
			}
			if cfg.MCPMarket.IsEnabled() {
				t.Error("mcp_market should be disabled")
			}
			if cfg.MCPMarket.Timeout != defaultMCPMarketTimeout {
				t.Errorf("Timeout = %s, want %s", cfg.MCPMarket.Timeout, defaultMCPMarketTimeout)
			}
			if cfg.MCPMarket.CacheTTL != defaultMCPMarketCacheTTL {
				t.Errorf("CacheTTL = %s, want %s", cfg.MCPMarket.CacheTTL, defaultMCPMarketCacheTTL)
			}
		})
	}
}

// TestLoad_MCPMarketEnabledAndInvalidURL verifies the enabled block loads with
// defaults and a non-http(s) url fails the load.
func TestLoad_MCPMarketEnabledAndInvalidURL(t *testing.T) {
	base := `
openai:
  api_key: sk-test
  models:
    - name: gpt-4o-mini
      max_context_tokens: 128000
      max_completion_tokens: 8192
mysql:
  dsn: "user:pass@tcp(127.0.0.1:3306)/db"
jwt:
  secret: "ok"
`

	cfg, err := Load(writeTempYAML(t, base+"\nmcp_market:\n  url: \"http://market/api\"\n"), RoleAgent)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !cfg.MCPMarket.IsEnabled() {
		t.Fatal("mcp_market should be enabled by a non-empty url")
	}

	_, err = Load(writeTempYAML(t, base+"\nmcp_market:\n  url: \"ftp://x\"\n"), RoleAgent)
	if err == nil {
		t.Fatal("ftp url should fail the load")
	}
	if !strings.Contains(err.Error(), "mcp_market.url") {
		t.Errorf("error = %v, want mcp_market.url mention", err)
	}
}
