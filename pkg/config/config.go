// Package config loads and validates the blowball backend configuration.
//
// Configuration is read from a YAML file. Values may reference environment
// variables using the ${VAR} or ${VAR:default} syntax; the loader expands
// them via os.ExpandEnv before unmarshalling.
package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/lush/blowball/pkg/rpcx"
)

// Role identifies which main-service binary is loading the config
// (split-service-configs): the role is pinned per binary and drives the
// per-service config-file contract — each file may only carry the sections
// (and, for shared sections, the sub-keys) its role actually consumes.
type Role string

const (
	// RoleAPI is the blowball-api service (CRUD/history/task-management).
	RoleAPI Role = "api"
	// RoleAgent is the blowball-agent service (streaming/turn pipeline).
	RoleAgent Role = "agent"
)

// Config is the root configuration tree mirroring config.yaml.
type Config struct {
	Server             ServerConfig             `yaml:"server"`
	OpenAI             OpenAIConfig             `yaml:"openai"`
	MySQL              MySQLConfig              `yaml:"mysql"`
	Redis              RedisConfig              `yaml:"redis"`
	Auth               AuthConfig               `yaml:"auth"`
	JWT                JWTConfig                `yaml:"jwt"`
	Agents             AgentsConfig             `yaml:"agents"`
	Tools              ToolsConfig              `yaml:"tools"`
	MCP                MCPConfig                `yaml:"mcp"`
	Landlock           LandlockConfig           `yaml:"landlock"`
	Logging            LoggingConfig            `yaml:"logging"`
	OnlyOffice         OnlyOfficeConfig         `yaml:"onlyoffice"`
	Artifact           ArtifactConfig           `yaml:"artifact"`
	Storage            StorageConfig            `yaml:"storage"`
	Messages           MessagesConfig           `yaml:"messages"`
	ScheduledTasks     ScheduledTasksConfig     `yaml:"scheduled_tasks"`
	ScheduledResources ScheduledResourcesConfig `yaml:"scheduled_resources"`
	InternalRPC        InternalRPCConfig        `yaml:"internal_rpc"`
	ScheduledRuntime   ScheduledRuntimeConfig   `yaml:"scheduled_runtime"`
	Memory             MemoryConfig             `yaml:"memory"`
	SkillMarket        SkillMarketConfig        `yaml:"skill_market"`
	MCPMarket          MCPMarketConfig          `yaml:"mcp_market"`
}

// WorkspaceBackendLocal is the default workspace storage backend: per-user
// data lives on each process's local disk under {data-dir}/data. This is the
// zero-behavior-change mode and the only supported mode on macOS/Windows dev.
const WorkspaceBackendLocal = "local"

// WorkspaceBackendShared declares that {data-dir}/data is a shared POSIX
// filesystem (operator-mounted JuiceFS backed by MinIO) so per-user data is
// shared across api/agent instances and DR-backed. Shared mode triggers a
// startup mount health check (see the workspace-shared-storage spec).
const WorkspaceBackendShared = "shared"

// defaultWorkspaceBackend is the backend used when storage.workspace.backend is
// omitted, preserving the pre-shared-storage local-disk behavior.
const defaultWorkspaceBackend = WorkspaceBackendLocal

// StorageConfig groups the physical-storage settings for blowball's on-disk
// data (the per-user data root {data-dir}/data: sessions warm tier, workspace,
// per-user skills). It does not affect MySQL or Redis, which are always remote.
type StorageConfig struct {
	Workspace WorkspaceStorageConfig `yaml:"workspace"`
}

// WorkspaceStorageConfig selects where the per-user workspace (and the wider
// per-user data subtree) physically lives. Backend is "local" (default, local
// disk) or "shared" (operator-mounted shared POSIX filesystem such as
// MinIO-backed JuiceFS). The value supports ${VAR} expansion like every other
// config field. In shared mode all existing POSIX file operations stay
// transparent — only the mount point changes — but the server runs a startup
// health check to refuse to boot if the shared mount is missing.
type WorkspaceStorageConfig struct {
	Backend string `yaml:"backend"`
}

// applyDefaults fills an omitted Backend with the local default. It is idempotent.
func (w *WorkspaceStorageConfig) applyDefaults() {
	if strings.TrimSpace(w.Backend) == "" {
		w.Backend = defaultWorkspaceBackend
	} else {
		w.Backend = strings.ToLower(strings.TrimSpace(w.Backend))
	}
}

// IsShared reports whether the workspace runs in shared-POSIX-filesystem mode,
// i.e. storage.workspace.backend == "shared".
func (w WorkspaceStorageConfig) IsShared() bool {
	return w.Backend == WorkspaceBackendShared
}

// validate rejects an unrecognized Backend value. The set is local|shared; any
// other value fails fast at load time rather than silently behaving as local.
func (w WorkspaceStorageConfig) validate() error {
	switch w.Backend {
	case WorkspaceBackendLocal, WorkspaceBackendShared:
		return nil
	default:
		return fmt.Errorf("storage.workspace.backend: unsupported value %q (want local|shared)", w.Backend)
	}
}

const (
	// defaultMaxInputTokens is the effective user-input token cap for the
	// streaming message endpoint when messages.max_input_tokens is unset
	// (add-input-token-limit): detection is on by default.
	defaultMaxInputTokens = 5000
	// defaultQueueMaxDepth is the per-session queued-message cap when
	// messages.queue is enabled without an explicit max_depth
	// (session-message-queue).
	defaultQueueMaxDepth = 8
)

// MessagesConfig holds the user-input limit and the in-session message queue
// (the top-level `messages:` block; see the add-input-token-limit and
// session-message-queue capabilities). The retired write-behind knobs
// flush_interval / flush_batch_size are rejected at load time below.
// MaxInputTokens caps the estimated token count of a user message on
// POST /sessions/:id/messages — a pointer so "unset → default 5000" and
// "explicit 0 → disable" coexist (a plain int cannot distinguish them).
// Omitted/zero fields fall back to the defaults; explicit negative values are
// rejected at load time.
type MessagesConfig struct {
	MaxInputTokens *int        `yaml:"max_input_tokens"`
	Queue          QueueConfig `yaml:"queue"`
}

// QueueConfig configures the in-session message queue (session-message-queue
// capability, the `messages.queue` sub-block). When Enabled, a POST to a
// session with a running turn is admitted into the per-session FIFO queue
// (Redis `queue:{sid}`) instead of being rejected with 409 SESSION_BUSY, and
// the queue head is started as the next turn once the running one finalizes.
// Default OFF — an omitted block or `enabled: false` is byte-for-byte
// pre-capability behavior (rollback = flip the switch). MaxDepth caps the
// queue length; admission beyond it returns 409 QUEUE_FULL. It is a pointer so
// "unset → default 8" and an explicit value are distinguishable; unlike
// max_input_tokens there is no "0 = disable" semantics — the Enabled flag is
// the switch, so any explicit non-positive value is rejected at load.
type QueueConfig struct {
	Enabled  bool `yaml:"enabled"`
	MaxDepth *int `yaml:"max_depth"`
}

// QueueMaxDepthLimit resolves the effective queue depth cap: an explicit value
// wins, unset falls back to the default 8. Validation guarantees any explicit
// value is positive, so callers can use the result directly.
func (m MessagesConfig) QueueMaxDepthLimit() int {
	if m.Queue.MaxDepth != nil {
		return *m.Queue.MaxDepth
	}
	return defaultQueueMaxDepth
}

// applyDefaults is a no-op kept for symmetry with the other config blocks:
// every remaining field is a pointer whose nil-ness is the "unset" signal.
func (m *MessagesConfig) applyDefaults() {}

// MaxInputTokensLimit resolves the effective user-input token cap: an explicit
// value wins (0 = token detection disabled), unset falls back to the default
// 5000. Handlers treat a non-positive result as "skip the token check" (the
// request-body byte cap is a separate constant and stays in force).
func (m MessagesConfig) MaxInputTokensLimit() int {
	if m.MaxInputTokens != nil {
		return *m.MaxInputTokens
	}
	return defaultMaxInputTokens
}

// validate rejects explicit non-positive values for the pointer fields.
func (m MessagesConfig) validate() error {
	if m.MaxInputTokens != nil && *m.MaxInputTokens < 0 {
		return fmt.Errorf("messages.max_input_tokens: must be zero (disable) or positive (got %d)", *m.MaxInputTokens)
	}
	if m.Queue.MaxDepth != nil && *m.Queue.MaxDepth <= 0 {
		return fmt.Errorf("messages.queue.max_depth: must be positive (got %d)", *m.Queue.MaxDepth)
	}
	return nil
}

// ScheduledTasksConfig controls the optional in-agent scheduler. Pointer
// fields distinguish omission (use defaults) from an explicitly invalid zero.
type ScheduledTasksConfig struct {
	Enabled        bool           `yaml:"enabled"`
	PollInterval   *time.Duration `yaml:"poll_interval"`
	MaxConcurrent  *int           `yaml:"max_concurrent"`
	MaxRunDuration *time.Duration `yaml:"max_run_duration"`
}

func (c ScheduledTasksConfig) PollIntervalValue() time.Duration {
	if c.PollInterval != nil {
		return *c.PollInterval
	}
	return 5 * time.Second
}

func (c ScheduledTasksConfig) MaxConcurrentValue() int {
	if c.MaxConcurrent != nil {
		return *c.MaxConcurrent
	}
	return 4
}

func (c ScheduledTasksConfig) MaxRunDurationValue() time.Duration {
	if c.MaxRunDuration != nil {
		return *c.MaxRunDuration
	}
	return 10 * time.Minute
}

func (c ScheduledTasksConfig) validate() error {
	if !c.Enabled {
		return nil
	}
	if c.PollInterval != nil && *c.PollInterval <= 0 {
		return fmt.Errorf("scheduled_tasks.poll_interval: must be positive")
	}
	if c.MaxConcurrent != nil && *c.MaxConcurrent <= 0 {
		return fmt.Errorf("scheduled_tasks.max_concurrent: must be positive")
	}
	if c.MaxRunDuration != nil && *c.MaxRunDuration <= 0 {
		return fmt.Errorf("scheduled_tasks.max_run_duration: must be positive")
	}
	return nil
}

// Defaults for the cross-session-memory capability (external OpenViking
// server). The recall knobs mirror OpenViking's official Claude Code
// integration defaults (limit 6 memories, ~2000-token injection budget); the
// recall timeout is deliberately tight because recall runs on the turn-start
// path, before the run claim.
const (
	defaultMemoryAccount         = "blowball"
	defaultMemoryRecallLimit     = 6
	defaultMemoryRecallBudget    = 2000
	defaultMemoryRecallTimeout   = 2 * time.Second
	defaultMemoryCaptureTimeout  = 30 * time.Second
	defaultMemoryMaxCaptureBytes = 256 << 10 // 256KB per captured message
)

// MemoryConfig holds the cross-session long-term memory settings (the
// top-level `memory:` block; cross-session-memory capability, backed by an
// external OpenViking server). Auto-only v1: recall at turn start + capture at
// turn end; no agent tools. Default OFF — an omitted block is zero behavior
// change. Per-user tenant isolation rides the X-OpenViking-User header
// (derived from the authenticated user_id): one operator APIKey + Account
// serve the whole deployment and the server enforces path-based isolation.
// APIKey may be empty against a local no-auth server. All strings get ${VAR}
// expansion like every other config field.
type MemoryConfig struct {
	Enabled           bool          `yaml:"enabled"`
	BaseURL           string        `yaml:"base_url"`
	APIKey            string        `yaml:"api_key"`
	Account           string        `yaml:"account"`
	RecallLimit       int           `yaml:"recall_limit"`        // memories fetched per recall
	RecallTokenBudget int           `yaml:"recall_token_budget"` // aggregate injected-block budget (CJK-aware estimate)
	RecallTimeout     time.Duration `yaml:"recall_timeout"`      // recall deadline (turn-start path)
	CaptureTimeout    time.Duration `yaml:"capture_timeout"`     // capture deadline (detached goroutine)
	MaxCaptureBytes   int           `yaml:"max_capture_bytes"`   // per-message byte cap, truncate with marker
}

// applyDefaults fills zero-valued fields with the documented defaults. It is
// idempotent and leaves explicit values (including negatives, which validate
// rejects when enabled) untouched.
func (m *MemoryConfig) applyDefaults() {
	if strings.TrimSpace(m.Account) == "" {
		m.Account = defaultMemoryAccount
	}
	if m.RecallLimit == 0 {
		m.RecallLimit = defaultMemoryRecallLimit
	}
	if m.RecallTokenBudget == 0 {
		m.RecallTokenBudget = defaultMemoryRecallBudget
	}
	if m.RecallTimeout == 0 {
		m.RecallTimeout = defaultMemoryRecallTimeout
	}
	if m.CaptureTimeout == 0 {
		m.CaptureTimeout = defaultMemoryCaptureTimeout
	}
	if m.MaxCaptureBytes == 0 {
		m.MaxCaptureBytes = defaultMemoryMaxCaptureBytes
	}
}

