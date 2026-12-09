## 1. 来源目录与台账

- [x] 1.1 在 `pkg/agent` 实现不可变 operator MCP 来源目录及 turn context 注入，复用 orchestrator 现有 `serverTools` 建立 registered-tool→server 反查；用测试覆盖 nil/空目录、通配符展开的已注册名称和带 prefix 的工具身份。
- [x] 1.2 实现 Run 局部、并发安全的来源台账及三类结果适配器：用户 `mcp_call`、operator MCP proxy、`webfetch`；用 table-driven 测试验证 envelope 解码、MCP content item 边界、spill preview-only、webfetch 请求/最终 URL 和 body 提取。
- [x] 1.3 在 root `dispatchRegistryTool` 的统一结果渲染后记录 `status=0` 来源，确保 length-continuation 路径同样覆盖；测试失败/渲染失败不记录、并发写入无 race、不同 Run 不共享记录。

## 2. `cite_sources` 工具

- [x] 2.1 定义 `cite_sources` 常量、模型描述、严格批量 JSON schema 和 tools[] 合成；测试交互式 root 无需 YAML 配置即可见，registry、动态子 Agent 和 scheduled turn 不可见。
- [x] 2.2 实现严格参数解析、1–20 项及 content 长度限制、类型专属字段校验、原子来源解析和内容精确包含校验；测试唯一内容匹配、显式 tool_call_id、重复结果歧义、来源/身份不匹配、跨 turn 和未执行 URL 拒绝，且验证过程无网络或工具重执行。
- [x] 2.3 实现成功结果的有序 `content/markdown/verified/tool_call_id` 输出和统一 Markdown renderer；测试 MCP anchor、operator 完整 registered tool 名、webfetch 最终 URL、label 特殊字符、URL 分隔字符编码及非 http(s) 拒绝。
- [x] 2.4 在 root 确定性预分发阶段拦截 `cite_sources`，保持非终态和现有工具错误通道；测试同轮并行来源不能被提前引用、其他独立工具不受影响、clarification/follow-ups/artifact gate 状态不变。

## 3. 提示词与端到端行为

- [x] 3.1 更新 `services/agent/config.example.yaml` 的 root 提示词，要求在来源结果返回后先批量登记引用，并在最终回答对应位置原样使用成功 Markdown，禁止修改目标、使用失败项或编造来源；确认不新增配置字段。
- [x] 3.2 增加 Agent/集成测试覆盖“MCP 或 webfetch 成功调用 → cite_sources 校验 → 后续最终回答”的完整路径，验证工具事件顺序、成功结果内容、普通最终 token 和模型未调用时后端不改写正文。

## 4. 持久化、文档与回归

- [x] 4.1 验证引用工具对经现有 round-final batch 写入并可重建为普通 transcript，最终 assistant Markdown 原样保留；断言无新增消息类型、SSE 事件、Redis key、MySQL 表，且新 turn 不能补引旧 tool_call_id。
- [x] 4.2 同步 `CLAUDE.md`、`AGENTS.md` 的 Agent/工具行为说明，保持新 capability spec、design 和实际实现一致；明确不包含前端、全文替换、终态提交、spill 文件补读和原始网页语义校验。
- [x] 4.3 对所有改动执行 gofmt，运行相关 `go test -race`、完整 `make test` 和 `make lint`，修复并复跑至全部通过；确认未生成或提交配置、凭据、运行时数据及 bin 产物。
- [x] 4.4 按贡献指南提交一个仅包含本功能源码、测试和文档的 Conventional Commit：`feat(agent): add result provenance`。

## 5. 溯源问题修复

- [x] 5.1 拒绝输入或最终 URL 中的 userinfo，确保 Markdown 和错误结果均不包含凭据，并补充输入/渲染两层回归测试。
- [x] 5.2 完整转义引用 label 的自动链接和行内 Markdown 语法，明确拒绝空行分段，覆盖 LF/CRLF 与空白行。
- [x] 5.3 将 operator MCP catalog 判断置于内置工具名分类之前，补充 operator MCP 注册同名 webfetch 的端到端来源解析测试。
- [x] 5.4 同步 design/spec 并运行相关 race 测试、完整 `make test` 和 `make lint`，通过后提交独立修复 Commit。

## 6. 原子值与按来源分组

- [x] 6.1 将 `cite_sources` 参数改为“一次调用一个来源 + `values` 数组（1–20 项）”，把来源字段校验提取为共享的来源解析，每个值展开为携带同一来源身份的校验请求；更新 schema、工具描述及 schema/解析测试。
- [x] 6.2 实现原子值校验（单行；普通值至多 80 runes，值本身为 http(s) URL 时至多 500 runes），在参数校验与 renderer 两层执行；测试覆盖长度边界、任意换行和旧版逐项引用数组被拒绝。
- [x] 6.3 验证一次调用的多个值按输入顺序逐个渲染并指向同一来源；更新端到端、同轮来源与跨 turn 回归测试的参数形态。
- [x] 6.4 更新 example 配置 root 提示词（每个来源一次调用、只提交结论引用到的原子值），同步 design/spec 与 `CLAUDE.md`、`AGENTS.md`，不新增配置字段。

## 7. 引用失败预算与可执行错误

- [x] 7.1 以 assistant round 为单位统计 `cite_sources` 失败（任一失败即计为失败 round，全部成功清零，无调用不变），连续 3 个失败 round 后在当前 Run 撤回工具：后续请求的 tools[] 换成不含该工具的列表，Run 开始时恢复；测试覆盖连续失败、成功重置、同轮成败并存、无调用 round、不跨 Run，以及 scheduled turn 不受影响。
- [x] 7.2 撤回的 round 末尾追加隐藏 user 指令（进入 live overlay，不落库、不产生事件），撤回后的调用直接返回固定错误；artifact 意图分类改用 Run 开始时捕获的 live messages，测试覆盖 compaction 携带该指令与意图分类不受影响。
- [x] 7.3 定位失败按原因区分并说明修正方式，歧义错误列出候选 `tool_call_id`，类型专属字段错误点名要省略的字段；更新台账与参数解析测试。
- [x] 7.4 工具描述与 example 配置的 root 提示词加入“失败后最多重试一次，再失败就放弃”的退出规则；同步 design/spec 与 `CLAUDE.md`、`AGENTS.md`，不新增配置字段。

## 8. operator MCP server 名的可见性

- [x] 8.1 orchestrator 在构造 root 之后，用 turn context 中的 operator MCP catalog 为 `cite_sources` 描述追加“注册名称 → server 名”列表（按 tools[] 顺序，只列该 agent 持有的工具），构造签名保持不变；schema 的 `mcp_server` 说明标明其为 server 名而非工具名。测试覆盖经 `Orchestrator.Handle` 的端到端描述、未持有工具不被列出、其余条目不变，以及无 operator 工具或无 `cite_sources` 时列表逐字节不变。
- [x] 8.2 同步 design/spec 与 `CLAUDE.md`、`AGENTS.md`，运行相关 race 测试、完整 `make test` 和 `make lint`，通过后提交独立修复 Commit。
