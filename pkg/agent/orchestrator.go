package agent

import (
	"context"
	"fmt"
	"runtime"
	"slices"

	"github.com/lush/blowball/pkg/config"
	"github.com/lush/blowball/pkg/logger"
	"github.com/lush/blowball/pkg/mcpmarket"
	"github.com/lush/blowball/pkg/modelcatalog"
	"github.com/lush/blowball/pkg/prompt"
	"github.com/lush/blowball/pkg/stream"
	"github.com/lush/blowball/pkg/tool"
	"github.com/lush/blowball/pkg/tool/luban"
	"github.com/lush/blowball/pkg/tool/mcp"
	"github.com/lush/blowball/pkg/tool/skill"
	"github.com/lush/blowball/pkg/tool/xizhi"
	"go.uber.org/zap"
)

// AgentFactory builds a fresh root agent for a single request. Tool closures
// bind to the requesting user's workspace_root, so each turn gets a fresh
// registry; dynamic children are then constructed lazily by the coordinator.
//
// Per-request construction is the documented choice. The alternative —
// passing workspace_root through context — was rejected because (a) the tool
// registry's Execute closures capture workspace_root at registration time and
// cannot be rebound via context, and (b) it would couple the tool layer to
// context plumbing it does not currently understand.
type AgentFactory interface {
	// Build returns a freshly-constructed Confucius agent for the request whose
	// user owns workspaceRoot. The coordinator builds a fresh generic instance
	// for every spawn, all wired to the same LLMClient.
	// The returned TurnCloser releases per-turn resources (the per-user MCP
	// connection manager) once the turn's Run completes; it is nil when no
	// per-turn resources were created.
	//
	// override (per-request-model-selection, model-effort-v2) is the
	// request-resolved turn config — (model, wire-family, effort) — injected
	// uniformly across the spawn tree. It is always non-zero in production:
	// the handler resolves every request against the mandatory catalog.
	//
	// ctx is the turn context: construction-time log sites (per-user MCP
	// config read failures) emit through logger.FromContext(ctx) so they carry
	// the turn's session_id/trace_id (tool-call-log-correlation capability).
	Build(ctx context.Context, workspaceRoot, userID string, override ModelOverride) (Agent, TurnCloser, error)
}

// TurnCloser releases per-turn resources created by AgentFactory.Build (the
// turn-scoped, per-user MCP connection manager). The orchestrator invokes it
// after the turn's Run completes. A nil TurnCloser means nothing to clean up.
type TurnCloser func()

// orchestratorFactory is the production AgentFactory. It clones the base
// config and rebuilds the per-agent tool registry and system prompt per request.
type orchestratorFactory struct {
	cfg              *config.Config
	modelCatalog     modelcatalog.Snapshot
	client           LLMClient
	baseRegistry     *tool.Registry       // holds process-wide tools (webfetch, MCP proxies, luban skill tools)
	serverTools      map[string][]string  // server name -> prefixed tool names
	skillLoader      *skill.Loader        // discovers global and per-user skills
	userMCP          config.UserMCPConfig // per-user MCP tool timeouts/enabled flag
	mcpMarket        *mcpmarket.Client    // optional MCP-market client (mcp-market capability; nil = off)
	snapshots        SubAgentSnapshotStore
	resourceGuard    xizhi.PathGuard // optional `.cron` write guard
	citationReviewer *CitationReviewer
	// scheduledTaskTools are the Scheduler-backed management tool names made
	// visible to every agent when the standalone Scheduler is configured.
	scheduledTaskTools []string
}

