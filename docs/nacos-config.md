# Nacos 启动配置

`blowball-api`、`blowball-agent` 和 `blowball-scheduler` 可以从 Nacos 获取各自的完整 YAML 配置。默认仍使用 `-f/--config` 文件（默认 `config.yaml`），无需修改现有部署。

**仅启动时获取一次，修改后必须重启。** 不注册 `ListenConfig`，不热更新，不合并多个 Data ID，不保存或读取最近成功快照。启用 Nacos 后，`-f` 指向的文件不参与配置读取；连接、认证、获取、空内容、解析或校验失败均阻止启动，不自动回退。配置获取和校验完成前不会初始化业务 logger、MySQL、Redis、RPC、HTTP 监听器或调度组件。

`blowball-api seed` 使用与 API 启动相同的来源和角色校验。`seed --dry-run` 保持原行为：只预览用户信息，不加载配置或连接数据库。**`officevers` 不在本阶段范围内**，继续使用原 flags/env 配置方式。

## Bootstrap 环境变量

Nacos 连接参数只来自服务进程的环境，不在业务 YAML 中增加 `nacos:` 段。

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `BLOWBALL_NACOS_ENABLED` | `false` | 显式启用 Nacos；未设置/空/`false` 使用本地文件。非空且无法解析为布尔值会失败，不视作关闭。建议只使用 `true`/`false`。 |
| `BLOWBALL_NACOS_SERVER_ADDR` | 无 | 启用时必填，单个 `host:port`，不含 scheme、路径或凭据。例如 `nacos.example.invalid:8848`；IPv6 使用 `[::1]:8848`。不接受地址列表。 |
| `BLOWBALL_NACOS_SCHEME` | `http` | 仅允许 `http` 或 `https`。生产环境建议 `https`。 |
| `BLOWBALL_NACOS_CONTEXT_PATH` | `/nacos` | 以 `/` 开头的 Nacos context path，不含 query/fragment。 |
| `BLOWBALL_NACOS_NAMESPACE_ID` | 空（public） | namespace **ID**，不是显示名称。 |
| `BLOWBALL_NACOS_GROUP` | `BLOWBALL` | 配置 group。 |
| `BLOWBALL_NACOS_DATA_ID` | 按服务决定 | 可覆盖下表默认 Data ID；分别设置各进程，不要把三个角色指向同一 YAML。 |
| `BLOWBALL_NACOS_USERNAME` | 空 | 可选的 Nacos 用户名。启用用户名/密码认证时通过部署凭据管理注入。 |
| `BLOWBALL_NACOS_PASSWORD` | 空 | 可选的 Nacos 密码；不输出到错误或日志。 |
| `BLOWBALL_NACOS_TIMEOUT` | `10s` | 官方 SDK 的获取请求超时，必须是正 Go duration，例如 `750ms`、`10s`。正的不足 1ms 数值向上取整为 1ms，不变成 SDK 默认值。 |

关闭 Nacos 时，其他 Nacos 变量不参与解析，也不创建客户端。开启时，空的可选值使用上述默认值。

| 进程 | 默认 Data ID | 校验 |
| --- | --- | --- |
| `blowball-api`、`blowball-api seed` | `blowball-api.yaml` | API 角色 YAML |
| `blowball-agent` | `blowball-agent.yaml` | Agent 角色 YAML |
| `blowball-scheduler` | `blowball-scheduler.yaml` | Scheduler 私有 YAML |

SDK 基线为 v2.3.6，根 `go.mod` 显式替换到 [`third_party/nacos-sdk-go`](../third_party/nacos-sdk-go/README.blowball.md) 的本地生命周期补丁，防止在途重连在 `CloseClient` 后复活连接。成功或失败获取结束都会取消并等待 SDK transport/worker；没有应用层监听或热更新。更新 SDK 时须保留并重跑关闭/重连回归，不能只删 replace。

SDK 的配置获取通过 Nacos v2 gRPC 完成，端口为 `SERVER_ADDR` 中端口 **+1000**（例如 8848 → 9848）。DNS、负载均衡或虚拟 IP 必须同时支持 HTTP 认证端口与该 gRPC 端口；单纯代理控制台 HTTP 不够。

`BLOWBALL_NACOS_TIMEOUT` 对应 SDK `TimeoutMs`，不是包含认证、初始 gRPC 建连和关闭的端到端墙钟时限；SDK 自己的建连尝试可能另耗时。本实现不增加应用层重试或后台获取任务。

## 启动方式

下面地址、namespace 和账号均为示例占位符，不是生产连接信息。使用部署系统的 secret/environment 注入认证变量，不把密码写进命令、镜像、Git 或业务 YAML 示例。

