## Why

Blowball 的关系型数据、调度状态和会话全文检索都压在 MySQL 上。会话检索使用的 ngram FULLTEXT 只能先在全部消息里匹配、再按用户过滤，线上 `GET /api/v1/sessions/search` 在数据量大时首次查询经常超过 5 秒 deadline 返回 503，第二次因为缓存已热才很快。团队同时需要 BM25 这类 MySQL 不具备的检索能力，并希望把关系数据和检索收进同一个 PostgreSQL 以降低运维组件数量。

本地评估已经证明 BM25 的检索质量优于 ngram（两个候选扩展 Recall@5 均为 0.688，ngram 为 0.563），但评估明确不覆盖主库替换本身：两个 store 包的事务、锁、幂等写入和时间语义在 PostgreSQL 上是否等价还没有证据。因此主库迁移需要一份自带决策门禁、迁移工具和回滚路径的独立变更，而不是把替换捆绑进检索评估。

## What Changes

- 新增 PostgreSQL 17 作为关系型存储后端，迁移期与 MySQL 并存。MySQL 只作过渡：生产切换稳定后由后续独立变更删除，最终数据只存入 PostgreSQL。
- 两个 store 包（`pkg/store/mysql`、`services/scheduler/internal/store`）保持单一 SQL 源码，把方言差异（upsert、命名锁、重复键判定、JSON 函数、优化器提示、全文检索）收敛到方言接口。迁移期 MySQL 的行为不变。
- 新增 PostgreSQL schema 轨道 `migrations/postgres/`：以一份对应 MySQL 当前状态（到 040 为止）的基线文件起步，之后每个新迁移在两个目录各有一份。用触发器等方式保留 `update_time` 自动更新等现有语义。
- 新增数据库后端配置：后端选择开关和 PostgreSQL 连接配置。缺省仍为 mysql，现有配置文件不改也能启动。api、agent、scheduler 三份配置必须选择同一后端。
- **BREAKING（检索匹配语义，仅 PostgreSQL 部署）**：会话内容搜索由 MySQL ngram FULLTEXT 改为 PostgreSQL 上的 BM25 扩展，同一关键词的命中集合可能与 ngram 不同。接口形状、会话级去重、按会话更新时间排序和游标分页的契约不变，仍不按相关度排序。
- 新增迁移工具和 runbook：预检、停写、导出导入、序列对齐、逐表校验、切换、回滚。正式切换前先在生产数据副本上完整演练。
- 现有依赖真实数据库的 store 测试在 MySQL 和 PostgreSQL 上各运行一遍（新增 `PG_TEST_DSN`）。
- 新增部署物料：带检索扩展的 PostgreSQL compose 服务和健康检查、Nacos 配置说明；现有文档里的 `mysql ... < migrations/mysql/NNN.sql` 命令补充 `psql` 版本。
- 阶段 0 是决策门禁：用一套独立的测试脚本，在目标服务器上以线上形态的数据和查询选定 BM25 扩展，补齐备份恢复与故障切换证据，复现搜索超时并作为 MySQL 与 PostgreSQL 的对照用例。门禁未通过时不进入实现阶段。

不在本变更范围：pgvector 与语义检索、session 日志写入 PostgreSQL、工具消息分离、删除 MySQL 后端。

## Capabilities

### New Capabilities

- `database-backend`: 关系型存储后端的选择与配置契约、迁移期两个后端的行为等价要求、进入实现前必须通过的决策门禁，以及数据迁移、切换和回滚的验收标准。

### Modified Capabilities

- `session-content-search`: 索引与匹配语义由 MySQL ngram FULLTEXT 改为 PostgreSQL 上的 BM25 扩展；owner 过滤要求在索引访问路径内完成，不得先取回其他用户的行；性能验收改为在 PostgreSQL 上以线上形态的数据执行。
- `per-service-config`: 新增数据库后端配置字段及其归属与跨服务一致要求；`mysql.dsn` 仅在后端为 mysql 时必填。

## Impact

- **代码**：`pkg/store/mysql` 与 `services/scheduler/internal/store` 的构造函数和方言差异点；`pkg/config` 与 scheduler 配置；`pkg/boot` 的存储初始化与关闭顺序；`services/apiserver/seed.go`；所有带真实数据库测试的包。HTTP 契约（`api/openapi.yaml`）和内部 gRPC 契约不变。
- **依赖**：新增 pgx v5 作为 PostgreSQL 驱动，不引入第二个 PostgreSQL 驱动。
- **运行环境**：目标服务器需要 PostgreSQL 17，并以超级用户安装检索扩展（需要修改 `shared_preload_libraries` 并重启）。扩展随阶段 0 的结论确定：pg_textsearch 需要同时安装 zhparser；pg_search 需要企业版才能保留流复制备库，社区版只能单节点。
- **数据**：一次性把 MySQL 的全部业务表迁入 PostgreSQL。数据量为百万级，预计停写窗口为分钟级；窗口内 MySQL 不接受新写入，回滚即切回原配置。
- **测试**：真实库 store 测试靠环境变量启用（未设置时跳过），仓库没有 CI 配置。双后端运行需要一次性 PostgreSQL 容器，并把启动命令和所需的检索扩展写进文档。`make test`、`make lint` 仍必须通过。
- **文档与规格**：`AGENTS.md` 的命令与架构说明、`docs/nacos-config.md`、新增迁移 runbook 与 PostgreSQL 部署说明；其他主规格中把 MySQL 作为持久化位置的规范性表述，由 `database-backend` 统一解释为所选后端，措辞清理留到删除 MySQL 的变更。
- **与 pgvector 评估的关系**：不依赖 worktree `blowball-pgvector-migration` 里的评估工具 `tools/pgvectoreval`，该 worktree 不需要合并，保持原样。阶段 0 的测试脚本放在 `scripts/search-eval/`，证据登记在本变更的 design 里，格式与之前那批评估报告不一致。