// validate guards only the enabled state — a disabled block may carry stale
// values without failing the load (Webfetch precedent for default-off knobs).
// When enabled, base_url is required and must be an absolute http(s) URL.
func (m MemoryConfig) validate() error {
	if !m.Enabled {
		return nil
	}
	if strings.TrimSpace(m.BaseURL) == "" {
		return fmt.Errorf("memory.base_url: required when memory.enabled is true")
	}
	u, err := url.Parse(strings.TrimSpace(m.BaseURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("memory.base_url: must be an absolute http(s) URL (got %q)", m.BaseURL)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("memory.base_url: unsupported scheme %q (want http or https)", u.Scheme)
	}
	if m.RecallLimit < 0 {
		return fmt.Errorf("memory.recall_limit: must be positive (got %d)", m.RecallLimit)
	}
	if m.RecallTokenBudget < 0 {
		return fmt.Errorf("memory.recall_token_budget: must be positive (got %d)", m.RecallTokenBudget)
	}
	if m.MaxCaptureBytes < 0 {
		return fmt.Errorf("memory.max_capture_bytes: must be positive (got %d)", m.MaxCaptureBytes)
	}
	if m.RecallTimeout < 0 {
		return fmt.Errorf("memory.recall_timeout: must be positive (got %s)", m.RecallTimeout)
	}
	if m.CaptureTimeout < 0 {
		return fmt.Errorf("memory.capture_timeout: must be positive (got %s)", m.CaptureTimeout)
	}
	return nil
}

// Defaults for the skill-market capability (remote-authorized skill source).
// The timeout bounds each allowlist fetch (it runs inside tool calls, so it
// must stay tight); the cache TTL is the revoke latency bound — an uninstalled
// skill disappears from the allowlist at most one TTL after the market side
// revokes it.
const (
	defaultSkillMarketTimeout  = 5 * time.Second
	defaultSkillMarketCacheTTL = 60 * time.Second
)

const (
	defaultMCPMarketTimeout  = 5 * time.Second
	defaultMCPMarketCacheTTL = 60 * time.Second
)

// SkillMarketConfig holds the skill-market settings (the top-level
// `skill_market:` block; skill-market capability). There is deliberately no
// `enabled` switch: an omitted block or an empty url means the capability is
// fully OFF (byte-for-byte pre-capability behavior) and a non-empty url
// enables it. All string values get ${VAR} expansion like every other config
// field. Validation guards only the enabled state — a url-less block may
// carry stale values without failing the load (the memory/Webfetch
// default-off precedent).
type SkillMarketConfig struct {
	URL      string        `yaml:"url"`       // market allowlist endpoint; the caller's login JWT rides Authorization: Bearer
	Timeout  time.Duration `yaml:"timeout"`   // per-fetch deadline
	CacheTTL time.Duration `yaml:"cache_ttl"` // per-user allowlist cache window
}

// IsEnabled reports whether the skill market is on: url set. Nil-receiver
// semantics are not needed (a value type), but callers construct the client
// only when this is true.
func (s SkillMarketConfig) IsEnabled() bool {
	return strings.TrimSpace(s.URL) != ""
}

// applyDefaults fills zero-valued durations with the documented defaults. It
// is idempotent and leaves explicit values (including negatives, which
// validate rejects when enabled) untouched.
func (s *SkillMarketConfig) applyDefaults() {
	if s.Timeout == 0 {
		s.Timeout = defaultSkillMarketTimeout
	}
	if s.CacheTTL == 0 {
		s.CacheTTL = defaultSkillMarketCacheTTL
	}
}

// validate guards only the enabled state (non-empty url): the url must be an
// absolute http(s) URL and both durations non-negative. Violations fail the
// load. A disabled block (empty url) validates as nil regardless of sibling
// values.
func (s SkillMarketConfig) validate() error {
	if !s.IsEnabled() {
		return nil
	}
	raw := strings.TrimSpace(s.URL)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("skill_market.url: must be an absolute http(s) URL (got %q)", s.URL)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("skill_market.url: unsupported scheme %q (want http or https)", u.Scheme)
	}
	if s.Timeout < 0 {
		return fmt.Errorf("skill_market.timeout: must be non-negative (got %s)", s.Timeout)
	}
	if s.CacheTTL < 0 {
		return fmt.Errorf("skill_market.cache_ttl: must be non-negative (got %s)", s.CacheTTL)
	}
	return nil
}

// MCPMarketConfig holds the MCP-market settings (the top-level `mcp_market:`
// block; mcp-market capability). It mirrors SkillMarketConfig verbatim: no
// `enabled` switch — an omitted block or an empty url means the capability is
// fully OFF and a non-empty url enables it.
type MCPMarketConfig struct {
	URL      string        `yaml:"url"`       // market allowlist endpoint; the caller's login JWT rides Authorization: Bearer
	Timeout  time.Duration `yaml:"timeout"`   // per-fetch deadline
	CacheTTL time.Duration `yaml:"cache_ttl"` // per-user allowlist cache window
}

// IsEnabled reports whether the MCP market is on: url set.
func (m MCPMarketConfig) IsEnabled() bool {
	return strings.TrimSpace(m.URL) != ""
}

// applyDefaults fills zero-valued durations with the documented defaults.
func (m *MCPMarketConfig) applyDefaults() {
	if m.Timeout == 0 {
		m.Timeout = defaultMCPMarketTimeout
	}
	if m.CacheTTL == 0 {
		m.CacheTTL = defaultMCPMarketCacheTTL
	}
}

// validate guards only the enabled state (non-empty url): the url must be an
// absolute http(s) URL and both durations non-negative.
func (m MCPMarketConfig) validate() error {
	if !m.IsEnabled() {
		return nil
	}
	raw := strings.TrimSpace(m.URL)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("mcp_market.url: must be an absolute http(s) URL (got %q)", m.URL)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("mcp_market.url: unsupported scheme %q (want http or https)", u.Scheme)
	}
	if m.Timeout < 0 {
		return fmt.Errorf("mcp_market.timeout: must be non-negative (got %s)", m.Timeout)
	}
	if m.CacheTTL < 0 {
		return fmt.Errorf("mcp_market.cache_ttl: must be non-negative (got %s)", m.CacheTTL)
	}
	return nil
}

// LandlockConfig holds the process-level Landlock sandbox directory policy (see
// the sandbox-directory-configuration spec). Enabled defaults to true via the
// *bool nil→enabled pattern: omitting the block preserves the historical
// landlock-protected behavior, while an explicit false
// skips ApplyLandlock entirely (warning-only). SystemReadOnly is the
// stat-guarded read-only system baseline; ExtraReadWrite / ExtraReadOnly are
// additional process-level RW/RO directories. All three lists default to the
// pre-configurability literals so an omitted block is byte-for-byte equivalent.
//
// The process RW/RO application directories ({data-dir}/data, {data-dir}/logs,
// {data-dir}/skills and {data-dir}/tools) are derived from -d and are NOT
// configurable here (design non-goal); this block only adds to them.
type LandlockConfig struct {
	Enabled        *bool    `yaml:"enabled"`
	SystemReadOnly []string `yaml:"system_read_only"`
	ExtraReadWrite []string `yaml:"extra_read_write"`
	ExtraReadOnly  []string `yaml:"extra_read_only"`
}

// IsEnabled reports whether landlock should be applied. It defaults to true when
// Enabled is unset, preserving the historical landlock-protected behavior; an
// explicit false opts out (ApplyLandlock is skipped with a warning).
func (l LandlockConfig) IsEnabled() bool {
	if l.Enabled == nil {
		return true
	}
	return *l.Enabled
}

// DefaultLandlockSystemReadOnly is the default system read-only baseline for the
// process-level Landlock restriction, mirroring the pre-configurability literal
// in landlock_linux.go. It includes /proc because the process-scope restriction
// needs proc readable.
func DefaultLandlockSystemReadOnly() []string {
	return []string{"/etc", "/usr", "/bin", "/lib", "/lib64", "/proc"}
}

// applyDefaults fills an omitted SystemReadOnly with the default baseline. It is
// idempotent. Enabled is intentionally left untouched: IsEnabled handles the
// nil→true default so an explicit false survives a round-trip.
func (l *LandlockConfig) applyDefaults() {
	if len(l.SystemReadOnly) == 0 {
		l.SystemReadOnly = DefaultLandlockSystemReadOnly()
	}
}

// validate enforces the landlock config-shape guards (see the
// sandbox-directory-configuration spec, "配置校验守卫"): every SystemReadOnly /
// ExtraReadOnly / ExtraReadWrite entry must be an absolute path, and
// ExtraReadWrite must not be "/" (too broad). The "≥1 effective RW dir" guard
// (2.1) depends on the runtime-derived dirs and is enforced in setupRuntime via
// ValidateLandlockRW.
func (l LandlockConfig) validate() error {
	for i, d := range l.SystemReadOnly {
		if !isAbs(d) {
			return fmt.Errorf("landlock.system_read_only[%d] %q: must be an absolute path", i, d)
		}
	}
	for i, d := range l.ExtraReadOnly {
		if !isAbs(d) {
			return fmt.Errorf("landlock.extra_read_only[%d] %q: must be an absolute path", i, d)
		}
	}
	for i, d := range l.ExtraReadWrite {
		if !isAbs(d) {
			return fmt.Errorf("landlock.extra_read_write[%d] %q: must be an absolute path", i, d)
		}
		if d == "/" {
			return fmt.Errorf("landlock.extra_read_write[%d]: %q is too broad", i, d)
		}
	}
	return nil
}

// ValidateLandlockRW enforces guard 2.1: when landlock is enabled, the effective
// read-write directory set (defaultRWDirs as derived by setupRuntime from -d,
// plus extraRWDirs) must be non-empty. It preserves applyLandlock's existing
// "≥1 RW directory" invariant. This is a startup-time check (called from
// setupRuntime) because defaultRWDirs are resolved from -d only after config
// load, so it cannot be evaluated inside Config.validate.
func ValidateLandlockRW(enabled bool, defaultRWDirs, extraRWDirs []string) error {
	if !enabled {
		return nil
	}
	for _, d := range defaultRWDirs {
		if strings.TrimSpace(d) != "" {
			return nil
		}
	}
	for _, d := range extraRWDirs {
		if strings.TrimSpace(d) != "" {
			return nil
		}
	}
	return fmt.Errorf("landlock: enabled but no read-write directory is configured")
}

// isAbs reports whether p is an absolute path (starts with '/'). The configured
// paths are Linux sandbox/landlock paths, so a leading slash is the definition
// of absolute; this deliberately avoids platform-specific filepath.IsAbs
// semantics so the behavior is identical when tests run on macOS/Windows.
func isAbs(p string) bool {
	return strings.HasPrefix(p, "/")
}

// OnlyOfficeConfig holds the server-side OnlyOffice DocumentServer integration
// settings (api service only). The editor-config signing endpoint signs
// DocEditor configs with Secret (HS256); it must match the DocumentServer
// local.json secret. ServerURL is the browser-facing origin the editor loads
// api.js from AND the host allowlist base for callback result URLs.
// InternalBackend is the origin the DocumentServer container uses to reach
// the blowball backend (for document.url and callbackUrl). All expand ${VAR}
// like every other config value; when Secret is empty the editor endpoints
// return 503 instead of signing an unverifiable config. (The office-vers base
// URL used to live here as version_service_url; it moved to
// ArtifactConfig.VersionServiceURL — see artifact block.)
type OnlyOfficeConfig struct {
	Secret          string `yaml:"secret"`
	ServerURL       string `yaml:"server_url"`
	InternalBackend string `yaml:"internal_backend"`
}

// applyDefaults fills the OnlyOffice ServerURL default when omitted. The browser
// loads api.js from this origin, so a sensible local default keeps a dev
// DocumentServer working without explicit config.
func (o *OnlyOfficeConfig) applyDefaults() {
	if strings.TrimSpace(o.ServerURL) == "" {
		o.ServerURL = "http://localhost"
	}
}

// DefaultArtifactMaxSnapshotBytes is the per-file snapshot size cap applied
// when artifact.max_snapshot_bytes is omitted (200MB). Artifacts larger than
// the cap are still announced (artifact event, no version_id) but not
// snapshotted into the version store.
const DefaultArtifactMaxSnapshotBytes int64 = 200 << 20

// ArtifactConfig groups the turn-artifacts capability settings (see the
// turn-artifacts spec). Version snapshots live in the office-vers service
// (version_service_url); when that URL is empty the capability degrades to
// announcing artifacts without version pins. The key moved here from
// onlyoffice.version_service_url (split-service-configs) because BOTH
// services consume it — the agent snapshots, the api serves version
// content/view configs — while the rest of the onlyoffice block is api-only.
// MaxSnapshotBytes caps per-file snapshot size; non-positive after defaults
// is rejected.
type ArtifactConfig struct {
	MaxSnapshotBytes  int64  `yaml:"max_snapshot_bytes"`
	VersionServiceURL string `yaml:"version_service_url"`
}

// applyDefaults fills the MaxSnapshotBytes default when omitted. An explicit
// zero in YAML is indistinguishable from omission (yaml v3), so zero also
// yields the default; disable snapshots by leaving the capability unwired.
func (a *ArtifactConfig) applyDefaults() {
	if a.MaxSnapshotBytes == 0 {
		a.MaxSnapshotBytes = DefaultArtifactMaxSnapshotBytes
	}
}

// validate rejects a negative snapshot cap.
func (a ArtifactConfig) validate() error {
	if a.MaxSnapshotBytes < 0 {
		return fmt.Errorf("artifact.max_snapshot_bytes must be >= 0")
	}
	return nil
}

// Defaults for `.cron` resource publication and pinned execution context.
const (
	DefaultScheduledResourceMaxFiles        = 1000
	DefaultScheduledResourceMaxTotalBytes   = 100 << 20 // 100 MiB
	DefaultScheduledResourceMaxFileBytes    = 100 << 20 // 100 MiB
	DefaultScheduledResourceMaxContextFiles = 100
	DefaultScheduledResourceMaxContextBytes = 4000
)

// InternalRPCConfig configures the main service's mutual-TLS internal gRPC
// listener and its Scheduler client. It is disabled by default: scheduling
// requires an explicitly deployed Scheduler (the embedded scheduler is gone).
type InternalRPCConfig struct {
	SecurityMode      rpcx.SecurityMode `yaml:"security_mode"`
	PeerTokens        RPCPeerTokens     `yaml:"peer_tokens"`
	ClientToken       string            `yaml:"client_token"`
	Enabled           bool              `yaml:"enabled"`
	Listen            string            `yaml:"listen"`
	Timeout           time.Duration     `yaml:"timeout"`
	TLS               TLSFilesConfig    `yaml:"tls"`
	SchedulerEndpoint string            `yaml:"scheduler_endpoint"`
	SchedulerTLS      TLSFilesConfig    `yaml:"scheduler_tls"`
}