```bash
# POSIX shell 示例；实际服务环境中注入凭据和业务密钥。
export BLOWBALL_NACOS_ENABLED=true
export BLOWBALL_NACOS_SERVER_ADDR=nacos.example.invalid:8848
export BLOWBALL_NACOS_SCHEME=https
export BLOWBALL_NACOS_NAMESPACE_ID=example-namespace-id
export BLOWBALL_NACOS_GROUP=BLOWBALL
export BLOWBALL_NACOS_TIMEOUT=10s
# BLOWBALL_NACOS_USERNAME / BLOWBALL_NACOS_PASSWORD 由凭据管理注入。
# 未设置 BLOWBALL_NACOS_DATA_ID 时，每个二进制使用自身默认值。

./bin/blowball-api -d /var/lib/blowball
./bin/blowball-agent -d /var/lib/blowball
./bin/blowball-scheduler -d /var/lib/blowball
./bin/blowball-api seed --username example-user
```

以上是各进程的独立启动命令，不是同一终端的顺序启动脚本。API 与 Agent 保持相同数据卷/`-d`，Scheduler 数据库权限和内部 RPC 仍遵循 [scheduled-tasks.md](scheduled-tasks.md)。Docker 部署需把变量注入每个目标服务的 `environment`/受控 env 文件，systemd 则由受控 `EnvironmentFile` 注入；仅在宿主机 export 不会自动进入现有容器。

### HTTPS 与认证

- `SCHEME=https` 同时开启认证 HTTP 和配置 gRPC 的 TLS；Nacos HTTP 端口和 `+1000` gRPC 端口都必须支持 TLS。不会因 TLS 错误降级成 HTTP。
- HTTP 与 gRPC 使用系统信任根并校验服务端证书/主机名。私有 CA 需加入服务进程/容器的信任根；Unix 可用部署方管理的 `SSL_CERT_FILE`/`SSL_CERT_DIR` 或 OS CA 安装流程。不要关闭证书校验。
- 本阶段不提供 Nacos 客户端证书或独立 CA 路径的业务配置字段；不要把 `internal_rpc.tls` 当作 Nacos TLS 配置，两条链路互不关联。
- 配置用户名后，先校验一次 HTTP 登录（状态码、响应 token 和 TTL），再构造 SDK 配置客户端；SDK 初始登录复用该成功响应，不重复向服务器登录。HTTP 拒绝、超时、TLS 错误或无效认证响应均阻止获取，即使 gRPC 后端允许匿名读取也不继续。
- 认证 HTTP 禁止跟随重定向，包括同源重定向，防止 307/308 将用户名/密码重放到其他 origin 或从 HTTPS 降级到 HTTP。部署方必须提供直接可用的登录地址。
- Nacos RBAC 应只授予各服务身份读取其 namespace/group/Data ID 的权限；发布权限单独授予操作员。用户名/密码不作为 server URL 的一部分。
- SDK 原始日志被禁用，避免错误响应、token 或缓存写入失败泄漏配置内容。应用错误保留安全来源和分类（认证/授权、超时、SDK 获取错误），不携带不可信的原始响应或错误链。
- SDK 快照回退被关闭，缓存/日志目录配置为不可写入配置文件的 null-device 路径，阻断 v2.3.6 的隐式快照写入和 failover 文件读取；不生成敏感临时 YAML 文件。

## 完整 YAML 示例

每个 Data ID 存储**一份完整服务配置**，不是公共片段。完整、带全部可选功能注释的模板仍在：

- [`services/apiserver/config.example.yaml`](../services/apiserver/config.example.yaml)
- [`services/agent/config.example.yaml`](../services/agent/config.example.yaml)
- [`services/scheduler/config.example.yaml`](../services/scheduler/config.example.yaml)

以下是可以独立加载的完整最小配置。业务环境必须提供 MySQL DSN、JWT secret，Agent 还需 LLM key；Scheduler 使用现有 mTLS 文件。地址均是 `.invalid` 占位符。

### `blowball-api.yaml`

```yaml
server:
  port: 8080
auth:
  password_required: true
database:
  backend: "${DATABASE_BACKEND:mysql}"   # mysql (default) | postgres
postgres:
  dsn: "${POSTGRES_DSN:}"                 # required when database.backend=postgres
mysql:
  dsn: "${MYSQL_DSN}"                     # required when database.backend=mysql; may be kept for rollback
redis:
  addr: "${REDIS_ADDR:redis.example.invalid:6379}"
  password: "${REDIS_PASSWORD:}"
  db: 0
jwt:
  secret: "${JWT_SECRET}"
  expire: 7d
storage:
  workspace:
    backend: local
openai:
  any_output_schema: false
internal_rpc:
  enabled: false
logging:
  level: info
  format: json
  output: [stderr, file]
```

### `blowball-agent.yaml`