// Build implements AgentFactory.
func (f *orchestratorFactory) Build(ctx context.Context, workspaceRoot, userID string, override ModelOverride) (Agent, TurnCloser, error) {
	// agent.skills must reference global skills only; user skills are discovered
	// at runtime via luban tools.
	if err := f.cfg.ValidateAgentSkills(userID, func(name, _ string) bool {
		return f.skillLoader.HasSkill(name, "")
	}); err != nil {
		return nil, nil, fmt.Errorf("agent factory: validate skills: %w", err)
	}

	// Per-turn model selection (per-request-model-selection, model-effort-v2):
	// the handler ALWAYS resolves a turn config (model + wire family + effort
	// — a parameter-less request takes the default entry + deployment default
	// effort), and Build injects that one value into every agent constructed
	// below — one turn, one model, one effort across the whole spawn tree.
	// Agent configs carry no model fields of their own anymore.
	confuciusCfg := f.cfg.Agents.Confucius
	subagentCfg := f.cfg.Agents.Subagent

	// Per-user MCP connection manager is created once per turn and shared
	// across Confucius + its sub-agents so connections are reused within the
	// turn and destroyed at turn end. It is only created when at least one agent
	// lists an mcp_* tool, to avoid needless allocation otherwise. The manager
	// is bound to this user's workspaceRoot, so credential isolation holds by
	// construction (see design D1/D5).
	var mcpMgr *mcp.Manager
	var closer TurnCloser
	if mcp.AnyMCPTool(confuciusCfg.Tools, subagentCfg.Tools) {
		mcpMgr = mcp.NewManager(mcp.ManagerOptions{
			WorkspaceRoot:         workspaceRoot,
			ConnectTimeout:        f.userMCP.ConnectTimeout,
			CallTimeout:           f.userMCP.CallTimeout,
			MaxInlineResultTokens: f.userMCP.MaxInlineResultTokensOrDefault(),
			Market:                f.mcpMarket,
		})
		closer = func() { _ = mcpMgr.Close() }
	}

	subagentLimits := &prompt.SubagentDispatchLimits{
		MaxConcurrent:   subagentCfg.MaxConcurrent,
		MaxTotalPerTurn: subagentCfg.MaxTotalPerTurn,
		MaxDepth:        subagentCfg.MaxDepth,
	}
	rootReg, rootCfg, err := f.buildAgentRegistry(ctx, confuciusCfg, subagentLimits, workspaceRoot, userID, mcpMgr)
	if err != nil {
		closeTurn(closer)
		return nil, nil, fmt.Errorf("agent factory: build confucius registry: %w", err)
	}
	subReg, renderedSubCfg, err := f.buildAgentRegistry(ctx, subagentCfg.AgentConfig, nil, workspaceRoot, userID, mcpMgr)
	if err != nil {
		closeTurn(closer)
		return nil, nil, fmt.Errorf("agent factory: build subagent registry: %w", err)
	}
	subCfg := subagentCfg
	subCfg.AgentConfig = renderedSubCfg
	spawnScope, err := unionRegistries(rootReg, subReg)
	if err != nil {
		closeTurn(closer)
		return nil, nil, fmt.Errorf("agent factory: build spawn scope: %w", err)
	}
	factory := func(spec SubAgentSpec) (Agent, error) {
		cfg := subCfg.AgentConfig
		cfg.Name = spec.Name
		cfg.SystemPrompt = spec.SystemPrompt
		cfg.Tools = spec.Tools
		cfg.MaxRounds = spec.MaxRounds
		cfg.OutputSchema = spec.OutputSchema
		cfg.Retry = spec.Retry
		rendered, err := f.renderSystemPrompt(ctx, cfg, nil, workspaceRoot, userID, spec.ToolRegistry, mcpMgr)
		if err != nil {
			return nil, err
		}
		spec.SystemPrompt = rendered
		spec.Turn = override
		return NewSubAgent(spec, f.client)
	}
	snapshots := f.snapshots
	if override := SubAgentSnapshotStoreFromContext(ctx); override != nil {
		snapshots = override
	}
	coordinator := newSpawnCoordinator(subCfg, factory, snapshots, nil)
	coordinator.rootRegistry = spawnScope
	coordinator.rootToolNames = unionToolNames(rootCfg.Tools, subCfg.Tools)
	confucius, err := newConfucius(rootCfg, f.client, rootReg, coordinator, override, userInteractionToolsEnabled(ctx), citeSourcesEnabled(ctx))
	if err != nil {
		closeTurn(closer)
		return nil, nil, fmt.Errorf("agent factory: build confucius: %w", err)
	}
	confucius.citationReviewer = f.citationReviewer
	confucius.citationReviewCfg = f.cfg.Tools.CiteSourcesReview.Resolve()
	// The catalog rides the turn context (design D2); the Run-scoped ledger
	// reads the same one, so the description and the lookup agree.
	if err := confucius.nameOperatorMCPServers(provenanceSourceCatalogFromContext(ctx)); err != nil {
		closeTurn(closer)
		return nil, nil, fmt.Errorf("agent factory: build confucius: %w", err)
	}
	return confucius, closer, nil
}

