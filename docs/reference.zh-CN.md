# 参考

[English](reference.md) · 简体中文

[README](../README.zh-CN.md) 背后的细节：组件、常用命令、安全模型、下载与校验、更新。自己部署中继见[自部署指南](self-hosting.zh-CN.md)。

## 组件

| 组件 | 运行在 | 职责 |
|---|---|---|
| **Daemon**（`remote-agent`） | 每台放代码的电脑，macOS 或 Linux | 在 tmux 里托管 agent 会话，读取 transcript，通过 CLI 的 hook 转交审批，注入输入。同一个二进制也是命令行工具。 |
| **中继**（`remote-agent-server`） | 你掌控的一台 Linux 服务器 | 设备鉴权，存储和转发密文，发送推送通知。读不到内容。 |
| **网页** | 任意 HTTPS 静态托管 | 可安装的 PWA：对话视图、实时终端、审批、Web Push。 |
| **Android App** | Android 8.0 及以上 | 原生客户端，带原生终端，可在通知里直接审批；和网页、iOS 一样，可成为账户的唯一管理端（配对、删除、续租约和恢复）。 |
| **iOS App**（预览） | iPhone 和 iPad，iOS 17 及以上 | SwiftUI 原生客户端，带原生终端、审批和图片。已在[美区 App Store](https://apps.apple.com/us/app/remote-agent/id6831608344)上架，见[现状与限制](../README.zh-CN.md#现状与限制)。 |

建账户的客户端持有账户根密钥，中继上没有。以后加入的设备通过管理端签出的成员状态加入，拿到内容密钥的 grant，不拿根密钥。可选的根密钥用于账户签名和离线备份，需要时由 `account secret` 另行保管；当前客户端不再用它解密协议 10 前的历史。新设备通过扫二维码或输入配对码加入账户，双方核对一串相同的 emoji 后才交换密钥。

## 命令

从客户端开的会话和从终端开的会话是同一种会话。命令行常用操作：

| 命令 | 用途 |
|---|---|
| `remote-agent codex` / `remote-agent claude` / `remote-agent agy` | 在当前目录启动会话并进入 |
| `remote-agent models [codex\|claude\|agy] [--json]` | 查看可用模型、支持的推理强度（effort）、Antigravity Orchestrator 可选 planner/executor 以及这台电脑新建会话的实际默认值 |
| `remote-agent session create [flags] [-- args]` | 在后台新建会话并打印 ID（支持 `--agent`、`--cwd`、`--model`、`--effort`、`--planner`、`--executor`、`--mode`、`--standard-context`、`--swarm`、`--title`、`--prompt`、`--login-shell`；见 `remote-agent session create help`） |
| `remote-agent session list [-a] [--json]` | 列出会话（查看单个会话用 `remote-agent session get ID [--json]`；ID 可以只写能区分的前几位） |
| `remote-agent session attach ID` | 进入一个正在运行的会话 |
| `remote-agent session send [--queue] [--swarm] ID TEXT` | 不进入会话，直接发消息（`-` 从标准输入读取；`--queue` 等当前轮结束；`--swarm` 仅 `agy` 会话可用，单次发起 Swarm） |
| `remote-agent session events ID -f [--json]` | 持续查看会话事件（审批、答问、切模型/模式、停止/恢复/fork 等见 `remote-agent session help`） |
| `remote-agent schedule OPERATION` | 管理这台电脑上的持久定时任务（见 `remote-agent schedule help`） |
| `remote-agent doctor` | 检查已安装的 CLI 是否符合 remote-agent 的预期。升级 Codex、Claude Code 或 Antigravity 后运行一次，会用掉一点模型额度 |
| `remote-agent account join --server URL --code CODE` | 用当前管理端显示的配对码加入账户 |
| `remote-agent account secret` | 打印保留的 root 备份材料；不能授权新设备、恢复管理权或让当前客户端读取已弃用的历史 |

全部命令见 `remote-agent --help`。

### CLI 与内置 MCP 的边界

两者都通过本机 `daemon.sock` 连接同一个 daemon，按场景分工：

| 入口 | 作用范围 | 职责 |
|---|---|---|
| **`remote-agent` CLI** | 整机级 | 面向终端用户、脚本与获授权的主控 Agent，提供完整的本机控制面：新建、列出、查看、发消息、审批、改名、恢复或结束任意会话，以及管理整机的全部定时任务。 |
| **`remote-agent mcp`**（`remote_agent`） | 绑定单个会话（`RA_SESSION`） | 托管会话启动时自动注入，无需修改全局或仓库配置；仅提供依赖当前对话与轮次上下文的能力（向该对话气泡交付下载卡片的 `send_file`、定时轮次内主动提醒的 `notify_user`，以及受限于本会话项目与权限范围的 `schedule_*`）。 |

## 安全模型

中继不可信。当前管理端是一个 Client 成员（网页、Android 或 iOS），用设备密钥签成员状态；每台设备自己签自己的信封。添加设备只能由当前管理端发起和批准，双方先核对四个图案。删除会轮换内容密钥，中继收到新状态后立即吊销被删设备；保留中继档案，另行确认“删除这台电脑的记录？”才清除。保留设备在 60 秒内后台装上。被删设备不能解开新内容；删除状态被执行电脑装上后也不能再授权，最坏等到它本地旧 head 的 72 小时租约过期（中继扣住删除状态时）。

保留端点的操作系统、客户端代码、随机数、私钥和本地安全状态必须可信且不能回滚。已下载内容不能擦除。当前管理端不能普通移除，也没有第二管理端；交接管理权由当前管理端批准并移除自己，保留可达历史。独立租约最长 72 小时，建议每天打开管理端并查看实际到期时间；过期后控制与新内容上传暂停，旧历史和本地 CLI 继续。管理端丢失时才用恢复码，诚实中继等待 48 小时，当前管理端可显式否决，普通续期不影响恢复。恢复码是紧急管理权凭证，不直接解开已存密文，但恢复成功会控制保留电脑；恶意中继持有码可绕过等待。保留电脑重试发布当前时期的 checkpoint，接任设备无需读取历史前缀即可看到当前会话。单台成员电脑被攻破会暴露账户范围的可达内容，但 Machine 身份不能向其他机器发送控制。成员链冲突时停止安全操作，由用户核对并明确重新加入；不自动选最长链。协议 10 前的 version-1 历史与图片不再支持查看，显示明确的格式停用错误。完整边界见[安全边界](scope.md#设备加入与移除)，升级见[协议 10 指南](self-hosting.zh-CN.md#升级到手机管理端协议-10)。

任一 Client 都能成为唯一管理端，Machine 不能。网页清理网站数据或换浏览器会丢失管理密钥，恢复码必须离线保存；持久存储许可不是备份，日常建议用 App 管理。iOS 没有后台安全提醒，建议每天打开查看恢复申请；网页推送也不保证送达。定时结果默认显示本机解密的任务名和摘要，网页通知在锁屏上也可能显示内容；见[通知边界](scope.md#4-信任边界)。

| 数据 | 中继能否看到 |
|---|---|
| 消息、工具调用、终端输出、审批请求、图片 | 不能 |
| 项目名、路径、git 远端、会话标题、机器名 | 不能 |
| 账户/设备私钥、恢复码、内容密钥和会话密钥 | 不能 |
| 设备、机器和会话 ID，公钥，成员关系，状态 epoch 和租约时间，时间戳，密文大小 | 能，公开签名状态和路由元数据 |
| 会话是否结束、何时结束 | 能 |
| 你的设备的 IP 地址 | 能，和任何服务器一样 |

网页刻意**不**由中继提供：否则被攻破的中继可以替换页面里的 JavaScript，绕过加密。请把网页托管在别处，例如 Cloudflare Pages。安全漏洞请通过 [GitHub security advisories](https://github.com/Lewin671/remote-agent/security/advisories/new) 私下报告，不要发在公开的 issue 里。

## 下载与校验

iOS 预览版从[美区 App Store](https://apps.apple.com/us/app/remote-agent/id6831608344)安装（iPhone 和 iPad，iOS 17+）。它与 GitHub Release 单独分发，产品版本可能不同。

每个 [GitHub Release](https://github.com/Lewin671/remote-agent/releases/latest) 都包含同一版本的以下组件：

| 文件 | 内容 | 平台 |
|---|---|---|
| `remote-agent-vX.Y.Z-<os>-<arch>.tar.gz` | daemon 和命令行，以及让它在后台运行的 `remote-agent-service` | macOS 和 Linux，arm64 和 amd64 |
| `remote-agent-server-vX.Y.Z-linux-<arch>.tar.gz` | 中继，附带含 HTTPS 的 Docker Compose 配置 | Linux，arm64 和 amd64 |
| `remote-agent-web-vX.Y.Z.tar.gz` | 网页的静态文件 | 任意 HTTPS 静态托管 |
| `remote-agent-vX.Y.Z.apk` | Android App | Android 8.0 及以上 |
| `SHA256SUMS` | 以上所有文件的校验和 | |

`install.sh` 会挑选合适的文件、按 `SHA256SUMS` 校验，并且无需 root 安装。想先看看它做什么，可以下载下来读一遍，再用 `sh install.sh` 运行。手动校验下载的文件：

```sh
sha256sum --check --ignore-missing SHA256SUMS   # macOS：shasum -a 256 --check --ignore-missing SHA256SUMS
```

Android App 始终用同一把密钥签名，证书的 SHA-256 指纹是：

```
8f:ea:c3:68:de:87:29:d5:25:ca:65:f7:40:36:83:27:17:76:68:af:e3:de:06:2a:df:09:3e:df:89:3f:20:cc
```

## 更新

- **iOS App**：通过 App Store 更新。
- **Android App**：从本仓库的 Release 自动更新，见 **设置 › 版本**。
- **Daemon**：`remote-agent update check`、`remote-agent update` 和 `remote-agent update status`。自动更新默认关闭；用 `remote-agent update auto enable --time 04:00`（本机时间）为这台电脑开启，用 `remote-agent update auto disable` 关闭。更新时通过 HTTPS 校验大小和 SHA-256，原子替换二进制，tmux 会话不中断，新 daemon 起不来就回滚。改变协议或存储数据的升级不会自动进行，请按发布说明操作。
- **中继和网页**：用新版本重新运行安装脚本。

## 源码结构

| 路径 | 内容 |
|---|---|
| `cmd/remote-agent`、`cmd/remote-agent-server` | daemon／命令行和中继的入口（Go） |
| `internal/` | Go 代码：daemon、中继服务、加密、Codex、Claude Code 和 Antigravity 的接入、更新器 |
| `proto/`、`gen/` | 协议定义（Protocol Buffers、Connect）和生成的代码 |
| `web/` | 网页客户端（TypeScript、React、Vite） |
| `android/`、`ios/` | 原生客户端（Kotlin + Jetpack Compose；Swift + SwiftUI） |
| `deploy/` | 容器镜像，以及随中继发布的自部署模板 |
| `scripts/` | 构建、测试、发布和部署工具 |
| `docs/` | 项目边界、架构、外部工具实测、计划和验收记录 |

从源码构建和运行见[开发指南](development.md)。