// TLSFilesConfig is the shared mTLS file set. ServerName pins the expected
// server certificate identity on the client side.
type TLSFilesConfig struct {
	CertFile   string `yaml:"cert_file"`
	KeyFile    string `yaml:"key_file"`
	CAFile     string `yaml:"ca_file"`
	ServerName string `yaml:"server_name"`
}

// ToRPCX converts the config file set to the shared transport type.
func (t TLSFilesConfig) ToRPCX() rpcx.TLSFiles {
	return rpcx.TLSFiles{CertFile: t.CertFile, KeyFile: t.KeyFile, CAFile: t.CAFile, ServerName: t.ServerName}
}

func (t TLSFilesConfig) applyDefaults() TLSFilesConfig {
	if t.ServerName == "" {
		t.ServerName = "blowball-scheduler"
	}
	return t
}

func (r *InternalRPCConfig) applyDefaults() {
	if r.SecurityMode == "" {
		r.SecurityMode = rpcx.SecurityModeMTLS
	}
	if r.Listen == "" {
		r.Listen = ":9092"
	}
	if r.Timeout <= 0 {
		r.Timeout = 5 * time.Second
	}
	r.SchedulerTLS = r.SchedulerTLS.applyDefaults()
}

// Validate rejects an incomplete enabled configuration. Disabled/omitted keeps
// zero behavior change (scheduled HTTP endpoints return 503, tools are not
// registered).
func (r InternalRPCConfig) Validate() error {
	if !r.Enabled {
		return nil
	}
	mode, err := rpcx.NormalizeSecurityMode(r.SecurityMode)
	if err != nil {
		return fmt.Errorf("internal_rpc.security_mode: %w", err)
	}
	if strings.TrimSpace(r.Listen) == "" {
		return fmt.Errorf("internal_rpc.listen is required when internal_rpc.enabled is true")
	}
	if mode == rpcx.SecurityModeMTLS {
		if err := requireTLSFiles("internal_rpc.tls", r.TLS); err != nil {
			return err
		}
	} else {
		if err := rpcx.ValidatePeerTokens(r.PeerTokens); err != nil {
			return fmt.Errorf("internal_rpc.peer_tokens: %w", err)
		}
		if err := rpcx.ValidateClientToken(r.ClientToken); err != nil {
			return fmt.Errorf("internal_rpc.client_token: %w", err)
		}
	}
	if strings.TrimSpace(r.SchedulerEndpoint) == "" {
		return fmt.Errorf("internal_rpc.scheduler_endpoint is required when internal_rpc.enabled is true")
	}
	if mode == rpcx.SecurityModeMTLS {
		if err := requireTLSFiles("internal_rpc.scheduler_tls", r.SchedulerTLS); err != nil {
			return err
		}
	}
	return nil
}

func requireTLSFiles(name string, files TLSFilesConfig) error {
	if files.CertFile == "" || files.KeyFile == "" || files.CAFile == "" {
		return fmt.Errorf("%s cert_file, key_file and ca_file are required (mutual TLS)", name)
	}
	return nil
}

// ScheduledRuntimeConfig bounds the main service's scheduled execution
// admission. It is a concurrency guard, not a CPU/memory partition; ordinary
// chat keeps its own admission policy.
type ScheduledRuntimeConfig struct {
	PollInterval       *time.Duration `yaml:"poll_interval"`
	LeaseDuration      *time.Duration `yaml:"lease_duration"`
	MaxConcurrent      *int           `yaml:"max_concurrent"`
	MaxPrepareAttempts *int           `yaml:"max_prepare_attempts"`
	ScanBatch          *int           `yaml:"scan_batch"`
}

// Values applies the documented defaults (5s/30s/4/3/50) and returns them.
func (c ScheduledRuntimeConfig) Values() (poll, lease time.Duration, concurrent, attempts, scan int) {
	pickD := func(v *time.Duration, def time.Duration) time.Duration {
		if v != nil {
			return *v
		}
		return def
	}
	pickI := func(v *int, def int) int {
		if v != nil {
			return *v
		}
		return def
	}
	return pickD(c.PollInterval, 5*time.Second), pickD(c.LeaseDuration, 30*time.Second),
		pickI(c.MaxConcurrent, 4), pickI(c.MaxPrepareAttempts, 3), pickI(c.ScanBatch, 50)
}

func (c ScheduledRuntimeConfig) validate() error {
	poll, lease, concurrent, attempts, scan := c.Values()
	for name, v := range map[string]time.Duration{"scheduled_runtime.poll_interval": poll, "scheduled_runtime.lease_duration": lease} {
		if v <= 0 {
			return fmt.Errorf("%s must be positive", name)
		}
	}
	for name, v := range map[string]int{"scheduled_runtime.max_concurrent": concurrent, "scheduled_runtime.max_prepare_attempts": attempts, "scheduled_runtime.scan_batch": scan} {
		if v <= 0 {
			return fmt.Errorf("%s must be positive", name)
		}
	}
	return nil
}

// ScheduledResourcesConfig bounds the `.cron` draft publication and the
// bounded resource context injected into a scheduled turn. Publication limits
// are positive; the context caps keep the runtime-only prefix small.
type ScheduledResourcesConfig struct {
	MaxFiles        int   `yaml:"max_files"`
	MaxTotalBytes   int64 `yaml:"max_total_bytes"`
	MaxFileBytes    int64 `yaml:"max_file_bytes"`
	MaxContextFiles int   `yaml:"max_context_files"`
	MaxContextBytes int   `yaml:"max_context_bytes"`
}

func (s *ScheduledResourcesConfig) applyDefaults() {
	if s.MaxFiles == 0 {
		s.MaxFiles = DefaultScheduledResourceMaxFiles
	}
	if s.MaxTotalBytes == 0 {
		s.MaxTotalBytes = DefaultScheduledResourceMaxTotalBytes
	}
	if s.MaxFileBytes == 0 {
		s.MaxFileBytes = DefaultScheduledResourceMaxFileBytes
	}
	if s.MaxContextFiles == 0 {
		s.MaxContextFiles = DefaultScheduledResourceMaxContextFiles
	}
	if s.MaxContextBytes == 0 {
		s.MaxContextBytes = DefaultScheduledResourceMaxContextBytes
	}
}

func (s ScheduledResourcesConfig) validate() error {
	if s.MaxFiles < 0 {
		return fmt.Errorf("scheduled_resources.max_files must be positive")
	}
	if s.MaxTotalBytes < 0 {
		return fmt.Errorf("scheduled_resources.max_total_bytes must be positive")
	}
	if s.MaxFileBytes < 0 {
		return fmt.Errorf("scheduled_resources.max_file_bytes must be positive")
	}
	if s.MaxContextFiles < 0 {
		return fmt.Errorf("scheduled_resources.max_context_files must be positive")
	}
	if s.MaxContextBytes < 0 {
		return fmt.Errorf("scheduled_resources.max_context_bytes must be positive")
	}
	return nil
}

// DefaultServerPort is the listen port used for the api and all roles when
// server.port is omitted. It matches the value documented in config.example.yaml.
const DefaultServerPort = 8080

// DefaultAgentPort is the listen port used for the agent role when
// server.agent_port is omitted. The agent role runs on its own listener so it
// can be operated independently of the api role (see the service-roles spec).
const DefaultAgentPort = 8081

// ServerConfig holds HTTP server settings.
//
// Port is the listener of the api service (server.port lives only in the api
// service's config file). AgentPort is the listener of the agent service
// (server.agent_port lives only in the agent service's config file); the
// per-file ownership is enforced at load (see validateRoleSections).
type ServerConfig struct {
	Port      int `yaml:"port"`
	AgentPort int `yaml:"agent_port"`
}

// applyDefaults fills zero-valued server fields with the role-aware defaults:
// Port → DefaultServerPort, AgentPort → DefaultAgentPort. It is idempotent.
func (s *ServerConfig) applyDefaults() {
	if s.Port == 0 {
		s.Port = DefaultServerPort
	}
	if s.AgentPort == 0 {
		s.AgentPort = DefaultAgentPort
	}
}

// OpenAIConfig holds OpenAI API client settings.
type OpenAIConfig struct {
	APIKey  string `yaml:"api_key"`
	BaseURL string `yaml:"base_url"`
	// TitleModel names the model used ONLY for async title generation
	// (model-effort-v2): it is a plain gateway model name, does NOT have to
	// appear in the Models catalog, and defaults to the default catalog entry
	// (see Config.TitleModelName). It replaced the legacy dual-meaning
	// openai.model field, which load now rejects as a residual.
	TitleModel string `yaml:"title_model"`
	// DefaultReasoningEffort is the deployment-level default thinking effort
	// (model-effort-v2): the single configuration source for the effort axis,
	// overridden per request by the `reasoning_effort` parameter. Closed set
	// none|low|medium|high|xhigh|max; unset normalizes to "none"
	// (applyDefaults) preserving the pre-change "thinking off by default"
	// spirit.
	DefaultReasoningEffort string `yaml:"default_reasoning_effort"`
	// AnyOutputSchema mirrors the presence of an agent output_schema for API
	// task validation. Set identically in API/Agent configs; Agent load checks
	// it against the private agent schemas.
	AnyOutputSchema bool `yaml:"any_output_schema"`
	// StreamIdleTimeout bounds the maximum gap between consecutive SSE frames
	// of a streaming chat call, including time-to-first-frame (the
	// llm-stream-watchdog capability). A stalled stream is aborted with a
	// typed transient-classified error instead of hanging the turn forever.
	// Zero (unset) disables the watchdog entirely (the pre-capability
	// behavior — the tools.timeouts opt-in convention); validate() rejects
	// negatives at load time. Unlike max_context_tokens no raw-value shadow
	// check is needed: yaml.v3 decodes durations via time.ParseDuration,
	// which parses fractions exactly (1.5s → 1500ms) and rejects garbage.
	StreamIdleTimeout time.Duration `yaml:"stream_idle_timeout"`
	// Models is the MANDATORY model catalog (per-request-model-selection,
	// tightened by model-effort-v2): the list of models a request may select
	// via the `model` / `reasoning_effort` body parameters, and the only
	// source of per-turn models — agents no longer carry model fields. All
	// entries share this single gateway's base_url/api_key. An empty catalog
	// fails config load (no implicit single-entry synthesis anymore). Catalog
	// entries must have unique, non-empty names, a positive-integer
	// max_context_tokens (the context-compaction threshold for turns that
	// resolve to that entry), and a positive-integer max_completion_tokens
	// (the output-token quota, per-model since per-model-completion-budget);
	// the finish_reason=length continuation is configured per entry via the
	// length_continue sub-block (a residual global openai.length_continue
	// block is rejected at load).
	Models []ModelCatalogEntry `yaml:"models"`
	// DefaultModel names the catalog entry used when a request omits `model`
	// (and the entry whose window bounds compaction for parameter-less
	// turns). Empty (the default) selects the FIRST catalog entry. Setting it
	// to a name outside the catalog fails validation.
	DefaultModel string `yaml:"default_model"`
}

// LengthContinueConfig configures the finish_reason=length continuation
// (llm-length-continuation capability, per-entry since
// per-model-completion-budget: the block lives inside an openai.models[]
// catalog entry). When enabled, a round whose LLM response ends length is
// continued — partial output kept, budget expanded by ExpandStep per attempt —
// up to MaxRetries continuations before the turn fails with agent_error
// length_exhausted. A zero block (unset or all-zero fields) disables the
// feature for that entry; negatives are rejected at load.
type LengthContinueConfig struct {
	// ExpandStep is the additive output-quota increment per continuation
	// attempt: attempt N (0-based) sends entry.max_completion_tokens +
	// N*ExpandStep. Zero defaults to DefaultLengthContinueStep() once the
	// block is enabled.
	ExpandStep int `yaml:"expand_step"`
	// MaxRetries is the number of CONTINUATIONS allowed per round (3 → 4
	// total attempts). Zero defaults to DefaultLengthContinueRetries() once
	// the block is enabled. Continuation attempts do not consume max_rounds.
	MaxRetries int `yaml:"max_retries"`
}

// Enabled reports whether the continuation feature is on: any non-zero field.
// A zero block means byte-for-byte pre-capability behavior.
func (l LengthContinueConfig) Enabled() bool {
	return l.ExpandStep > 0 || l.MaxRetries > 0
}

// Resolve returns the normalized (expandStep, maxRetries) pair for an enabled
// block, substituting defaults for zero siblings. Callers must consult
// Enabled() first; a disabled block resolves to (0, 0).
func (l LengthContinueConfig) Resolve() (expandStep, maxRetries int) {
	if !l.Enabled() {
		return 0, 0
	}
	step, retries := l.ExpandStep, l.MaxRetries
	if step <= 0 {
		step = DefaultLengthContinueStep()
	}
	if retries <= 0 {
		retries = DefaultLengthContinueRetries()
	}
	return step, retries
}

// Default continuation parameters: a step matching the common catalog
// max_completion_tokens (8192) and the explored retry bound of 3
// continuations.
func DefaultLengthContinueStep() int    { return 8192 }
func DefaultLengthContinueRetries() int { return 3 }