func closeTurn(closer TurnCloser) {
	if closer != nil {
		closer()
	}
}

func unionRegistries(left, right *tool.Registry) (*tool.Registry, error) {
	out := tool.NewRegistry()
	if err := out.Merge(left); err != nil {
		return nil, err
	}
	if err := out.Merge(right); err != nil {
		return nil, err
	}
	return out, nil
}

func unionToolNames(groups ...[]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, group := range groups {
		for _, name := range group {
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			out = append(out, name)
		}
	}
	return out
}

// buildAgentRegistry creates a registry scoped to workspaceRoot containing the
// tools this agent is allowed to use: built-ins listed in cfg.Tools, MCP tools
// allowed by cfg.MCP, luban skill tools when they are configured, and the
// per-user mcp_* tools when the agent lists one and a turn-scoped manager is
// available.
func (f *orchestratorFactory) buildAgentRegistry(ctx context.Context, cfg config.AgentConfig, subagentLimits *prompt.SubagentDispatchLimits, workspaceRoot, userID string, mcpMgr *mcp.Manager) (*tool.Registry, config.AgentConfig, error) {
	mcpToolNames := f.allowedMCPTools(cfg.MCP)
	fullToolNames := append([]string(nil), cfg.Tools...)
	fullToolNames = append(fullToolNames, f.scheduledTaskTools...)
	fullToolNames = append(fullToolNames, mcpToolNames...)

	allowed := make(map[string]struct{}, len(fullToolNames))
	for _, n := range fullToolNames {
		allowed[n] = struct{}{}
	}

	reg := tool.NewRegistry()
	// This per-request registry is the actual tool-execution path during a turn,
	// so the per-tool timeout map (tools.timeouts) must be applied here for the
	// timeouts to take effect (capability: tool-execution-timeout).
	reg.SetTimeouts(f.cfg.Tools.Timeouts)
	var vision xizhi.VisionClient
	if f.cfg.Tools.Xizhi.ViewImage.Enabled {
		vc, err := NewVisionClient(f.client, f.modelCatalog, f.cfg.Tools.Xizhi.ViewImage.Model, f.cfg.Tools.Xizhi.ViewImage.Resolve().MaxOutputTokens)
		if err != nil {
			return nil, cfg, fmt.Errorf("agent factory: vision client: %w", err)
		}
		vision = vc
	}
	xizhi.RegisterAll(reg, workspaceRoot, f.cfg.Tools.Xizhi, vision, f.resourceGuard)

	for _, spec := range f.baseRegistry.List() {
		// Skip Xizhi tools — they were re-registered above with the right
		// workspace_root; re-registering would fail (duplicate name).
		if isXizhiTool(spec.Name) {
			continue
		}
		if _, ok := allowed[spec.Name]; !ok {
			continue
		}
		if err := reg.Register(spec); err != nil {
			return nil, cfg, fmt.Errorf("agent factory: re-register %q: %w", spec.Name, err)
		}
	}

	// Per-user mcp_* tools. They are registered per-turn (bound to the
	// turn-scoped, per-user manager) rather than copied from the base registry,
	// because they hold per-turn connection state. Only registered when the
	// agent lists one and a manager exists (created once per turn in Build).
	if mcpMgr != nil && agentListsMCPTool(cfg.Tools) {
		if err := mcp.RegisterAll(reg, mcp.NewTools(mcpMgr)); err != nil {
			return nil, cfg, fmt.Errorf("agent factory: register mcp tools: %w", err)
		}
	}

	rendered, err := f.renderSystemPrompt(ctx, cfg, subagentLimits, workspaceRoot, userID, reg, mcpMgr)
	if err != nil {
		return nil, cfg, err
	}
	cfg.Tools = fullToolNames
	cfg.SystemPrompt = rendered
	return reg, cfg, nil
}

// agentListsMCPTool reports whether the agent's configured tools include any
// per-user mcp_* tool.
func agentListsMCPTool(tools []string) bool {
	return slices.ContainsFunc(tools, mcp.IsMCPTool)
}

