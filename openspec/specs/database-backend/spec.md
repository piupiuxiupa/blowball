# database-backend Specification

## Purpose

定义关系型存储后端（MySQL 过渡、PostgreSQL 目标）的选择与迁移期契约、PostgreSQL schema 轨道、进入实现前的决策门禁，以及数据迁移、停写切换和回滚的验收标准。

## Requirements

### Requirement: 后端选择与整体切换

系统 SHALL 支持以 `mysql` 或 `postgres` 作为关系型存储后端。`mysql` 是迁移期后端；生产切换到 PostgreSQL 并结束观察期后，SHALL 由独立变更删除。api、agent、scheduler 三个服务共用同一个数据库，部署文档 SHALL 写明三份配置必须选择同一后端，不得混用。

#### Scenario: 部署文档禁止混用后端

- **WHEN** 检查部署文档和三个服务的 example 模板
- **THEN** 文档写明 `database.backend` 与 `postgres` 段必须在三份配置里保持一致，并说明混用会让定时任务的会话与主服务的会话落在不同存储
### Requirement: 迁移期两个后端行为等价

迁移期内两个 store 包 SHALL 保持单一 SQL 源码，后端差异 SHALL 只存在于方言接口的实现里，覆盖 upsert、命名锁、重复键判定、取回自增主键、JSON 函数、优化器提示、全文检索和占位符。除 `session-content-search` 规格明确列出的检索差异外，两个后端 SHALL 对上层提供相同的方法、相同的返回约定（缺失记录返回 `(nil, nil)`）和相同的可观察行为。

仓库中依赖真实数据库的 store 测试 SHALL 能在任一后端上运行。迁移期内改动 store 时，这些测试 SHALL 在两个后端上都通过。

#### Scenario: 同一套测试在两个后端上通过

- **WHEN** 分别设置 MySQL 和 PostgreSQL 的测试连接串运行 store 测试
- **THEN** 同一组测试在两个后端上全部通过，断言不因后端而改写

#### Scenario: 值未变化的更新得到相同结论

- **WHEN** 一条更新语句匹配到行，但写入的值与原值相同
- **THEN** 调用方据返回值得出的结论在两个后端上一致，即使两个后端报告的影响行数不同

#### Scenario: 取回自增主键在两个后端上一致

- **WHEN** 调用方在插入一行或多行后读取新行的自增主键
- **THEN** 两个后端返回的 ID 都对应实际插入的行，不依赖 ID 连续的假设
### Requirement: PostgreSQL schema 轨道

`migrations/mysql/` SHALL 保存 MySQL 编号增量迁移；`migrations/postgres/` SHALL 以一份基线文件对应 MySQL 迁移到 040 为止的状态；此后每个新迁移 SHALL 在 `migrations/mysql/` 与 `migrations/postgres/` 各有一份且编号相同。把该目录的全部文件应用到空的 PostgreSQL 17 数据库 SHALL 成功，并得到与 MySQL 轨道逐表一致的列、可空性、默认值、唯一约束、外键和索引。

`update_time` 的自动更新规则 SHALL 与 MySQL 一致：只有行的其他列确实发生变化才更新，语句显式赋值时不覆盖。

#### Scenario: 空库应用 schema 轨道

- **WHEN** 在空的 PostgreSQL 17 数据库上按顺序应用 `migrations/postgres/` 的全部文件
- **THEN** 全部执行成功，逐表对照 MySQL 轨道没有差异

#### Scenario: 未变化的更新不触碰更新时间

- **WHEN** 一条更新语句把某行的列写成与原值相同
- **THEN** 该行的 `update_time` 保持不变，与 MySQL 上的行为一致

#### Scenario: 新迁移两轨同编号

- **WHEN** 新增编号为 041 的迁移
- **THEN** `migrations/mysql/041_*.sql` 与 `migrations/postgres/041_*.sql` 同时存在

### Requirement: One-shot schema initialization for each database backend

系统 SHALL 为 MySQL 和 PostgreSQL 分别提供一份可在空数据库上一次性执行的完整 schema 初始化 SQL。每份文件 SHALL 与该后端当前有序增量迁移所得 schema 一致；增量迁移 SHALL 保留，用于升级既有数据库。

#### Scenario: Initialize an empty MySQL database

- **WHEN** 运维在空 MySQL 数据库上执行 MySQL 完整初始化文件
- **THEN** 数据库得到当前 MySQL 迁移轨道定义的完整 schema，无需再逐个执行迁移文件

#### Scenario: Initialize an empty PostgreSQL database

- **WHEN** 运维在空 PostgreSQL 数据库上执行 PostgreSQL 完整初始化文件
- **THEN** 数据库得到当前 PostgreSQL 迁移轨道定义的完整 schema，无需再逐个执行迁移文件

#### Scenario: Keep existing database upgrades incremental