// ModelCatalogEntry is one selectable model in the openai.models catalog
// (per-request-model-selection). The entry carries only the per-model
// dimensions a request can select on: the model name (what the request sends
// and what the agents run), its context window in tokens (drives the
// context-compaction threshold for turns that resolve to this model), its
// output-token quota (max_completion_tokens — shared by every agent of a turn
// that resolves to this entry since per-model-completion-budget), and whether
// the model supports reasoning — a capability marker that decides the entry's
// wire family (thinking entries always send reasoning_effort, literal none
// included, plus max_completion_tokens) and gates request reasoning_effort
// values (a non-thinking entry only accepts none, with the deployment default
// clamped to none + WARN). The optional LengthContinue sub-block is the
// per-entry finish_reason=length continuation switch.
type ModelCatalogEntry struct {
	Name             string `yaml:"name"`
	MaxContextTokens int    `yaml:"max_context_tokens"`
	Thinking         bool   `yaml:"thinking"`
	// Vision marks the entry as able to receive image attachments on user
	// messages (add-image-attachments). Requests carrying attachments that
	// resolve to a non-vision entry are rejected with 400 MODEL_NOT_VISION —
	// no silent degradation. Defaults to false; unset entries behave exactly
	// as before this capability existed.
	Vision bool `yaml:"vision"`
	// MaxCompletionTokens is the model's output-token quota — the field
	// semantic is "output quota" and the wire family translates it: a
	// thinking:true entry sends it as max_completion_tokens, a thinking:false
	// entry as the legacy max_tokens parameter (an acknowledged naming
	// awkwardness the wire family owns; see per-model-completion-budget
	// design D1). Required positive integer; quota migrated here from the
	// removed agents.<name>.max_tokens.
	MaxCompletionTokens int `yaml:"max_completion_tokens"`
	// LengthContinue is the per-entry finish_reason=length continuation
	// policy (llm-length-continuation): zero/unset disables continuation for
	// this entry (length keeps terminating the round silently); any non-zero
	// field enables it with missing siblings defaulted. Migrated here from
	// the removed global openai.length_continue block.
	LengthContinue LengthContinueConfig `yaml:"length_continue"`
}

// reasoningEfforts is the closed set of legal openai.default_reasoning_effort
// (and request reasoning_effort) values.
var reasoningEfforts = map[string]bool{
	"none": true, "low": true, "medium": true, "high": true, "xhigh": true, "max": true,
}

// applyDefaults normalizes an omitted DefaultReasoningEffort to "none". It is
// idempotent and leaves explicit values (valid or not) untouched — validate
// rejects illegal ones.
func (o *OpenAIConfig) applyDefaults() {
	if strings.TrimSpace(o.DefaultReasoningEffort) == "" {
		o.DefaultReasoningEffort = "none"
	}
}

// FindModelCatalogEntry returns the explicit catalog entry with the given
// name, ok=false when the catalog is unconfigured or holds no such entry.
func (o OpenAIConfig) FindModelCatalogEntry(name string) (ModelCatalogEntry, bool) {
	for _, m := range o.Models {
		if m.Name == name {
			return m, true
		}
	}
	return ModelCatalogEntry{}, false
}

// validate enforces the model-effort-v2 config shape. The openai.models
// catalog is MANDATORY (≥1 entry — an empty catalog fails load instead of
// synthesizing an implicit one). Entries must have unique, non-empty names,
// a positive-integer max_context_tokens (the compaction threshold) and a
// positive-integer max_completion_tokens (the output quota,
// per-model-completion-budget; fractional values of both are caught by the
// raw-value shadow check in Load — yaml.v3 silently truncates them —
// negatives decode exactly and are rejected here). Each entry's
// length_continue sub-block rejects negatives. default_model (when set) must
// name a catalog entry, and default_reasoning_effort must be inside the
// closed set none|low|medium|high|xhigh|max (applyDefaults already
// normalized an empty value to none). A negative StreamIdleTimeout is a
// typo: zero is the documented off switch, so nothing legitimate decodes
// negative.
func (o OpenAIConfig) validate() error {
	if o.StreamIdleTimeout < 0 {
		return fmt.Errorf("openai.stream_idle_timeout: must be a positive duration or 0 (0 disables the stream idle watchdog; got %s)", o.StreamIdleTimeout)
	}
	if len(o.Models) == 0 {
		return fmt.Errorf("openai.models: the model catalog is required (model-effort-v2): configure at least one {name, max_context_tokens, thinking, max_completion_tokens} entry")
	}
	seen := make(map[string]struct{}, len(o.Models))
	for i, m := range o.Models {
		if strings.TrimSpace(m.Name) == "" {
			return fmt.Errorf("openai.models[%d].name: must be non-empty", i)
		}
		if _, dup := seen[m.Name]; dup {
			return fmt.Errorf("openai.models[%d].name: duplicate model name %q (catalog names must be unique)", i, m.Name)
		}
		seen[m.Name] = struct{}{}
		if m.MaxContextTokens <= 0 {
			return fmt.Errorf("openai.models[%d].max_context_tokens: must be a positive integer (got %d)", i, m.MaxContextTokens)
		}
		if m.MaxCompletionTokens <= 0 {
			return fmt.Errorf("openai.models[%d].max_completion_tokens: must be a positive integer (entry %q; got %d) — migrate the removed agents.<name>.max_tokens quota here (per-model-completion-budget)", i, m.Name, m.MaxCompletionTokens)
		}
		if m.LengthContinue.ExpandStep < 0 || m.LengthContinue.MaxRetries < 0 {
			return fmt.Errorf("openai.models[%d].length_continue (entry %q): expand_step and max_retries must be positive integers or 0 (0/unset disables length continuation for this entry; got expand_step=%d, max_retries=%d)", i, m.Name, m.LengthContinue.ExpandStep, m.LengthContinue.MaxRetries)
		}
	}
	if o.DefaultModel != "" {
		if _, ok := seen[o.DefaultModel]; !ok {
			return fmt.Errorf("openai.default_model: %q is not an openai.models catalog entry", o.DefaultModel)
		}
	}
	if !reasoningEfforts[o.DefaultReasoningEffort] {
		return fmt.Errorf("openai.default_reasoning_effort: invalid value %q (must be none, low, medium, high, xhigh or max)", o.DefaultReasoningEffort)
	}
	return nil
}

// MySQLConfig holds MySQL connection settings.
type MySQLConfig struct {
	DSN      string `yaml:"dsn"`
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
	DBName   string `yaml:"dbname"`
}

// RedisConfig holds Redis connection settings.
type RedisConfig struct {
	Addr     string `yaml:"addr"`
	Password string `yaml:"password"`
	DB       int    `yaml:"db"`
}

// JWTConfig holds JWT signing settings.
type JWTConfig struct {
	Secret string `yaml:"secret"`
	Expire string `yaml:"expire"`
}

// AuthConfig holds login policy. PasswordRequired gates whether Login verifies
// the supplied password against the stored bcrypt hash. It is a pointer so an
// unset value can default to "required": omitting the key preserves the
// historical password-based behavior, while an explicit false enables
// passwordless login (any seeded, active user logs in by username alone).
type AuthConfig struct {
	PasswordRequired *bool `yaml:"password_required"`
}

// IsPasswordRequired reports whether login must verify a password. It defaults
// to true when auth.password_required is omitted, preserving the password-based
// default; an explicit false opts into passwordless login.
func (a AuthConfig) IsPasswordRequired() bool {
	if a.PasswordRequired == nil {
		return true
	}
	return *a.PasswordRequired
}

// ParseDuration resolves the configured expire duration. The value may be a
// plain Go time.Duration string (e.g. "24h", "30m") or a short form with a
// trailing unit suffix d/w/h/m (e.g. "7d", "2w", "30m"). Unsupported values
// fall back to time.ParseDuration.
func (j JWTConfig) ParseDuration() (time.Duration, error) {
	raw := strings.TrimSpace(j.Expire)
	if raw == "" {
		return 0, fmt.Errorf("jwt.expire is empty")
	}
	return parseDuration(raw)
}

// AgentMCPConfig holds per-agent MCP server and tool allowlists.
type AgentMCPConfig struct {
	Servers []AgentMCPServerConfig `yaml:"servers"`
}

// AgentMCPServerConfig declares one allowed MCP server and the tools from it
// the agent may use. Tools ["*"] allows every tool discovered from that server.
type AgentMCPServerConfig struct {
	Name  string   `yaml:"name"`
	Tools []string `yaml:"tools"`
}

// AgentRetryConfig is the per-agent transient-error retry policy (capability
// C, extended by llm-round-retry). One block governs BOTH retry levels of the
// agent: the round-level retry of each individual StreamChat call inside
// runLLMRound (all three agents' main loops and wrap-up rounds) and — for
// sub-agents — Confucius's dispatch-level retry of a failed Run. All three
// agents default to enabled: a side-effecting agent's dispatch retry is made
// safe by the ToolCallTracker idempotency gate (a dispatch is retried only
// before that invocation executed any tool call), not by the enabled flag.
// Zero-value fields are filled by applyRetryDefaults.
type AgentRetryConfig struct {
	Enabled        bool          `yaml:"enabled"`
	MaxAttempts    int           `yaml:"max_attempts"`    // total attempts including the first; 0 -> default
	InitialBackoff time.Duration `yaml:"initial_backoff"` // first retry delay; 0 -> default
	MaxBackoff     time.Duration `yaml:"max_backoff"`     // backoff cap; 0 -> default
	BudgetTokens   int           `yaml:"budget_tokens"`   // per-turn retry token cap (round- and dispatch-level shared pool; confucius's value drives the turn); 0 -> no budget

	// present records whether a `retry:` key appeared in the YAML at all (set
	// by UnmarshalYAML). It disambiguates "no retry block" — where
	// applyRetryDefaults overrides the zero value with the default-enabled
	// policy — from an explicitly configured block whose every field is zero
	// (`retry: {enabled: false}`), whose operator choice survives. It never
	// round-trips to YAML and is never written by struct literals in code.
	present bool
}

// UnmarshalYAML marks the block as explicitly present, then decodes the
// ordinary fields (the `plain` alias sheds this method so the decode does not
// recurse). Only applyRetryDefaults reads `present`.
func (r *AgentRetryConfig) UnmarshalYAML(node *yaml.Node) error {
	type plain AgentRetryConfig
	if err := node.Decode((*plain)(r)); err != nil {
		return err
	}
	r.present = true
	return nil
}

// Default retry parameters: a small fixed budget that recovers from a
// transient blip without amplifying cost on a sustained outage. Tune with
// real 429 data.
const (
	defaultRetryMaxAttempts    = 3
	defaultRetryInitialBackoff = 500 * time.Millisecond
	defaultRetryMaxBackoff     = 4 * time.Second
)

// DefaultRetryMaxAttempts / DefaultRetryInitialBackoff / DefaultRetryMaxBackoff
// expose the retry defaults for callers outside the config package (the agent
// retry wrapper uses them when a policy omits the fields). They mirror the
// private constants above.
func DefaultRetryMaxAttempts() int              { return defaultRetryMaxAttempts }
func DefaultRetryInitialBackoff() time.Duration { return defaultRetryInitialBackoff }
func DefaultRetryMaxBackoff() time.Duration     { return defaultRetryMaxBackoff }

// defaultAgentMaxRounds is the per-agent tool-calling loop cap applied when an
// agent omits max_rounds (or sets it <= 0). 100 reproduces the prior
// hard-coded constants exactly (zero behavior change); operators tune the cap
// per agent via agents.<name>.max_rounds.
const defaultAgentMaxRounds = 100

// DefaultAgentMaxRounds exposes the agent round-cap default for callers
// outside the config package (the agent constructors apply it when an agent
// omits max_rounds). Mirrors the private constant above.
func DefaultAgentMaxRounds() int { return defaultAgentMaxRounds }

// AgentConfig describes a single agent's runtime settings. It carries ONLY
// the agent's capability surface — prompt, tools, skills, round cap,
// structured output, retry (model-effort-v2 removed the model/thinking/
// reasoning_effort fields, and per-model-completion-budget removed max_tokens:
// the model, effort, output quota, and continuation policy are turn-level
// attributes resolved from the openai.models catalog +
// openai.default_reasoning_effort + request parameters, and load rejects the
// removed fields as residuals).
type AgentConfig struct {
	Name         string         `yaml:"name"`
	SystemPrompt string         `yaml:"system_prompt"`
	Tools        []string       `yaml:"tools"`
	MCP          AgentMCPConfig `yaml:"mcp"`
	Skills       []string       `yaml:"skills"`
	// MaxRounds bounds the agent's tool-calling loop — the number of LLM
	// rounds the loop runs before terminating. When the model keeps emitting
	// tool_calls without converging, the loop stops at MaxRounds and the agent
	// runs one tool-disabled wrap-up round to synthesize a final answer (see
	// the agent-orchestration spec, "Agent tool-calling loop round cap and
	// graceful termination"). 0 / unset falls back to DefaultAgentMaxRounds()
	// at agent construction; validate() rejects negative values.
	MaxRounds int `yaml:"max_rounds"`
	// OutputSchema is an optional raw JSON Schema (string form) that, when set,
	// makes the sub-agent enable OpenAI structured output
	// (response_format: json_schema) on its FINAL tool-calling round (the
	// round with no tool_calls, finish_reason=stop). This constrains the
	// content returned to the parent to conform to the schema. Only meaningful
	// for sub-agents (Liang); Confucius never sets it and Chongzhi's output is
	// file changes, not structured text. Structured output is incompatible
	// with reasoning (effort != none), so Config.validate fails the load when
	// any output_schema agent coexists with a non-none
	// openai.default_reasoning_effort (model-effort-v2's config-level gate),
	// and the handler 400s requests whose resolved effort is not none.
	//
	// Decision (task 6.1, design Open Question): the schema is inlined as a
	// YAML multi-line string rather than referenced via output_schema_file —
	// single-file readability wins for the small Liang schemas; split to a file
	// only if a schema grows large.
	OutputSchema string `yaml:"output_schema"`
	// Retry is the per-agent transient-error retry policy (capability C,
	// extended by llm-round-retry): one block governs both the agent's
	// round-level StreamChat retry and its dispatch-level retry. Defaults are
	// applied per-agent by applyRetryDefaults (enabled for all three agents).
	Retry AgentRetryConfig `yaml:"retry"`
}