// allowedMCPTools returns the prefixed tool names this agent is allowed to use
// based on its MCP configuration. A server entry with tools ["*"] allows every
// tool discovered from that server.
func (f *orchestratorFactory) allowedMCPTools(mcp config.AgentMCPConfig) []string {
	var out []string
	for _, s := range mcp.Servers {
		known := f.serverTools[s.Name]
		if len(s.Tools) == 1 && s.Tools[0] == "*" {
			out = append(out, known...)
			continue
		}
		out = append(out, s.Tools...)
	}
	return out
}

func isXizhiTool(name string) bool {
	switch name {
	case xizhi.NameReadFile, xizhi.NameWriteFile, xizhi.NameModifyFile,
		xizhi.NameListFiles, xizhi.NameTree, xizhi.NameFind, xizhi.NameGrep, xizhi.NameDeleteFile,
		xizhi.NameViewImage:
		return true
	}
	return false
}

func isLubanTool(name string) bool {
	switch name {
	case luban.ToolListSkills, luban.ToolReadSkill, luban.ToolInstallSkill:
		return true
	}
	return false
}

// renderSystemPrompt builds the complete system prompt for an agent.
func (f *orchestratorFactory) renderSystemPrompt(ctx context.Context, cfg config.AgentConfig, subagentLimits *prompt.SubagentDispatchLimits, workspaceRoot, userID string, reg *tool.Registry, mcpMgr *mcp.Manager) (string, error) {
	tools := f.collectTools(cfg)
	// Per-user mcp_* tools are registered per-turn (not in the base registry),
	// so surface them from the per-agent registry so the prompt advertises the
	// same tools the model can actually call.
	if reg != nil {
		for _, spec := range reg.List() {
			if mcp.IsMCPTool(spec.Name) {
				tools = append(tools, prompt.ToolInfo{Name: spec.Name, Description: spec.Description})
			}
		}
	}

	input := prompt.RenderInput{
		BasePrompt:       cfg.SystemPrompt,
		Workspace:        workspaceRoot,
		GlobalSkillsDir:  "/skills/global",
		UserSkillsDir:    "/workspace/.blowball/skills",
		UserID:           userID,
		Platform:         runtime.GOARCH,
		OS:               runtime.GOOS,
		Cutoff:           "August 2025",
		Tools:            tools,
		Skills:           f.collectSkills(cfg),
		SubagentDispatch: subagentLimits,
		SourceCitations:  subagentLimits != nil && citeSourcesEnabled(ctx),
	}
	// Advertise the caller's per-user MCP servers (server-level name +
	// description only) when the family is active. Credentials are never loaded
	// into the prompt — only name/url/description are rendered.
	if mcpMgr != nil {
		input.UserMCP = collectUserMCPServers(ctx, workspaceRoot, f.mcpMarket, userID)
	}
	return prompt.RenderSystemPrompt(input)
}

// collectUserMCPServers reads the caller's per-user MCP config (with market
// entries merged in, workspace-first) and returns the server-level
// descriptions for system-prompt advertisement. A missing or unreadable
// config yields no servers (the read error is logged but never crashes the
// turn — see the "malformed config does not crash" requirement); a market
// failure degrades fail-closed to the workspace-only list.
func collectUserMCPServers(ctx context.Context, workspaceRoot string, market *mcpmarket.Client, userID string) []prompt.MCPServerInfo {
	cfg, err := mcp.LoadServersWithMarket(ctx, userID, workspaceRoot, market)
	if err != nil {
		logger.FromContext(ctx).Warn("load per-user mcp config for prompt failed; skipping user mcp advertisement",
			zap.String("workspace", workspaceRoot),
			zap.Error(err))
		return nil
	}
	out := make([]prompt.MCPServerInfo, 0, len(cfg.Servers))
	for _, s := range cfg.SortedServers() {
		source := ""
		if s.Market() {
			source = "market"
		}
		out = append(out, prompt.MCPServerInfo{Name: s.Name, Description: s.Description, URL: s.URL, Source: source})
	}
	return out
}

