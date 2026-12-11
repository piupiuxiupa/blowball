## 1. 会话镜像与数据库迁移

- [x] 1.1 新增 `migrations/040_session_cite_sources.sql`，为 `sessions` 和 `sessions_deleted` 添加 `last_cite_sources TINYINT(1) NOT NULL DEFAULT 0`，写明迁移顺序、存量默认关闭和回滚步骤；同步 `pkg/model/model_test.go`、`pkg/store/mysql/scheduled_store_test.go`、`pkg/store/mysql/session_turn_selection_test.go` 等手写 schema。
- [x] 1.2 在 `pkg/model/session.go` 的 `Session` / `TurnSelection` 增加溯源镜像字段，更新 `pkg/store/mysql/session.go` 的会话 SELECT、启动镜像 UPDATE 和删除归档 INSERT/SELECT；scheduled 表不增加该列。
- [x] 1.3 在 `pkg/handler/session.go` 的详情响应增加非空 `cite_sources: boolean`，从会话镜像读取；更新 `api/openapi.yaml` 的消息请求与会话详情 schema，列表响应保持不变。

## 2. 请求、队列与审计链路

- [x] 2.1 在 `sendMessageRequest`、`turnRequest`、`run.QueueEntry`、`turnexec.Request` 增加 `CiteSources bool`，在 HTTP 直接执行、入队、pump/reconciler 恢复和无锁降级路径逐层传递；旧队列条目缺省为 false。
- [x] 2.2 在 `Executor.Start` 把当前请求开关安装到 turn context，并在 `sessionTurnConfigJSON` 及相应 session-log turn options 中记录 `cite_sources`；不得从会话镜像解析执行开关。
- [x] 2.3 将请求中的布尔值接入现有 `BeforeRun` / `RecordTurnSelection` 镜像写入点，确保只有实际启动的交互式 turn 覆盖镜像，scheduled turn 不写普通会话镜像。

## 3. 主 Agent 条件性能力与提示词

- [x] 3.1 在 `pkg/agent` 增加独立的 root `citeSourcesEnabled` 构造状态，把它传入 `buildConfuciusToolsJSONForSource` / `combineRegularAndRootTools`；仅交互式 root 且开关为 true 时追加 cite_sources，保留 clarification/follow-ups 的原有 interactive 语义。
- [x] 3.2 仅在溯源开启时准备撤回用 tools[]、创建 Run 来源台账、初始化并统计失败预算；关闭时伪造调用返回固定“本回合未启用”错误，不访问台账、不累计预算，子 Agent 和 scheduled 伪造调用仍走 unknown-tool。
- [x] 3.3 在 `pkg/prompt.RenderInput` 增加 Source Citations 布尔输入和代码持有的固定段落，orchestrator 仅对开启溯源的交互式 root 设置；子 Agent 与 scheduled root 始终为 false，关闭时其余提示词保持不变。
- [x] 3.4 编写新提示词：主 Agent 直接取数、先生成候选 Markdown、原始值逐字复制、禁止换算/舍入/翻译/自拟内容、重复来源必须带真实 `tool_call_id`、确认后再组织回答、只使用已验证 Markdown、子 Agent 结果不可引用及失败退出规则。

## 4. 候选 Markdown 工具契约

- [x] 4.1 重写 `citeSourcesArgsSchema` 和严格参数解码：顶层仅 `citations`，1–20 项，每项仅 `markdown` 与可选非空 `tool_call_id`；拒绝旧版 `type` / `values` / 独立来源字段及所有未知字段。
- [x] 4.2 实现单一候选行内链接解析器，恰好解析一条链接并解码 label/target；拒绝额外前后文、图片、自动链接、嵌套链接、换行和非法转义，保留 80/500 runes 限制。
- [x] 4.3 将 `anchor_mcp:mcp__<server>__<tool>` 和 http(s) URL 转换为内部引用身份，严格处理百分号解码、空 server/tool、其他 scheme、userinfo 和非法目标；复用当前 Run 台账完成身份匹配、逐字 label 包含校验和 `tool_call_id` 歧义消除。
- [x] 4.4 保留单次调用原子性和分类错误，成功后按输入顺序返回 `content` / `markdown` / `verified:true` / 实际 `tool_call_id`；用真实来源记录和统一 renderer 安全重建 Markdown，不改变原始值的显示形式。
- [x] 4.5 更新 `CiteSourcesDescription` 和 operator MCP server 名附加说明，使模型能从工具描述直接得到两种候选链接格式及每个 operator 工具应使用的 server 名。