// SubAgentPresetConfig is a named configuration template for dynamic
// sub-agent dispatch. A preset only supplies defaults; explicit spawn
// parameters override it, and its tool list remains subject to parent-scope
// narrowing at dispatch time.
type SubAgentPresetConfig struct {
	SystemPrompt string   `yaml:"system_prompt"`
	Tools        []string `yaml:"tools"`
}

// SubAgentConfig is the generic sub-agent default configuration plus the
// turn-wide topology budgets shared by every descendant. The embedded
// AgentConfig carries the same capability surface as any other agent while
// keeping agents.subagent a single YAML block.
type SubAgentConfig struct {
	AgentConfig `yaml:",inline"`
	// MaxDepth is the maximum number of sub-agent edges below Confucius.
	// The default 1 preserves the historical flat topology.
	MaxDepth int `yaml:"max_depth"`
	// MaxConcurrent bounds simultaneously running dispatches across the whole
	// tree, including ancestors that are waiting on descendants.
	MaxConcurrent int `yaml:"max_concurrent"`
	// MaxTotalPerTurn bounds all dispatches in one turn. Every dispatch is a
	// fresh instance; there is no model-driven resume path.
	MaxTotalPerTurn int `yaml:"max_total_per_turn"`
	// MaxSnapshotBytes bounds one persisted messages_json snapshot. Larger
	// snapshots retain identity/status but are stored as resume-ineligible.
	MaxSnapshotBytes int                             `yaml:"max_snapshot_bytes"`
	Presets          map[string]SubAgentPresetConfig `yaml:"presets"`
}

// Defaults for dynamic sub-agent topology and snapshots. max_concurrent must
// exceed max_depth because synchronous nested dispatch holds a slot for every
// waiting ancestor; equal values can deadlock two sibling chains.
const (
	defaultSubAgentMaxDepth         = 1
	defaultSubAgentMaxConcurrent    = 4
	defaultSubAgentMaxTotalPerTurn  = 12
	defaultSubAgentMaxSnapshotBytes = 1 << 20
)

// applyDefaults fills omitted topology/snapshot values and is idempotent.
func (s *SubAgentConfig) applyDefaults() {
	if s.MaxDepth == 0 {
		s.MaxDepth = defaultSubAgentMaxDepth
	}
	if s.MaxConcurrent == 0 {
		s.MaxConcurrent = defaultSubAgentMaxConcurrent
	}
	if s.MaxTotalPerTurn == 0 {
		s.MaxTotalPerTurn = defaultSubAgentMaxTotalPerTurn
	}
	if s.MaxSnapshotBytes == 0 {
		s.MaxSnapshotBytes = defaultSubAgentMaxSnapshotBytes
	}
}

// AgentsConfig holds the root orchestrator and the generic sub-agent default.
type AgentsConfig struct {
	Confucius AgentConfig    `yaml:"confucius"`
	Subagent  SubAgentConfig `yaml:"subagent"`
}

// HasOutputSchema reports whether an agent configures a nonempty output schema.
func (a *AgentsConfig) HasOutputSchema() bool {
	return strings.TrimSpace(a.Confucius.OutputSchema) != "" ||
		strings.TrimSpace(a.Subagent.OutputSchema) != ""
}

// validate checks every agent's MCP server references point to a declared
// global MCP server. Tool and skill existence are validated later once the
// remote tool list and skill directories are known. (model-effort-v2 removed
// the per-agent thinking/effort validation — those fields no longer exist;
// the output_schema × reasoning gate now lives in Config.validate against
// openai.default_reasoning_effort.)
func (a *AgentsConfig) validate(serverNames map[string]struct{}) error {
	validateAgent := func(name string, cfg *AgentConfig) error {
		// Validate OutputSchema parses as JSON when set (fail fast at load
		// rather than on the final sub-agent round).
		if strings.TrimSpace(cfg.OutputSchema) != "" {
			if !json.Valid([]byte(cfg.OutputSchema)) {
				return fmt.Errorf("agents.%s.output_schema: must be valid JSON", name)
			}
		}
		// Validate retry backoff parameters when retry is enabled.
		if cfg.Retry.Enabled {
			if cfg.Retry.MaxAttempts < 0 {
				return fmt.Errorf("agents.%s.retry.max_attempts: must be >= 0", name)
			}
			if cfg.Retry.InitialBackoff < 0 || cfg.Retry.MaxBackoff < 0 {
				return fmt.Errorf("agents.%s.retry: backoff durations must be >= 0", name)
			}
			if cfg.Retry.MaxBackoff > 0 && cfg.Retry.InitialBackoff > cfg.Retry.MaxBackoff {
				return fmt.Errorf("agents.%s.retry: initial_backoff must be <= max_backoff", name)
			}
		}
		// MaxRounds: negative is a typo, not "use default" — reject it. 0 is
		// valid and means "use the default" (applied at agent construction, not
		// here, matching how retry defaults are applied per-agent).
		if cfg.MaxRounds < 0 {
			return fmt.Errorf("agents.%s.max_rounds: must be >= 0 (0 means use the default)", name)
		}
		for i, s := range cfg.MCP.Servers {
			if strings.TrimSpace(s.Name) == "" {
				return fmt.Errorf("agents.%s.mcp.servers[%d]: name must be non-empty", name, i)
			}
			if _, ok := serverNames[s.Name]; !ok {
				return fmt.Errorf("agents.%s.mcp.servers[%d]: unknown mcp server %q", name, i, s.Name)
			}
		}
		return nil
	}
	if err := validateAgent("confucius", &a.Confucius); err != nil {
		return err
	}
	if err := validateAgent("subagent", &a.Subagent.AgentConfig); err != nil {
		return err
	}
	if a.Subagent.MaxDepth < 0 {
		return fmt.Errorf("agents.subagent.max_depth: must be >= 0 (0 means use the default)")
	}
	if a.Subagent.MaxConcurrent < 0 {
		return fmt.Errorf("agents.subagent.max_concurrent: must be >= 0 (0 means use the default)")
	}
	if a.Subagent.MaxTotalPerTurn < 0 {
		return fmt.Errorf("agents.subagent.max_total_per_turn: must be >= 0 (0 means use the default)")
	}
	if a.Subagent.MaxSnapshotBytes < 0 {
		return fmt.Errorf("agents.subagent.max_snapshot_bytes: must be >= 0 (0 means use the default)")
	}
	if a.Subagent.MaxConcurrent <= a.Subagent.MaxDepth {
		return fmt.Errorf("agents.subagent.max_concurrent: must be greater than max_depth (%d) so synchronous nested dispatches cannot deadlock (got %d)",
			a.Subagent.MaxDepth, a.Subagent.MaxConcurrent)
	}
	for presetName, preset := range a.Subagent.Presets {
		if strings.TrimSpace(presetName) == "" {
			return fmt.Errorf("agents.subagent.presets: name must be non-empty")
		}
		if strings.TrimSpace(preset.SystemPrompt) == "" && len(preset.Tools) == 0 {
			return fmt.Errorf("agents.subagent.presets.%s: must set system_prompt or tools", presetName)
		}
	}
	return nil
}

// XizhiToolConfig is the enabled flag for a single Xizhi tool.
type XizhiToolConfig struct {
	Enabled bool `yaml:"enabled"`
}

// XizhiConfig groups the Xizhi workspace-scoped file tools.
type XizhiConfig struct {
	Read      XizhiToolConfig `yaml:"read"`
	Write     XizhiToolConfig `yaml:"write"`
	Modify    XizhiToolConfig `yaml:"modify"`
	ListFiles XizhiToolConfig `yaml:"list_files"`
	Tree      XizhiToolConfig `yaml:"tree"`
	Find      XizhiToolConfig `yaml:"find"`
	Grep      XizhiToolConfig `yaml:"grep"`
	Delete    XizhiToolConfig `yaml:"delete"`
	ViewImage ViewImageConfig `yaml:"view_image"`
}

// Default xizhi_view_image knobs. Vision is off until Enabled is set; these
// values bound model cost and raw-capture row size once an operator turns it
// on. MaxImageBytes keeps the base64-encoded image (~4/3 of the raw bytes)
// comfortably below the llm_raw_log.raw MEDIUMTEXT 16 MiB ceiling, preserving
// the raw-capture "never truncate" invariant.
const (
	DefaultViewImageMaxImageBytes  = 8 << 20
	DefaultViewImageMaxOutputToken = 2048
	DefaultViewImageTimeout        = 60 * time.Second
)

// ViewImageConfig configures the workspace image-understanding sidecar
// (xizhi_view_image): the tool reads an image from the user's workspace and
// asks the designated vision model to describe it, returning text to the main
// agent. The image never enters the main conversation pipeline.
type ViewImageConfig struct {
	Enabled         bool          `yaml:"enabled"`
	Model           string        `yaml:"model"`
	MaxImageBytes   int           `yaml:"max_image_bytes"`
	MaxOutputTokens int           `yaml:"max_output_tokens"`
	Timeout         time.Duration `yaml:"timeout"`
}

// Resolve returns the effective view-image configuration, substituting
// defaults for unset or invalid numeric values. It deliberately does not
// inspect Enabled: callers can report normalized settings even when the tool
// is disabled.
func (v ViewImageConfig) Resolve() ViewImageConfig {
	if v.MaxImageBytes <= 0 {
		v.MaxImageBytes = DefaultViewImageMaxImageBytes
	}
	if v.MaxOutputTokens <= 0 {
		v.MaxOutputTokens = DefaultViewImageMaxOutputToken
	}
	if v.Timeout <= 0 {
		v.Timeout = DefaultViewImageTimeout
	}
	return v
}

// validate rejects an enabled view-image block whose model is missing or not
// resolvable against the mandatory model catalog. Numeric values are not
// rejected here: Resolve documents and normalizes zero/negative values like
// the other tool knobs. Unlike the webfetch digest model, the vision model
// MUST be explicit — silently defaulting the chat model to a vision task
// would surprise deployments whose default entry has no vision capability.
func (v ViewImageConfig) validate(openAI OpenAIConfig) error {
	if !v.Enabled {
		return nil
	}
	name := strings.TrimSpace(v.Model)
	if name == "" {
		return fmt.Errorf("tools.xizhi.view_image.model: model is required when view_image is enabled (must appear in openai.models)")
	}
	if _, ok := openAI.FindModelCatalogEntry(name); !ok {
		return fmt.Errorf("tools.xizhi.view_image.model: unknown model %q (must appear in openai.models)", name)
	}
	return nil
}

// Default webfetch digest knobs. Digesting is off until its Enabled field is
// set; these values bound model cost once an operator turns it on.
const (
	DefaultWebfetchDigestThresholdBytes     = 128 << 10
	DefaultWebfetchDigestSingleShotMaxBytes = 256 << 10
	DefaultWebfetchDigestChunkBytes         = 32 << 10
	DefaultWebfetchDigestMaxChunks          = 8
	DefaultWebfetchDigestConcurrency        = 3
	DefaultWebfetchDigestTimeout            = 120 * time.Second
	DefaultWebfetchDigestChunkTokens        = 1200
	DefaultWebfetchDigestFinalTokens        = 4000
)

// WebfetchDigestConfig configures threshold-gated small-model digestion for
// unusually large extracted documents. Zero/negative numeric fields resolve to
// the documented defaults so the block mirrors webfetch's other knob semantics.
type WebfetchDigestConfig struct {
	Enabled            bool          `yaml:"enabled"`
	Model              string        `yaml:"model"`
	ThresholdBytes     int           `yaml:"threshold_bytes"`
	SingleShotMaxBytes int           `yaml:"single_shot_max_bytes"`
	ChunkBytes         int           `yaml:"chunk_bytes"`
	MaxChunks          int           `yaml:"max_chunks"`
	Concurrency        int           `yaml:"concurrency"`
	Timeout            time.Duration `yaml:"timeout"`
	ChunkOutputTokens  int           `yaml:"chunk_output_tokens"`
	FinalOutputTokens  int           `yaml:"final_output_tokens"`
}

// Resolve returns the effective digest configuration, substituting defaults for
// unset or invalid numeric values. It deliberately does not inspect Enabled:
// callers can report normalized settings even when digestion is disabled.
func (d WebfetchDigestConfig) Resolve() WebfetchDigestConfig {
	if d.ThresholdBytes <= 0 {
		d.ThresholdBytes = DefaultWebfetchDigestThresholdBytes
	}
	if d.SingleShotMaxBytes <= 0 {
		d.SingleShotMaxBytes = DefaultWebfetchDigestSingleShotMaxBytes
	}
	if d.SingleShotMaxBytes <= d.ThresholdBytes {
		d.SingleShotMaxBytes = d.ThresholdBytes + DefaultWebfetchDigestChunkBytes
	}
	if d.ChunkBytes <= 0 {
		d.ChunkBytes = DefaultWebfetchDigestChunkBytes
	}
	if d.MaxChunks <= 0 {
		d.MaxChunks = DefaultWebfetchDigestMaxChunks
	}
	if d.Concurrency <= 0 {
		d.Concurrency = DefaultWebfetchDigestConcurrency
	}
	if d.Timeout <= 0 {
		d.Timeout = DefaultWebfetchDigestTimeout
	}
	if d.ChunkOutputTokens <= 0 {
		d.ChunkOutputTokens = DefaultWebfetchDigestChunkTokens
	}
	if d.FinalOutputTokens <= 0 {
		d.FinalOutputTokens = DefaultWebfetchDigestFinalTokens
	}
	return d
}

