---
name: xxl-cli
description: Use when querying, configuring or triggering XXL-Job tasks through the `xxl` CLI — 查任务、看执行记录和失败原因、触发任务、新建/修改/启停/删除任务、查执行器分组、配置调度中心 profile 或登录会话。Trigger for XXL-Job、xxl-job-admin、调度中心、执行器、joblog、cron 任务排查与定时任务操作。
---

# xxl-cli

所有 XXL-Job 查询、排查、触发与配置操作统一通过 `xxl` CLI 执行，不要手写 `curl` 拼接 `/api` 或控制台接口。

## 入口与环境确认

```bash
xxl version
xxl config show           # 查看本机已配置的所有环境 profile（token/cookie/password 已自动掩码）
xxl group list            # 查看当前默认环境的执行器分组
```

- 操作前先跑 `xxl config show` 确认本机现有的环境 profile 名称与对应的调度中心地址。
- 不带 `--server` 时使用 `current` 指向的默认环境（可用 `xxl config use <profile>` 切换）。
- **引号规则**：若 profile 名称或参数值包含 `&`、空格等特殊字符，命令行中一律加引号，例如：
  ```bash
  xxl job list --server 'proj-a&b-beta'
  ```

## 登录与过期自动续期（2.4.x 必须）

XXL-Job 2.4.x 的管理接口只有控制台会话，没有任务级 OpenAPI（`/api` 仅保留执行器注册和回调）。通过命令行输入账号、无回显密码及环境默认负责人完成初始化与登录：

```bash
xxl config login
# 依次输入：
# 1. profile 名称（如 dev / beta / prod）
# 2. 调度中心地址（含上下文路径，如 https://xxl.example.com/xxl-job-admin）
# 3. 登录账号
# 4. 登录密码（终端无回显）
# 5. 默认任务负责人（author，新建任务未传 --author 时自动填充）
```

- **凭据安全存储**：本机 `config.json`（权限 `0600`）默认只存 `username`、`author` 和会话 `cookie`，**不落盘明文密码**；密码存入系统原生凭据库（macOS Keychain / Windows 凭据管理器 / Linux `secret-tool`）。
- **过期自动 Renew**：执行任何命令遇到会话过期（`302 -> /toLogin`）时，CLI 会自动从系统凭据库（或 `--password-env` 指定的环境变量）取出密码，静默调用 `/login` 续期并写回新 Cookie，无缝重试当前命令。
- 同一调度中心多账号：建两个不同名字、相同地址的 profile 分别登录即可。
- 若个别环境挂了外部网关 SSO 无法直接提交账号密码，可加 `--browser` 走本地临时代理网页登录。

## 查执行器

```bash
xxl group list --server <profile>                 # 输出 id / appname / 标题 / 注册方式
xxl group list --server <profile> --keyword 订单 --json
```

选执行器的方法：

1. 当多个业务模块共用同一个 `xxl-job-admin` 实例时，依靠 `group` 区分模块；标题通常对应模块名，可直接按 `--keyword` 过滤。
2. 不确定归属哪个执行器时，先按任务名反查：`xxl job list --server <profile> --keyword 发票`，输出每条都会带 `group=id(标题)`。
3. **`group id` 在每个环境各不相同**：在 `prod` 操作前必须在 `prod` 上重新执行 `xxl group list` 核对真实 `group id`，严禁直接套用 `dev`/`beta` 的 id。

## 查任务

```bash
xxl job list --server <profile>                              # 默认 100 条，带执行器标题
xxl job list --server <profile> --group 43 --limit 50
xxl job list --server <profile> --keyword 定时 --status running
xxl job list --server <profile> --handler demoJobHandler
xxl job get --server <profile> --id 626                      # 查看单任务完整配置
xxl job list --server <profile> --json                       # 结构化 JSON 输出（供脚本/Agent 使用）
```

## 查执行记录和失败原因

