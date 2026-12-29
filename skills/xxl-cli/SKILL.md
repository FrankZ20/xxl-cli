---
name: xxl-cli
description: Use when querying, configuring or triggering XXL-Job tasks through the `xxl` CLI — 查任务、看执行记录和失败原因、触发任务、新建/修改/启停/删除任务、查执行器分组、配置调度中心 profile 或登录会话。Trigger for XXL-Job、xxl-job-admin、调度中心、执行器、joblog、cron 任务排查。
---

# xxl-cli

通过本机 `xxl` CLI 管理与排查 XXL-Job 任务，避免手写 `curl` 拼接控制台接口。

## 常用入口

```bash
xxl version
xxl config show           # 查看所有环境 profile（凭证自动掩码）
xxl group list            # 查看执行器分组
```

## 登录与环境初始化

```bash
xxl config login --name dev --addr https://xxl.example.com/xxl-job-admin
```

- 终端交互输入账号、无回显密码与该环境的默认任务负责人（`author`）。
- 密码默认存入系统凭据库（macOS Keychain / Windows 凭据管理器 / Linux `secret-tool`），`config.json`（`0600`）只存会话 Cookie；执行命令遇到会话过期时会自动续期并重试。

## 查询与排查

```bash
# 查执行器（不同环境的 group id 不同，切换环境后必须重查）
xxl group list --server <profile> [--keyword 关键词] [--json]

# 查任务列表与详情
xxl job list --server <profile> [--group <id>] [--keyword 关键词] [--status running|stopped] [--json]
xxl job get --server <profile> --id <jobId> [--json]

# 查执行记录与失败堆栈（区分调度失败 triggerMsg 与执行失败 handleMsg）
xxl log list --server <profile> --job <jobId> [--status fail] [--since 24h] [--verbose] [--json]
```

## 触发与写操作

```bash
# 触发任务（务必加 --watch 等待本次执行结果；退出码 10=调度失败，11=执行失败）
xxl job trigger --server <profile> --id <jobId> [--param '{}'] --watch

# 新建 / 修改 / 启停 / 删除
xxl job create --server <profile> --group <groupId> --desc "任务描述" --cron "0 0/5 * * * ?" --handler xxxJobHandler [--param '{}']
xxl job update --server <profile> --id <jobId> --cron "0 0/10 * * * ?"
xxl job start|stop --server <profile> --id <jobId>
xxl job rm --server <profile> --id <jobId> --yes
```

注意：
- **生产环境默认只读**：对生产环境执行任何 `trigger / create / update / start / stop / rm` 前，必须先向用户确认目标环境与任务 ID。
- 修改运行中任务的 `cron` 后，需 `stop` 再 `start` 使新调度周期生效。
