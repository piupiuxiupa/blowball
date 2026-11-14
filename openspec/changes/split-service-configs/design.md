# Design: split-service-configs

## Context

api/agent 角色今天共用一份全量 `config.yaml`（`pkg/config.Load(path)` 角色无关、未知顶层 key 静默忽略）、一个 `boot.Runtime` 装配、以及开发单体 `cmd/blowball`（`serve --role all|api|agent`）。探索阶段已确认的事实：

- **api 与 agent 之间没有任何直接调用**：所有协作都经共享 MySQL/Redis/文件系统数据平面（api 读 agent 写的 run claim/queue key；双方读写同一 DB 与卷）。因此配置分离不需要新增 api↔agent RPC（方案 A）。
- `blowball-scheduler` 已是"独立配置文件 + 裸跑 CLI + gRPC 通信"的完整先例（`services/scheduler/config.yaml`，compose 里 `["-f", ...]` 无子命令）。
- `boot.go` 声称 api 角色也消费 `MCPMarket`，但 `apiserver.Wire` 无任何引用——注释过期，`mcp_market` 实为 agent-only。
- `onlyoffice.version_service_url` 是 office-vers 服务地址，被 api（版本内容/版本视图端点）与 agent（turn-artifacts 快照）共用，却住在 api-only 的 `onlyoffice:` 块里。
- api 与 agent 共用 `internal_rpc.listen: ":9092"` 默认值，同机部署会撞端口。

## Goals / Non-Goals

**Goals:**

- 每个服务一份只含自己真正用到的配置；未知 key 与对方段落 fail-fast。
- 删除单体与 `--role` 概念；standalone 二进制 CLI 扁平化（对齐 scheduler 先例）。
- `version_service_url` 迁到 `artifact:` 块，agent 配置完全不含 `onlyoffice:`。
- 操作员有明确的单文件→双文件迁移路径。

**Non-Goals:**

- 不新增任何 api↔agent RPC；共享数据平面（MySQL schema、Redis key 约定、共享卷）保持为两服务间的契约。
- 不拆分 `Config` 结构体、不拆 `pkg/boot.Runtime`（保持"wiring 层切分、package 层共享"的仓库哲学）。
- 不做配置热更新/合并机制；不做跨文件一致性运行时校验。

## Decisions

### D1. 拓扑维持双入口（方案 A），无新增 RPC

前端继续直接访问 api:8080（CRUD）与 agent:8081（SSE）。api↔agent 的"接口"仍是共享数据平面，由同一仓库同版本发布保证兼容。备选（api 单入口 + SSE-over-gRPC 桥）被否决：收益（单一公网面）不抵 SSE 桥接复杂度，且与本变更目标正交，可作为后续独立 change。

### D2. 删除单体，`--role` 退役；`boot.Setup` 保留 role 参数

- 删除 `cmd/blowball/`、`pkg/handler.RegisterRoutes`（union 注册）、Makefile 的 `build`/`run` 单体目标。
- `boot.Setup(configPath, dataRoot, role)` 保留 role 入参（合法值仅 `api`/`agent`），继续驱动：角色日志文件名、api 角色的 `openai.api_key` 宽免、以及新增的按角色构造（`MCPMarket` 仅 agent）。
- 集成测试引擎改为显式 `RegisterAPIRoutes` + `RegisterAgentRoutes` 两段注册（替代 `RegisterRoutes`），一台引擎双分区，行为与今天等价。

### D3. 配置模型：单一 union 结构体 + 角色感知加载层

保留 `pkg/config` 的 union `Config` 结构体（跨角色共享代码按仓库布局归 `pkg/`；monolith 已删，但两服务的装配包 `apiserver.Wire`/`agentserver.Wire` 都吃同一个 `Runtime.Cfg`）。新增加载层：

```
config.Load(path, role)   // role: config.RoleAPI | config.RoleAgent
  1) 既有 ${VAR} 展开 + 凭证保护展开
  2) yaml.Decoder + KnownFields(true) 严格解码 —— 未知 key 一律报错（修掉今天静默忽略的洞）
  3) 角色独占校验（下表）—— 合法 schema 但不属于本角色的 key/段落报错
  4) 既有全量校验（目录、引用、残留 key 拒绝等）不变
```

备选（拆成 `APIConfig`/`AgentConfig` 两个结构体）被否决：校验逻辑复制必漂移，且迫使 `boot.Runtime` 携带两种类型。

**角色归属矩阵**（子 key 级；空 = 整段）：

