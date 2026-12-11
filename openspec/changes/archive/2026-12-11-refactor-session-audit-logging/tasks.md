## 1. 事件合同与配置

- [x] 1.1 在 `pkg/model` / `pkg/sessionlog` 定义版本化会话事件、事件类型、请求状态、LLM purpose、全文载荷和可空指标字段，覆盖 local/Doris 共用序列化与字段往返测试。
- [x] 1.2 实现并发安全的 turn recorder、context 元数据、单调 `event_seq` / `call_seq`、agent run/round/step 归属及唯一事件 ID，测试并行子 Agent 与工具下无重复序号或串号。
- [x] 1.3 在 `pkg/config` 增加 agent-only `session_logging`，实现 local 默认值、Doris 必填校验、秘密脱敏和 API role-section 拒绝，并更新 agent 配置示例及配置测试。
- [x] 1.4 实现 recorder 的有界入队、脱离请求取消的短超时、丢弃/失败/pending 计数与非递归结构化错误日志，测试队列满和依赖超时不会改变 turn 结果。

## 2. 本地 JSONL 后端

- [x] 2.1 在 `pkg/store/local` 实现 `<data-dir>/logs/sessions/<user_id>/<session_id>/<trace_id>.jsonl` writer，校验/编码安全路径段，使用 0700 目录、0600 文件和追加写入，测试路径穿越、同 session 多 turn 与重开追加。
- [x] 2.2 实现本地批量写、每批 Sync、有界 final drain 和磁盘/权限错误隔离，测试每行是完整 JSON、长全文不截断、无 lumberjack/TTL/清理路径且写失败不影响业务调用。

## 3. LLM 全文与指标采集

- [x] 3.1 将现有 raw capture 的实发请求、缝合响应/错误转换为 `llm_request` / `llm_response` / `llm_error` 事件，保留 call 关联、完整扩展字段与 base64 图片脱敏，移除新链路逐 chunk 捕获并移植现有配对/顺序回归测试。
- [x] 3.2 在 Chat Completions 客户端记录开始/结束、首个非空 content/reasoning/tool delta、总时长、TTFT、生成耗时与吞吐量，测试正常、tool-only、空帧、无输出错误、取消和 idle watchdog。
- [x] 3.3 在 Responses 客户端实现同一时间口径和终态状态映射，覆盖 completed、incomplete、failed、取消、watchdog 与无终态流，确保两协议指标语义一致。
- [x] 3.4 映射两协议输入、缓存读取、输出、reasoning 和总 token，使用可空字段表示未上报并实现 `usage_complete` 聚合；测试 cached-token 有无、零值与缺失的区别，且既有 done/`turn_usage` JSON 不变。
- [x] 3.5 为 main、retry、length continuation、round-cap wrap-up、compaction、title、artifact intent、follow-ups、webfetch digest 和未分类调用附加 purpose，测试所有内部调用请求/响应全文均进入审计后端且不进 SSE。
- [x] 3.6 对 LLM 终态记录非敏感有效配置允许列表、request_status、原始 finish_reason、HTTP 状态和模型工具调用数，测试 `tool_calls`/`length` 不被误判为 turn 状态且凭据绝不进入日志。

## 4. Turn、上下文与工具轨迹

- [x] 4.1 在 turn 执行边界记录 `turn_started`、完整 `user_message` 和至多一个 `turn_finished`，涵盖交互/scheduled 的配置、最终回答、完成/失败/取消/超时状态、轮次/步骤、工具次数和聚合用量。
- [x] 4.2 在 system prompt、恢复历史、memory recall、runtime status、工具结果、mid-turn compaction 和隐藏纠正/指令的实际变更点记录全文注入/压缩轨迹，集成测试验证实发请求与轨迹一致且隐藏内容不进入客户端事件。
- [x] 4.3 在 Agent 工具派发边界记录普通注册表工具、spawn/动态子 Agent、clarification、cite_sources 等内部工具的 `tool_call` / `tool_result` 全文、独立耗时和真实状态，不依赖 Registry.Call 覆盖全部工具。
- [x] 4.4 测试并行工具、unknown tool、参数错误、执行失败、取消和超时的完整结果与归属，保持现有 zap 摘要日志以及 `messages` / `tool_calls` / follow-ups 临时步骤的业务持久化行为不变。

## 5. Redis Streams 待写缓冲

