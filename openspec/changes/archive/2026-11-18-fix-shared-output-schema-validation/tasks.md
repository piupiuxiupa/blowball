## 1. 回归与实现

- [x] 1.1 先补充本地/Nacos 解析和 API/Agent 模型准入一致性测试，观察共享信息缺失与镜像不匹配的失败。
- [x] 1.2 添加共享布尔标志与 Agent 实际 schema 判定，保留角色边界和已有校验诊断。
- [x] 1.3 将共享标志纳入模型选择，并恢复 API 默认 effort 与任务保存冲突校验。

## 2. 配置与契约

- [x] 2.1 更新两份服务模板、共享字段约定和 Nacos/本地迁移说明。
- [x] 2.2 同步 per-service-config 主规格和 delta specs，明确无需跨文件读取或新 RPC。

## 3. 验证

- [x] 3.1 完成相关包及服务的 race 回归、全量 make test 和 vet。
- [x] 3.2 校验 OpenSpec，检查 diff 与提交范围，不包含既有 Makefile 修改或构建产物。
