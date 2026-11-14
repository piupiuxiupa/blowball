# Delta: turn-artifacts

## MODIFIED Requirements

### Requirement: 产物版本快照
系统 SHALL 在 turn 结束时为本轮每个产物创建版本快照：将文件内容上传至 office-vers 服务（`POST /documents/{user_id}/{path}`，位于用户工作空间之外），记录其返回的 `version_id`，并在版本索引中记录 `(user_id, path, version_id, size, mime, created_at)`。同一 `path` 的新快照内容与该 path 最新版本完全一致时 SHALL 复用既有 `version_id` 而不上传（去重在本服务侧完成）。版本服务地址由 `artifact.version_service_url` 配置（由 `onlyoffice.version_service_url` 迁移而来，旧 key 在配置加载时以迁移指引拒绝）；未配置时 SHALL 降级为仅发产物事件、不携带 version_id。

#### Scenario: Snapshot created for new artifact
- **WHEN** turn 结束且产物 `reports/a.docx` 是首次产出
- **THEN** 文件内容上传至 office-vers，索引新增一条记录携带其返回的 `version_id`

#### Scenario: Overwrite produces new version
- **WHEN** 后续 turn 覆盖了 `reports/a.docx` 且内容发生变化
- **THEN** 索引为该 path 新增一条新版本记录，旧版本内容仍可读取

#### Scenario: Identical content reuses version
- **WHEN** 某 turn 触碰了文件但内容与该 path 最新版本逐字节一致
- **THEN** 该产物复用最新版本的 `version_id`，不写入新快照

#### Scenario: Version store is outside the workspace
- **WHEN** 版本快照被写入
- **THEN** 快照内容存储于 office-vers 服务（不在用户工作空间目录树内），agent 无法通过 `xizhi_*` 或 bash 沙箱读写版本库

#### Scenario: Version store unconfigured degrades gracefully
- **WHEN** `artifact.version_service_url` 未配置且 turn 产出了文件
- **THEN** artifact 事件照常发出但不携带 version_id，不产生快照