// collectTools converts the tools allowed for this agent into prompt.ToolInfo
// values, preserving the built-in / MCP-server grouping.
func (f *orchestratorFactory) collectTools(cfg config.AgentConfig) []prompt.ToolInfo {
	builtIn, mcpByServer := f.classifyTools(cfg)
	var tools []prompt.ToolInfo
	for _, spec := range builtIn {
		tools = append(tools, prompt.ToolInfo{Name: spec.Name, Description: spec.Description})
	}
	for serverName, specs := range mcpByServer {
		for _, spec := range specs {
			tools = append(tools, prompt.ToolInfo{Name: spec.Name, Description: spec.Description, Server: serverName})
		}
	}
	return tools
}

// collectSkills converts the global skills allowed for this agent into
// prompt.SkillInfo values. Only global skills are injected into the system
// prompt; user skills are discovered at runtime via luban_list_skills.
func (f *orchestratorFactory) collectSkills(cfg config.AgentConfig) []prompt.SkillInfo {
	if len(cfg.Skills) == 0 {
		return nil
	}
	allSkills := f.skillLoader.ListGlobal()
	allowed := skill.Filter(allSkills, cfg.Skills)
	var skills []prompt.SkillInfo
	for _, s := range allowed {
		skills = append(skills, prompt.SkillInfo{Name: s.Name, Description: s.Description, Location: s.Location})
	}
	return skills
}

// classifyTools splits the tools relevant to this agent into built-in tools and
// MCP tools grouped by server. The classification uses the serverTools mapping
// populated at MCP registration time.
func (f *orchestratorFactory) classifyTools(cfg config.AgentConfig) ([]*tool.ToolSpec, map[string][]*tool.ToolSpec) {
	allowedMCP := make(map[string]struct{})
	for _, name := range f.allowedMCPTools(cfg.MCP) {
		allowedMCP[name] = struct{}{}
	}
	toolToServer := make(map[string]string)
	for serverName, names := range f.serverTools {
		for _, n := range names {
			toolToServer[n] = serverName
		}
	}

	var builtIn []*tool.ToolSpec
	mcpByServer := make(map[string][]*tool.ToolSpec)
	for _, spec := range f.baseRegistry.List() {
		if isXizhiTool(spec.Name) {
			continue
		}
		if _, ok := allowedMCP[spec.Name]; ok {
			serverName := toolToServer[spec.Name]
			mcpByServer[serverName] = append(mcpByServer[serverName], spec)
			continue
		}
		// Treat luban skill tools as built-in so they appear in the system prompt
		// regardless of whether the agent also has them in cfg.Tools.
		if isLubanTool(spec.Name) {
			builtIn = append(builtIn, spec)
			continue
		}
		// Only include built-ins that are explicitly listed in cfg.Tools so we
		// do not leak unrelated process-wide tools.
		if slices.Contains(cfg.Tools, spec.Name) {
			builtIn = append(builtIn, spec)
		}
	}
	return builtIn, mcpByServer
}

// Orchestrator is the top-level entry point that the HTTP handler calls per
// chat request. It builds a per-request agent set via the AgentFactory (so
// generic children bind to the right user workspace), seeds the Confucius loop with
// the user message, runs the loop, and emits a final done event with the
// aggregated token-usage breakdown.
type Orchestrator struct {
	factory AgentFactory
	// workspaceRootForUser is captured for handler convenience; the
	// orchestrator's per-request Build is driven by the workspaceRoot string
	// handed to Handle, not by this function. Phase 9's handler can call this
	// closure to compute workspaceRoot from a user_id before invoking Handle.
	workspaceRootForUser WorkspaceRootForUser
}

// SetResourceGuard attaches the managed `.cron` write guard to the production
// factory. It must be called at wiring time before any turn starts; a custom
// test factory is unaffected (the guard is only consumed by the production
// agent registry builder).
func (o *Orchestrator) SetResourceGuard(g xizhi.PathGuard) {
	if f, ok := o.factory.(*orchestratorFactory); ok {
		f.resourceGuard = g
	}
}

// EnableScheduledTaskTools makes the Scheduler-backed management tools visible
// to every agent of a turn. It must be called at wiring time, after the tools
// are registered in the base registry.
func (o *Orchestrator) EnableScheduledTaskTools(names []string) {
	if f, ok := o.factory.(*orchestratorFactory); ok {
		f.scheduledTaskTools = names
	}
}

