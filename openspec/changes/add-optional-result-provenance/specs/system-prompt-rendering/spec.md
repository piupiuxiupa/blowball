## ADDED Requirements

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
