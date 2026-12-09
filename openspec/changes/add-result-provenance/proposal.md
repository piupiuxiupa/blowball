## Why

当前 Agent 可以使用 MCP 和 webfetch 返回的数据形成最终回答，但回答中的数值、引文和网页结论没有可校验的来源链接，用户难以追溯事实依据，模型也可能把内容归到错误的工具或未实际抓取的网址。需要在前置工具阶段提供确定性的来源匹配、内容校验和规范 Markdown 生成能力。

## What Changes

- 为交互式 root Confucius 增加合成工具 `cite_sources`；模型在最终回答前按来源提交原子值（一次调用一个来源，`values` 为 1–20 项），工具逐值校验并返回规范 Markdown，模型在最终回答的对应位置原样使用。
- 增加当前 turn 范围内的来源台账，记录 root 直接执行成功的 `mcp_call`、operator MCP proxy 和 `webfetch` 调用及其工具身份、调用 ID 和可校验内容；台账不得跨用户或跨 turn 共享。
- 按 `type + 来源字段 + value` 匹配真实调用，并支持用可选 `tool_call_id` 消除同一来源多次调用的歧义；未执行、执行失败、内容不包含或候选不唯一时均拒绝生成已验证引用。
- MCP 引用输出 `[value](anchor_mcp:mcp__<server>__<tool>)`；网页引用输出 `[value](<webfetch 实际最终 URL>)`。输出由后端统一转义和格式化。
- `cite_sources` 的工具描述逐一列出 agent 持有的 operator MCP 工具及其 `mcp_server`（这些工具在 tools[] 中只显示注册名称），schema 标明 `mcp_server` 是 server 名而非工具名，避免模型把工具名当成 server 名。
- 更新 root 提示词，要求涉及本轮 MCP/网页数据的最终回答先调用该工具：每个来源一次调用、只提交结论引用到的原子值，并原样使用校验成功的 Markdown，不得自行改写链接目标或伪造引用。
- 约束失败的引用调用：`cite_sources` 连续 3 个 round 失败后，当前 Run 撤回该工具并追加一条隐藏指令，要求模型继续完成任务且不再新增引用。定位失败按原因区分并说明修正方式（`tool_call_id` 不存在、来源身份没有成功调用、value 未逐字包含、歧义并列出候选 ID），类型专属字段错误点名要省略的字段；工具描述与 root 提示词加入“失败后最多重试一次，再失败就放弃”的退出规则。
- 引用工具的调用和结果沿用现有 tool_call/tool_result、round-final persistence 和历史重建链路，不新增 SSE 事件、消息类型或数据库表。
- 本变更不提交完整回答草稿、不替模型执行全文替换、不增加终态提交工具，不修改前端；动态子 Agent 内部调用、scheduled turn、跨 turn 引用以及摘要前网页原文的语义校验不在首期范围内。

## Capabilities

### New Capabilities

- `result-provenance`: 定义交互式 root 的当前 turn 来源台账、`cite_sources` 参数与可见性、真实来源匹配、内容包含校验、歧义处理、规范 Markdown 输出、模型使用约束及持久化边界。

### Modified Capabilities

无。该变更不修改现有工具结果 envelope 的字段或语义，也不改变 MCP、webfetch 自身的行为契约。

## Impact

- 主要影响 `pkg/agent` 的 root tools[] 合成、合成工具分发和 registry 工具结果记录，以及 `pkg/agent`/`pkg/tool` 之间面向 MCP、webfetch 的来源元数据适配。
- 需要复用现有 operator MCP server→tool 归属信息，以及用户 MCP 调用参数和 webfetch 最终 URL；不重新调用 MCP 或网页来验证引用。
- 更新 `services/agent/config.example.yaml` 的 root 提示词和相应 Agent 测试。
- 不改变 HTTP API、OpenAPI、MySQL/Redis schema、模型目录或配置字段；不引入第三方依赖，不要求前端配合即可按约定输出文本。