- **WHEN** 运维升级一个已初始化的数据库
- **THEN** 继续按该后端的增量迁移流程升级，不把完整初始化文件作为既有数据库的升级脚本

#### Scenario: Detect bootstrap snapshot drift

- **WHEN** 任一后端增加或修改增量 schema 迁移
- **THEN** 对应完整初始化文件同步更新，并由 schema 对照验证其与迁移轨道最终结果一致

### Requirement: 进入实现前的决策门禁

PostgreSQL 方言、schema 轨道和检索实现开始之前，SHALL 在目标服务器上取得并记录四类证据：检索扩展的线上形态测试、备份恢复与扩展升级与故障切换的验证、搜索超时在 MySQL 8.0 上的复现、以及用基线 schema 试跑 store 测试得到的失败清单。

检索扩展 SHALL 按预先声明的延迟目标选定：暖态 p95 不超过 50 ms、p99 不超过 200 ms，冷缓存下的首次查询不超过 1 秒。测试数据 SHALL 采用线上形态（会话与消息的关联、百万级消息、用户数据量偏斜），冷缓存 SHALL 指数据库重启且操作系统页缓存清空后的状态，其首次查询 SHALL 单独计时并记录。选定的扩展和证据位置 SHALL 回写到本变更的 design。

#### Scenario: 证据缺失时不进入实现

- **WHEN** 目标服务器上的检索测试或运维验证尚未完成
- **THEN** 不开始 PostgreSQL 方言、schema 轨道和检索实现的编码

#### Scenario: 默认候选不达标时更换扩展

- **WHEN** pg_textsearch 在线上形态测试中未达到延迟目标
- **THEN** 采用 pg_search，并在部署文档中写明社区版没有流复制备库，以及这对备份恢复的影响

#### Scenario: 冷缓存首次查询超过目标不算通过

- **WHEN** 某个扩展在冷缓存下、数据量最大的用户用常见词发起的首次检索超过 1 秒
- **THEN** 该扩展未通过门禁，不能以暖态延迟达标为由选用它
### Requirement: 数据迁移的校验

数据迁移 SHALL 先在生产数据副本上完整演练一次，并记录每一步的耗时。迁移工具 SHALL 包含预检、导出、导入、序列对齐和校验五类脚本。切换之前 SHALL 同时满足：逐表行数一致、逐表按主键排序的校验和一致、自增序列的当前值不小于该表的最大 ID、外键完整。任一项不满足 SHALL 阻止切换。

#### Scenario: 校验不一致阻止切换

- **WHEN** 任一张表的行数或校验和在两边不一致
- **THEN** 校验脚本以非零状态退出，runbook 规定此时不修改配置

#### Scenario: 演练先于正式切换

- **WHEN** 还没有在生产数据副本上完成一次全流程演练
- **THEN** 不安排正式切换窗口
### Requirement: 停写窗口内的切换与回滚

正式切换 SHALL 在停写窗口内进行：api、agent、scheduler 全部停止，MySQL 不接受新写入，不采用双写或增量同步。切换 SHALL 只通过修改三份配置的 `database.backend` 并重启服务完成。

窗口内的回滚 SHALL 只需把 `database.backend` 改回 `mysql` 并重启，不需要反向同步。观察期长度 SHALL 在切换前确定并写入 runbook；观察期内 PostgreSQL 上产生的新写入不会回到 MySQL，runbook SHALL 写明此时回滚的前提。

#### Scenario: 窗口内回滚

- **WHEN** 切换后的验证失败且仍处于停写窗口
- **THEN** 把配置改回 `mysql` 并重启后，服务在 MySQL 上恢复，没有数据丢失

#### Scenario: 观察期内的回滚有前提

- **WHEN** 观察期内 PostgreSQL 已经产生新写入，此时决定回滚
- **THEN** runbook 要求先停止服务并确认这些写入可以丢弃，否则不得回滚
### Requirement: 部署物料与运行文档

仓库 SHALL 提供带所选检索扩展的 PostgreSQL 部署方式与健康检查、Nacos 配置中新增字段的说明、迁移 runbook（预检、停写、导数据、校验、切换、验证、回滚），以及现有文档中每一条应用 MySQL 迁移的命令所对应的 PostgreSQL 版本。`AGENTS.md` SHALL 写明迁移期内改动 store 必须在两个后端上运行真实库测试，并给出启动一次性数据库的命令。

#### Scenario: 文档命令可以照抄执行

- **WHEN** 按 runbook 在目标服务器上从空库执行到切换
- **THEN** 每一步命令都能照抄执行，不需要临场编写 SQL

#### Scenario: 双后端测试的运行方式有据可查

- **WHEN** 贡献者在迁移期内修改 store
- **THEN** 可以按 `AGENTS.md` 的说明启动一次性数据库，并在两个后端上运行真实库测试