// validate rejects a digest model that cannot be resolved against the mandatory
// model catalog. Numeric values are not rejected here: Resolve documents and
// normalizes zero/negative values like the other webfetch knobs.
func (d WebfetchDigestConfig) validate(openAI OpenAIConfig) error {
	if !d.Enabled {
		return nil
	}
	if name := strings.TrimSpace(d.Model); name != "" {
		if _, ok := openAI.FindModelCatalogEntry(name); !ok {
			return fmt.Errorf("tools.webfetch.digest.model: unknown model %q (must appear in openai.models)", name)
		}
	}
	return nil
}

// WebfetchConfig holds the process-level webfetch tool settings.
type WebfetchConfig struct {
	Enabled          bool                 `yaml:"enabled"`
	Timeout          time.Duration        `yaml:"timeout"`
	MaxRedirects     int                  `yaml:"max_redirects"`
	MaxDownloadBytes int                  `yaml:"max_download_bytes"`
	MaxOutputBytes   int                  `yaml:"max_output_bytes"`
	Digest           WebfetchDigestConfig `yaml:"digest"`
}

// UserMCPConfig holds per-user MCP tool settings. Per-user MCP activates
// automatically when an agent lists an mcp_* tool; the configurable knobs are
// the connect handshake timeout and the total per-call timeout. Zero values
// fall back to package defaults (connect 5s, total 10s).
type UserMCPConfig struct {
	ConnectTimeout time.Duration `yaml:"connect_timeout"`
	CallTimeout    time.Duration `yaml:"call_timeout"`
	// MaxInlineResultTokens caps the estimated token count of an mcp_call
	// result returned inline to the model (mcp-call-result-spill). Over the
	// cap the full result is spilled to a workspace file under
	// tmp/mcp-outputs/ and the model receives a small path+preview envelope.
	// A *int distinguishes unset (default 20000) from an explicit 0, which
	// DISABLES the automatic spill (byte-for-byte prior behavior); negative
	// values fail config load. The model's explicit output_path parameter
	// still spills unconditionally when set.
	MaxInlineResultTokens *int `yaml:"max_inline_result_tokens"`
}

// defaultMaxInlineResultTokens is the per-user-MCP inline-result cap applied
// when max_inline_result_tokens is omitted (~15% of a 128K-token window — the
// sensible ceiling for a single tool result's share of the context).
const defaultMaxInlineResultTokens = 20000

// MaxInlineResultTokensOrDefault resolves the effective inline-result cap:
// unset → the 20000 default, explicit values verbatim (0 = disabled).
func (u UserMCPConfig) MaxInlineResultTokensOrDefault() int {
	if u.MaxInlineResultTokens == nil {
		return defaultMaxInlineResultTokens
	}
	return *u.MaxInlineResultTokens
}

// validate rejects a negative inline-result cap (an explicit negative can
// only be a config mistake; unset and explicit 0 are both meaningful).
func (u UserMCPConfig) validate() error {
	if u.MaxInlineResultTokens != nil && *u.MaxInlineResultTokens < 0 {
		return fmt.Errorf("tools.user_mcp.max_inline_result_tokens must be >= 0 (got %d); unset applies the %d default, 0 disables the automatic spill",
			*u.MaxInlineResultTokens, defaultMaxInlineResultTokens)
	}
	return nil
}

// ExecutorToolConfig holds the per-tool settings for the bash executor. Network
// is a *bool so an omitted value defaults to ENABLED (true) — bash ships with
// network on so pip-via-bash (python3 -m pip install) reaches PyPI out of the
// box; operators set network: false to tighten. Use NetworkEnabled() to read the
// effective value (nil → true).
type ExecutorToolConfig struct {
	Enabled            bool          `yaml:"enabled"`
	Timeout            time.Duration `yaml:"timeout"`
	MaxOutputBytes     int           `yaml:"max_output_bytes"`
	AllowedEnvPatterns []string      `yaml:"allowed_env_patterns"`
	// Env is the operator-defined environment-literal map (KEY: value) injected
	// into every bash sandbox as the middle layer of the three-tier env
	// construction: host allowlist (filterEnv, lowest) < Env literals (middle) <
	// forced invariants (HOME, PATH prepend, PYTHONPATH prepend, highest). An Env
	// entry overrides a same-named host allowlist variable and is itself
	// overridden by the forced invariants. Values are subject to the global
	// ${VAR} / ${VAR:default} expansion applied to the whole YAML document at
	// load, so secrets may reference the host environment rather than being
	// hard-coded. HOME is a reserved key (rejected by validate); key names must
	// match ^[A-Za-z_][A-Za-z0-9_]*$. Omitted/empty → zero behavior change.
	Env     map[string]string `yaml:"env"`
	Network *bool             `yaml:"network"`
}

// ExecutorConfig groups the sandboxed command execution tools. Only the bash
// executor remains; the dedicated python/pip_install executors were removed
// (Python code and pip installs run via bash). The persistent PYTHONPATH bridge
// (/workspace/.pip) is still injected into every bash sandbox so pip-via-bash
// installs remain importable by later python3 invocations.
type ExecutorConfig struct {
	Bash    ExecutorToolConfig    `yaml:"bash"`
	Sandbox ExecutorSandboxConfig `yaml:"sandbox"`
}

// MountSpec describes one operator-configured extra mount for the bwrap sandbox.
// Host is the absolute host path; Target is the in-sandbox path (it defaults to
// Host when the config entry omits a target). Entries are parsed once at config
// load so the sandbox runner never touches the raw "host:target" strings.
type MountSpec struct {
	Host   string
	Target string
}

// ExecutorSandboxConfig holds the per-command bwrap sandbox directory policy
// (see the sandbox-directory-configuration spec). SystemReadOnly is the
// stat-guarded read-only system baseline (no /proc: bwrap synthesizes /proc via
// --proc). ExtraReadOnly / ExtraReadWrite are operator data-set and
// writable-cache mounts supporting the "host" or "host:target" forms, parsed at
// load time into the *Mounts fields. Defaults reproduce the pre-configurability
// literals so an omitted block is byte-for-byte equivalent.
type ExecutorSandboxConfig struct {
	SystemReadOnly       []string    `yaml:"system_read_only"`
	ExtraReadOnly        []string    `yaml:"extra_read_only"`
	ExtraReadWrite       []string    `yaml:"extra_read_write"`
	ExtraReadOnlyMounts  []MountSpec `yaml:"-"`
	ExtraReadWriteMounts []MountSpec `yaml:"-"`
}

// DefaultExecutorSystemReadOnly is the default system read-only baseline for the
// bwrap sandbox, mirroring the pre-configurability literal in bwrap.go (no
// /proc: bwrap synthesizes /proc itself with --proc).
func DefaultExecutorSystemReadOnly() []string {
	return []string{"/usr", "/bin", "/lib", "/lib64", "/etc"}
}

// applyDefaults fills an omitted SystemReadOnly with the default baseline. It is
// idempotent.
func (s *ExecutorSandboxConfig) applyDefaults() {
	if len(s.SystemReadOnly) == 0 {
		s.SystemReadOnly = DefaultExecutorSystemReadOnly()
	}
}

// ParseMounts parses operator extra-mount entries of the form "host" (target
// equals host) or "host:target" (custom in-sandbox path) into MountSpec values.
// Each host MUST be absolute; a relative or empty host is rejected. A
// "host:target" entry with an empty target is rejected. This runs at config load
// (fail-fast): on success the sandbox runner consumes only the parsed MountSpec
// slice, never the raw strings.
func ParseMounts(entries []string) ([]MountSpec, error) {
	out := make([]MountSpec, 0, len(entries))
	for i, e := range entries {
		e = strings.TrimSpace(e)
		if e == "" {
			return nil, fmt.Errorf("entry[%d]: empty", i)
		}
		host, target := e, e
		if idx := strings.IndexByte(e, ':'); idx >= 0 {
			host = strings.TrimSpace(e[:idx])
			target = strings.TrimSpace(e[idx+1:])
			if target == "" {
				return nil, fmt.Errorf("entry[%d] %q: target after ':' is empty", i, e)
			}
		}
		if host == "" || !isAbs(host) {
			return nil, fmt.Errorf("entry[%d] %q: host must be an absolute path", i, e)
		}
		out = append(out, MountSpec{Host: host, Target: target})
	}
	return out, nil
}

// sandboxInvariantTargets are the fixed bwrap in-sandbox paths that the
// load-bearing invariants (PYTHONPATH /workspace/.pip, --chdir /workspace, the
// synthetic $HOME, $HOME/.local/bin, the skills mounts) depend on. An extra
// mount targeting any of them is rejected (guard 2.4) because it would shadow
// or collide with a fixed path and break sandbox semantics.
var sandboxInvariantTargets = []string{"/workspace", "/home", "/skills", "/tmp", "/proc", "/dev"}

// validate enforces the executor sandbox config-shape guards and resolves the
// extra-mount entries into parsed MountSpecs. SystemReadOnly must be absolute;
// ExtraReadWrite must not be "/"; extra-mount hosts must be absolute (via
// ParseMounts); extra-mount targets must not collide with the fixed invariants
// or a system baseline entry (guard 2.4). On success ExtraReadOnlyMounts /
// ExtraReadWriteMounts are populated for the sandbox runner. It has a pointer
// receiver because it populates those parsed fields.
func (s *ExecutorSandboxConfig) validate() error {
	for i, d := range s.SystemReadOnly {
		if !isAbs(d) {
			return fmt.Errorf("tools.executor.sandbox.system_read_only[%d] %q: must be an absolute path", i, d)
		}
	}
	for i, d := range s.ExtraReadWrite {
		if d == "/" {
			return fmt.Errorf("tools.executor.sandbox.extra_read_write[%d]: %q is too broad", i, d)
		}
	}

	roMounts, err := ParseMounts(s.ExtraReadOnly)
	if err != nil {
		return fmt.Errorf("tools.executor.sandbox.extra_read_only: %w", err)
	}
	rwMounts, err := ParseMounts(s.ExtraReadWrite)
	if err != nil {
		return fmt.Errorf("tools.executor.sandbox.extra_read_write: %w", err)
	}

	// Forbidden target set: the fixed invariants plus the system baseline (an
	// extra mount should not shadow a baseline read-only bind).
	forbidden := make(map[string]struct{}, len(sandboxInvariantTargets)+len(s.SystemReadOnly))
	for _, t := range sandboxInvariantTargets {
		forbidden[t] = struct{}{}
	}
	for _, t := range s.SystemReadOnly {
		forbidden[t] = struct{}{}
	}
	for _, m := range roMounts {
		if _, bad := forbidden[m.Target]; bad {
			return fmt.Errorf("tools.executor.sandbox.extra_read_only: target %q conflicts with a fixed sandbox path or system baseline", m.Target)
		}
	}
	for _, m := range rwMounts {
		if _, bad := forbidden[m.Target]; bad {
			return fmt.Errorf("tools.executor.sandbox.extra_read_write: target %q conflicts with a fixed sandbox path or system baseline", m.Target)
		}
	}

	s.ExtraReadOnlyMounts = roMounts
	s.ExtraReadWriteMounts = rwMounts
	return nil
}

// DefaultExecutorToolConfig returns the recommended defaults for the bash
// executor. It is used when the tool block is omitted or fields are zero-valued.
// Network defaults to true so pip-via-bash (python3 -m pip install) can reach
// PyPI out of the box; operators may set bash.network: false to tighten.
func DefaultExecutorToolConfig() ExecutorToolConfig {
	return ExecutorToolConfig{
		Enabled:            false,
		Timeout:            30 * time.Second,
		MaxOutputBytes:     65536,
		AllowedEnvPatterns: []string{"PATH", "HOME", "LANG", "USER", "TERM", "PYTHON*"},
		Network:            new(true),
	}
}

// ApplyDefaults fills zero-valued executor fields with the recommended defaults.
// A negative MaxOutputBytes is left as-is so the caller can reject it;
// a zero value is replaced with the default. Network is a *bool: an unset (nil)
// value is filled with the default (true) so the effective value round-trips;
// an explicit false survives unchanged.
func (e *ExecutorToolConfig) ApplyDefaults() {
	def := DefaultExecutorToolConfig()
	if e.Timeout == 0 {
		e.Timeout = def.Timeout
	}
	if e.MaxOutputBytes == 0 {
		e.MaxOutputBytes = def.MaxOutputBytes
	}
	if len(e.AllowedEnvPatterns) == 0 {
		e.AllowedEnvPatterns = def.AllowedEnvPatterns
	}
	if e.Network == nil {
		e.Network = def.Network
	}
}

// NetworkEnabled reports the effective network policy for the bash sandbox:
// true when Network is unset (the default, so pip-via-bash reaches PyPI) or
// explicitly true; false only when explicitly set to false.
func (e ExecutorToolConfig) NetworkEnabled() bool {
	if e.Network == nil {
		return true
	}
	return *e.Network
}

// envKeyNameRe matches a legal environment-variable name: an ASCII letter or
// underscore followed by letters, digits, or underscores. It is the fail-fast
// guard for tools.executor.bash.env keys (design D5).
var envKeyNameRe = regexpMustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// validate enforces the operator env-literal guards on
// tools.executor.bash.env (fail-fast, in the ParseMounts style): HOME is a
// reserved key (the forced invariant layer always wins it, so an operator value
// would be silently ignored — reject it explicitly), and every key name must be
// a legal environment-variable name. An omitted or empty Env is valid.
func (e ExecutorToolConfig) validate() error {
	for key := range e.Env {
		if key == "HOME" {
			return fmt.Errorf("tools.executor.bash.env: HOME is reserved (forced to the synthetic sandbox home)")
		}
		if !envKeyNameRe.MatchString(key) {
			return fmt.Errorf("tools.executor.bash.env: invalid key name %q (must match ^[A-Za-z_][A-Za-z0-9_]*)", key)
		}
	}
	return nil
}