- [x] 4.6 统一候选/台账网页 URL 的 Markdown 安全规范化；MCP server/tool 的 `_` 规范编码为 `%5F`，拒绝歧义目标并保证无损解析。

## 5. 测试代码

- [x] 5.1 更新并新增 model/store/handler 测试，覆盖新旧会话默认 false、显式 true/false 镜像、未启动请求不改镜像、详情非空布尔字段、列表不携带、删除归档和 scheduled 转换副本默认关闭。
- [x] 5.2 更新队列与 turn 测试，覆盖 `cite_sources` 在直接执行、Redis/memstore 队列序列化、pump、reconciler 和降级路径中的传递，以及旧条目缺省关闭和审计 config JSON。
- [x] 5.3 更新 tools/prompt/orchestrator 测试，覆盖关闭无工具无提示词无台账、开启仅 root 获得三者、operator server 名仍可见、子 Agent/scheduled 始终排除，以及关闭伪造调用和跨 Run 开关重置。
- [x] 5.4 重写 provenance table-driven 测试，覆盖合法 MCP/网页候选链接、旧参数拒绝、严格格式、Markdown/JSON 解码、原值不改写、单位换算和舍入拒绝、特殊字符、URL userinfo、失败来源、spill/digest 边界、批次原子性、重复来源歧义和显式 ID。
- [x] 5.5 更新 root loop、internal persistence、历史重放和集成测试，覆盖确认后使用返回 Markdown、同轮来源限制、连续失败撤回、撤回后固定错误、关闭不触发预算、新 Run 重新开启及旧历史工具对重放。
- [x] 5.6 基于事故形态构造显式合成的最小回归 fixture，覆盖“同一来源工具多次调用的歧义”和“来源为 12345678901.23 元、候选为 123.46 亿元”的拒绝路径；不得复制本地数据库中的业务值、凭据或无关内容。

- [x] 5.7 增加含括号 URL、MCP 双下划线/尾下划线/工具内双下划线的完整渲染-解析-台账回归测试，并同步提示词和规格。

## 6. 配置与运维文档

- [x] 6.1 删除 `services/agent/config.example.yaml` 中固定的 Source Citations 段落，更新 `docs/web-search.md` 及相关文档，说明默认关闭、开启后仅 root 生效、网页仍需 webfetch，以及 Nacos/自有 BasePrompt 必须一次性删除旧段落。
- [x] 6.2 核对提案、design、delta specs、`api/openapi.yaml` 和实现中的字段名、候选链接形状、迁移文件名及回滚说明一致；记录前端需在同 Session 保持、详情恢复并显式发送布尔字段。

## 7. 统一验证与提交

- [x] 7.1 在全部实现和测试代码完成后运行 `gofmt`、`openspec validate --all --strict --no-interactive` 和 `git diff --check`，修正规格或文档问题。
- [x] 7.2 运行 `make test` 和 `make lint`；用一次性 `mysql:8.0` 容器及 `MYSQL_TEST_DSN`（`multiStatements=true&loc=UTC`）实际执行迁移和 MySQL-backed 会话测试，不指向开发库。
- [x] 7.3 用真实模型或录制回放验证开启时的“候选链接 → 工具确认 → 最终回答”流程，以及关闭时无工具和无提示词；记录验证结果，不将提示词遵守宣称为后端硬保证。
- [x] 7.4 检查最终 diff 仅包含本 change 所需改动，确认数据库迁移和部署顺序已写明，按仓库规范创建 scoped Conventional Commit；前端仓库配套修改单独提交。
- [x] 7.5 对两项身份编码修复复跑定向测试、make test、make lint、OpenSpec 与 diff 检查，更新 verification.md 并创建独立 fix commit。
