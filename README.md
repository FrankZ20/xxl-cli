# xxl-cli

轻量、零外部依赖的 **XXL-Job 命令行工具**：支持多环境 Profile 管理、执行器与任务查询、新建/修改/启停/删除任务、手动触发并实时轮询执行结果（`--watch`）、故障日志诊断与自动升级。

编译产物为单个静态二进制文件，使用者无需安装 Go。兼容 XXL-Job **2.2 / 2.3 OpenAPI** 与 **2.4.x 控制台会话模式**。

## 一键安装

### macOS / Linux

```bash
curl -fsSL https://raw.githubusercontent.com/FrankZ20/xxl-cli/main/install.sh | sh
```

脚本默认直连 GitHub 下载二进制压缩包，若国内办公网下载大文件超时会自动回退加速镜像，并**强制核对官方 `api.github.com` 返回的 SHA256 摘要**。

若 `raw.githubusercontent.com` 也无法访问，可通过加速镜像拉取安装脚本（注意：经第三方镜像拉取脚本本身需信任该镜像源）：

```bash
curl -fsSL https://ghfast.top/https://raw.githubusercontent.com/FrankZ20/xxl-cli/main/install.sh | sh
```

### Windows PowerShell

```powershell
irm https://raw.githubusercontent.com/FrankZ20/xxl-cli/main/install.ps1 | iex
```

若 `raw.githubusercontent.com` 无法访问（经第三方镜像拉取脚本本身需信任该镜像源）：

```powershell
irm https://ghfast.top/https://raw.githubusercontent.com/FrankZ20/xxl-cli/main/install.ps1 | iex
```

安装完成后验证与日后升级：

```bash
xxl version
xxl self-update
```

## 安装 AI Agent Skill（Claude Code / Codex / Cursor / Antigravity）

仓库内置了配套的 [`skills/xxl-cli/SKILL.md`](skills/xxl-cli/SKILL.md)，让 AI Coding Agent 能自动规范地查询执行器、排查任务报错日志、触发 `--watch` 验证并遵守生产环境写保护规则。

使用 `skills` CLI 一键全局安装：

```bash
npx skills add FrankZ20/xxl-cli -g
```

或无 Node.js 环境下直接拉取安装到 `~/.agents/skills/xxl-cli`（并软链至 Claude Code / Codex）：

```bash
mkdir -p ~/.agents/skills/xxl-cli ~/.claude/skills ~/.codex/skills
curl -fsSL https://raw.githubusercontent.com/FrankZ20/xxl-cli/main/skills/xxl-cli/SKILL.md -o ~/.agents/skills/xxl-cli/SKILL.md
ln -sfn ~/.agents/skills/xxl-cli ~/.claude/skills/xxl-cli
ln -sfn ~/.agents/skills/xxl-cli ~/.codex/skills/xxl-cli
```

## 快速开始：配置环境与登录

交互式初始化环境并登录（适配 XXL-Job 2.4.x 控制台会话及所有需要登录的调度中心）：

```bash
xxl config login
```

按提示依次输入：
1. **profile 名称**（例如 `dev`、`beta`、`prod`）
2. **调度中心地址**（含上下文路径，如 `https://xxl.example.com/xxl-job-admin`）
3. **登录账号**
4. **登录密码**（终端隐藏回显）
5. **默认任务负责人（author）**（每个环境独立配置，`xxl job create` 未传 `--author` 时自动填充；配置多个环境时会自动带出已有环境的负责人供回车确认）

也可以通过参数结合交互密码一步到位：

```bash
xxl config login --name beta --addr https://xxl-beta.example.com/xxl-job-admin --username zhangsan --author 张三
```

### 凭据安全与过期自动续期（Auto Renew）

- 本机配置文件 `config.json`（权限 `0600`）**默认只存用户名、默认负责人与会话 Cookie，不落盘明文密码**。
- 登录校验成功后，密码默认存入**系统原生凭据库**：
  - **macOS**：系统钥匙串（Keychain）
  - **Windows**：Windows 凭据管理器（Credential Manager）
  - **Linux**：`secret-tool`（libsecret）；无桌面服务器可配合 `--password-env XXL_PASS` 或 `--save-password`