// ToolsConfig groups all tool configuration.
type ToolsConfig struct {
	Xizhi    XizhiConfig    `yaml:"xizhi"`
	Webfetch WebfetchConfig `yaml:"webfetch"`
	Executor ExecutorConfig `yaml:"executor"`
	UserMCP  UserMCPConfig  `yaml:"user_mcp"`
	// Timeouts maps a built-in tool name (the same identifier agents reference in
	// their tools: lists) to a per-invocation execution budget. Enforced centrally
	// at the registry dispatch entry point (capability: tool-execution-timeout):
	// a tool mapped to a positive duration is bounded by that duration on every
	// Call; an absent entry or a zero/negative duration is unbounded (the prior
	// behavior). For remote tools that already have a native timeout (webfetch /
	// bash / per-user mcp), this acts as a looser outer backstop — the native
	// (tighter) bound still fires first in normal operation.
	Timeouts map[string]time.Duration `yaml:"timeouts"`
}

// MCPConfig holds external MCP server configuration.
type MCPConfig struct {
	Servers []MCPServerConfig `yaml:"servers"`
}

// MCPServerConfig describes a single external MCP server.
type MCPServerConfig struct {
	Name        string            `yaml:"name"`
	Transport   string            `yaml:"transport"`
	URL         string            `yaml:"url"`
	Command     string            `yaml:"command"`
	Args        []string          `yaml:"args"`
	Env         map[string]string `yaml:"env"`
	Headers     map[string]string `yaml:"headers"`
	Timeout     time.Duration     `yaml:"timeout"`
	CallTimeout time.Duration     `yaml:"call_timeout"`
	Reconnect   bool              `yaml:"reconnect"`
	Prefix      string            `yaml:"prefix"`
}

// LoggingConfig holds structured logging settings.
//
// Output selects the log sinks. Recognized values are "stderr", "stdout"
// (console sinks) and "file" (the rotated file sink under the runtime logs
// directory). When Output is empty it defaults to ["stderr", "file"]. Format
// selects the encoder for every enabled sink: "json" (default) or "console".
type LoggingConfig struct {
	Level  string        `yaml:"level"`
	Format string        `yaml:"format"`
	Output []string      `yaml:"output"`
	File   LogFileConfig `yaml:"file"`
}

// LogFileConfig holds lumberjack rotation settings for the file log sink.
// Zero values fall back to the defaults applied in applyDefaults.
type LogFileConfig struct {
	MaxSizeMB  int  `yaml:"max_size_mb"`
	MaxBackups int  `yaml:"max_backups"`
	MaxAgeDays int  `yaml:"max_age_days"`
	Compress   bool `yaml:"compress"`
}

// DefaultLogFileConfig returns the lumberjack defaults used when a file sink is
// enabled but the operator omits one or more rotation fields. Compress is left
// false to match the bool zero value (it cannot be auto-defaulted, since false
// is itself a valid explicit choice).
func DefaultLogFileConfig() LogFileConfig {
	return LogFileConfig{
		MaxSizeMB:  100,
		MaxBackups: 7,
		MaxAgeDays: 30,
	}
}

// DefaultLoggingOutput is the sink set used when logging.output is omitted.
var DefaultLoggingOutput = []string{"stderr", "file"}

// applyDefaults fills zero-valued logging fields with the recommended
// defaults: format → "json", output → [stderr, file], and the lumberjack
// rotation defaults. It is idempotent.
func (l *LoggingConfig) applyDefaults() {
	if strings.TrimSpace(l.Format) == "" {
		l.Format = "json"
	}
	if len(l.Output) == 0 {
		l.Output = append([]string(nil), DefaultLoggingOutput...)
	}
	def := DefaultLogFileConfig()
	if l.File.MaxSizeMB == 0 {
		l.File.MaxSizeMB = def.MaxSizeMB
	}
	if l.File.MaxBackups == 0 {
		l.File.MaxBackups = def.MaxBackups
	}
	if l.File.MaxAgeDays == 0 {
		l.File.MaxAgeDays = def.MaxAgeDays
	}
}

// Load reads the YAML config at path, expands ${VAR} / ${VAR:default}
// environment references, unmarshals it into a Config, and validates required
// fields. It returns an error if the file cannot be read, parsed, or fails
// validation.
// Load reads, expands, and validates the config file for the given service
// role (split-service-configs). The file must match the per-service ownership
// matrix: foreign sections/sub-keys and unknown keys are load errors.
func Load(path string, role Role) (*Config, error) {
	if role != RoleAPI && role != RoleAgent {
		return nil, fmt.Errorf("config validation error: unknown service role %q (want %q or %q)", string(role), RoleAPI, RoleAgent)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}

	return parse(data, path, role)
}

// Parse expands and validates configuration content for the given service role.
// source identifies the file or remote Data ID in errors; content is not logged.
func Parse(data []byte, source string, role Role) (*Config, error) {
	cfg, err := parse(data, source, role)
	if err != nil {
		return nil, fmt.Errorf("config %q: %w", source, RedactParseError(err))
	}
	return cfg, nil
}

func parse(data []byte, source string, role Role) (*Config, error) {
	if role != RoleAPI && role != RoleAgent {
		return nil, fmt.Errorf("config validation error: unknown service role %q (want %q or %q)", string(role), RoleAPI, RoleAgent)
	}
	expanded, err := expandRPCCredentialEnv(data)
	if err != nil {
		return nil, fmt.Errorf("parse config %q: %w", source, err)
	}

	// The office-vers base URL moved out of the onlyoffice block
	// (split-service-configs); a stale onlyoffice.version_service_url would be
	// silently dropped by the typed decode (the field no longer exists there),
	// so probe the raw map and fail with a migration pointer.
	var shadowOnlyOffice struct {
		OnlyOffice map[string]any `yaml:"onlyoffice"`
	}
	if err := yaml.Unmarshal([]byte(expanded), &shadowOnlyOffice); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", source, err)
	}
	if _, ok := shadowOnlyOffice.OnlyOffice["version_service_url"]; ok {
		return nil, fmt.Errorf("config validation error: onlyoffice.version_service_url was removed (split-service-configs): rename it to artifact.version_service_url (the api service serves version content/view configs from it, the agent service snapshots turn artifacts to it)")
	}

	// Per-service ownership check on the raw YAML, BEFORE the typed decode, so
	// a foreign-but-schema-valid section gets a pointed "belongs to the other
	// service" error rather than being silently accepted by the union struct.
	if err := validateRoleSections(expanded, role); err != nil {
		return nil, err
	}

	// Shadow decode of the raw YAML for the checks the typed Config cannot
	// express (the fraction-truncation precedent): (1) model-effort-v2's
	// residual-field rejection — the removed keys (openai.model, top-level
	// openai.max_context_tokens, agents.<name>.model|thinking|reasoning_effort)
	// would otherwise be silently ignored by the typed decode, and a silently
	// dropped `thinking: true` in particular would turn reasoning off without
	// a trace; per-model-completion-budget adds agents.<name>.max_tokens and
	// the global openai.length_continue to that list; (2) every
	// openai.models[].max_context_tokens and max_completion_tokens MUST be an
	// integer — yaml.v3 silently truncates a fractional value into the int
	// field (12.5 → 12), so integer-ness is checked on the raw value (a float
	// that is not whole, or any non-numeric value, fails fast;
	// context-compaction spec: "a configured value MUST be a positive
	// integer").
	var shadow struct {
		OpenAI map[string]any `yaml:"openai"`
	}
	if err := yaml.Unmarshal([]byte(expanded), &shadow); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", source, err)
	}
	if _, ok := shadow.OpenAI["model"]; ok {
		return nil, fmt.Errorf("config validation error: openai.model was removed (model-effort-v2): rename it to openai.title_model if it only served title generation; per-turn models now come from the openai.models catalog")
	}
	if _, ok := shadow.OpenAI["max_context_tokens"]; ok {
		return nil, fmt.Errorf("config validation error: openai.max_context_tokens was removed (model-effort-v2): set max_context_tokens on each openai.models catalog entry instead")
	}
	if _, ok := shadow.OpenAI["length_continue"]; ok {
		return nil, fmt.Errorf("config validation error: openai.length_continue was removed (per-model-completion-budget): configure the length_continue sub-block on the openai.models catalog entries that need finish_reason=length continuation instead")
	}
	var residualAgentFields struct {
		Agents map[string]map[string]any `yaml:"agents"`
	}
	if err := yaml.Unmarshal([]byte(expanded), &residualAgentFields); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", source, err)
	}
	for agentName, fields := range residualAgentFields.Agents {
		for _, removed := range []string{"model", "thinking", "reasoning_effort", "max_tokens"} {
			if _, ok := fields[removed]; !ok {
				continue
			}
			switch removed {
			case "model":
				return nil, fmt.Errorf("config validation error: agents.%s.model was removed (model-effort-v2): the model now comes from the openai.models catalog (openai.default_model or the request `model` parameter)", agentName)
			case "thinking":
				return nil, fmt.Errorf("config validation error: agents.%s.thinking was removed (model-effort-v2): thinking is a catalog-entry capability (openai.models[].thinking) plus openai.default_reasoning_effort", agentName)
			case "reasoning_effort":
				return nil, fmt.Errorf("config validation error: agents.%s.reasoning_effort was removed (model-effort-v2): promote the level to openai.default_reasoning_effort if it was uniform across agents", agentName)
			case "max_tokens":
				return nil, fmt.Errorf("config validation error: agents.%s.max_tokens was removed (per-model-completion-budget): the output quota is a per-model attribute — set max_completion_tokens on the openai.models catalog entry instead", agentName)
			}
		}
	}
	for _, removed := range []string{"chongzhi", "liang"} {
		if _, ok := residualAgentFields.Agents[removed]; ok {
			return nil, fmt.Errorf("config validation error: agents.%s was removed by dynamic-subagents: migrate its prompt/tool defaults into agents.subagent or a named agents.subagent.presets entry, then dispatch with spawn_subagent", removed)
		}
	}
	// The removed tools.xizhi.glob_files key (replaced by tools.xizhi.find,
	// tool xizhi_find) would be silently ignored by the typed decode; probe the
	// raw map so a stale config fails fast with a migration pointer.
	var shadowTools struct {
		Tools struct {
			Xizhi map[string]any `yaml:"xizhi"`
		} `yaml:"tools"`
	}
	if err := yaml.Unmarshal([]byte(expanded), &shadowTools); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", source, err)
	}
	if _, ok := shadowTools.Tools.Xizhi["glob_files"]; ok {
		return nil, fmt.Errorf("config validation error: tools.xizhi.glob_files was removed; use tools.xizhi.find (tool xizhi_find)")
	}
	// The retired write-behind flusher knobs (messages.flush_interval /
	// messages.flush_batch_size) would be silently ignored by the typed
	// decode; probe the raw map so a stale config fails fast.
	var shadowMessages struct {
		Messages map[string]any `yaml:"messages"`
	}
	if err := yaml.Unmarshal([]byte(expanded), &shadowMessages); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", source, err)
	}
	for _, removed := range []string{"flush_interval", "flush_batch_size"} {
		if _, ok := shadowMessages.Messages[removed]; ok {
			return nil, fmt.Errorf("config validation error: messages.%s was removed with the write-behind flusher (message-final-persistence): round finals are written to MySQL directly — delete the key", removed)
		}
	}
	if rawModels, ok := shadow.OpenAI["models"].([]any); ok {
		for i, raw := range rawModels {
			entry, _ := raw.(map[string]any)
			if entry == nil {
				continue
			}
			for _, field := range []string{"max_context_tokens", "max_completion_tokens"} {
				switch v := entry[field].(type) {
				case nil, int, uint, int64:
				case float64:
					if v != float64(int64(v)) {
						return nil, fmt.Errorf("config validation error: openai.models[%d].%s: must be a positive integer (got %v)", i, field, v)
					}
				default:
					return nil, fmt.Errorf("config validation error: openai.models[%d].%s: must be a positive integer (got %T)", i, field, v)
				}
			}
		}
	}

	// Typed decode with KnownFields: unknown keys (typos, stale sections) are
	// load errors, never silently ignored. This runs AFTER the residual-key
	// probes above so removed keys keep their pointed migration messages.
	var cfg Config
	dec := yaml.NewDecoder(strings.NewReader(expanded))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", source, err)
	}

	cfg.OpenAI.applyDefaults()
	cfg.Logging.applyDefaults()
	cfg.OnlyOffice.applyDefaults()
	cfg.Artifact.applyDefaults()
	cfg.ScheduledResources.applyDefaults()
	cfg.InternalRPC.applyDefaults()
	cfg.Server.applyDefaults()
	cfg.Storage.Workspace.applyDefaults()
	cfg.Landlock.applyDefaults()
	cfg.Messages.applyDefaults()
	cfg.Memory.applyDefaults()
	cfg.SkillMarket.applyDefaults()
	cfg.MCPMarket.applyDefaults()
	cfg.Tools.Executor.Bash.ApplyDefaults()
	cfg.Tools.Executor.Sandbox.applyDefaults()
	// Per-agent retry defaults (capability C, extended by llm-round-retry): all
	// three agents default to retry-enabled for both retry levels. The
	// zero-value Enabled=false is preserved only when the operator explicitly
	// configures the block (retry: {enabled: false}).
	cfg.Agents.Subagent.applyDefaults()
	cfg.Agents.applyRetryDefaults()

	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if role == RoleAgent && cfg.OpenAI.AnyOutputSchema != cfg.Agents.HasOutputSchema() {
		return nil, fmt.Errorf("config validation error: openai.any_output_schema must match whether agents.confucius or agents.subagent configures output_schema; set the same value in api and agent configs")
	}

	return &cfg, nil
}

