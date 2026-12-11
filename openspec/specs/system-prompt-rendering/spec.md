# Capability: System Prompt Rendering

## Purpose

TBD — System prompt rendering for the prompt package, providing clean separation from tool and skill registries.

## Requirements

### Requirement: Prompt package provides system prompt rendering
`pkg/prompt` SHALL provide a function `RenderSystemPrompt` that renders a complete system prompt from plain input data.

#### Scenario: Render with environment only
- **WHEN** `RenderSystemPrompt` is called with `BasePrompt`, `Workspace`, `UserID`, `Platform`, `OS`, and `Cutoff`
- **THEN** the output contains a single `# Environment` section with all provided fields

#### Scenario: Render with tools
- **WHEN** `RenderSystemPrompt` is called with built-in tools and MCP tools grouped by server
- **THEN** the output contains a `## Built-in Tools` section and per-server `###` sections under `## MCP Tools`

#### Scenario: Render with skills
- **WHEN** `RenderSystemPrompt` is called with one or more skills
- **THEN** the output contains a `## Skills` section with an XML-style `<skills>` catalog

#### Scenario: Render omits empty sections
- **WHEN** `RenderSystemPrompt` is called with no tools and no skills
- **THEN** the output does not contain empty `## Built-in Tools`, `## MCP Tools`, or `## Skills` sections

### Requirement: Prompt package does not depend on tool or skill registries
`pkg/prompt` SHALL NOT import `pkg/tool`, `pkg/tool/skill`, or any registry/loader type. It SHALL render only the data passed via `RenderInput`.

#### Scenario: Unit test without registry
- **WHEN** a test renders a system prompt using `RenderInput` with hand-crafted `ToolInfo` and `SkillInfo` values
- **THEN** the test succeeds without constructing a `tool.Registry` or `skill.Loader`

### Requirement: Environment is rendered exactly once
The final system prompt sent to the LLM SHALL contain exactly one `# Environment` section.

#### Scenario: Orchestrator builds agent system prompt
- **WHEN** `AgentFactory.Build` constructs an agent
- **THEN** the resulting `cfg.SystemPrompt` contains exactly one `# Environment` section

#### Scenario: OpenAI client converts messages
- **WHEN** `OpenAIClient` converts a system message to OpenAI parameters
- **THEN** it does not append an additional environment section

### Requirement: Environment includes workspace, platform, OS, userID, cutoff, and skill directories
The `# Environment` section SHALL list the primary working directory, platform, OS, user ID, assistant knowledge cutoff, global skills directory, and per-user skills directory.

#### Scenario: System prompt includes all environment fields
- **WHEN** an agent is built for user `u-1` with workspace `/data/u-1/workspace`, global skills directory `/app/skills`, and user skills directory `/data/u-1/workspace/.blowball/skills`
- **THEN** its system prompt environment section includes the workspace path, `runtime.GOARCH`, `runtime.GOOS`, `u-1`, the knowledge cutoff, `/app/skills`, and `/data/u-1/workspace/.blowball/skills`

#### Scenario: Skill directories are shown as sandbox-resolvable paths
- **WHEN** the system prompt is rendered for an agent that will run inside a bubblewrap sandbox
- **THEN** the environment section exposes the global skills directory as `/skills/global` and the per-user skills directory as `/workspace/.blowball/skills`

### Requirement: Render with skills
The system prompt SHALL render a `## Skills` section with an XML-style `<skills>` catalog when one or more skills are configured. The section SHALL tell the agent it may use the `bash` tool to read and execute files under the exposed skill directories（`python`/`pip_install` 专用执行器已移除，技能目录文件的读取与执行统一经 `bash`，例如 `bash` 调用 `python3 <script>`）。The section SHALL clarify that **global** skill directories are read-only and must not be modified; per-user skills live under the workspace at `.blowball/skills` and are managed exclusively via `luban_*` tools. `xizhi_*` tools MUST NOT be used to access `.blowball` or any skill directory.

#### Scenario: Skill catalog includes directory guidance
- **WHEN** an agent is configured with the `ifind-finance-data` skill
- **THEN** its system prompt skills section informs the agent that helper scripts are available under `/skills/global/ifind-finance-data/`
- **AND** it instructs the agent to use the `bash` tool (not `xizhi_*` tools) to access those files
- **AND** it states that per-user skills reside at `/workspace/.blowball/skills` and are managed via `luban_*` tools

### Requirement: Document Output Strategy 使用动态条件性格式选择

`RenderSystemPrompt` 渲染的 Document Output Strategy SHALL 保持独立的“是否需要文档产物”判断，并将格式选择定义为仅在该判断成立后应用的第二步。提示词 SHALL NOT 固定默认 HTML，也 SHALL NOT 限制 Markdown 只能由用户显式提出。

