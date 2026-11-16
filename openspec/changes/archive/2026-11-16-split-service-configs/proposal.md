# Proposal: split-service-configs

## Why

api 与 agent 两个角色今天仍是"同一进程装配的两份路由"：共用一个 `config.yaml`（22 个段落全量解析、角色无关校验）、一个 `boot.Runtime`、一个数据平面。操作员无法为单个服务裁剪配置，写错段名会被静默忽略，`server.port`/`server.agent_port`、`onlyoffice` 等对方段落混在同一文件里互相干扰。既然单体（`--role all`）已无部署价值，应把它退役，让每个服务像 `blowball-scheduler` 一样：自己的配置文件只含自己真正用到的段落，服务间协作维持现有共享数据平面（方案 A，无新增 api↔agent RPC）。

## What Changes

- **BREAKING** 删除开发单体 `cmd/blowball`（`serve --role all|api|agent` 与单体 `seed`），`--role` 概念整体退役；`pkg/handler.RegisterRoutes`（union 注册）随之删除。部署只保留 `blowball-api` / `blowball-agent` / `blowball-scheduler` / `officevers` 四个独立服务。
- **BREAKING** 配置文件按服务拆分：`services/apiserver/config.example.yaml` 与 `services/agent/config.example.yaml`（对齐 scheduler 先例），根 `config.example.yaml` 删除。每个文件只含该服务的段落。
- **BREAKING** `config.Load` 变为角色感知：未知 key 严格拒绝（yaml `KnownFields`）；角色独占校验——api 配置出现 `agents:`/`tools:`/`mcp:`/`memory:` 等对方段落即报错，agent 配置出现 `auth:`/`onlyoffice:` 同理；`server.port` 只许出现在 api 配置、`server.agent_port` 只许出现在 agent 配置。
- **BREAKING** CLI 扁平化（对齐 `blowball-scheduler` 裸跑先例）：`blowball-agent -f <cfg> -d <dir>` 直接运行，无 `serve` 子命令；`blowball-api` 裸跑即 serve，保留 `seed` 子命令（用户管理是 api 职责）与 `version`/`help`。
- **BREAKING** `onlyoffice.version_service_url` 迁移到 `artifact.version_service_url`（agent 的产物快照与 api 的版本内容/版本视图端点都读它；`artifact:` 块已存在，零新增段落）。旧 key 按惯例 fail-fast 并带迁移指引。迁移后 agent 配置完全不含 `onlyoffice:` 块。
- `boot.Setup` 角色化构造：`MCPMarket` 仅在 agent 角色构造（api 分区无引用，`boot.go` 的"api 也用"注释已过期）；api 角色的 `openai.api_key` 宽免逻辑保持。
- 双份必一致字段（`mysql`/`redis`/`jwt.secret`/`storage`/`openai.models` 目录等）在两份 example 中显式标注"必须与另一服务一致"。
- 集成测试 fixture 拆成 api/agent 两份配置，测试引擎显式 `RegisterAPIRoutes` + `RegisterAgentRoutes`（替代 union 注册），真实跑到两套角色校验。
- 同步 Makefile（移除单体 `build`/`run` 目标）、`deploy/compose/all-in-one.yaml`（挂载两份配置、command 去掉 `serve`）、`deploy/apiserver/Jenkinsfile`、CLAUDE.md / AGENTS.md。

## Capabilities

### New Capabilities
- `per-service-config`: 每服务独立配置文件的 schema、角色独占段落表、严格未知 key 拒绝、双份必一致字段契约、example 文件位置。

### Modified Capabilities
- `service-roles`: "Process role selection"（`--role all|api|agent`）退役，改为 standalone 二进制角色钉死 + 裸跑 CLI 形态；"all 角色注册全部路由 / all 角色单监听"场景删除；seed 仅存于 `blowball-api`。
- `monorepo-service-topology`: "Development monolith retained" 需求整体移除（单体及其行为一致性场景不再成立）。
- `service-deployment`: all-in-one compose 挂载/启动命令改为两份 per-service 配置与裸跑命令。
- `office-file-editing`: 历史版本只读配置需求中的 `onlyoffice.version_service_url` 引用改为 `artifact.version_service_url`。
- `turn-artifacts`: 版本快照需求中的版本库地址配置键同步改名。

## Impact

- **代码**：`pkg/config`（Load 签名、角色校验、严格解码）、`pkg/boot`（Setup/Runtime 角色化）、`pkg/handler/router.go`（删 RegisterRoutes）、`cmd/blowball/`（整目录删除）、`services/apiserver/` 与 `services/agent/`（cmd 扁平化、`internal/run` 适配、新 example 配置）、`pkg/boot/boot.go` 的 artifact 装配改读新键。
- **配置**：操作员现有单文件 `config.yaml` 必须拆成两份（迁移 = 按段落归属切分 + 改 `version_service_url`）；未知 key 从静默忽略变为启动失败。
- **部署**：compose/Jenkinsfile/systemd 引用的命令行与配置路径变更；同机部署时 api 与 agent 的 `internal_rpc.listen` 从共用 `:9092` 默认值变为各配各的（顺带修掉潜在端口冲突）。
- **文档**：CLAUDE.md、AGENTS.md、`docs/`、受影响的 openspec specs。
- **不改动**：api↔agent 之间不新增任何 RPC（维持共享 MySQL/Redis/FS 数据平面）；路由分区、SSE 契约、openapi.yaml 均不变。
