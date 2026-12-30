# MySQL → PostgreSQL 迁移 Runbook

本 runbook 覆盖把 Blowball 的关系型存储从 MySQL 8.0 一次性迁到 PostgreSQL 17
（`pg_search` 社区版 + `pg_search` BIDEX 投影索引，见 design D6）的完整步骤。
正式切换前必须先在生产数据副本上完整演练一次并记录每一步耗时（任务 7.9/8.1）。

## 前置条件

- 使用 `deploy/postgres/Dockerfile.pg_search` 构建的镜像
  （`blowball-postgres:pg17-pg-search-0.26.5`，版本见 `deploy/postgres/VERSIONS.md`），
  并确保 `shared_preload_libraries = 'pg_search'`。
- 数据库已启用 `citext`、`vector`、`pg_search` 扩展，字符集 UTF-8，时区 UTC。
- 工具：`mysql`、`psql`、`python3`、`pg_dump`/`pg_basebackup`（备份与恢复时）。
- api、agent、scheduler 三份配置最终必须选择同一个 `database.backend`，并指向同一个
  PostgreSQL 数据库。

### 一次性本地 PostgreSQL 容器

```bash
docker build -f deploy/postgres/Dockerfile.pg_search \
  -t blowball-postgres:pg17-pg-search-0.26.5 .
docker run -d --name blowball-pg \
  -e POSTGRES_PASSWORD=change-me -e POSTGRES_DB=blowball \
  -p 5432:5432 blowball-postgres:pg17-pg-search-0.26.5
```

## 1. 预检（MySQL）

```bash
MYSQL_HOST=127.0.0.1 MYSQL_PORT=3306 MYSQL_USER=root MYSQL_PASSWORD=... \
MYSQL_DATABASE=blowball scripts/mysql-to-pg/precheck.sh
```

脚本输出各表行数、服务器时区/排序规则，并检查：

- 无符号列超出 PostgreSQL 有符号范围的值（失败即退出非零）
- 零日期（`0000-00-00...`）
- 文本列中的 NUL 字节

任一项失败或存在非零计数时，先修正数据再继续。确认 `api`、`agent`、`scheduler`
配置中的时区/DNS `loc` 读到的时间一致。

## 2. 停止写入

依次停止 `blowball-api`、`blowball-agent`、`blowball-scheduler` 三个服务，确认
MySQL 不再接受业务写入（窗口内不接受任何新写入）。记录停写时间作为回滚边界。

## 3. 在 PostgreSQL 上建 schema

全新空 PostgreSQL 库用一份完整 bootstrap SQL 初始化（包含 040 基线、041/042
检索结构、043/044 及所有表、触发器和 BM25 索引）：

```bash
export PGHOST=127.0.0.1 PGPORT=5432 PGUSER=postgres PGPASSWORD=... PGDATABASE=blowball PGTZ=UTC
psql -X -q -v ON_ERROR_STOP=1 -f migrations/bootstrap/postgres.sql
# 等价校验路径：按文件名顺序应用增量轨道
# for f in migrations/postgres/*.sql; do psql -X -q -v ON_ERROR_STOP=1 -f "$f"; done
```

MySQL 全新空库同样用 `mysql ... < migrations/bootstrap/mysql.sql` 一次初始化；
已有数据库不使用 bootstrap，继续按编号增量升级（MySQL 编号迁移位于
`migrations/mysql/`，PostgreSQL 只应用 `migrations/postgres/` 中新增的同编号文件，
不重跑 040 基线）。schema 由
`migrations/postgres/`/bootstrap 快照定义，导入工具不建表也不改 schema。

## 4. 导出与导入数据

```bash
# MySQL 导出（manifest 记录列/主键/表顺序；顺序为 users、sessions、scheduled_sessions 后其余表）
MYSQL_HOST=127.0.0.1 MYSQL_PORT=3306 MYSQL_USER=root MYSQL_PASSWORD=... \
MYSQL_DATABASE=blowball scripts/mysql-to-pg/export.py /tmp/blowball-export

# PostgreSQL 导入（不含 schema 变更）
export PGHOST=127.0.0.1 PGPORT=5432 PGUSER=postgres PGPASSWORD=... PGDATABASE=blowball PGTZ=UTC
scripts/mysql-to-pg/import.py /tmp/blowball-export
```

导入顺序由 manifest 保证：先 `users`、`sessions`、`scheduled_sessions`，再导入其余表。
导入完成后由 post-import 脚本补齐序列、`ANALYZE`、并重建批量导入后的 BM25 索引：

```bash
scripts/mysql-to-pg/post_import.sh
```

## 5. 校验（任一不一致阻止切换）

```bash
export PGHOST=127.0.0.1 PGPORT=5432 PGUSER=postgres PGPASSWORD=... PGDATABASE=blowball PGTZ=UTC
MYSQL_HOST=127.0.0.1 MYSQL_PORT=3306 MYSQL_USER=root MYSQL_PASSWORD=... \
MYSQL_DATABASE=blowball scripts/mysql-to-pg/verify.py
```

校验逐表行数、按主键排序的 SHA-256 校验和、每个 identity 序列当前值
不小于最大 ID、所有外键无孤儿行；任一项不一致脚本以非零状态退出，此时**不要**
修改 Nacos 配置。

同时验证检索可用：以数据量最大的用户在 PostgreSQL 上执行一次常见词搜索
（窗口约 5 秒），并执行 `SELECT count(*) FROM messages` 与序列检查。

## 6. 切换

1. 在 Nacos 中把 api、agent、scheduler 三份配置的 `database.backend` 改为
   `postgres`，并确认三份配置的 `postgres.dsn` 指向同一数据库（`mysql` 段可保留
   以便回滚）。
2. 按 **scheduler → agent → api** 的顺序启动服务。
3. 验证：抽样检查会话列表、消息分页、`GET /api/v1/sessions/search`（含数据量最大
   用户的常见词查询）、一次定时任务执行；确认启动日志无数据库错误。

## 7. 回滚

- **停写窗口内**：服务已停且 MySQL 没有新写入，直接把三份配置的
  `database.backend` 改回 `mysql` 并重启服务即可，无数据丢失。
- **观察期内**：PostgreSQL 已产生新写入且不会反向同步到 MySQL。回滚前必须先停止
  服务，并由负责人确认这些新写入**可以丢弃**（或已人工导出）；否则不得回滚。
- **观察期长度**：默认 **7 天**；必须在正式切换前由发布负责人确认并写入变更记录。
  观察期结束时记录检索延迟/错误率，并建立后续"删除 MySQL 后端"变更。

## 备份与恢复

PG 为 `pg_search` 社区版单节点部署（备库不可用）。备份使用逻辑备份
`pg_dump -Fc`（RPO=0 于停写窗口；恢复实测见
`openspec/changes/migrate-store-to-postgres/evidence/phase0-ops/`），或停写后
`pg_basebackup` 物理备份。社区版不得依赖流复制备库提供读服务。