// HandleWithBudget installs the optional per-turn request estimator alongside
// the round hook. The original Handle entry point remains for callers that do
// not need budgeting (including tests and pre-compaction paths).
func (o *Orchestrator) HandleWithBudget(ctx context.Context, workspaceRoot, userID string, messages []Message, hub *stream.Hub, roundHook RoundHook, estimator RoundRequestEstimator, override ModelOverride) error {
	return o.handleWithSeams(ctx, workspaceRoot, userID, messages, hub, roundHook, estimator, nil, override)
}

// HandleWithSeams installs both the next-request estimator and the expanded
// budgeted hook, preserving Handle's original signature for unaffected callers.
func (o *Orchestrator) HandleWithSeams(ctx context.Context, workspaceRoot, userID string, messages []Message, hub *stream.Hub, roundHook RoundHook, estimator RoundRequestEstimator, budgetedHook BudgetedRoundHook, override ModelOverride) error {
	return o.handleWithSeams(ctx, workspaceRoot, userID, messages, hub, roundHook, estimator, budgetedHook, override)
}

func (o *Orchestrator) handleWithSeams(ctx context.Context, workspaceRoot, userID string, messages []Message, hub *stream.Hub, roundHook RoundHook, estimator RoundRequestEstimator, budgetedHook BudgetedRoundHook, override ModelOverride) error {
	ctx = skill.WithUserID(ctx, userID)
	if f, ok := o.factory.(*orchestratorFactory); ok {
		ctx = withProvenanceSourceCatalog(ctx, newProvenanceSourceCatalog(f.serverTools))
	}
	confucius, closer, err := o.factory.Build(ctx, workspaceRoot, userID, override)
	if err != nil {
		return fmt.Errorf("orchestrator: build agents: %w", err)
	}
	if closer != nil {
		defer closer()
	}
	if roundHook != nil {
		if hs, ok := confucius.(RoundHookSetter); ok {
			hs.SetRoundHook(roundHook)
		}
	}
	if es, ok := confucius.(RoundRequestEstimatorSetter); ok {
		es.SetRoundRequestEstimator(estimator)
	}
	if hs, ok := confucius.(BudgetedRoundHookSetter); ok {
		hs.SetBudgetedRoundHook(budgetedHook)
	}
	content, usage, breakdown, err := confucius.Run(ctx, messages, hub)
	if err != nil {
		emitDone(hub, ctx, doneUsage{confucius: usage, breakdown: breakdown, override: override, content: content, err: err})
		return fmt.Errorf("orchestrator: confucius run: %w", err)
	}
	emitDone(hub, ctx, doneUsage{confucius: usage, breakdown: breakdown, override: override, content: content})
	return nil
}

// NewOrchestrator constructs the production Orchestrator. workspaceRootForUser
// is an optional convenience closure that maps a user ID to its workspace root
// path; it is stored on the returned Orchestrator so handlers can call
// o.WorkspaceRootForUser(userID) without recomputing the path. serverTools is
// the server-name -> tool-names mapping produced by mcpclient registration;
// skillLoader discovers global and per-user skills for system prompt injection.
func NewOrchestrator(client LLMClient, cfg *config.Config, baseRegistry *tool.Registry, serverTools map[string][]string, skillLoader *skill.Loader, workspaceRootForUser WorkspaceRootForUser, snapshotStores ...SubAgentSnapshotStore) (*Orchestrator, error) {
	if cfg == nil {
		return nil, fmt.Errorf("agent: orchestrator requires non-nil config")
	}
	if client == nil {
		return nil, fmt.Errorf("agent: orchestrator requires non-nil LLM client")
	}
	if baseRegistry == nil {
		baseRegistry = tool.NewRegistry()
	}
	if serverTools == nil {
		serverTools = make(map[string][]string)
	}
	if skillLoader == nil {
		skillLoader = skill.NewLoader("", nil)
	}
	var snapshots SubAgentSnapshotStore
	if len(snapshotStores) > 0 {
		snapshots = snapshotStores[0]
	}
	factory := &orchestratorFactory{
		cfg:          cfg,
		client:       client,
		baseRegistry: baseRegistry,
		serverTools:  serverTools,
		skillLoader:  skillLoader,
		userMCP:      cfg.Tools.UserMCP,
		snapshots:    snapshots,
	}
	return &Orchestrator{factory: factory, workspaceRootForUser: workspaceRootForUser}, nil
}