```yaml
server:
  agent_port: 8081
database:
  backend: "${DATABASE_BACKEND:mysql}"
postgres:
  dsn: "${POSTGRES_DSN:}"
mysql:
  dsn: "${MYSQL_DSN}"
redis:
  addr: "${REDIS_ADDR:redis.example.invalid:6379}"
  password: "${REDIS_PASSWORD:}"
  db: 0
jwt:
  secret: "${JWT_SECRET}"
  expire: 7d
storage:
  workspace:
    backend: local
# Agent-only session audit log; omitted also defaults to local.
session_logging:
  backend: local
openai:
  api_key: "${OPENAI_API_KEY}"
  base_url: "${OPENAI_BASE_URL:https://llm.example.invalid/v1}"
  # Agent-only default; nonempty model_catalog_entries.protocol takes precedence.
  protocol: chat_completions
  any_output_schema: false
agents:
  confucius:
    name: Confucius
    system_prompt: "Answer the user's request."
    tools: []
  subagent:
    name: Subagent
    system_prompt: "Complete the task supplied by the parent agent."
    tools: []
internal_rpc:
  enabled: false
logging:
  level: info
  format: json
  output: [stderr, file]
```

### `blowball-scheduler.yaml`

```yaml
database:
  backend: "${SCHEDULER_DATABASE_BACKEND:mysql}"
postgres:
  dsn: "${SCHEDULER_POSTGRES_DSN:}"
mysql:
  dsn: "${SCHEDULER_MYSQL_DSN}"
rpc:
  security_mode: mtls
  listen: ":9091"
  timeout: 5s
  tls:
    cert_file: "${SCHEDULER_TLS_CERT:/etc/blowball/tls/scheduler.crt}"
    key_file: "${SCHEDULER_TLS_KEY:/etc/blowball/tls/scheduler.key}"
    ca_file: "${SCHEDULER_TLS_CA:/etc/blowball/tls/ca.crt}"
main_service:
  api_endpoint: "${MAIN_API_RPC_ENDPOINT:api.example.invalid:9092}"
  agent_endpoint: "${MAIN_AGENT_RPC_ENDPOINT:agent.example.invalid:9093}"
  timeout: 5s
  tls:
    cert_file: "${SCHEDULER_CLIENT_TLS_CERT:/etc/blowball/tls/scheduler-client.crt}"
    key_file: "${SCHEDULER_CLIENT_TLS_KEY:/etc/blowball/tls/scheduler-client.key}"
    ca_file: "${SCHEDULER_CLIENT_TLS_CA:/etc/blowball/tls/ca.crt}"
    server_name: "${MAIN_RPC_SERVER_NAME:blowball-api}"
scheduler:
  execution_enabled: false
  poll_interval: 5s
  max_concurrent: 4
  max_run_duration: 10m
  lease_duration: 30s
  max_attempts: 3
  retry_backoff: 1s
  scan_batch: 100
  max_input_tokens: 5000
logging:
  level: info
  format: console
  output: [stdout, file]
```

Scheduler 当前对两个 main-service 连接使用同一 TLS 配置；根据现有部署证书契约设置 `server_name` 和证书 SAN，不在此变更中改变 RPC 安全装配。以上 API/Agent 示例关闭调度 RPC；启用调度时按现有模板和运行文档完整配置双方内部 RPC。

### 展开和校验

`${ENV_VAR}` / `${ENV_VAR:default}` 在**读取内容的服务进程**内展开，不是在 Nacos 发布时展开。Nacos 中的占位符可以保留，敏感值从容器/服务环境注入。未设置必需变量会导致现有业务校验失败。

复用原加载器语义：API/Agent 对“已设置为空”的变量保留空值，默认值仅用于未设置变量；Scheduler 对空值也使用 default。配置来源不会改变这一既有差异。需要必填凭据时，不设置示例默认 secret。

角色独占段、未知 key、移除字段迁移提示、默认值和必填校验对远程内容同样生效。Scheduler 现在也拒绝未知 key：以前被静默忽略的拼写错误会阻止启动，应先修正。解析错误包含来源及字段/原因，省略配置值片段（YAML 类型错误也可能回显截断密钥，因此不能原样转发）。

复合映射键的 `invalid map key` 错误同样移除完整值表示，包括未加引号的数值和布尔值。启动认证 HTTP 连接禁用 keep-alive，避免异常代理或服务端在 `Content-Length` 之外发送的 token 字节进入标准库日志；这一保护不依赖 SDK 静默日志，也不关闭进程全局日志。

### 结构化输出共享校验标志

`openai.any_output_schema` 是 API/Agent 必须一致的布尔标志，默认 `false`；实际 `agents.confucius.output_schema` 和 `agents.subagent.output_schema` 仍只放在 Agent 配置中。任一 schema 非空时，两份配置都须设为 `true`，且数据库 `model_catalog_settings.default_reasoning_effort` 必须为 `none`；该交叉条件在模型快照启动校验时失败。API 据此在保存定时任务前拒绝非 `none` effort，与 Agent 执行准入保持一致。

