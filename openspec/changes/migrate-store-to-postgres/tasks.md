## 1. 阶段 0 准备

- [x] 1.1 不合并 worktree `blowball-pgvector-migration`，本变更不使用其中的评估工具 `tools/pgvectoreval`；把 `/private/tmp` 里最终那几组评估报告拷贝到持久位置，并在本变更的 design 里登记路径。
- [x] 1.2 在 `scripts/search-eval/` 下搭阶段 0 的测试脚本，分 `postgres/` 和 `mysql/` 两个子目录，各自放建表、造数据、检索语句和计时脚本；计时区分冷缓存（见 design 对冷缓存的定义）与暖缓存，并保存 `EXPLAIN ANALYZE`。
- [x] 1.3 目标服务器是 Linux。按 design D11 写 `deploy/postgres/Dockerfile`（以官方 `postgres:17` 为基础加装 pg_textsearch、zhparser、citext），另做一份装 pg_search 的对照镜像；本地和目标服务器都用这两个镜像，记录全部版本号。

## 2. 阶段 0：检索扩展的线上形态测试

- [x] 2.1 写 PostgreSQL 侧的建表和检索脚本：表结构对应 `sessions` 和 `messages`，同时实现"检索投影表"与"`messages` 加 `user_id`"两种候选；pg_textsearch 和 pg_search 各有一条检索语句，语义与 store 的检索一致（会话去重、按会话更新时间排序、游标分页）。
- [x] 2.2 写造数据脚本，用固定 seed 生成百万级、用户数据量偏斜的数据；查询集覆盖中文、英文、代码标识符、常见词，以及数据量最大的用户。MySQL 侧用同一份分布生成同等数据量。
- [x] 2.3 在目标服务器上分别用 pg_textsearch 和 pg_search 运行，记录冷缓存（数据库重启并清空操作系统页缓存后的首次查询，见 design 对冷缓存的定义）与暖缓存的 p50、p95、p99、执行计划、索引构建时间、索引体积和消息写入吞吐的变化。
- [x] 2.4 按暖态 p95 不超过 50 ms、p99 不超过 200 ms、冷缓存下首次查询不超过 1 秒这三个目标判定，选定扩展，并确定检索实现采用投影表还是给 `messages` 加 `user_id`。
- [x] 2.5 把扩展结论和证据路径回写到 design.md 的 D6，并补上冷缓存首次查询的结论。

## 3. 阶段 0：运维证据、超时复现与等价性清单

- [x] 3.1 在目标服务器上验证 pg_dump 逻辑备份和 pg_basebackup 物理备份的恢复，记录 RPO、RTO，确认恢复后行数一致且检索可用。
- [x] 3.2 验证检索扩展和 zhparser 的安装与升级路径（含 `ALTER EXTENSION ... UPDATE`），记录步骤和耗时。
- [x] 3.3 用流复制备库验证故障切换，并记录所选扩展能否在备库上执行检索；pg_search 社区版把"备库不可用"记为已确认的结论。
- [x] 3.4 用 `scripts/search-eval/mysql/` 的脚本，在 MySQL 8.0 上以同等数据量复现 `GET /api/v1/sessions/search` 首次查询超时，记录冷态和暖态的耗时与 `EXPLAIN ANALYZE`，确认或推翻"先全库匹配再按用户过滤造成 I/O"的推断。
- [x] 3.5 在临时分支上写出 PG 基线 schema 的初稿，用它试跑现有 store 测试，产出"PostgreSQL 上失败点"清单，并归类到 design D5 的各项。
- [x] 3.6 把备份恢复、扩展升级和故障切换的证据（命令、耗时、日志位置）登记到本变更的 design；`evaluate-pgvector-migration` 的任务 5.2 和 5.3 不在本变更范围内。
- [x] 3.7 阶段 0 评审：第 2、3 组的证据齐全并已回写 design 之后，才开始第 5 组。

## 4. 阶段 1：方言接缝（只接 MySQL，可与第 2、3 组并行）

- [x] 4.1 新增 `pkg/store/dialect`：后端枚举、方言接口和 MySQL 实现，接口先覆盖占位符、优化器提示、命名锁和重复键判定。
- [x] 4.2 在 `pkg/store/mysql` 引入数据库句柄和事务句柄的执行包装（方法名与签名同 sqlx），调用点的文字不变；为"MySQL 后端原样透传"补单元测试。
- [x] 4.3 把 4 处 `USE INDEX` 和 2 处 `STRAIGHT_JOIN` 改为经方言生成，并用测试断言 MySQL 上生成的 SQL 与改前逐字节相同。
- [x] 4.4 把 3 处 `GET_LOCK` / `RELEASE_LOCK` 和 2 处错误号 1062 判定改为经方言；scheduler 的 store 同样接入方言。
- [x] 4.5 把约 13 处 upsert、4 处 `LastInsertId` 和 6 处 `JSON_*` 改为经方言或改写成两个后端都能跑的写法；逐处记录冲突列。
- [x] 4.6 逐个过一遍 26 处 `RowsAffected`，标注是否依赖"实际改变的行数"这一语义并产出清单；依赖的改写为不依赖影响行数的判断。
- [x] 4.7 把 `message.go` 里按首个 ID 推算多行插入 ID 的写法改为逐个取回 ID。
- [x] 4.8 过一遍 16 个未显式指定隔离级别的事务和 1 个显式 REPEATABLE READ 的事务，逐个记录对隔离级别和锁定读的依赖。
- [x] 4.9 回归：`make test`、`make lint` 通过；`MYSQL_TEST_DSN` 下的真实库测试全部通过。

## 5. 阶段 2：PostgreSQL schema 轨道

