## 1. 数据库与模型目录

- [x] 1.1 新增 `migrations/037_model_catalog_entry_connections.sql`，为 `model_catalog_entries` 添加 `base_url VARCHAR(2048) NOT NULL DEFAULT ''` 和 `api_key VARCHAR(512) NOT NULL DEFAULT ''`，不新增索引或破坏性 down migration；通过 migration 内容检查确认既有行默认使用普通连接。
- [x] 1.2 扩展 `modelcatalog.Entry`、MySQL 条目 row/SELECT/映射和 `NewSnapshot`：连接字段使用 `json:"-"`，两个值去首尾空白后保存，成对为空/非空分别表示普通/专属连接，半配置返回包含条目名和缺失维度但不包含字段值的校验错误。
- [x] 1.3 更新 `pkg/modelcatalog`、`pkg/store/mysql` 和 `pkg/boot` 测试，覆盖完整连接的一致读取与规范化、既有空值行为、两种半配置、纯空白、错误脱敏、校验失败不发布 Redis，以及连接只随重启后的新内存快照更新。

## 2. 集中式客户端路由

- [x] 2.1 让 `agent.NewClientResolver` 显式接收启动 `modelcatalog.Snapshot`，在 resolver 内建立仅以 `Entry.Name` 为键、仅含完整专属连接的私有只读映射；更新 `services/agent/agent.go` 装配和受签名变化影响的测试，不改变 Selection、ModelOverride、LLMRequest 或 scheduled snapshot。
- [x] 2.2 将 `StreamChat` 的解析改为 `resolve(ctx, req.Model)`：命中专属连接时复制全局 `OpenAIConfig`，同时覆盖 BaseURL/APIKey，通过现有 factory 与 raw sink 构造客户端并在用户 token 查询前返回；未命中时原样保留用户 token、全局 fallback 和错误语义，并保留 stream idle timeout。
- [x] 2.3 扩展 `pkg/agent/client_resolver_test.go` 的优先级矩阵：专属模型在有/无用户 token、无用户身份、token store 报错时均使用自己的 URL/key 且不读取 token；普通模型在有/无 token 和 token store 报错时保持原行为；两个模型互不串连接，display 不作为键，factory 能观察最终配置且 sink/timeout 不丢失。
- [x] 2.4 增加使用两个独立测试网关的 Agent 集成测试，验证专属模型实际请求 Host/Base URL、Authorization 和 wire model 均来自条目，而普通模型仍使用全局 URL 与用户 token；让专属网关返回认证/权限/瞬时错误，验证现有错误与 retry 通道始终留在同一连接，不回退用户或全局凭据。

## 3. 全调用点与保密回归

- [x] 3.1 更新共享客户端调用链测试，验证根/子 Agent 使用所选模型的专属连接，标题、compaction、vision、webfetch、scheduled 和格式修正分别按自己的 `LLMRequest.Model` 路由；覆盖目录内 title_model 命中专属连接、目录外 title_model 保持普通规则。
- [x] 3.2 扩展 Redis 模型快照与 `/api/v1/models` 测试，在条目 URL/key 中放入唯一敏感哨兵，断言完整 Redis JSON 和 HTTP 响应既不包含字段名也不包含值，同时保持既有公开模型字段、排序、默认项和无 TTL 行为。
- [x] 3.3 扩展启动/请求日志与 LLM raw capture 回归测试，验证专属模型成功、网关错误和 retry 路径均不出现模型 key、Authorization header 或完整 OpenAIConfig，并确认现有请求/响应捕获和启动日志仍正常工作。

## 4. 文档与最终验证

- [x] 4.1 更新 `docs/model-catalog.md`、`docs/model-catalog.example.sql`、`CLAUDE.md` 和 `AGENTS.md` 的相关模型目录说明：记录新列、成对校验、优先级矩阵、全调用点规则、目录外 title_model 边界、明文凭据保护、migration/协调重启及非破坏性回滚；不修改 OpenAPI 或引入前端步骤。
- [x] 4.2 运行相关包定向测试后执行 `make test`、`make lint` 和 `openspec validate add-per-model-connections --strict`，确认全部通过；检查最终 diff 只包含本变更所需的实现、测试、migration、规格和文档，不包含真实凭据或无关改动。