启用 schema 的旧部署必须补充该标志：Agent 启动会核对它是否匹配实际 schema，缺失或错误的值会使加载失败并指向 `openai.any_output_schema`。从无 schema 切换到有 schema（或反向切换）时，协调更新两份本地文件或 Data ID 并重启 API/Agent；只改变非空 schema 的内容、不改变其是否存在时，无需改变共享标志。未启用 schema 的旧配置无需新增该字段。回滚到不认识此 key 的旧二进制前，应从回滚配置中移除它。

### 会话审计日志配置

`session_logging` 是 Agent 独占配置，API 配置出现该节会拒绝加载。省略时默认 `local`；切换为 `doris` 前必须先完成 [session-audit-logging.md](session-audit-logging.md) 中的 Doris 4.1.0 建表、最小权限和 Redis 持久化准备。Nacos 只在启动时读取该节，修改后必须重启 Agent。回滚到不认识该节的旧二进制前，先从回滚 YAML 中移除 `session_logging`；Doris pending 的排空与恢复按运维文档执行。

### 数据库后端配置字段

迁移期新增的共享字段（api、agent、scheduler 三份配置同名字段，**必须一致**）：

| 字段 | 规则 |
| --- | --- |
| `database.backend` | `mysql`（缺省，可省略整段）或 `postgres`；其他值加载失败并指出该字段 |
| `postgres.dsn` | `database.backend=postgres` 时必填；省略 backend 或设为 mysql 时不要求 |
| `mysql.dsn` | `database.backend=mysql` 时必填（沿用旧校验）；设为 postgres 时可省略，也可保留用于回滚 |

三个服务各自加载自己的 YAML，系统不做运行时跨文件校验；切换或回滚时只改这三份
配置的 `database.backend` 并重启服务。PostgreSQL 连接参数、镜像和已知行为差异见
[postgres-backend.md](postgres-backend.md)，切换流程见
[mysql-to-postgres-migration.md](mysql-to-postgres-migration.md)。

## 发布、重启与回滚

1. **准备受控回滚文件。** 为三个服务保存已验证的本地 YAML 版本，限制权限；不要提交真实配置或密钥。将同一完整 YAML 发布到角色专属 Data ID，保留进程环境占位符。
2. **核对共享字段。** API/Agent 的 MySQL、Redis、JWT、workspace backend、`openai.any_output_schema`、调度连接/安全契约、资源限制和 skill-market 配置需要协调。模型目录/默认项不在 Data ID 中，通过 MySQL 维护；详见 [model-catalog.md](model-catalog.md)。Nacos 不提供跨 Data ID 原子发布，本程序也不读取其他服务的 Data ID 做一致性检查。
3. **注入 bootstrap 和业务环境。** 核对 namespace ID、group、默认/覆盖 Data ID、HTTPS 信任根、HTTP 与 gRPC 端口，以及认证身份的读权限。保留 `-f` 仅作为人工切回本地模式时的路径。
4. **协调重启。** 先发布所有受影响 Data ID，再按部署计划 drain/重启对应服务。更改共享 JWT/数据库时必须协调 API 和 Agent，避免暂时的 401 或不同数据面。模型目录修改通过 SQL 完成，并重启所有 API/Agent 副本取得新启动快照；不要误以为发布 Nacos 会热更新模型。Scheduler 重启使用原 drain/lease 流程，不重放未知执行。
5. **核对启动来源。** API/Agent 的 `runtime layout.config`、Scheduler 的 `scheduler starting.config`、非 dry-run seed 的 stderr 显示 `nacos:<namespace>/<group>/<data_id>`，public 显示 `nacos:public/...`。不打印业务 YAML 或认证字段。
6. **验收。** 检查健康、登录与 Agent JWT、模型目录/发送、MySQL/Redis 访问及 Scheduler RPC。需要验收 seed 时使用受控测试账号；它会写数据库，`--dry-run` 不证明配置加载。修改 Nacos 后确认旧进程不变化，再重启取得新版本。
7. **回滚二选一。** 恢复 Nacos 的上一份完整 YAML 并重启；或显式设置 `BLOWBALL_NACOS_ENABLED=false`（也可移除该变量），再以原 `-f /etc/blowball/<service>.yaml` 重启。恢复本地模式不是 Nacos 故障时的自动行为。

模型目录使用独立 MySQL schema 和启动快照，迁移、Redis TTL=-1 检查、滚动重启与旧二进制/旧配置回滚见 [model-catalog.md](model-catalog.md)。Nacos 故障只阻断 Nacos 模式的新启动/配置加载命令；已经启动的进程不依赖后续 Nacos 可用性，本地文件模式保持独立。