| 段落 | api | agent | 备注 |
|---|---|---|---|
| `server.port` / `server.agent_port` | ✅ / ❌ | ❌ / ✅ | 对方端口 key 出现即报错（防"设了没人监听"） |
| `auth` | ✅ | ❌ | agent 不服务 `/auth/login` |
| `onlyoffice` | ✅ 全段 | ❌ | 版本库地址迁走后 agent 完全不需要 |
| `openai` | `models` `default_model` `default_reasoning_effort` | 全段（含 `api_key`/`base_url`/`title_model`/`stream_idle_timeout`） | api 的 `/models` 与任务默认模型只读目录；目录两份**必须一致** |
| `messages` | 仅 `queue.enabled` | 全段（`max_input_tokens`、queue 准入） | api 只用它开关列表标记 |
| `agents` `tools` `mcp` `memory` `scheduled_runtime` `mcp_market` | ❌ | ✅ | 纯 agent |
| `scheduled_tasks` | ✅（解析性遗留） | ✅（解析性遗留） | `enabled: true` 双方都 fail-fast（现状） |
| `scheduled_resources` `internal_rpc` `skill_market` | ✅ | ✅ | 完整双份 |
| `artifact` | 仅 `version_service_url` | 全段 | api 的版本内容/视图端点要读它 |
| `mysql` `redis` `jwt` `storage` `landlock` `logging` | ✅ | ✅ | 双份必一致（`logging`/`landlock` 值可各自独立） |

子 key 级排除用既有的 shadow-decode 机制实现（与残留字段拒绝同套路）。

**双份必一致契约**：`mysql`/`redis`/`jwt.secret`/`storage`/`openai.models` 在两份 example 中显式标注"必须与另一服务一致"。不做运行时跨文件校验（单服务加载时看不见对方文件）；漂移的失败模式都是显性的——jwt 漂移 → 对端 401；目录漂移 → 发送时 400 INVALID_MODEL；DB 漂移 → 读写互不可见，立即暴露。

### D4. `onlyoffice.version_service_url` → `artifact.version_service_url`

`artifact:` 块已存在且语义贴合（历史版本视图端点看的就是 artifact 版本），零新增段落。旧 key（出现在任一角色的 `onlyoffice:` 内）fail-fast 并带迁移指引，沿用 `openai.model` 类残留 key 的报错模式。备选（新开顶层 `officevers:` 块）被否决：单 key 不值得新段落。

### D5. CLI 扁平化（对齐 `blowball-scheduler`）

```
blowball-agent [-f config] [-d dir]        # 裸跑 = serve；version/help 保留
blowball-api  [-f config] [-d dir]         # 裸跑 = serve
blowball-api  seed [flags]                 # 子命令保留（用户管理是 api 职责）
blowball-api  version | help
```

分发规则：首参为保留字（`seed`/`version`/`help`/`-h`）走子命令，否则全部视作 flag 交给 serve 路径；未知裸词报错退出（保持今天对未知子命令的非零退出语义）。`--role` flag 不复存在，传入即 flag 解析失败。compose 与 systemd 的 command 行同步去掉 `serve`。

### D6. `boot.Setup` 按角色构造

`MCPMarket` 仅在 agent 角色构造（api 侧确认无引用）；`Market`（skill_market）双角色维持（api 的 `/skills` 端点需要）；ResourceSvc/Guard/SchedulerClient 双角色维持（api 的任务资源端点 + ControlService 需要）。

### D7. example 配置位置

`services/apiserver/config.example.yaml`、`services/agent/config.example.yaml`（对齐 `services/scheduler/config.example.yaml` 先例）；根 `config.example.yaml` 删除。`deploy/compose/all-in-one.yaml` 改挂两份。

## Risks / Trade-offs

- [操作员迁移成本：单文件拆两份 + 改 key] → 迁移 = 按矩阵切段落 + `version_service_url` 改名；两文件可从旧文件机械导出。旧 key/多余段落全部 fail-fast，宁可启动失败不可静默漏配。
- [`openai.models` 双份漂移] → example 显式标注必一致；漂移在发送时以 400 INVALID_MODEL 显性暴露。根治（api 经 gRPC 向 agent 取目录）留给未来的单入口方案。
- [`KnownFields` 严格化把今天被容忍的杂 key 变成启动失败] → 这正是本变更的意图之一；错误信息指向具体 key，属一次性迁移成本。
- [删除 `RegisterRoutes` 波及集成测试与 `role_ownership_test`] → 测试改为显式双分区注册；分区 404 断言语义不变。
- [`boot.Runtime` 仍是 union 结构] → 有意为之（见 Non-Goals）；角色构造差异全部收敛在 `Setup` 内，不扩散。

## Migration Plan

1. 按矩阵把现有 `config.yaml` 拆成 api/agent 两份（`mysql`/`redis`/`jwt`/`storage`/`openai.models` 等双份照抄；`onlyoffice.version_service_url` 改名为 `artifact.version_service_url`）。
2. 部署侧更新：compose/系统单元的 command 去掉 `serve`、挂载路径改各服务目录下的配置文件；同机部署时给 api/agent 配不同的 `internal_rpc.listen`。
3. 滚动重启两服务（无 DB schema 变更、无数据迁移；顺序无关——两者本就互不调用）。
4. 回滚：换回旧二进制 + 旧单文件配置即可，无状态残留。

## Open Questions

无——探索阶段已定案：方案 A、删单体、CLI 扁平化、key 迁入 `artifact:`、example 放 `services/*/`。