- [x] 5.1 在 `pkg/store/redis` 实现固定 stream/group 的 XADD、consumer-group 读取、pending 查询、XAUTOCLAIM、XACK/XDEL 和深度统计，不设置 MAXLEN，覆盖 Redis 7 命令参数与错误测试。
- [x] 5.2 实现 Doris flusher 的 5 秒、500 条、32 MiB 三触发、有序 NDJSON 组批和单条超批独立发送，测试全文不截断、无逐事件小批次及批次边界。
- [x] 5.3 实现 pending 优先、其他消费者超时 pending 恢复、明确成功后 ack/delete、退避重试和有界 final flush，故障注入覆盖读取后崩溃、Doris 失败、结果未知、永久拒绝和停机未排空，验证不主动丢未确认记录。
- [x] 5.4 用真实 Redis 7 验证多消费者无互相覆盖、pending 接管、成功后缓冲清理及重启恢复；记录 AOF/noeviction/独立实例部署前提，不以 miniredis 不支持命令的测试结果替代真实验证。

## 6. Doris 4.1.0 表与 Stream Load

- [x] 6.1 新增独立 `deploy/doris/session_event_log.sql`，实现设计中的全部关联/状态/配置/时间/token/全文字段、Unique Key merge-on-write、`(session_id,event_time,event_id)` 幂等键、日级自动 RANGE 分区和 session HASH 分桶，不含 TTL、历史分区 drop、外键或 MySQL migration。
- [x] 6.2 在真实 Doris 4.1.0 执行 DDL 并验证自动建分区、毫秒时间、可空指标、长 STRING 全文和重复 event_id 去重；将实际验证命令与结果写入 Doris runbook。
- [x] 6.3 在 `pkg/store/doris` 实现带 Basic Auth 的 NDJSON Stream Load 客户端，处理 FE 重定向、Expect/超时、稳定 label、严格模式、完整响应状态分类和有界重试，测试 HTTP 200 但 Fail、5xx、publish timeout、label 冲突与结果未知。
- [x] 6.4 将 Redis 批次接入 Doris writer，只有明确成功才 ack；以真实 Doris 故障恢复和重复导入验证事件唯一键最终去重，永久表/权限错误保持 pending 并持续报错，不自动跳过 poison record。

## 7. 服务装配、迁移与运维文档

- [x] 7.1 在 agent 启动/关闭流程按 backend 装配 local writer 或 Redis Streams + Doris flusher；验证默认 local、Doris 不可达仍可启动、API 不启动该链路，以及 stop-admission、final drain、资源关闭顺序。
- [x] 7.2 用新 recorder 替换旧 `llmraw` 生产 wiring，在新路径覆盖配对、失败隔离、批触发和 final drain 回归后移除本变更造成的旧 LIST/MySQL writer 孤儿代码与测试；保留 migration 011、历史表和历史数据，不新增回填或删除逻辑。
- [x] 7.3 编写 `docs/session-audit-logging.md` 并更新 Nacos 配置说明，记录配置示例、Doris 手工 DDL、全文数据权限、本地布局、容量估算、Redis AOF/noeviction、XINFO/XPENDING 检查、丢失窗口、故障恢复和先移除新配置再回滚旧二进制的步骤。
- [x] 7.4 核对 `llm-raw-capture` delta 与实现一致，并在变更同步/归档内容中更新其 Purpose 对新存储的指向，避免主 spec 仍描述默认 MySQL。

## 8. 端到端验收与仓库门禁

- [x] 8.1 完成真实 handler + orchestration 集成场景，分别验证 local 与 Doris 事件的直接回答、多轮工具、并行子 Agent、memory、compaction、内部 LLM、取消/超时/失败、全文和顺序，且业务表、turn_usage 与 SSE 逐项保持原行为。
- [x] 8.2 在 Doris 4.1.0 + Redis 7 做 Doris 停写恢复、消费者重启、未知结果重试和真实全文分布压测，确认积压可恢复、重复统计不发生，并据结果确认或调整 5 秒/500 条/32 MiB 常量及设计记录。
- [x] 8.3 完成全部实现与测试代码后运行 `make test` 和 `make lint`，保留并修复本变更相关回归；若仅出现已知并发敏感用例失败，按仓库既有方式单独重跑确认。
- [x] 8.4 运行 `openspec validate --all --strict --no-interactive` 与 `git diff --check`，核对文档引用、配置示例和 runbook 命令，并确认无本地 config、凭据、日志或构建产物进入变更。
- [x] 8.5 修复审查回归：Responses `web_search` sidecar 接入 session recorder，LLM 失败终态保留已上报 usage，turn 聚合逐字段区分 NULL 与显式零，子 Agent registry 超时保留原始 cause，Doris nudge 同时检查条数与待写字节数；补充对应单元及 race 回归测试。

验证版本说明（2026-12-11）：按用户本次明确选择，6.2 / 6.4 / 8.2 使用 Doris 4.1.2 和现有 Redis 8.8.0 DB 15 完成；文档记录实际版本，不将本轮结果冒充 Doris 4.1.0 或 Redis 7 验证。
