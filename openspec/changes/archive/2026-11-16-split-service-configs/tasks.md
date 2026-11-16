# Tasks: split-service-configs

## 1. 配置层：角色感知加载与严格校验（pkg/config）

- [x] 1.1 定义 `config.Role`（`RoleAPI`/`RoleAgent`）并把 `Load(path)` 改为 `Load(path, role)`；现有调用方（boot、seed、测试）随之改造
- [x] 1.2 严格解码：`yaml.Decoder` + `KnownFields(true)` 替代 `yaml.Unmarshal` 的宽松解码；未知顶层段落/子 key 报错并指出位置（新增单测：拼错段名、拼错子 key 均拒绝）
- [x] 1.3 角色独占校验（shadow-decode，沿用残留字段拒绝套路）：api 配置拒绝 `agents`/`tools`/`mcp`/`memory`/`scheduled_runtime`/`mcp_market`/`server.agent_port`/`openai.{api_key,base_url,title_model,stream_idle_timeout}`/`messages.{max_input_tokens,queue.max_depth}`/`artifact.max_snapshot_bytes`；agent 配置拒绝 `auth`/`onlyoffice`/`server.port`；每条错误指明归属服务（新增单测覆盖矩阵双侧）
- [x] 1.4 `version_service_url` 迁移：`ArtifactConfig` 增加 `VersionServiceURL`，从 `OnlyOfficeConfig` 删除该字段；任一配置出现旧 key `onlyoffice.version_service_url` 时 fail-fast 并给出迁移指引（单测）
- [x] 1.5 更新消费方：`boot.NewArtifactService`、`apiserver.Wire` 的 `OnlyOfficeSettings` 装配改读 `cfg.Artifact.VersionServiceURL`；grep 全仓 `VersionServiceURL` 清零旧引用

## 2. boot 角色化与单体删除

- [x] 2.1 `boot.Setup` 收窄 role 合法值为 `api`/`agent`（`all` 报错）；`MCPMarket` 仅 agent 角色构造，修正 `boot.go` 里"api 也消费 MCPMarket"的过期注释
- [x] 2.2 删除 `cmd/blowball/`（main/serve/seed/serve_test）与 `pkg/handler.RegisterRoutes`；`router.go` 注释同步（union 注册退役）
- [x] 2.3 `pkg/handler/router_test.go`：union 路由集测试改为显式 `RegisterAPIRoutes` + `RegisterAgentRoutes` 断言；`role_ownership_test.go` 的分区 404 断言保持通过
- [x] 2.4 两个 `internal/run` 包改为裸运行入口（`Serve(configPath, dataDir)` 不变，确认无 role 分支残留）

## 3. CLI 扁平化

- [x] 3.1 `services/agent/cmd/blowball-agent`：去 `serve` 子命令，裸 flags 运行；保留 `version`/`help`；未知裸词非零退出（对齐 scheduler main 的形态）
- [x] 3.2 `services/apiserver/cmd/blowball-api`：裸 flags = serve；保留 `seed`/`version`/`help` 子命令；usage 文本更新
- [x] 3.3 单测：`--role` 传入两二进制均非零退出；裸运行分发正确（flag 开头走 serve、保留字走子命令）

## 4. 示例配置与部署工件

- [x] 4.1 编写 `services/apiserver/config.example.yaml`（server.port/auth/onlyoffice/mysql/redis/jwt/storage/logging/landlock/internal_rpc/scheduled_tasks/scheduled_resources/skill_market/openai 目录三键/messages.queue.enabled/artifact.version_service_url；双份字段标注"必须与 agent 服务一致"）
- [x] 4.2 编写 `services/agent/config.example.yaml`（server.agent_port/openai 全段/agents/tools/mcp/memory/messages/scheduled_runtime/mcp_market/mysql/redis/jwt/storage/logging/landlock/internal_rpc/scheduled_tasks/scheduled_resources/skill_market/artifact 全段；同上标注）
- [x] 4.3 删除根 `config.example.yaml`；两份新 example 分别以 `Load(path, RoleAPI)` / `Load(path, RoleAgent)` 实际加载通过（单测或加载冒烟）
- [x] 4.4 `deploy/compose/all-in-one.yaml`：apiserver/agent 改挂各自 example、command 去 `serve`；`internal_rpc.listen` 两服务示例改为不同端口
- [x] 4.5 检查 `deploy/apiserver/Jenkinsfile`、`deploy/agent/`、systemd/脚本中的 `serve`/`config.example.yaml` 引用并同步更新
- [x] 4.6 Makefile：移除单体 `build`/`run` 目标，`build-all` 收窄；`run-api`/`run-agent` 指向新配置文件路径

## 5. 测试与集成

- [x] 5.1 `test/integration`：引擎改为显式 `RegisterHealthz + RegisterAPIRoutes + RegisterAgentRoutes`（`registerAllRoutes` 测试助手，union 注册删除）；集成测试的配置本就是 Go 结构体直构、无文件 fixture 可拆——全量通过
- [x] 5.2 `pkg/config` 既有测试改造到 `Load(path, role)`；补角色矩阵、旧 key 迁移、双份漂移行为（jwt 不一致 → 401、目录漂移 → 400 INVALID_MODEL）的测试
- [x] 5.3 `make test`（`go test -race ./...`）与 `make lint` 全绿；四个二进制 `make build-*` 全部成功

## 6. 文档同步

- [x] 6.1 CLAUDE.md：Commands（裸运行、seed、配置文件路径）、Architecture（删单体/--role 表述、配置分离段落）、约定处同步
- [x] 6.2 AGENTS.md 与 `docs/`（scheduled-tasks.md 等提到主服务启动/配置的部分）sweep 更新
- [x] 6.3 提交并按 Conventional Commits 分批落盘；归档时同步主 specs（openspec archive 流程）