// WithCitationReviewer installs the startup-resolved full-draft reviewer.
func (o *Orchestrator) WithCitationReviewer(reviewer *CitationReviewer) *Orchestrator {
	if f, ok := o.factory.(*orchestratorFactory); ok {
		f.citationReviewer = reviewer
	}
	return o
}

// WithModelCatalog attaches the fixed startup snapshot used by catalog-aware
// sidecars constructed for each turn. It does not install a refresh mechanism.
func (o *Orchestrator) WithModelCatalog(snapshot modelcatalog.Snapshot) *Orchestrator {
	if f, ok := o.factory.(*orchestratorFactory); ok {
		f.modelCatalog = snapshot
	}
	return o
}

// WithMCPMarket attaches the MCP-market client (mcp-market capability) used
// by per-turn managers and the system-prompt advertisement. nil (the
// default) keeps workspace-only behavior. Chainable.
func (o *Orchestrator) WithMCPMarket(c *mcpmarket.Client) *Orchestrator {
	if f, ok := o.factory.(*orchestratorFactory); ok {
		f.mcpMarket = c
	}
	return o
}

// WorkspaceRootForUser is a function type alias that maps a user ID to the
// absolute path of the user's workspace root. Handlers typically return
// filepath.Join(dataDir, userID, "workspace").
type WorkspaceRootForUser = func(userID string) string

// Handle executes one full chat turn:
//   - Build a per-request agent set via the factory (spawn tree → user workspace),
//   - Run the Confucius loop with the provided conversation history,
//   - Stream events to hub,
//   - Emit a final done event with the aggregated usage breakdown.
//
// roundHook (optional, context-compaction capability) is installed on the
// freshly-built Confucius as the between-rounds mid-turn compaction seam; nil
// runs the loop hook-free.
//
// override (per-request-model-selection, model-effort-v2) is the
// request-resolved turn config — (model, wire-family, effort) — the factory
// injects uniformly into all three agents. Always non-zero in production:
// the handler resolves every request against the mandatory catalog.
//
// workspaceRoot is the absolute path to the requesting user's workspace
// directory (data/{user_uuid}/workspace). userID identifies the caller so the
// factory can load user-specific skills and validate skill permissions.
func (o *Orchestrator) Handle(ctx context.Context, workspaceRoot, userID string, messages []Message, hub *stream.Hub, roundHook RoundHook, override ModelOverride) error {
	ctx = skill.WithUserID(ctx, userID)
	if f, ok := o.factory.(*orchestratorFactory); ok {
		ctx = withProvenanceSourceCatalog(ctx, newProvenanceSourceCatalog(f.serverTools))
	}
	confucius, closer, err := o.factory.Build(ctx, workspaceRoot, userID, override)
	if err != nil {
		return fmt.Errorf("orchestrator: build agents: %w", err)
	}
	// Release per-turn resources (the per-user MCP connection manager) once the
	// turn's Run completes, regardless of success/failure. The closer is nil
	// when no per-turn resources were created.
	if closer != nil {
		defer closer()
	}
	if roundHook != nil {
		if hs, ok := confucius.(RoundHookSetter); ok {
			hs.SetRoundHook(roundHook)
		}
	}

	content, usage, breakdown, err := confucius.Run(ctx, messages, hub)
	if err != nil {
		// Even on error we emit done so the SSE client terminates. The
		// Confucius loop already emitted agent_error + agent_end for the
		// failing turn.
		emitDone(hub, ctx, doneUsage{
			confucius: usage,
			breakdown: breakdown,
			override:  override,
			content:   content,
			err:       err,
		})
		return fmt.Errorf("orchestrator: confucius run: %w", err)
	}

	emitDone(hub, ctx, doneUsage{confucius: usage, breakdown: breakdown, override: override, content: content})
	return nil
}

// doneUsage is the payload assembled into the final done event's Meta.usage.
// confucius is the aggregate turn usage (Confucius + all dispatched
// sub-agents); breakdown is the per-agent attribution + orchestration meta
// Confucius assembled during its dispatch loop (Confucius's own usage under
// "Confucius", each dispatched sub-agent under its display name, plus the
// parallel flag and ordered spawn invocation list). Both are persisted into
// turn_usage so historical cost is queryable per agent and per session.
type doneUsage struct {
	confucius Usage
	breakdown *TurnBreakdown
	override  ModelOverride
	content   string
	err       error
}