- 日常执行命令直接复用缓存 Cookie；**当检测到会话过期（`302 -> /toLogin` 或返回登录页 HTML）时，CLI 会自动从系统凭据库或环境变量取出密码，静默调用 `/login` 续期并写回新 Cookie，无缝重试当前命令**。
- 若个别环境接入了外部网关 SSO 无法直接提交账号密码，可追加 `--browser` 走本地临时代理网页登录。

### OpenAPI Token 模式（2.2 / 2.3）

若调度中心对 `/api/jobinfo/*` 开放了 `XXL-JOB-ACCESS-TOKEN` 鉴权，可使用 `config init` 初始化（交互终端下同样会提示配置该环境的默认 `author`；注意 `config init --password` 为明文写入 `0600` 配置文件，若使用账号密码登录更推荐使用 `xxl config login` 存系统凭据库）：

```bash
xxl config init --name dev --addr http://127.0.0.1:8080/xxl-job-admin --token-env XXL_DEV_TOKEN
```

常用环境变量覆盖：`XXL_ADDR`、`XXL_TOKEN`、`XXL_CONFIG`、`XXL_UPDATE_BASE`、`XXL_GITHUB_REPO`、`XXL_GITHUB_MIRROR`、`XXL_GITHUB_TOKEN`。

管理多环境：

```bash
xxl config show           # 查看所有环境（token/cookie/password 自动脱敏）
xxl config use beta       # 切换默认环境
xxl config path           # 查看配置文件路径
```

## 常用命令

所有查询与触发命令均支持 `--server <profile>` 临时指定环境，以及 `--json` 输出结构化 JSON 供脚本或 AI Agent 调用。

```bash
# 1. 查看执行器分组（id / appname / 标题 / 注册方式）
xxl group list [--keyword 订单] [--limit 50] [--json]

# 2. 查询任务列表与单任务详情
xxl job list [--group 2] [--status all|running|stopped] [--keyword 对账] [--handler demoJobHandler] [--author 张三] [--json]
xxl job get --id 7 [--json]

# 3. 新建、修改、启停与删除任务（未传 --author 时自动取当前环境配置的 author）
xxl job create --group 2 --desc "每日对账任务" --cron "0 0 2 * * ?" --handler reconcileJobHandler [--param '{}'] [--author 张三]
xxl job update --id 7 --cron "0 0/10 * * * ?" [--desc "..."] [--handler "..."] [--param "..."]
xxl job start --id 7
xxl job stop --id 7
xxl job rm --id 7 --yes

# 4. 手动触发任务（加 --watch 实时轮询直到执行结束并直接输出成功/失败原因）
xxl job trigger --id 7 [--param '{"date":"2026-01-01"}'] --watch [--watch-timeout 10m]

# 5. 查看执行日志与故障诊断（自动区分“调度失败”与“执行失败”并给出排查建议）
xxl log list --job 7 [--status all|success|fail|running] [--since 24h] [--limit 20] [--verbose] [--json]

# 6. 检查更新与自升级（直连超时自动尝试加速镜像并校验官方 SHA256）
xxl self-update --check
xxl self-update [--version v0.1.0] [--mirror https://ghfast.top] [--yes]
```

### 退出码规范

| 退出码 | 含义 |
| --- | --- |
| `0` | 执行成功 |
| `1` | 请求或调用失败 |
| `2` | 命令行参数错误 |
| `10` | 任务调度失败（如执行器未注册、网络不通、token 不匹配） |
| `11` | 任务执行失败（执行器运行过程中抛出异常） |

## 版本差异速查

| XXL-Job 版本 | 管理接口路径 | 推荐配置方式 |
| --- | --- | --- |
| `2.2 / 2.3` | `/api/jobinfo/*`、`/api/joblog/*`（OpenAPI） | `xxl config init`（`mode` 留空）或 `xxl config login`（`console` 模式） |
| `2.4.x` | `/jobinfo/*`、`/joblog/*`（仅控制台会话，`/api` 仅保留执行器注册与回调） | `xxl config login`（自动设置 `mode: "console"`） |

## 从源码构建与发版

仅构建与发版机器需要 Go 1.22+：

```bash
# 本地编译
go build -o bin/xxl .

# 运行测试
go test ./...

# 交叉编译全平台归档包到 dist/
VERSION=v0.1.0 ./release.sh

# 推送 tag 触发 GitHub Actions 自动构建并发布 GitHub Release
git tag v0.1.0
git push origin v0.1.0
```
