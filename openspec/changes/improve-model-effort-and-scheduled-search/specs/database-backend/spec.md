# Spec Delta

## ADDED Requirements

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