// validateRoleSections enforces the per-service config-file contract
// (split-service-configs): a service's config file may only carry the
// sections — and, for the shared sections, the sub-keys — that the service
// actually consumes. Ownership matrix:
//
//	api only     server.port, auth, onlyoffice
//	agent only   server.agent_port, openai credentials (api_key/base_url/
//	             title_model/stream_idle_timeout), messages.max_input_tokens
//	             and queue admission (queue.max_depth), agents, tools, mcp,
//	             memory, scheduled_runtime, mcp_market, artifact.max_snapshot_bytes
//	both         mysql, redis, jwt, storage, landlock, logging, internal_rpc,
//	             scheduled_tasks (parse-only legacy), scheduled_resources,
//	             skill_market, openai.models/default_model/
//	             default_reasoning_effort/any_output_schema, messages.queue.enabled,
//	             artifact.version_service_url
//
// Presence in the raw YAML is the trigger: a foreign key fails load even when
// its value is empty, so a misrouted knob surfaces at startup instead of
// silently configuring nothing.
func validateRoleSections(expanded string, role Role) error {
	var raw map[string]any
	if err := yaml.Unmarshal([]byte(expanded), &raw); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	section := func(name string) map[string]any {
		m, _ := raw[name].(map[string]any)
		return m
	}
	api := role == RoleAPI

	// Whole sections owned by exactly one service.
	if api {
		for _, name := range []string{"agents", "tools", "mcp", "memory", "scheduled_runtime", "mcp_market"} {
			if _, ok := raw[name]; ok {
				return fmt.Errorf("config validation error: %s is an agent-service (blowball-agent) config section; remove it from the api service's config file", name)
			}
		}
	} else {
		for _, name := range []string{"auth", "onlyoffice"} {
			if _, ok := raw[name]; ok {
				return fmt.Errorf("config validation error: %s is an api-service (blowball-api) config section; remove it from the agent service's config file", name)
			}
		}
	}

	// Listener keys: each config carries only its own port, so a port set on
	// the wrong service fails load instead of listening nowhere.
	if api {
		if _, ok := section("server")["agent_port"]; ok {
			return fmt.Errorf("config validation error: server.agent_port belongs to the agent service's config; the api service listens on server.port")
		}
	} else if _, ok := section("server")["port"]; ok {
		return fmt.Errorf("config validation error: server.port belongs to the api service's config; the agent service listens on server.agent_port")
	}

	if api {
		// openai: the api service echoes the catalog (/models, task defaults)
		// but never calls the LLM, so it carries only shared model-validation metadata.
		for key := range section("openai") {
			switch key {
			case "models", "default_model", "default_reasoning_effort", "any_output_schema":
			default:
				return fmt.Errorf("config validation error: openai.%s is an agent-service (blowball-agent) config field; the api service consumes only openai.models/default_model/default_reasoning_effort/any_output_schema", key)
			}
		}
		// messages: the api service only toggles the queue-info list marker.
		for key := range section("messages") {
			if key != "queue" {
				return fmt.Errorf("config validation error: messages.%s is an agent-service (blowball-agent) config field; the api service consumes only messages.queue.enabled", key)
			}
		}
		if queue, ok := section("messages")["queue"].(map[string]any); ok {
			for key := range queue {
				if key != "enabled" {
					return fmt.Errorf("config validation error: messages.queue.%s is an agent-service (blowball-agent) config field; the api service consumes only messages.queue.enabled", key)
				}
			}
		}
		// artifact: the api service resolves/serves versions but never
		// snapshots, so max_snapshot_bytes stays with the agent.
		for key := range section("artifact") {
			if key != "version_service_url" {
				return fmt.Errorf("config validation error: artifact.%s is an agent-service (blowball-agent) config field; the api service consumes only artifact.version_service_url", key)
			}
		}
	}
	return nil
}

// validate enforces required fields after loading.
func (c *Config) validate() error {
	if c.ScheduledTasks.Enabled {
		return fmt.Errorf("config validation error: scheduled_tasks.enabled is no longer supported (extract-scheduler-service): the embedded scheduler was removed; deploy the standalone Scheduler (services/scheduler), configure internal_rpc.scheduler_endpoint, and remove the legacy scheduled_tasks block")
	}
	if strings.TrimSpace(c.JWT.Secret) == "" {
		return fmt.Errorf("config validation error: jwt.secret must be non-empty")
	}
	if strings.TrimSpace(c.MySQL.DSN) == "" {
		return fmt.Errorf("config validation error: mysql.dsn must be non-empty")
	}
	if err := c.Logging.validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.Storage.Workspace.validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.Messages.validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.ScheduledTasks.validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.Memory.validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.SkillMarket.validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.MCPMarket.validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.Artifact.validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.ScheduledResources.validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.InternalRPC.Validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.ScheduledRuntime.validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.MCP.validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.Agents.validate(c.MCP.serverNames()); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.Landlock.validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.Tools.Executor.Sandbox.validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.Tools.Executor.Bash.validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.Tools.UserMCP.validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.Tools.Webfetch.Digest.validate(c.OpenAI); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.Tools.Xizhi.ViewImage.validate(c.OpenAI); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	if err := c.OpenAI.validate(); err != nil {
		return fmt.Errorf("config validation error: %w", err)
	}
	// output_schema × reasoning cross-check (model-effort-v2): structured
	// output and reasoning are mutually exclusive, and with a deployment-level
	// default effort a parameter-less turn would silently hit the conflict at
	// runtime — so fail the load when any output_schema agent coexists with a
	// non-none default. The runtime twin (request-resolved effort != none →
	// 400) lives in the handler.
	if c.OpenAI.DefaultReasoningEffort != "none" {
		for _, name := range []string{"confucius", "subagent"} {
			var cfg AgentConfig
			switch name {
			case "confucius":
				cfg = c.Agents.Confucius
			case "subagent":
				cfg = c.Agents.Subagent.AgentConfig
			}
			if strings.TrimSpace(cfg.OutputSchema) != "" {
				return fmt.Errorf("config validation error: agents.%s.output_schema conflicts with openai.default_reasoning_effort %q (structured output and reasoning are mutually exclusive; use a none default and select effort per request)", name, c.OpenAI.DefaultReasoningEffort)
			}
		}
		if c.OpenAI.AnyOutputSchema {
			return fmt.Errorf("config validation error: openai.any_output_schema conflicts with openai.default_reasoning_effort %q (structured output and reasoning are mutually exclusive; use a none default)", c.OpenAI.DefaultReasoningEffort)
		}
	}
	return nil
}

// ModelCatalog returns the deployment's model catalog (per-request-model-
// selection, made mandatory by model-effort-v2): the openai.models list
// verbatim. The catalog is required at load, so there is no implicit
// synthesized fallback anymore.
func (c *Config) ModelCatalog() []ModelCatalogEntry {
	return c.OpenAI.Models
}

// DefaultModelName returns the effective default model name: openai.default_model
// when set, else the first catalog entry. This is the model a parameter-less
// turn resolves to for run-meta/turn_usage recording and the compaction
// threshold.
func (c *Config) DefaultModelName() string {
	if c.OpenAI.DefaultModel != "" {
		return c.OpenAI.DefaultModel
	}
	return c.OpenAI.Models[0].Name
}

// TitleModelName resolves the title-generation model (model-effort-v2):
// openai.title_model when set, else the default catalog entry. Wiring calls
// this once and hands the resolved name to the TitleService.
func (c *Config) TitleModelName() string {
	if strings.TrimSpace(c.OpenAI.TitleModel) != "" {
		return c.OpenAI.TitleModel
	}
	return c.DefaultModelName()
}

// validate checks the logging format and output sink names. Format must be one
// of json|console; output entries must each be one of stderr|stdout|file.
func (l LoggingConfig) validate() error {
	switch l.Format {
	case "json", "console":
	default:
		return fmt.Errorf("logging.format: unsupported value %q (want json|console)", l.Format)
	}
	for i, sink := range l.Output {
		switch sink {
		case "stderr", "stdout", "file":
		default:
			return fmt.Errorf("logging.output[%d]: unsupported sink %q (want stderr|stdout|file)", i, sink)
		}
	}
	return nil
}

// validate checks every configured MCP server for required fields and
// uniqueness.
func (m MCPConfig) validate() error {
	seen := make(map[string]struct{}, len(m.Servers))
	for i, s := range m.Servers {
		if strings.TrimSpace(s.Name) == "" {
			return fmt.Errorf("mcp.servers[%d]: name must be non-empty", i)
		}
		if strings.TrimSpace(s.Transport) == "" {
			return fmt.Errorf("mcp.servers[%d]: transport must be non-empty", i)
		}
		switch s.Transport {
		case "sse":
			if strings.TrimSpace(s.URL) == "" {
				return fmt.Errorf("mcp.servers[%d] (name=%q): url is required for sse transport", i, s.Name)
			}
		case "http":
			if strings.TrimSpace(s.URL) == "" {
				return fmt.Errorf("mcp.servers[%d] (name=%q): url is required for http transport", i, s.Name)
			}
		case "stdio":
			if strings.TrimSpace(s.Command) == "" {
				return fmt.Errorf("mcp.servers[%d] (name=%q): command is required for stdio transport", i, s.Name)
			}
		default:
			return fmt.Errorf("mcp.servers[%d] (name=%q): unsupported transport %q", i, s.Name, s.Transport)
		}
		if _, exists := seen[s.Name]; exists {
			return fmt.Errorf("mcp.servers: duplicate server name %q", s.Name)
		}
		seen[s.Name] = struct{}{}
	}
	return nil
}

// applyRetryDefaults fills per-agent retry defaults: Confucius and the generic
// sub-agent default to retry-enabled (llm-round-retry) — a side-effecting
// dispatch's retry safety is carried by the ToolCallTracker
// idempotency gate, not by the enabled flag. Backoff fields use the package
// defaults when zero. An agent that explicitly sets Retry.Enabled keeps its
// choice; only the zero value is overridden. It is idempotent.
func (a *AgentsConfig) applyRetryDefaults() {
	applyOne := func(cfg *AgentConfig, defaultEnabled bool) {
		// Only override Enabled when no `retry:` key appeared at all. An
		// explicitly configured block keeps the operator's value — including
		// `retry: {enabled: false}`, which decodes to the all-zero struct and
		// is distinguishable from an absent block only through the
		// UnmarshalYAML-set `present` flag.
		if !cfg.Retry.present {
			cfg.Retry.Enabled = defaultEnabled
		}
		if cfg.Retry.Enabled {
			if cfg.Retry.MaxAttempts == 0 {
				cfg.Retry.MaxAttempts = defaultRetryMaxAttempts
			}
			if cfg.Retry.InitialBackoff == 0 {
				cfg.Retry.InitialBackoff = defaultRetryInitialBackoff
			}
			if cfg.Retry.MaxBackoff == 0 {
				cfg.Retry.MaxBackoff = defaultRetryMaxBackoff
			}
		}
	}
	applyOne(&a.Confucius, true) // round-level retry by default
	applyOne(&a.Subagent.AgentConfig, true)
}

// serverNames returns the set of declared global MCP server names.
func (m MCPConfig) serverNames() map[string]struct{} {
	out := make(map[string]struct{}, len(m.Servers))
	for _, s := range m.Servers {
		out[s.Name] = struct{}{}
	}
	return out
}

// ValidateAgentMCPTools checks every concrete tool name listed in agent MCP
// configurations against the discovered tools for the referenced server.
// serverTools maps server name to the set of prefixed tool names discovered from
// that server. A wildcard ("*") entry is always valid. The function is intended
// to be called after MCP client registration has populated serverTools.
func (c *Config) ValidateAgentMCPTools(serverTools map[string]map[string]struct{}) error {
	for _, agentName := range []string{"confucius", "subagent"} {
		var cfg AgentConfig
		switch agentName {
		case "confucius":
			cfg = c.Agents.Confucius
		case "subagent":
			cfg = c.Agents.Subagent.AgentConfig
		}
		for _, s := range cfg.MCP.Servers {
			known, ok := serverTools[s.Name]
			if !ok {
				return fmt.Errorf("agents.%s.mcp.servers: unknown server %q", agentName, s.Name)
			}
			for _, toolName := range s.Tools {
				if toolName == "*" {
					continue
				}
				if _, exists := known[toolName]; !exists {
					return fmt.Errorf("agents.%s.mcp.servers[%q]: unknown tool %q", agentName, s.Name, toolName)
				}
			}
		}
	}
	return nil
}

// ValidateAgentSkills checks every skill name listed in agent configurations
// against the union of global and per-user skill names for the supplied userID.
// The hasSkill function should report whether a skill with the given name
// exists. An empty userID checks only the global skill directory.
func (c *Config) ValidateAgentSkills(userID string, hasSkill func(name, userID string) bool) error {
	for _, agentName := range []string{"confucius", "subagent"} {
		var cfg AgentConfig
		switch agentName {
		case "confucius":
			cfg = c.Agents.Confucius
		case "subagent":
			cfg = c.Agents.Subagent.AgentConfig
		}
		for _, skillName := range cfg.Skills {
			if !hasSkill(skillName, userID) {
				return fmt.Errorf("agents.%s.skills: unknown skill %q", agentName, skillName)
			}
		}
	}
	return nil
}

// corresponding environment variable values. A reference with a default is
// left as the default when the variable is unset; a reference without a
// default becomes empty when unset, matching os.ExpandEnv semantics while
// adding optional defaults.
func expandEnv(s string) string {
	return envExpander.ReplaceAllStringFunc(s, func(match string) string {
		// Strip surrounding ${ and }.
		inner := match[2 : len(match)-1]
		name := inner
		def := ""
		if before, after, ok := strings.Cut(inner, ":"); ok {
			name = before
			def = after
		}
		if v, ok := os.LookupEnv(name); ok {
			return v
		}
		return def
	})
}

var envExpander = regexpMustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(:[^}]*)?\}`)