```bash
xxl log list --server <profile> --job 626 --status fail --since 24h
xxl log list --server <profile> --job 626 --limit 20
xxl log list --server <profile> --job 626 --verbose          # 输出完整 handleMsg 与异常堆栈
```

输出会自动区分两类失败：

- **调度失败**（`triggerMsg`）：执行器不在线、地址为空、token 不匹配。此时不会产生 `handleCode`。
- **执行失败**（`handleMsg`）：任务在执行器侧跑起来了但抛出异常，可看到异常首行和堆栈。

常见报错对应含义：
- `执行器地址为空` / `no available address` → 执行器未注册或已下线，检查执行器进程与注册配置。
- `connect timed out` / `Connection refused` → 调度中心连不到执行器，检查执行器端口、防火墙或容器网络。
- `access token` 错误 → 调度中心与执行器配置的 `accessToken` 不一致。

## 触发任务

```bash
xxl job trigger --server <profile> --id 626 --watch
xxl job trigger --server <profile> --id 626 --param '{"date":"2026-01-01"}' --watch --watch-timeout 5m
```

- `--watch` 会轮询本次触发产生的新日志直到执行结束，直接给出成功/失败结论与原因。**不加 `--watch` 只代表调度请求被接受，不代表任务执行成功。**
- 退出码：`0` 成功、`1` 调用失败、`2` 参数错误、`10` 调度失败、`11` 执行失败。

## 写操作（生产环境须先确认）

```bash
xxl job create --server <profile> --group 43 --desc "任务描述" --cron "0 0/5 * * * ?" --handler xxxJobHandler [--param '{}'] [--author 负责人]
xxl job update --server <profile> --id 626 --cron "0 0/10 * * * ?"
xxl job start|stop --server <profile> --id 626
xxl job rm --server <profile> --id 626 --yes                 # 不带 --yes 直接退出 2
```

规则：

- **生产环境（`prod`）默认只读**。执行任何 `create / update / start / stop / rm / trigger` 前，必须先向用户确认，并明确指出目标环境 profile 与任务 `id`。
- `job create` 未显式传 `--author` 时，自动取该环境在 `config login` / `config init` 时配置的默认负责人 `author`（其次取登录 `username`）。
- 新建任务默认处于**停止**状态，确认无误后需显式执行 `xxl job start --id <id>`。
- 修改运行中任务的 `cron` 后，需要 `stop` 再 `start` 让新调度周期生效（CLI 会给出提示）。
- `rm` 会连带删除该任务的历史执行日志与 GLUE 记录，仅在用户明确确认后加 `--yes` 执行。

## 版本差异

| XXL-Job 版本 | 管理接口路径 | profile 配置方式 |
|---|---|---|
| `2.2 / 2.3` | `/api/jobinfo/*`、`/api/joblog/*` + `accessToken` | `xxl config init`（不设 `mode`）或 `xxl config login`（`console` 模式） |
| `2.4.x` | 控制台 `/jobinfo/*`、`/joblog/*` + 登录会话 | `xxl config login`（自动设 `mode: "console"`） |

注意：2.4.x 的 `/api/*` 只接受 `callback`、`registry`、`registryRemove`；访问 `/api/jobinfo` 会因路径不存在落到 `/error` 并被权限拦截器 `302` 重定向到 `/toLogin`——不要把这种 `302` 误判成“该 OpenAPI 路径可用只是需要登录”，2.4.x 必须走 `mode: "console"`。

## 常见坑

- profile 名或参数值含 `&`、空格时务必加引号，否则会被 shell 截断。
- `XXL_ADDR` / `XXL_TOKEN` 环境变量优先级高于配置文件，会覆盖所有 `--server`；排查连接异常时先确认当前 shell 未被环境变量污染。
- `job update` 为增量更新，只覆盖命令行显式传入的字段，未传字段保持原值。
- 升级 CLI：`xxl self-update --check`；非交互环境升级必须加 `--yes`。