提示词 SHALL 指示：真实当前用户消息之后的最新 `current_status` 带有具体 `artifact_output_preference` 时，主要最终产物使用其格式和对应扩展名，包括 `pptx -> .pptx`。只有最新状态中的具体偏好有效；最新状态没有具体偏好时表示 `auto`，旧状态中的格式块不得继承为当前选择。自动模式下根据用户自然语言要求、内容结构、数据形态与可用工具自主选择。提示词 SHALL 保留普通问答、澄清、闲聊和简单计算不生成文档的反例，并明确格式偏好本身不是生成触发条件。

提示词 SHALL 要求生成真实目标格式，不得只修改文件扩展名；无法生成所选格式时应说明限制，不得静默替换格式。该格式规则 SHALL 与既有文件命名、工作空间写入、产物链接和质量要求并存。

#### Scenario: 最新状态中的具体格式偏好覆盖自动选择

- **WHEN** 系统提示词与最新 current_status 中携带 current-turn `docx` 或 `pptx` 偏好的文档任务共同生效
- **THEN** 提示词指示主要最终产物使用真实 `.docx` 或 `.pptx`
- **AND** 不再默认生成 `.html`

#### Scenario: 最新状态没有偏好时不继承旧格式

- **WHEN** 历史 current_status 含有 docx 偏好，但最新 current_status 没有具体格式块
- **THEN** 当前 turn 按 auto 处理，不继承 docx
- **AND** 提示词要求模型根据当前任务自主选择合适格式
- **AND** 不包含 DEFAULT to HTML 或 Markdown 仅限显式请求的固定规则

#### Scenario: 格式偏好不改变生成门槛

- **WHEN** 普通短问答的最新 current_status 携带 `pdf` 格式偏好
- **THEN** 提示词仍根据普通问答反例不要求生成文档
- **AND** pdf 偏好仅在原本需要产物时适用

#### Scenario: 不允许伪造目标格式

- **WHEN** 当前主要最终产物受到 `pptx`、`pdf` 或 `xlsx` 偏好约束
- **THEN** 提示词要求生成真实对应格式，而不是把 HTML 或文本仅重命名为目标扩展名
- **AND** 无法生成时要求明确说明而非静默交付另一种格式

### Requirement: Workspace is passed explicitly, not read from context
`RenderSystemPrompt` SHALL receive `Workspace` as an input field. The rendering pipeline SHALL NOT read `ctx.Value("workspace")` to obtain the workspace path.

#### Scenario: Render without request context
- **WHEN** `RenderSystemPrompt` is called with a `Workspace` string and no context
- **THEN** it renders the workspace path correctly

### Requirement: Multi-form skill install guidance
When the system prompt renders a Skills section, it SHALL include guidance describing the install shapes supported by `luban_install_skill` and how to handle install-documentation URLs. Specifically, the guidance SHALL convey: (a) `luban_install_skill` can install a whole git repo, a single sub-skill selected via the `skill` parameter, or a single `SKILL.md`; (b) if a `.md` URL is not itself a skill, the tool returns the document content rather than installing, and the agent SHOULD read that content, determine the real source URL, and call `luban_install_skill` again with it; (c) when a user asks to install from an instruction page, the agent SHOULD follow that page to the real artifact instead of assuming the page itself is the skill.

#### Scenario: Install guidance describes the supported shapes
- **WHEN** the system prompt renders a Skills section for an agent with `luban_install_skill` available
- **THEN** the section describes whole-repo, sub-skill (`skill`), and single-SKILL.md installs

#### Scenario: Install guidance describes the install-doc flow
- **WHEN** the system prompt renders a Skills section
- **THEN** the section tells the agent that a non-skill `.md` URL is returned as an install document to read, and that the agent should follow it to the real source and re-install

#### Scenario: Agent follows an instruction page to the real source
- **WHEN** the user asks to install a skill from an instruction-page URL
- **THEN** the rendered guidance directs the agent to read the returned install-doc content and install the real source it points at, rather than treating the page as the skill

### Requirement: Workspace file output convention and tmp cleanup guidance
`RenderSystemPrompt` 渲染的系统提示词 SHALL 包含一段工作空间文件输出规范（位于 `renderWorkspaceConvention()` 约定段，与既有“相对路径/沙箱 `/tmp` 映射到 `./tmp/`”约定并存），明确以下指引供模型遵循：

- **临时产物入 `tmp/`**：探索性计算、调试转储、测试脚手架等非最终交付物的中间文件 SHALL 写入 `tmp/`。
- **交付物入工作空间并归组**：最终交付物 SHALL 写入工作空间（非 `tmp/`），按主题/任务归入有意义的目录，相关联的多个文件 SHALL 放进同一目录而非散落各处。
- **`tmp/` 及时清理**：`tmp/` 为临时草稿区，Agent SHALL 在草稿完成其使命后及时清理；清理 SHALL 优先使用 `xizhi_delete`，当该工具不可用时可用 `bash rm`。
- **禁止 `tmp/` 作交付物路径**：Agent 不得把 `tmp/` 路径作为交付物路径交给用户（因为 `tmp/` 内容是临时的、会被清理）。
- **交付物必须链接**：Agent SHALL 在最终回复中为每个最终交付物使用产物链接语法 `[显示名](blowball://workspace/<工作区相对路径>)`；显示名建议使用文件名。链接 SHALL 只用于最终交付物，且 SHALL NOT 携带任何查询参数。Agent SHALL 被明确告知：未使用产物链接的交付物不会进入 artifact 记录。