- [x] 5.1 编写 `migrations/postgres/040_baseline.sql`：按 design D4 的类型映射转换全部 38 张表及其索引、唯一约束和外键，约束名与 MySQL 保持一致。
- [x] 5.2 为带 `ON UPDATE CURRENT_TIMESTAMP` 的表创建触发器（共用一个触发器函数），并用测试验证"值未变化不更新、显式赋值不覆盖"。
- [x] 5.3 `users.username` 使用 `citext`，并验证登录和唯一约束在大小写不同的输入下行为不变。
- [x] 5.4 新增 schema 对照测试：把 MySQL 轨道和 PG 轨道分别应用到最新，逐表比较列、可空性、默认值、索引、唯一约束和外键。
- [x] 5.5 按任务 2.4 的结论实现检索所需的表结构（投影表，或 `messages.user_id` 及其索引），放进 PG 轨道在基线之后的迁移文件。

## 6. 阶段 2：PostgreSQL 方言与检索

- [x] 6.1 实现 PostgreSQL 方言：构造函数接受后端并用 pgx 打开连接；命名锁用 64 位键和独占连接上的 `lock_timeout`（取到后复位）；重复键按 SQLSTATE 23505 和约束名判定；自增主键用 `RETURNING id`；补齐 JSON 等价表达式。
- [x] 6.2 实现检索语句：使用任务 2.4 选定的扩展，用户条件参与索引访问，SQL 整条由方言提供。
- [x] 6.3 配置：新增 `database.backend`（缺省 mysql）和 `postgres.dsn` 及其校验；更新 api、agent、scheduler 三份 example 模板和 scheduler 的配置模块；补配置解析的单元测试。
- [x] 6.4 `pkg/boot`、`seed` 子命令和 scheduler 的 `main.go` 按配置选择后端，并保持原有的关闭顺序。
- [x] 6.5 测试基建：新增 `PG_TEST_DSN`；测试启动时把 PG 迁移轨道应用到一次性数据库；14 个带手写 DDL 的测试文件在 setup 和 cleanup 里按后端分支；`lockTestSchema` 经方言加锁。
- [x] 6.6 在 PG 上跑通全部真实库 store 测试；为任务 4.6 和 4.8 清单里的每一项补对照用例，在两个后端上跑同一份断言。
- [x] 6.7 在真实 PG 上实跑并发不变量：scheduler 的 claim、执行回执、附件配额锁、会话转换的唯一约束。
- [x] 6.8 大小写与时间：ID 列在 API 边界规范成小写；补一个对照测试，用同一批行比较两个后端读出的时刻和排序结果。
- [x] 6.9 回归：`make test`、`make lint` 通过；`MYSQL_TEST_DSN` 和 `PG_TEST_DSN` 下的真实库测试各自全部通过。

## 7. 阶段 3：迁移工具与部署物料

- [x] 7.1 在 `scripts/mysql-to-pg/` 写预检脚本：各表行数、时区与排序规则、超出有符号范围的值、零日期和 NUL 字节。
- [x] 7.2 写导出与导入脚本：schema 只由 PG 轨道生成，工具只导数据；按先 `users`、`sessions` 后其余表的顺序导入。
- [x] 7.3 写导入后脚本：对齐自增序列、`ANALYZE`、创建 BM25 索引。
- [x] 7.4 写校验脚本：逐表行数、按主键排序的校验和、序列当前值不小于最大 ID、外键完整；任一项不一致以非零状态退出。
- [x] 7.5 写 runbook `docs/mysql-to-postgres-migration.md`：预检、停写、导数据、校验、切换、验证、回滚，写明观察期长度和观察期内回滚的前提。
- [x] 7.6 写 `docs/postgres-backend.md`：扩展安装与版本、配置字段、与 MySQL 的已知行为差异、备份恢复方式（选 pg_search 时写明单节点约束）。
- [x] 7.7 部署物料：`deploy/postgres/Dockerfile` 与对应的 PostgreSQL compose 服务、健康检查；`docs/nacos-config.md` 增加新字段；现有文档里 9 处应用 MySQL 迁移的命令补充对应的 `psql` 命令；在 compose 里确认 MySQL 的初始化只挂载 `migrations/mysql/`，不会执行 `migrations/postgres/` 或 `migrations/bootstrap/` 下的文件。
- [x] 7.8 更新 `AGENTS.md`：环境要求、启动命令、一次性 PG 容器的启动步骤，以及迁移期内改动 store 必须在两个后端上运行真实库测试。
- [ ] 7.9 在生产数据副本上完整演练一次，记录每一步的耗时并据此确定停写窗口长度；根据演练结果确定导入工具（pgloader 或 CSV 加 `COPY`）并回写 design D10。

## 8. 阶段 4：切换与观察

- [ ] 8.1 切换前核对：观察期长度已确定、回滚负责人已确认、校验脚本在演练副本上通过。
- [ ] 8.2 在停写窗口内执行 runbook：停服务、预检、建 schema、导数据、导入后处理、校验、修改 Nacos 配置，再按 scheduler、agent、api 的顺序启动。
- [ ] 8.3 验证：抽样检查会话列表、消息分页、检索（含数据量最大的用户用常见词发起的检索）和一次定时任务执行。
- [ ] 8.4 观察期内记录检索延迟和错误率；结束时把观察结果写入 design，并建立"删除 MySQL 后端"的后续变更。

## 9. 规格与文档同步

- [x] 9.1 按 delta 更新主规格：`session-content-search`、`per-service-config`，新增 `database-backend`。
- [x] 9.2 审查其他主规格里把 MySQL 作为持久化位置的规范性表述，列出清单交给"删除 MySQL 后端"的变更处理。
- [x] 9.3 运行 `openspec validate --all --strict --no-interactive` 和 `git diff --check`，核对文档里的本地引用和命令。
