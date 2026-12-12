<div align="center">

<img src="web/public/icon-192.png" width="76" height="76" alt="remote-agent 图标">

# remote-agent

**跑在自己电脑上的编程 Agent，在手机上随时接力。**

通过网页、Android 或 iOS，远程操作本机 `tmux` 里的 **Claude Code**、**Codex** 与 **Antigravity**。<br>原生 CLI 会话，全程端到端加密，支持一键自部署。

[60 秒试用](#在公共中继上试用) · [自己部署](#自己部署) · [工作原理](#工作原理) · [方案对比](#和其他方案的区别) · [常见问题](#常见问题) · [参考手册](docs/reference.zh-CN.md) · [English](README.md)

[![最新版本](https://img.shields.io/github/v/release/Lewin671/remote-agent?label=release&color=1d1d1f)](https://github.com/Lewin671/remote-agent/releases/latest) [![许可证：AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-0066cc)](LICENSE) [![下载 Android APK](https://img.shields.io/badge/Android-下载_APK-248a3d?logo=android&logoColor=white)](https://github.com/Lewin671/remote-agent/releases/latest) [![美区 App Store](https://img.shields.io/badge/App_Store-iOS_预览版-0066cc?logo=apple&logoColor=white)](https://apps.apple.com/us/app/remote-agent/id6831608344)

<br>

<img src="docs/assets/keynote.zh-CN.webp" width="920" alt="产品演示：在 Mac 或 Linux 电脑的 tmux 里运行原生 Claude Code、Codex 或 Antigravity；权限请求经端到端加密中继送达手机，点一下允许即可继续运行测试；随时一键切到自动适配手机宽度的实时 tmux 终端；支持通知栏快捷审批、100 MiB 文件互传与定时巡检。">

</div>

---

## 为什么做 remote-agent？

在工位上开一个重构任务，起身出门，在地铁上点一下「允许」放行 `go test`，回到电脑前直接用键盘接着干——**始终是同一个会话**。

| 原生 CLI，而非 API 套壳 | 专为手机打磨的交互 | 零知识端到端加密 |
|---|---|---|
| 在本机 `tmux` 中原样启动 [Claude Code](https://github.com/anthropics/claude-code)、[Codex CLI](https://github.com/openai/codex) 和 Antigravity（`agy`），完整保留现有套餐登录态、Hooks、MCP 工具与本地开发环境。 | 手机上既能看排版清爽的对话、Diff、底部审批卡、100 MiB 文件卡与定时结果收件箱，也能点一下切回那块真实的 `tmux` 终端屏幕。 | 所有内容离开设备前已完成加密。中继服务器只存储与转发密文，无需公网 IP、无需端口映射，也不用配 VPN。 |

## 在公共中继上试用

自建服务之前，可以先用维护者提供的公共中继，约 1 分钟即可跑通。

### 1. 在手机或浏览器上创建账户

任选一个客户端创建账户，并**离线妥善保存只显示一次的恢复码**：

- **网页端（PWA，支持 iPhone 与桌面）：** [remote-agent.top](https://remote-agent.top) *（iPhone Safari 点「分享 › 添加到主屏幕」即可开启网页推送）*
- **Android（8.0+）：** 在 [最新 Release](https://github.com/Lewin671/remote-agent/releases/latest) 的 **Assets** 中下载 `.apk` 安装包（后续支持应用内自更新）
- **iOS 预览版（17+）：** [美区 App Store](https://apps.apple.com/us/app/remote-agent/id6831608344) *（支持 iPhone 与 iPad）*

建好账户后，打开客户端的 **设置 › 添加设备** 获取配对码。

### 2. 把你的 Mac 或 Linux 电脑接入账户

**方式 A — 直接让你的编程 Agent 替你安装（最省事）**

在已装有 `tmux` 3.2+ 的电脑上，把下面这段话贴给 Claude Code、Codex 或 Antigravity：

```text
按 https://github.com/Lewin671/remote-agent/blob/main/README.zh-CN.md#在公共中继上试用
在这台电脑上安装 remote-agent：运行安装脚本和 `remote-agent-service install`，
在执行 `remote-agent account join` 之前停下来，问我要配对码。
```

**方式 B — 手动在终端执行四条命令**

```sh
curl -fsSL https://raw.githubusercontent.com/Lewin671/remote-agent/main/install.sh | sh
remote-agent-service install                                                         # 在后台常驻运行 daemon
remote-agent account join --server https://relay.remote-agent.top --code <配对码>
remote-agent claude                                                                  # 或：remote-agent codex / agy
```

启动后，这个终端会话就已经实时出现在你的手机上了。

> [!NOTE]
> `relay.remote-agent.top` 与 `remote-agent.top` 由维护者提供，方便快速体验：通信同样端到端加密，但使用官方托管网页意味着你信任维护者部署的这份前端静态文件。公共中继单账户限 8 台设备、2 台电脑、200 个会话，不承诺 SLA。日常主力使用可随时[自己部署](#自己部署)。

## 在手机上能做什么

| 能力 | 说明 |
|---|---|
| **跟进与指挥** | 清晰查看回复正文、思考摘要、工具调用与代码变更；随时追问、排队插话、中断当前轮、压缩上下文，或在支持的 CLI 中切换模型与推理强度。 |
| **一键安全审批** | 命令执行请求、Agent 提问与实施计划以底部深色停靠卡呈现；超长命令必须滚到底看全末尾参数才解锁「允许」，防止误批。Android 支持在系统通知栏直接放行短命令。 |
| **实时 `tmux` 终端** | 一键切到真实的 `tmux` 终端画面，自动按手机屏幕列宽适配，配备 `Esc`、`Tab`、`Ctrl+C` 与方向键双排快捷栏。 |
| **图片与 100 MiB 文件** | 从手机发送截图、照片或任意文件（单文件最大 100 MiB，单条最多 6 个）；Agent 也可调用 `send_file` 将生成的报告、视频或压缩包以文件卡发回手机下载。 |
| **多电脑与状态总览** | 在名下任意电脑的任意项目里远程新建会话；随时查看电脑在线/直连状态、磁盘与内存压力，以及各 CLI 的额度余量与 Token 输出速度。 |
| **定时运行与收件箱** | 支持单次、固定间隔或按日历时间自动运行提示词（新开对话或续接指定对话），运行摘要统一汇总到定时收件箱。 |
| **即时推送通知** | 本轮回复完成、等待权限审批、定时任务跑完或电脑磁盘空间告急时，通过 Web Push 与 Android 推送即时提醒。 |
| **内置会话级 MCP** | 托管会话自动注入会话绑定的 MCP 工具（`send_file`、`notify_user` 与 `schedule_*`），不污染全局或仓库配置。 |

## 工作原理

```text
┌─────────────────────────────┐           只转发密文              ┌─────────────────────────────┐
│  你的 Mac / Linux 电脑       │ ◄══════ 中继 (HTTPS/WS) ══════► │  网页 · Android · iOS       │
│  remote-agent + tmux        │ ◄──── 可选 WebRTC 加密直连 ────► │  手机掌管授权与本地密钥      │
│  claude · codex · agy       │       全程端到端加密 (E2EE)       │  在设备本机解密渲染          │
└─────────────────────────────┘                                  └─────────────────────────────┘
          仅主动外连                                                        仅主动外连
   （无需开端口、无需公网 IP）
```

1. **电脑端 Daemon（`remote-agent`）：** 单个 Go 二进制文件，在 `tmux` 中以原生交互形态托管 CLI，解析其 transcript 与 hook，并在数据离开电脑前完成加密。Daemon 全程主动外连，无需配置公网 IP、端口转发或 VPN。
2. **零信任中继（`remote-agent-server`）：** 仅负责设备鉴权以及密文的存储与转发，从不持有解密密钥，看不到提示词、代码、终端输出、文件内容或项目路径。
3. **三端客户端（`网页 PWA`、`Android`、`iOS 预览版`）：** 在本机解密。网络条件允许时（如双端具备 IPv6 或同处局域网），客户端与电脑会自动建立端到端认证的 WebRTC 直连通道，断网或切网时无感回退至中继。

创建账户的那台客户端是账户的唯一**管理端**，用设备私钥签署成员链；新设备通过配对码并双向核对四个图案加入，移除设备立即轮换内容密钥，远程控制受 72 小时租约保护。完整边界见[参考手册 › 安全模型](docs/reference.zh-CN.md#安全模型)。

## 自己部署

自建整套服务只需三部分：Linux 服务器上的**中继**、静态 HTTPS 托管上的**网页端**（与中继分离部署，防止中继被攻破后篡改前端脚本），以及开发机上的 **Daemon**。详细步骤见[自部署指南](docs/self-hosting.zh-CN.md)。

**1. 部署中继** —— 在装有 Docker 且已解析好域名的 Linux 服务器上：

```sh
curl -fsSL https://raw.githubusercontent.com/Lewin671/remote-agent/main/install.sh | sh -s -- server
# 在 remote-agent-server/.env 中填写 RELAY_DOMAIN 和 ALLOWED_ORIGINS，然后启动：
cd remote-agent-server && docker compose up -d --build
```

**2. 部署网页端** —— 静态文件，可托管在 Cloudflare Pages 或任意 HTTPS 静态站点：

```sh
curl -fsSL https://raw.githubusercontent.com/Lewin671/remote-agent/main/install.sh | sh -s -- web
npx wrangler pages deploy remote-agent-web --project-name <你的项目名>
```

> [!IMPORTANT]
> 请将中继与网页放在**同一个注册域名**下（例如 `ra.example.com` 和 `app.example.com`）。AdGuard 等部分内容拦截器会丢弃跨站 WebSocket，导致网页端能登录却一直连不上。

**3. 接入电脑** —— 在装有 `tmux` 3.2+ 且已登录 CLI 的 macOS 或 Linux 上：

```sh
curl -fsSL https://raw.githubusercontent.com/Lewin671/remote-agent/main/install.sh | sh
remote-agent-service install
remote-agent account join --server https://ra.example.com --code <配对码>
remote-agent codex                                          # 或：remote-agent claude / agy
```

先在客户端用中继的 `setup token` 创建账户，再从管理端的 **设置 › 添加设备** 获取配对码把电脑加进去即可。

## 和其他方案的区别

| | remote-agent | 手机 SSH + tmux | Claude Code Remote Control |
|---|---|---|---|
| **支持的 Agent** | Claude Code、Codex 与 Antigravity | 任意命令行工具 | 仅 Claude Code |
| **手机端体验** | 原生对话、审批卡片、推送提醒、大文件、定时任务 + 实时终端 | 纯字符终端 | 在 Claude App 或 claude.ai 聊天 |
| **网络配置** | 零入站配置（双向主动外连 + 可选 WebRTC 直连） | 需公网 SSH / 内网穿透 / 组网 VPN | 零入站配置（连往 Anthropic） |
| **数据经过哪里** | 你自建或公共中继，**中继只见密文** | SSH 直连隧道 | Anthropic 官方服务器 |
| **会话生命周期** | 常驻 `tmux`，关掉终端或手机 App 仍继续跑 | 常驻 `tmux` | 本地 Claude Code 进程退出即结束 |
| **开源与自建** | 是（AGPL-3.0） | 是 | 否 |

## 常见问题

**需要额外配 API Key 吗？会产生额外费用吗？**
不需要。`remote-agent` 直接驱动你在电脑终端里已经登录好的 CLI，用量算在对应 CLI 原有的订阅套餐或 API Key 上；`remote-agent` 自身不发起任何模型请求，软件本身按 AGPL-3.0 免费开源。

**中继服务器能看到我的代码、提示词或目录名吗？**
看不到。对话正文、工具输出、终端画面、图片、文件、项目名、机器名与本地路径全部在你的设备端完成端到端加密。中继只能看到随机 ID、公钥、时间戳、密文体积与连接 IP。详见[中继能看到什么](docs/reference.zh-CN.md#安全模型)。

**电脑终端和手机可以同时操作同一个会话吗？**
可以。用 `remote-agent claude`、`remote-agent codex` 或 `remote-agent agy` 启动的会话（或用 `remote-agent session attach <id>` 接入的会话），和手机上看到的是同一个 `tmux` 会话，多端输入按到达顺序送入。

**关掉手机 App 或进电梯断网了会怎样？**
Agent 会在电脑的 `tmux` 里照常运行；手机恢复网络后通过加密快照与增量事件自动补齐进度。电脑合盖睡眠时进程随系统暂停；Daemon 重启后会自动重连仍在运行的 `tmux` 会话。

**支持 Windows 吗？**
暂不支持原生 Windows；Daemon 运行于 **macOS** 与 **Linux**（arm64 / amd64）。

## 现状与限制

- **尚未到 1.0：** 升级时请将中继、Daemon 与客户端一起升级并先读 Release 说明；协议或存储代数演进时可能需要重新配对或清理本机状态。
- **界面语言：** 客户端界面目前默认使用**简体中文**（多语言文案架构已接入，英文界面正在完善中）。
- **Antigravity 会话控制：** Antigravity（`agy`）的模型与推理强度在新建会话时选定。
- **iOS 预览版：** 已上架[美区 App Store](https://apps.apple.com/us/app/remote-agent/id6831608344)（iOS 17+，支持 iPhone 与 iPad），其他地区可用 Xcode 从源码构建；原生 App 暂未接入系统推送（在 iPhone 上如需推送，可将网页端添加到主屏幕使用 Web Push）。
- **自建中继上的 Android 推送：** 官方编译发布的 APK 仅能经维护者的中继接收 FCM 推送；自建中继推荐使用网页端的 Web Push（或自行配置 Firebase 从源码编译 APK）。
- **单人账户设计：** 一个账户对应你个人名下的多台设备，不设团队协作与会话共享；同一台中继可承载多个彼此隔离的独立账户。

## 文档

- **[参考手册](docs/reference.zh-CN.md)** —— 组件职责、CLI 与内置 MCP 命令、安全模型、安装包校验与更新方式
- **[自部署指南](docs/self-hosting.zh-CN.md)** —— 从 Release 部署中继、网页端与 Daemon 的完整步骤
- **[开发说明](docs/development.md)** —— 从源码构建、本地隔离联调与检查命令
- **[AGENTS.md](AGENTS.md)** —— 仓库贡献者与编程 Agent 的工作规范
- **反馈与安全** —— 提交问题请至 [Issues](https://github.com/Lewin671/remote-agent/issues) *（切勿粘贴密钥、setup token、配对码或原始日志）* · 报告安全漏洞请走私密的 [Security Advisories](https://github.com/Lewin671/remote-agent/security/advisories/new)

## 许可证

[AGPL-3.0](LICENSE)。若将修改后的版本作为网络服务运行，须向该服务的用户开放完整源码。