#### Scenario: Convention distinguishes temporary from deliverables
- **WHEN** 系统提示词被渲染
- **THEN** 约定段指示临时/中间产物写入 `tmp/`、最终交付物写入工作空间（非 `tmp/`）

#### Scenario: Convention directs grouping related files
- **WHEN** 系统提示词被渲染
- **THEN** 约定段指示相关联的文件放进同一目录、按主题/任务归组

#### Scenario: Convention directs timely tmp cleanup via xizhi_delete
- **WHEN** 系统提示词被渲染
- **THEN** 约定段指示 Agent 在草稿完成使命后及时清理 `tmp/`，并优先使用 `xizhi_delete`（不可用时 `bash rm`）

#### Scenario: Convention forbids handing tmp paths as deliverables
- **WHEN** 系统提示词被渲染
- **THEN** 约定段指示不得把 `tmp/` 路径作为交付物路径交给用户

#### Scenario: Convention coexists with relative-path and tmp-mapping guidance
- **WHEN** 系统提示词被渲染
- **THEN** 输出规范与既有“`xizhi_*` 用相对路径”“沙箱 `/tmp` 映射到 `./tmp/`”指引并存于同一约定段，互不取代

#### Scenario: Convention requires a link for every deliverable
- **WHEN** 系统提示词被渲染
- **THEN** 约定段指示每个最终交付物都必须使用 `[显示名](blowball://workspace/<工作区相对路径>)` 链接，且链接不携带查询参数

#### Scenario: Convention states the consequence of omitting a link
- **WHEN** 系统提示词被渲染
- **THEN** 约定段明确指示未链接的交付物不会进入 artifact 记录

#### Scenario: Convention limits links to deliverables
- **WHEN** 系统提示词被渲染
- **THEN** 约定段指示产物链接仅用于最终交付物，`tmp/` 与 `.blowball/` 路径不得出现在产物链接中

### Requirement: 按溯源开关渲染主 Agent Source Citations

`RenderSystemPrompt` SHALL 通过 `RenderInput` 的纯数据布尔字段决定是否渲染代码管理的 Source Citations 段落。orchestrator SHALL 仅对当前 turn `cite_sources:true` 的交互式 root 设置该字段；动态子 Agent 和 scheduled turn SHALL 始终设置为 false。关闭时渲染结果 SHALL 与不具有该段落的既有提示词保持一致，不得残留要求调用 cite_sources 的固定配置提示词。

该段落 SHALL 使用模型可执行的固定流程：主 Agent 先直接取得 MCP/webfetch 结果；在完整回答前生成 `[原始值](anchor_mcp:mcp__<server>__<tool>)` 或 `[原始值](<实际抓取的 URL>)` 候选链接；把候选链接交给 cite_sources 验证；收到成功结果后再自行组织回答并原样使用返回的 Markdown。

提示词 SHALL 明确原始值必须逐字复制，不得改变数字、精度、单位、日期、名称或拼写，不得提交模型自行生成、换算、舍入、翻译或拼接的内容。它 SHALL 要求 anchor_mcp 的 server/tool 中每个 `_` 编码为 `%5F`，并要求同一来源多次调用时提供真实 `tool_call_id`，并说明子 Agent 内部结果不可引用、需要引用的数据必须由 root 直接取得。工具描述与该段落 SHALL 保留失败后修正重试一次、再次失败则放弃的退出规则。

#### Scenario: 开启的交互式 root 获得完整流程提示词

- **WHEN** orchestrator 为 `cite_sources:true` 的交互式 root 渲染系统提示词
- **THEN** 输出包含代码管理的 Source Citations 段落，说明候选 Markdown 格式、原始值逐字约束、歧义 ID、确认后作答和失败退出规则

#### Scenario: 关闭时不注入引用规则

- **WHEN** 交互式 root 的请求省略 `cite_sources` 或携带 false
- **THEN** 渲染结果不包含 Source Citations 或要求调用 cite_sources 的指令，BasePrompt 相同的情况下其余内容保持不变

#### Scenario: 子 Agent 与 scheduled turn 不获得引用规则

- **WHEN** root 开启溯源后构造动态子 Agent，或构造 scheduled root
- **THEN** 对应系统提示词均不包含 Source Citations，即使其 BasePrompt 或历史内容提到引用也不注入该代码段落

#### Scenario: 配置中的旧固定段落需要移除

- **WHEN** 部署配置的 BasePrompt 仍包含旧 Source Citations 固定段落
- **THEN** 迁移要求运维删除该旧段落；代码不得把配置中的旧段误解为当前 turn 已开启溯源