// emitDone builds the authoritative per-agent usage object and emits the
// terminal done event. The usage object shape is (see the turn-cost-tracking
// spec, authoritative shape):
//
//	{
//	  "total":     {prompt_tokens, completion_tokens, total_tokens, reasoning_tokens?},
//	  "by_agent":  {<agent display name>: {prompt_tokens, ...}},
//	  "meta":      {sub_agent_invocations: [...], parallel: bool, context_tokens?, max_context_tokens?, input_budget_tokens?},
//	}
//
// `total` is the aggregate turn usage. `by_agent` carries the per-agent
// breakdown Confucius assembled; it always includes "Confucius" and one entry
// per dispatched sub-agent. `meta` records whether any assistant round
// dispatched >=2 tool_calls (parallel) and which dynamic sub-agents fired
// (sub_agent_invocations, deduplicated, dispatch order). On error, an `error`
// field is added at the top level describing the failure.
func emitDone(hub *stream.Hub, ctx context.Context, u doneUsage) {
	meta := buildMetaObject(u.breakdown)
	if u.override.MaxContextTokens > 0 {
		meta["max_context_tokens"] = u.override.MaxContextTokens
	}
	if budget := NewRequestBudget(u.override.MaxContextTokens, u.override.MaxCompletionTokens); budget.InputTokens > 0 {
		meta["input_budget_tokens"] = budget.InputTokens
	}
	usage := map[string]any{
		"total":    usageObject(u.confucius),
		"by_agent": buildByAgentObject(u.breakdown),
		"meta":     meta,
	}
	if u.err != nil {
		usage["error"] = u.err.Error()
		logger.FromContext(ctx).Warn("orchestrator completed with error",
			zap.Error(u.err),
			zap.Int("total_tokens", u.confucius.TotalTokens))
	}
	done := stream.DoneEvent(usage)
	if u.breakdown != nil && u.breakdown.ArtifactValidationSkipped {
		done.Meta[stream.MetaArtifactValidationSkipped] = true
	}
	if u.err == nil && u.breakdown != nil && u.breakdown.AwaitingClarification {
		done.Meta[stream.MetaAwaitingClarification] = true
	}
	if !hub.SendCtx(ctx, done) {
		return
	}
}

// buildByAgentObject renders the breakdown's per-agent map into the done
// event's usage.by_agent object: {<agent name>: usageObject(...)}. When the
// breakdown is nil (no dispatch happened, e.g. an error before Run produced a
// breakdown) it returns an empty object.
func buildByAgentObject(b *TurnBreakdown) map[string]any {
	if b == nil || len(b.ByAgent) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(b.ByAgent))
	for name, u := range b.ByAgent {
		out[name] = usageObject(u)
	}
	return out
}

// buildMetaObject renders the breakdown's orchestration meta into the done
// event's usage.meta object: {sub_agent_invocations: [...], parallel: bool}.
// When the breakdown is nil it returns an empty meta with a false parallel flag
// and an empty invocations list.
func buildMetaObject(b *TurnBreakdown) map[string]any {
	m := map[string]any{
		"sub_agent_invocations": []map[string]any{},
		"parallel":              false,
	}
	if b == nil {
		return m
	}
	m["parallel"] = b.Parallel
	if len(b.SubAgentInvocations) > 0 {
		invocations := make([]map[string]any, 0, len(b.SubAgentInvocations))
		for _, invocation := range b.SubAgentInvocations {
			invocations = append(invocations, map[string]any{
				"agent_instance_id":  invocation.AgentInstanceID,
				"parent_instance_id": invocation.ParentInstanceID,
				"order":              invocation.Order,
			})
		}
		m["sub_agent_invocations"] = invocations
	}
	// round_capped is emitted ONLY when an agent hit its cap this turn, so
	// non-capped turns serialize identically to before (additive key).
	if b.RoundCapped {
		m["round_capped"] = true
	}
	// context_tokens carries the turn's last-round prompt+completion for
	// turn_usage.context_tokens (context-compaction capability). Additive key,
	// omitted on zero (turns that made no LLM call serialize as before).
	if b.LastRoundContextTokens > 0 {
		m["context_tokens"] = b.LastRoundContextTokens
	}
	return m
}
