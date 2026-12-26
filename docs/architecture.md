# 架构与技术决策

项目边界见 [scope.md](scope.md)。本文记录各端怎么划分、彼此怎么通信、怎么接入 Codex、Claude Code 和 Antigravity，以及技术决策和理由。几个主题另有文档：Android 客户端见 [android-client.md](android-client.md)，iOS 客户端见 [ios-client.md](ios-client.md)，会话里的图片见 [session-images.md](session-images.md)，文件附件见 [session-files.md](session-files.md)，传输模块与直连见 [transport.md](transport.md)，账户、密钥、报文与同步见 [architecture-security-sync.md](architecture-security-sync.md)，daemon 设置、定时任务与电脑状态见 [architecture-daemon-schedules.md](architecture-daemon-schedules.md)，Codex / Antigravity 接入与模型用量见 [architecture-cli-usage.md](architecture-cli-usage.md)。各 CLI 的实测行为见 [codex-notes.md](codex-notes.md)、[claude-code-notes.md](claude-code-notes.md) 和 [antigravity-notes.md](antigravity-notes.md)，还没定的问题见 [plan.md](plan.md) 的「待确认」。

章节编号被代码注释引用（如 `architecture §13`），所以不重排、不改号。

## 1. 各端与部署

```
 手机 / 平板 / 浏览器              VPS（海外）                         每台电脑
 ────────────────────             ───────────                         ────────
 PWA / Android App                 Caddy（HTTPS）                      remote-agent（Go）
   │  网页来自 Cloudflare Pages      └─ remote-agent-server（Go）        ├─ daemon
   │  App 侧载安装                      SQLite                          ├─ 本地 CLI 命令
   │                                                                    └─ hook 入口
   └──────── HTTPS / WSS ────────▶ api.<域名> ◀──────── HTTPS / WSS ─────┘
                                                                     tmux ─ codex
```

| 端 | 形态 | 部署 |
|---|---|---|
| `remote-agent` | Go 单二进制：daemon、本地 CLI（`remote-agent codex` 等）和 hook 入口都在里面 | 每台电脑一个 |
| `remote-agent-server` | Go 单二进制，SQLite 存储，不直接对外暴露端口 | VPS 上，前面由 Caddy 负责 HTTPS 和反向代理，域名为 `api.<域名>`（当前部署在 `relay.remote-agent.top`，见下文） |
| `web` | PWA，React + Vite + TypeScript | Cloudflare Pages，和 server 在同一个注册域名下（当前在 `remote-agent.top`，见下文） |
| `android` | 原生 App，Kotlin + Jetpack Compose，见 [android-client.md](android-client.md) | 自己签名的 APK，侧载安装 |
| `ios` | 原生 App，Swift + SwiftUI，见 [ios-client.md](ios-client.md) | App Store 正式发布与 TestFlight 内部测试（流程见 [development.md](development.md#ios-app-store-自动发布)） |

当前的 VPS 上有一个多个服务共用的 Caddy（docker compose 项目 `/opt/caddy`，占用 80/443），server 因此也用容器部署：接入 Caddy 所在的 docker 网络 `proxy`，不映射主机端口，Caddyfile 里只加一个站点块反代过去。它是公共中继：服务器上的 `.env`（不在仓库里）设 `RA_SIGNUP=open`，`RA_TRUSTED_PROXIES` 设成 `proxy` 网络的地址段，让 server 按 Caddy 报告的真实地址限流。镜像基于 `scratch`，以 nobody 运行，根文件系统只读（SQLite 的临时文件写在 64 MiB 的 tmpfs `/tmp`），内存上限 256 MiB，健康检查由二进制自己的 `healthcheck` 子命令请求 `/healthz`。`scratch` 里没有 CA 根证书，而 Web Push 和 FCM 都要访问 HTTPS，所以 server 二进制带上了 Go 的 `x509roots/fallback`（Mozilla 的根证书），系统里没有根证书时使用它。部署文件和脚本在 `deploy/`。

网页部署在 Cloudflare Pages 的项目 `remote-agent` 上（`remote-agent.pages.dev`），绑定根域名 `remote-agent.top`。Pages 绑定根域名要求域名的 DNS 托管在 Cloudflare，所以 `remote-agent.top` 的 NS 指向 Cloudflare：根域名由 Pages 自动解析，`ra` 是指向 VPS 的 A 记录，只做 DNS、不经 Cloudflare 代理（Caddy 自己签证书，WebSocket 直连）。绑子域名时 Pages 也接受外部 DNS 用 CNAME 接入，那样域名不用迁。新版 wrangler 默认把 `pages project create` 转成 Workers，所以创建项目时要加 `--force`，之后的部署不用。构建时会生成 `_headers`，让 Pages 在响应头里带上和页面里一致的 CSP，外加 `frame-ancestors 'none'` 等只能靠响应头生效的限制。server 的 `ALLOWED_ORIGINS` 要包含网页的地址。

网页代码**不由 VPS 提供**：如果 VPS 被攻破后能替换网页的 JS，端到端加密就会被绕过。放在另一个平台上，攻击者必须同时攻破两处才行。Cloudflare 账号因此也成了关键资产，必须开启两步验证。

代码放在同一个仓库：一个 Go module，外加 `web/`、`android/` 和 `ios/` 三个目录。

### 产品版本与发布

各端使用根目录 `version.properties` 中的同一个产品版本，Android 的 `androidVersionCode` 每次发布递增。正式 tag 为 `vMAJOR.MINOR.PATCH`，与文件严格一致；daemon/server 的 `--version`、网页和 App 设置页显示产品版本和源提交。协议版本独立，不随产品版本自动增长；产品版本不同不是拒绝连接的理由，协议版本不同才是（见第 4 节的「版本」）。

Go 构建要求至少 1.26.12，发布流水线用 `govulncheck` 检查代码可达的已知漏洞。

发布按开发任务完成触发，不按时间触发：agent 完成一项功能或相关修复并验收后，按 [AGENTS.md](../AGENTS.md) 自动更新版本、推送 tag，无需逐次确认。新功能升 minor，修复升 patch，1.0 以前的不兼容改动升 minor，1.0 起升 major。纯文档、界面稿和测试改动不发版。GitHub 的 `Release` 流水线从 tag 运行 Go、网页、Android 检查，全部通过才发布：正式签名 APK，daemon（macOS 和 Linux 的 arm64、amd64）和 server（Linux 的 arm64、amd64）的压缩包，网页包，以及覆盖全部文件的 `SHA256SUMS`。源提交写在私有 Release 的说明中，各端仍统一版本。我们自己的部署由 `scripts/ship.sh` 从 tag 的源码构建上线（server、Cloudflare Pages 上的网页和本机 daemon），这些压缩包是给别人部署用的，见下文「公开发布」。已发布 tag 和附件不覆盖；暂时失败允许重跑，代码修复使用新版本。

正式 APK 缺少固定签名或 Firebase 客户端配置就停止发布，不退回 debug 签名。GitHub Secrets 的 `ANDROID_SIGNING` 保存签名 keystore 与签名参数，`ANDROID_GOOGLE_SERVICES` 保存客户端配置；FCM 服务账户和账户加密密钥不进入构建流水线。签名密钥必须另有本地备份。手动 `Build development APK` 生成独立 `.dev` 应用，与正式版数据分开，使用固定签名以便后续覆盖升级，推送关闭，产物保留 3 天。

**公开发布**：源码仓库 `Lewin671/remote-agent` 是公开的（2026-10-17 起；之前源码私有，产物另发到 `Lewin671/remote-agent-releases`，那个仓库已归档，只留着让旧安装升级过来）。每一版的全部文件和一份清单 `latest.properties`（版本、versionCode、端到端协议版本 `protocol`、中继协议版本 `relayProtocol`、APK 文件名、SHA-256、大小、发布说明）就发布成本仓库的 Release，标为最新的那个有两个用途：App 和 daemon 读它的清单、按版本号下载（[android-client · 更新](android-client.md#更新)、[daemon 更新](#daemon-更新)）；别人照根目录的 README 和 [self-hosting.md](self-hosting.md) 部署自己的中继、网页和 daemon。安装脚本 `install.sh` 和自部署说明直接从 `main` 读取，改了不用发版。

给别人用的产物不带我们自己的部署：`scripts/build-dist.sh` 构建网页时不设默认中继（我们自己的网页由 `pnpm run deploy` 另行构建，带默认中继）；server 的压缩包里是 `deploy/self-host/` 的模板（自带 Caddy），不是 `deploy/` 里接入我们那台共用 Caddy 的那份；Go 构建关掉了自动嵌入的仓库信息，压缩包的文件头不记打包者。`scripts/public_scan.py` 把关，查到就失败、不发布，有三层：按名单查域名、主机名、邮箱、设备号、私钥和填了值的 setup token（指向我们自己的条目放在 Secret `RA_PUBLIC_DENY` 和本机 `~/.config/remote-agent/public-deny`，不在公开的源码里；读不到就不发布，命中时只报序号），压缩包和 APK 逐个成员查；按文件名拒绝部署的配置和状态（`.env`、数据库、密钥、日志、sourcemap）和链接，不看内容；打包时（`--release`）要求这一版的文件和每个压缩包的成员正好是预期的那些，多一个少一个都不行。它在打包（`package-release.sh`）和发布（`publish-public.sh`）时各运行一遍。名单挡不住没见过的标识，所以新增公开内容时仍要人看一遍。

别人的部署有两处和我们的不一样，公开文档里写明：正式 APK 绑定我们的 Firebase 项目，别人的 server 发不了 FCM，App 在他们那里没有推送（网页的 Web Push 不受影响）；网页由他们自己托管。

`Release` 工作流用自己的 `GITHUB_TOKEN` 发布，不需要别的令牌。`publish-public.sh` 先扫描产物和 tag 的公开说明，核对完整文件集合、`SHA256SUMS` 和 APK 清单；先建草稿，上传完再下载所有附件逐个核对，全部一致才公开。草稿可重试；已公开版本只核对，不改附件或说明，内容不同就失败。旧 tag 重试不会把较新版本挤下「最新」。

发布失败时，手动运行 `Release` 并填入 tag 重跑。产物和 tag 校验使用 tagged checkout，发布工具和隐私扫描使用本次工作流所在的提交，因此修复工具后可重试旧版本；网页包的成员名单取自该 tag 的 `web/public`。需要修复产品代码时仍发新版本；不填 tag 则跑全端检查和打包演练，不公开任何版本。Release 的说明只用 tag 中面向用户的变化和升级要求，不带提交日志或部署信息。

部署 server 前，`deploy/deploy.sh` 先在中继上用新版本试读账户（`admin retired`，判断和 server 拒绝续写账户链用的是同一个函数）：新版本会拒绝的账户比正在运行的版本多，就停止部署，线上不变。这样退役旧格式时不会把还没升级的账户留在没有版本可用的状态。确实要继续用 `RA_ALLOW_RETIRED=1`。

Release 不自动部署 VPS/Cloudflare：我们自己的部署在 Release 工作流成功后由本机的 `scripts/ship.sh` 一次上线，从 tag 的干净 checkout 构建并嵌入版本和源提交，按 server（代码有变才部署）、网页、本机 daemon 的顺序逐个部署并核对线上版本，不从 Release 晋级产物，也不需要在 GitHub 存服务器或 Cloudflare 的凭据。别人的 daemon 可由本机用户显式开启兼容版本自动更新；App 的更新也要在手机上点一下，再由系统确认安装。各端不保证跨版本互通：协议版本变了就要一起升级，数据格式变了要手动迁移或重建，这些升级要求写在发布说明中。

### daemon 更新

`remote-agent update check` 检查最新正式版；`update`（可加 `--version X.Y.Z`）安装比磁盘当前版本新的兼容版；`update status` 显示运行版本、空闲状态、自动更新设置和最近结果。首次使用需通过公开 Release 安装器升级到带更新命令的版本。源码构建带 `source` 渠道，只有 `build-dist.sh` 产出的 `release` 渠道允许自更新，避免覆盖开发者安装。

自动更新默认关闭，每台机器单独用 `update auto enable --time 04:00` 开启、`update auto disable` 关闭。macOS 使用独立 LaunchAgent（本地日历时间，登录时也检查，睡眠错过的日历触发在唤醒后合并执行）；Linux 使用独立 systemd user oneshot 和带 `Persistent=true` 的 timer，随机延后最多 10 分钟。Linux 的用户服务需保持用户 manager 运行，和 daemon 自身的服务前提相同。定时器触发独立保留的 `remote-agent.updater` 副本（每次更新前刷新为当前已验证的安装），它在无残留事务时读取磁盘当前版本，避免副本版本落后阻止后续更新；新主程序无法执行时仍可恢复事务。定时器仅触发这个本地 CLI 更新进程，不改 daemon 的 unit 或安装时的 PATH，也不在 daemon 进程里更新自己。

更新清单复用每个 tag 的 `latest.properties`，附件名由版本和平台推导；每平台大小与 SHA-256 来自已校验的 `SHA256SUMS`，公开发布时再次核对附件和清单。清单与下载通过 HTTPS，附件重定向不得降到 HTTP。信任根是官方 GitHub 发布账户与 TLS；SHA-256 校验传输和文件一致性，不是独立的发布签名。只取正式版，不降级；先确定最新版本，再从固定 tag 获取清单和附件。最新版本不兼容时记录阻止原因，不自动寻找更旧版本。

端到端协议版本（`protocol`）、中继协议版本（`relayProtocol`）和 daemon 全部持久数据的存储代数都必须与当前安装相同，并且该版明确允许自动安装；任一协议号变化、缺字段（包括缺少 `relayProtocol`）、未知格式或需人工迁移的版本均拒绝，手动 `update` 也不绕过。`RelayVersion` 变化时的自动安装门禁见[第 4 节](#4-协议设计要点)。**残留窗口**：拆分前的旧 updater 不认识 `relayProtocol`，只核对 `protocol` 和 `daemonState`；若某版只升 `RelayVersion`（该版关闭自动安装），而后续某版未再改 `RelayVersion` 且把 `daemonAutomatic` 改回 `true`，仍停留在拆分前的旧 daemon 查询最新版时可能跨过这次 `RelayVersion` 升级被自动安装，若其连接的自部署中继未升级就会登录失败且不回滚。因此，**第一次升 `RelayVersion` 的那一版，发布说明必须要求所有 daemon 手动升级**。破坏性升级仍按发布说明使用安装器、协调客户端与会话内 MCP 重连。中继在登记、登录和配对时核对 `RelayVersion`，不核对密文内的 `PeerVersion`；临时断网不作为回滚条件。

存储代数及该版自动安装许可由 `internal/updater/policy.json` 同时提供给编译产物和发布流程。任何 daemon/本机 CLI 写入的持久格式（账户、设置、定时任务、会话及输入队列、图片等）不再能被上一版安全读取时，必须递增代数并将自动安装许可关闭，在发布说明写明人工处理。入口在读写前核对状态目录的 `state-generation`；第 1 代允许为已有安装补上标记，之后拒绝不同代数或未标记的旧数据，不迁移、不改写未知数据。标记只能防止明确的代数不匹配，不能替代开发者对存储格式变化的审查。

第一版只更新标准后台服务正在管理的安装；未安装服务、已停服务、服务路径不同、运行 PID 与服务 PID 不同均拒绝。daemon 在恢复会话成功后，才在 owner-only Unix socket 提供独立于协议 interceptor 的健康接口及空闲判断。它观察运行中回合、菜单操作、审批、问题、计划、输入队列和 held、未确认输入、未匹配输入、启动中的会话、待完成图片上传和定时任务；连续观察空闲至少 30 秒才允许尝试，下载完立即再次核对。忙时推迟到下次触发，不中断任务；这仍是重启前的观测，不能保证本地原生 CLI 在最后检查之后不会开始工作。tmux/PTY host 不被 updater 停止，远程连接短暂重连。

更新进程按安装路径持有排他锁，校验下载及压缩包固定成员，验证候选程序报告的版本、渠道、协议和代数后，将旧二进制备份、事务日志和目录同步落盘，再原子替换并重启服务。新版本和服务 PID 必须一致且稳定至少 5 秒；失败恢复旧二进制并重启。目录里保留 `remote-agent.previous` 一份上一版供人工恢复；依赖声明更新到状态目录的 `THIRD_PARTY_NOTICES.txt`。不改会话数据、账户或 tmux server。

中断后的下一次 `update` 先处理残留事务，再访问发布源：确认新版本健康则提交，否则回滚。自动恢复累计三次仍失败就停止并要求人工重试；已回滚的同一目标版不再自动安装，用户可运行一次手动 `update` 重试。自动更新未开启时，可手动用 `remote-agent.updater update --helper-for /绝对路径/remote-agent` 触发同样的恢复入口；该参数只允许从目标旁的更新器副本调用。最近结果和失败原因保存在状态目录，`update status` 可查；LaunchAgent 输出在 `update.log`，Linux 输出在 user journal。自动更新开关不会由安装器或 Release 默认打开。


## 2. 报文分层

所有跨网络的业务消息都分两层，类似信封和信纸；设备间的 Path 在信封之外再承载传输帧，见 [transport.md](transport.md)：

- **外层（信封）**：发给谁、哪个会话、序号、鉴权。server 靠它来转发和存储，**server 能读**。
- **内层（内容）**：消息、工具调用、审批、终端数据、指令。先用 Protobuf 编码，再加密，**只有客户端和 daemon 能读**。

以手机经中继发一条消息、Codex 回复为例（直连只替换设备间指令的投递路径，回复事件仍先在 server 落库再推送）：

```
 手机（PWA）                    server（VPS）                 电脑（daemon）                  Codex（tmux 里）
 ───────────                    ─────────────                 ──────────────                  ────────────────

 ① 用户输入
   "帮我修一下这个 bug"
        │
   [生成内层] 写成内层消息
   [加密]     内层 → 密文
   [生成外层] 装进信封：
     发给 机器A / 会话123
        │
        └──── 外层 ─────────▶ [读外层] 看收件人
                               存密文，转发给机器A
                               （内层打不开）
                                     │
                                     └──── 外层 ─────────▶ [读外层] 找到会话123
                                                           [解密]  密文 → 内层
                                                           [读内层] 拿到文字
                                                                 │
                                                                 └─ tmux 粘贴 + 回车 ─▶ ② Codex 开始干活
                                                                                             │
                                                                                        写 rollout 文件
                                                                                             │
                                                           [读 rollout] ◀────────────────────┘
                                                           [生成内层] "已修改 main.go …"
                                                           [加密]     内层 → 密文
                                                           [生成外层] 装进信封：
                                                             来自 机器A / 会话123，序号 42
                                                                 │
                               [读外层] 存下序号42 ◀──── 外层 ────┘
                               推给所有在线客户端
                                     │
 [读外层] 会话123 有新消息 ◀─ 外层 ──┘
 [解密]  密文 → 内层
 [读内层] ③ 显示 Codex 的回复
```

| 角色 | 外层（信封） | 内层（内容） |
|---|---|---|
| 手机 / 其他客户端 | 生成、读取 | 生成、读取 |
| server | 读取，按它转发、存储 | **碰不到**，只存和转发密文 |
| daemon | 生成、读取 | 生成、读取 |
| Codex | 不涉及 | 不涉及：只知道 tmux 输入进来的文字，以及自己写出的 rollout |

本地 CLI、hook 和 daemon 之间的通信不经过 server，只有一层，不需要加密。

发给 server 自己处理的请求（登录、拉列表和历史）只用到外层字段，返回的会话内容仍是密文。密钥怎么来、设备怎么配对、报文的具体格式见第 9、10 节。

## 3. 通信方式

**所有通信都通过 IDL 定义，不手写请求。** IDL 用 Protobuf，工具链用 `buf`；server 与 daemon 的 Go 端用 protoc-gen-go 和 connect-go，客户端共享核心 `clientcore` 统一负责中继 RPC 编解码与错误解析，网页 / Android / iOS 三端壳通过原生 HTTP 客户端（`fetch` / OkHttp / `URLSession`）按 Connect 协议的二进制 Protobuf 路径和请求头收发字节，不再依赖各自的 Connect 客户端库。账户/历史服务与设备间传输分开：

```text
客户端 ── HTTPS RPC / 主 WebSocket ── server ── 主 WebSocket ── daemon
           账户、安全状态、历史同步、事件先存后推、通知

客户端 ─────────── Link（设备间密文）────────────────────── daemon
                     ├─ RelayPath：HTTPS Forward / WSS，经 server 转发
                     └─ DirectPath：WebRTC DataChannel，后台打洞
```

| 链路 | 承载方式 | 理由 |
|---|---|---|
| 登录、账户、列表、历史 | ConnectRPC over HTTPS | server 自己处理，不纳入设备间传输模块 |
| 事件实时推送 | 主 WebSocket | server 先落库再推送，直连不改变持久同步语义 |
| 客户端 ↔ daemon 的指令、查询、终端与分块 | Link 选路：中继或直连（各端默认自动，可按设备和电脑关闭），实现与验收状态见 [plan.md](plan.md#传输模块与直连) | 上层不关心路径，鉴权、幂等与并发准入共享，路径只见密文 |
| 本地 CLI、hook ↔ daemon | ConnectRPC over Unix socket | 本机入口和原生 CLI 会话保持原样 |

RelayPath 的指令由客户端 HTTPS `Forward` 经 server 转给 daemon 主 WebSocket，结果原路返回；终端使用独立 `/v1/term` WebSocket，不落库、不与事件推送挤队列。daemon 与 server 也分主连接和终端连接；DirectPath 的隔离与恢复见下文链接。

服务主流建立 WebSocket 不代表已经收到 `Ready`，就绪与登录/历史 RPC 都有期限。浏览器不能观察控制 Ping/Pong，server 发送无内容应用心跳；网页按原始收帧更新时间，不等待历史处理完成。网页登录/安全同步按各次认证响应、分页请求进度计时，不把正常多次往返误判成单次握手超时。旧连接回调不能接管新代次，连接状态通知不等待列表解密。当前静默故障检测与同接口换网仍有缺口，修复统一见 [传输设计 §4](transport.md#4-网络切换与第-0-期中继修复)。

### 传输模块与直连

设备间通信采用独立传输模块：先中继、后台探测，直连打通且不差于中继才升级，失效回退；交互热备和大块续传保证切路语义。server 为信令新增非持久定向转发，账户与历史职责不变；四端分层、WebRTC/STUN 选型、安全绑定、网络变化与界面规则统一在 [transport.md](transport.md) 维护。NAT 采样等仍成立的事实及原型证据在 [transport-notes.md](transport-notes.md)，不能据其承诺真实移动网络成功率；实现和未验证范围见 [plan.md](plan.md#传输模块与直连)。

## 4. 协议设计要点

以下原则已经定下，具体做法见第 10 节：

- **指令并发**：daemon 对设备间指令设固定并发上限，中继重连与直连共用同一个 dispatcher 和限额；重复请求等待可随连接取消，避免不可信 server 用大量密文或重放占满本机内存。
- **幂等**：设备间指令带稳定的请求 ID 和原截止时间；daemon 持久记录受理与结果，已有结果直接返回，不能确认时保持 unknown，不重复注入；跨路协调见 [transport.md](transport.md#指令与结果)，过期上传块依赖 offset 幂等的重试例外见 [分块续传](transport.md#分块续传)
- **防重放**：加密时把版本、发送方、目标机器、会话 ID、请求 ID 或序号、截止时间一起纳入认证数据；过期或重复的审批一律拒绝
- **历史和实时衔接**：server 先写库再推送；客户端按序号去重、补缺口
- **终端积压**：终端帧和队列有界；路径切换由逻辑流恢复，超出重放/积压窗口才重建并抓快照，见 [transport.md](transport.md#终端连续性)
- **离线**：server 对不在线的 daemon 立即返回“不可用”、不排队；单路失败不等于逻辑离线，设备间恢复见 [transport.md](transport.md#4-网络切换与第-0-期中继修复)
- **版本**：不做跨版本兼容，版本不一致就拒绝并提示更新，不逐项降级（规则见 [AGENTS.md](../AGENTS.md)）。协议版本号拆成两层，**各自严格一致，中继暂不做 N-1 兼容**；两套常量均在五处保持同值，以 Go 的 `internal/protocol/parity_test.go` 为权威检查（iOS 的 `VersionTests` 保留并行核对）：
  - **中继协议版本（`RelayVersion`）**：五处同值常量分别为 Go `internal/relayproto`（`Version`）、`clientcore/sync/types.go`（`RelayVersion`）、网页 `web/src/protocol.ts`（`RELAY_PROTOCOL_VERSION`）、Android `core/Version.kt`（`RELAY_PROTOCOL_VERSION`）、iOS `RACore/Version.swift`（`relayProtocolVersion`）。沿用 `relay.proto` 现有的 `protocol_version` 字段，中继在 4 个入口（`RegisterDevice`、`Login`、`PeekPairing`、`JoinPairing`）做严格相等核对。
  - **端到端协议版本（`PeerVersion`）**：五处同值常量分别为 Go `internal/protocol`（`PeerVersion`）、`clientcore/sync/types.go`（`PeerVersion`）、网页 `web/src/protocol.ts`（`PEER_PROTOCOL_VERSION`）、Android `core/Version.kt`（`PEER_PROTOCOL_VERSION`）、iOS `RACore/Version.swift`（`peerProtocolVersion`）。用于 `MachineMeta.protocol_version`、`Command.protocol_version`、`peerwire` 的 `Context.protocol` 和本机 Unix socket 的 `Remote-Agent-Protocol` 头（覆盖更新后未重启的 daemon 和旧会话里仍在运行的 MCP 进程）。daemon 把它写进机器元数据，客户端发现不一致就不向这台机器发指令并说明该更新哪一端；客户端把它写进每条指令，daemon 发现不一致就拒绝执行。中继转发密文指令时不参与 `PeerVersion` 核对；只改端到端协议时只升 `PeerVersion`，公共中继和自部署中继都不用升级。未知字段边界分两类处理：信任根与外层路由/控制结构（`v1.Envelope`、`v1.Header` 投影、`v1.PairApproval`、`v1.MachineReplacementProof`、`v1.PairingPayload`，以及 `shared/peerwire` 的外层包、`PeerSignal` 和除 `Control 14` 内嵌 `MachineCapabilities` 外的全部 `TransportControl`）严格递归拒收未知字段（fail-closed）；已认证的端到端业务载荷（`Event`、`Session` 与内嵌 `LiveSnapshot`、`MachineMeta` 与内嵌 `MachineCapabilities`、`Command`、`CommandResult`、`TerminalFrame`、`NotifyContent`、`ImagePayload`、`ProjectPrefs`、`DeviceMeta`）以及 `Control 14 CapabilitySnapshot` 内的 `MachineCapabilities`（标签号大于当前已知最大标签且线编码规范有界）在保留全部结构与头绑定不变量的前提下允许未知可选字段（forward-compatible）。因此同一 `PeerVersion` 内的增量版本可通过 `MachineCapabilities` 协商新能力并附加可选字段，而不会触发同大版本较早端的 `invalid authenticated object`；daemon 收到同 `PeerVersion` 下未知的未来 `Command` 分支（`Kind == nil` 且带未知字段）时，经认证和幂等落库后返回签名的 `CommandResult{outcome: "rejected", reason: "unsupported_command"}`（`error_code: "unimplemented"`），客户端结算为确定性拒绝并提示更新电脑端，不冻结指令槽位也不自动重试。破坏性改动或必须两端同时具备的新语义仍须递增 `PeerVersion`。
  - **中继可见面与两项机械检查**：中继可见面包括 `relay.proto`、`envelope.proto`、`transport.proto` 外层帧（`FrameClass`、`DirectedPeerFrame`、`PeerFrameDelivery`、`PeerFrameResult`）与 `shared/peerwire/schema_data.go` 中的 `DirectedPeerFrame` schema、密文大小上限与转发超时（`internal/server/server.go` 的 `maxEnvelopeBytes`、`maxSessionMetaEnvelopeBytes`、`maxSessionKeyEnvelopeBytes`、`ForwardTimeout` 等，以及 `internal/server/directory.go` 的 `maxPrefsBytes`、`maxDeviceMetaBytes`）、`internal/server/push.go` 的 `NotifyKind` 白名单与兜底推送文案、`internal/server/directed.go` 的定向帧类配额，以及明文信封头语义（`Header.kind/seq/request_id` 与 revision CAS）。凡是触及这些的 Peer 功能，都必须判断是否升 `RelayVersion`。
    - **指纹金样**：`internal/relayproto/surface_test.go` 与 `internal/relayproto/testdata/relay_surface.golden` 核对上述 proto 与 `DirectedPeerFrame` schema；破坏性变化未升 `RelayVersion` 或纯新增未提供 `-additive "<理由>"` 即失败，`-update` 拒绝在金样缺失时重建（首次生成须显式用 `-init`）。`scripts/release.py` 在 `prepare` 和 `validate` 中还会把当前金样与上一个正式 tag 的金样逐项比对，拦住删改或重建金样绕过升号。
    - **提交尾注与发布门禁**：`scripts/release.py`（`prepare`、`validate`、`check-relay-impact`，以及 `scripts/dev/check.py go full`）校验改动 `internal/server/**`（不含 `*_test.go`）、`proto/remoteagent/v1/{relay,envelope,transport}.proto` 或 `internal/relayproto/testdata/relay_surface.golden` 的提交必须带 `Relay-Impact: none|additive|bump` 尾注（已推到 `main` 的漏写提交可在 `scripts/relay-impact-overrides.txt` 补记）；声明 `bump` 时核对 `relayproto.Version` 相对上一正式 tag 确实变化，且只要 `relayproto.Version` 变化就强制 `internal/updater/policy.json` 将 `automatic` 设为 `false`（即清单 `daemonAutomatic=false`）。
  - **客户端之间共享的对象（不受 `PeerVersion` 保护）**：经中继存储并在客户端之间共享、daemon 不核对的对象（`ProjectPrefs`、`DEVICE_META`）在拆分后可能被不同 `PeerVersion` 的客户端交替读写。这类对象只能做「旧端原样保留未知字段」的纯增量改动（`clientcore` 在 `ProjectPrefs` 读-改-写重新封装 `PutAccountPrefs` 时逐层克隆并原样保留顶层、`ProjectPref`、`ProjectSettings` 与 `AgentSettings` 的未知字段字节）；否则必须递增对象自带的 `schema`，并要求三端遇到不认识的 `schema` 时拒绝写入、提示更新。
  - **配对载荷（`PairingPayload`）**：封装在 `e2e.Version` 的配对信封内，外层 `Envelope`、`Header` 与 `PairingPayload` 作为信任根严格拒收未知字段，改动结构须升 `e2e.Version`（入网端附带的 `DeviceMeta` 允许增量未知字段，但其外层 `Envelope` 与 `Header` 仍严格拒收未知字段）。配对时不做 `PeerVersion` 早检，两端 `PeerVersion` 不一致在配对完成后由既有版本不匹配提示引导升级。
  - **信封格式、持久化布局与升级要求**：信封格式另有版本号 `Header.version`，安全域内容以 `shared/devicesec` 的 `devicesec.Version` 为准，配对以 `internal/e2e` 的 `e2e.Version` 为准；协议号变化本身不改变已存信封。协议 10 之前的 version-1 历史已停止支持，客户端显示「这条历史是旧版加密格式，已不再支持查看」，不迁移或清除旧密文。中继数据库布局以 `internal/server/store.go` 的 `schemaVersion` 为准，daemon 状态代数与自动安装许可由 `internal/updater/policy.json` 定义。客户端 `v4` 本地安全记录（`clientcore/security` 的 `storeCodecVersion = 4` 与设备私钥）、daemon 的 `security-v4.db` 配对身份及会话/定时状态、server 的账户与成员状态库属于不可自动恢复状态，后续演进只做原地向前兼容扩展（可选尾段、新表或可选列）或保留身份的原地迁移，禁止通过清库重建升级；纯本地密文缓存与缩略图缓存仍可直接清空重拉。传输的新约定与安全绑定见 [transport.md](transport.md#5-协议与安全绑定)，历史版本搭配说明见[第 18 节](architecture-daemon-schedules.md#协议版本与升级)。恶意中继不会替用户阻止旧程序。协议 9 或更早版本升级必须先按[手动升级指南](self-hosting.zh-CN.md#升级到手机管理端协议-10)让手机成为管理端并重新配对保留设备。
  - **拆分后的跨端过渡边界**：
    1. 同一个用户的电脑、原生客户端和同版本网页之间仍然要求 `PeerVersion` 一致，iOS App Store 审核那 1–3 天的原生端空窗照旧。
    2. 官方网页（`remote-agent.top`）由公共中继所有账户共用：当 `PeerVersion` 递增而 `RelayVersion` 未变时，`scripts/ship.sh` 自动找出上一 `PeerVersion`（`N-1`）的最后一个正式 Release tag，以 `VITE_BASE=/p<N-1>/` 构建到同源子路径 `/p<N-1>/` 并随根路径新版一并部署到 Cloudflare Pages。子路径构建与根路径共享同一浏览器源（复用现有的 `remote-agent-security-v4`、不可导出 WebCrypto 设备密钥与密文事件缓存，无需重新登录或配对），不注册或抢占根路径 `/sw.js`，也不自动刷新到根路径新版；根路径网页检测到电脑端 `PeerVersion` 较旧时在横幅提供「使用旧版网页」跳转入口，子路径网页在首页及电脑升级后提供「返回最新版」入口。若 `RelayVersion` 一同递增，旧网页无法登录新中继，则不保留该子路径。
    3. 协议 10→17 的 7 次升级里，有 4 次中继代码未改动却被迫一起升级；往后多少次升级不碰中继（例如 70%–85%）只是推测，尚无证据。

## 5. 技术决策

| 决策 | 结论 | 理由 |
|---|---|---|
| 语言 | daemon 和 server 都用 Go，全部重写，不复用 Happy 和 botmux 的代码 | 单二进制、内存占用低、方便分发；需要的功能远少于 Happy |
| 参考实现 | Happy（协议、加密、客户端交互）和 botmux（tmux、Codex 的各种坑）**只作参考** | 两者都是 MIT 协议，但它们是 TS 写的，而且范围远大于本项目 |
| 客户端 | 自己写 PWA（React + Vite + TypeScript），部署在 Cloudflare Pages；Android 和 iOS 另做原生 App（[android-client.md](android-client.md)、[ios-client.md](ios-client.md)） | PWA 一套代码覆盖所有设备，不上架应用商店，网页不和 server 放在一起；Android 是主力手机，终端和通知要做到原生体验 |
| 客户端共享核心 | 三端的客户端逻辑只在独立 Go module `clientcore/` 写一份，按 Elm/Crux 的方式持有状态、产出视图模型和副作用；Android、iOS 经 gomobile、网页经 WASM 调用，各端只画界面和执行 I/O；见下文「客户端共享核心」 | 同一套规则原来在 TS、Kotlin、Swift 各写一份，改一次写三遍、靠向量对齐；daemon 和 server 已是 Go |
| 通信 | 服务通信使用 ConnectRPC 和主 WebSocket；设备间通信使用 Link，详见 [transport.md](transport.md) | 见第 3 节 |
| HTTPS | server 只监听本机端口，由 Caddy 负责证书和反向代理 | |
| server 存储 | SQLite | 单用户，部署简单 |
| tmux 接入 | 使用独立的 socket（`tmux -L remote-agent`）；P0 直接执行 tmux 命令（建会话、抓屏、存活检查），终端视图（P2）再接 control mode（`tmux -C`） | 不影响平时用的 tmux；P0 不需要 pane 的字节流，会话存活由 tmux 和 PTY 代理判断 |
| 输入 | tmux pane 里跑一层 PTY 代理（`remote-agent pty-host`），Codex 以原生 TUI 跑在它下面；本地按键和远程注入都经过它，见第 6 节 | 注入时要先确认输入框为空再写入；只靠 tmux 命令，检查和写入之间本地敲的键会混进远程消息 |
| tmux 依赖 | 必需；安装脚本和 `remote-agent` 启动时检查是否存在、版本是否满足 | |
| 输出来源 | Codex rollout jsonl，不从屏幕解析消息 | 屏幕内容不可靠 |
| 审批超时 | 拒绝；默认 10 分钟，`remote-agent daemon --approval-timeout` 可调 | 安全优先；手机上从收到提醒到处理需要时间 |
| 本地状态 | 每个会话一个目录：`session.json`、append-only 的 `events.jsonl` 和待发消息 `queue.json`；事件记录里带着读到的 rollout 位置，同时充当读取进度。一次追加的几条事件（一行 rollout 解析出的，或分支复制来的历史）是一批：位置记在最后一条上，其余各条带 `more` 标记；崩溃后文件末尾只剩半批时，打开日志会把这半批整批截掉。事件只在有人读的时候留在内存里，两分钟没读就释放，下次读时再从文件加载；追加和等待新事件只需要条数，不用加载 | 重启后从记录的位置接着读，事件序号连续、不重复，写了一半的那一行重读时每条事件只出现一次；已受理的消息不丢；单用户、单机，不需要数据库 |
| `/` 开头的输入 | 客户端不直接注入：常用命令做成按钮和面板，其余先提醒再发送 | 带参数的斜杠命令会被当成普通消息发给模型；打开菜单的命令在手机上看不到（[codex-notes §6](codex-notes.md#6-踩过的坑)） |
| 上下文提示 | 占用超过 80% 时提示，并提供「压缩」按钮（注入 `/compact`） | 数据来自 rollout 的 `token_count` |


### daemon 内部分层

`internal/daemon` 内部按四层划分，入口、功能模块与会话核心通过窄接口解耦，不再直接跨模块读写 `Daemon` 内部字段：

```
第 1 层  入口        rpc.go 的 handler：收请求、校验参数、转给对应模块，不写业务逻辑
第 2 层  功能模块    internal/daemon/{schedules,attachments,settings} 等子包：
                     各自持有自己的状态与锁，只通过本包定义的小接口调用会话核心
第 3 层  会话核心    internal/daemon：会话表、输入队列、审批、注入、生命周期
第 4 层  底层工具    agent 适配器、tmux、ptyhost、eventlog
```

分层遵守三条约束：

1. **单向依赖**：功能子包不 import `internal/daemon`，子包之间互不 import，也不 import `internal/relay`、`internal/server`、`cmd/...` 或具体 CLI 适配器包（`internal/codex`、`internal/claude`、`internal/antigravity`），由 `internal/daemon/deps_test.go` 守卫；跨子包共用的原子写盘、错误分类、随机 ID 与可取消互斥锁收拢到中立叶子包 `internal/fsutil`，并由同一守卫验证 `internal/fsutil` 仅依赖 Go 标准库，不会成为子包间的状态桥梁。
2. **窄接口装配**：每个功能子包只定义自身需要的最小宿主接口（`schedules.Sessions`、`attachments.Sessions`、`settings.Host`），由 `internal/daemon` 侧的适配器实现并在初始化时注入。
3. **不跨层持锁回调**：子包调用宿主接口前先拍下快照并释放自身锁；会话核心调用子包时也不持有会话锁。仅保留五处会话核心对 `attachments` 叶子存储的原子短调用：
   - `readMu` 下 `ImageStore.Process` 提取内联图片（注：`ImageStore.Process` 持 `ImageStore.mu` 时会调用 `Paused`/`WriteFailed` → `attachments.Sessions.StoragePaused`/`NoteWriteError`，但两者只进入 `diskGuard` 叶子锁，不触碰会话锁或 `Daemon.mu`）；
   - `lifecycleMu`+`s.mu` 下入队接管 `TakeUploads`/`Untake`/`UntakeFiles` 与 `queue.json` 落盘后 `ConfirmAcceptance`；
   - `ctlMu`+`s.mu` 下进入 `PASTING_IMAGES` 时 `Expose`；
   - `lifecycleMu` 下会话退出时 `DropSession`；
   - `s.mu` 下 `annotateUserMessage` 调用 `RecognizeFiles`（`inject.go`，仅执行 `os.Stat` 校验本地路径，既不获取 `Uploads.mu`，也不回调 `attachments.Sessions`）。
   除上述 `ImageStore.Process` 的纯叶子磁盘守卫回调外，其余 `attachments` 操作（上传块读写与提交、`SendFile`、`UsageSnapshot`、`GC`、`TrimImageCache`）均在 `Uploads.mu` 之外读取 `attachments.Sessions`，锁有向图严格单向无环。

### 客户端共享核心

三端（网页、Android、iOS）的客户端逻辑只在 Go 的 `clientcore/` 里写一份；各端是「壳」，只负责画界面和执行 I/O。目标形态借鉴 Elm 架构和 Crux：核心持有状态、处理事件、产出视图模型和要执行的副作用，壳不做任何业务判断。

#### 分层

```
┌──────────────── 壳（每端一份）────────────────┐
│ 界面    React / Compose / SwiftUI：只渲染 ViewModel，把用户操作发成 Event │
│ 文案    把 ViewModel 里的 Text{key,args} 翻成本地语言（i18n 生成的包装器） │
│ 执行器  执行 Effect：网络、存储、密钥、计时器、推送、文件和图片、剪贴板     │
│ 原生件  终端模拟器、Markdown 渲染、相机扫码、系统通知等平台组件             │
└──────────── Dispatch(Event) / View(Screen)，只传 protobuf 字节 ────────────┘
┌──────────────── 核心 clientcore（Go，一份）────────────────┐
│ app       根状态机：Model、Event 分发、Effect 汇总、通知哪些界面变了 │
│ screens   每个界面一个视图模型构建器：home、project、session、new、  │
│           schedules、settings、machine…，输出界面直接渲染的 ViewModel │
│ sync      同步引擎（sans-IO）：连接状态机、缓冲与补缺口、分页、指令生命周期 │
│ security  加密信封、成员链、配对、恢复、安全操作状态机                 │
│ domain    纯规则：projection、lists、agents、schedule、quota…           │
│ wire      官方 protobuf-go 生成代码（gen/remoteagent/{v1,core/v1}）     │
└────────────────────────────────────────────────────────────┘
```

依赖只能向下：`app → screens → sync / security → domain → wire`。`domain` 是不持有状态的纯函数，可以产出 `core/v1` 里的值类型（`Text`、图表、提醒卡这类视图片段），但不知道有哪些界面；整屏视图模型只在 `screens` 组装。`screens` 不做 I/O，所有层都不读时钟、不取随机数、不起 goroutine、不打日志；时间、随机数和 I/O 结果都以 Event 的形式进来。daemon 与核心共用、不属于客户端的纯规则（如判断指令是否执行的 `outcome`、成员链与信封校验）放在 `shared/`，两边各自 import，不复制。

#### 壳的两层职责边界

网页、Android 和 iOS 三个客户端壳各自只保留**界面**和**执行器**两层薄代码，二者对协议的认知严格隔离：

| 壳里的层 | 应该知道 | 不应该知道 |
|---|---|---|
| 界面（React / Jetpack Compose / SwiftUI） | 核心产出的视图模型、表达用户操作的意图事件、多语言文案（`Text`） | 任何客户端与 server / daemon 之间的线上协议消息（`v1.Command`、`ImageRef`、`Envelope` 等）及服务端报错原文 |
| 执行器（网络、本地存储、平台密钥、系统文件） | 字节如何收发与存取：WebSocket、WebRTC、RPC 路径、Bearer 认证头、数据库与文件读写、平台密钥签名与协商 | 字节内部的业务含义：不拼装业务请求、不解密或解析业务响应、不按命令种类截获缓存、不按报错文字分支 |

遵守以下约束：

- **核心持有全部业务规则与状态机**：连接与重连、命令槽位与重试去重、列表过滤排序、草稿与附件编排、安全向导与轮询、中继一元 RPC 超时与结构化错码归一化（壳只回报原始 HTTP 响应或 `RelayTransportErrorKind`，不手填 Connect 数字码）、直连字节管道上的信令帧/`Envelope` 编解码与在途 RPC 路由、直连 PC 失败退场（`disconnected` 等待 ICE 自愈；`failed` 发出在途去重的 `getStats` 采样并起 300 ms 核心定时器，先到者触发 `pc_failed` 关闭）、退出账号时的中继推送注销 RPC 与网页通知偏好回滚、连接检测 `/healthz` 探测（3 次顺序探测、8 s 超时、中位数与 `>= 500 ms` 判慢）、用量 90 天裁剪/分桶/切机器重置、日历跨度（`AppRootViewModel.shell_requirements` 声明 36 个月与 180 天含明日共 181 个本地午夜）以及结束会话分页默认每页 30 条都只在 `clientcore` 实现一次、测一次；壳内不新增业务状态机或二次转换层（如把核心视图模型再映射成壳自有的领域对象）。`DispatchCommandEffect` / `CommandOutcomeEvent` 仅保留给无密钥的 Demo 模式与金样夹具使用。
- **契约类型边界**：`proto/remoteagent/core/v1/*` 的视图模型、屏幕请求与界面意图事件禁止引用 `remoteagent.v1` 下的任何协议 `message` 或响应内嵌 `enum`（仅白名单内的顶层领域 `enum` 可复用）；执行器 `Effect` 与结果 `Event` 传递线上数据时使用不透明 `bytes`（或已封印密文字节）。该边界由 `clientcore/app/boundary_test.go` 自动化测试守护，历史白名单只减不增。
- **跨边界预算与热路径隔离**：终端 PTY 字节流与大文件分片走执行器专用管道直达终端渲染器或磁盘，不经过核心视图模型。
- **单核心生命周期**：App 从启动第一帧（含未建号、配对加入、紧急恢复、设备被移除等状态）起只运行唯一一个 `Core` 实例，不为登录前向导或退出检查另起第二个驱动循环。

#### 边界：两个调用，一套消息

- `Dispatch(Event) → Effects`：壳把用户操作、网络收到的报文、存储读取结果、计时器到期、生命周期变化都包成 `Event` 交给核心；核心更新状态，返回一批 `Effect`：要发的请求和报文、要读写的存储、要设的计时器、要签名或协商的密钥操作、要发的通知，以及 `Render{screens}`（哪些界面的视图模型变了）
- `View(Screen) → ViewModel`：壳按需取某个界面的视图模型（聊天这类长列表带可见窗口），直接交给界面渲染。界面里出现的每个值都由核心算好：排序、分组、状态、是否可点、路径缩写、标题截断、要显示哪条文案和参数
- 消息定义在 `proto/remoteagent/core/v1/`（`app.proto` 的 `Event`、`Effect`、`Screen`——其中 `Event` 按 `lifecycle`/`navigation`/`session`/`media`/`schedules`/`settings`/`transport`/`security` 8 个子域嵌套、`Effect` 按 `lifecycle`/`storage`/`media`/`transport`/`security` 5 个壳执行器子域嵌套以实现 $O(1)$ 分发，各界面一个 `*_view.proto`）。这是客户端内部契约，不是 wire 协议，改它不升协议版本；但三端和核心同版本发布
- 绑定只有这两个函数加 `New`/`Close`，用 gomobile 和 WASM 各包一次。新增功能只改 proto 和 Go，不加绑定函数，壳里不写逐个接口的包装

#### 界面要好改

界面会经常改，所以视图模型只描述「是什么」，不描述「长什么样」：

- 核心给：有哪些行、顺序和分组；状态、语气这类枚举；能做哪些操作及禁用原因；显示哪条文案和参数；数据的全集
- 壳决定：用什么组件、布局、间距、颜色、图标、动画和手势；枚举映射成什么样子；每端、宽屏或窄屏挑哪些字段显示
- 视图模型和 `View` 请求都不带屏幕尺寸、宽窄屏这类参数：同一界面只有一份视图模型，给全量数据和语义标记（例如「最需要处理的一项」），折叠成前几条、用卡片还是普通行、分栏还是单栏由壳决定
- 只有随状态变化的文字由核心给 `Text`；按钮名、标题、读屏标签这类固定文案留在壳里直接用 i18n 包装器，改它不碰核心
- 视图模型里不出现颜色、图标名、组件类型、布局位置这类字段。判断一次改动放哪边：只改怎么看起来 → 只改壳或文案 JSON；改显示什么或什么时候显示 → 改核心（三端随后各接一次）
- 核心和三端同版本发布，视图模型的 proto 可以随时加字段，不需要兼容旧版本
- 金样视图模型同时是预览数据：网页 `?demo`、Compose Preview、SwiftUI Preview 直接用它，改界面不需要起 server 和 daemon

#### 文案

核心决定「说什么」，壳决定「怎么说」。视图模型里的文字用 `Text{key, args}` 表示，key 取自 `i18n/messages/*.json`，`scripts/i18n.py` 同时给 Go 生成 key 常量；数量用参数交给各端的复数规则。壳只调用生成的包装器把它翻成字符串，不拼句子、不判断该显示哪句。

#### 状态归属与线程

- 核心持有全部客户端状态的权威副本（机器、会话、事件、偏好、草稿、安全状态）。壳不保留会被核心推导的状态，只保留纯界面状态（滚动位置、展开/收起、输入框正在输入的文字）
- 核心单线程：网页在主线程调用；Android 在一个串行 dispatcher 上调用；iOS 在一个 actor 上调用。执行器可以并发，结果统一回到这个线程发 Event
- 界面订阅方式各端照旧：网页 `useSyncExternalStore`，Android `StateFlow`，iOS `@Observable`；收到 `Render` 后只重取对应界面的视图模型

#### 密钥

Android 和 iOS 解锁后私钥字节在内存里，可以交给核心直接用；网页的设备私钥是不可导出的 WebCrypto 密钥。核心统一用 Effect 请求「对这些字节签名」「和这个公钥做 X25519」，由壳执行后以 Event 回填。这样三端走同一条路径，核心不假定能拿到私钥。

#### 体积与性能预算

- 体积：`scripts/core/build.sh` 构建时检查三项上限，超过就构建失败并删掉产物：`core.wasm` brotli（质量 6）`4,990,000 B`、Android `jni/arm64-v8a/libgojni.so` `16,350,000 B`、iOS `Corebind.xcframework` 的 `ios-arm64` 切片 `22,300,000 B`。超了先瘦身；确实要变大，单独一个提交改上限并写明理由。历次调整见该脚本的提交历史，当前实测见 [plan.md](plan.md)。已定的取舍：统一用官方 protobuf-go，它的生成代码与反射运行时约占迁移期体积增量的六成，换来单一类型栈，只冻结、不回退；对本仓自己的包关闭内联（`CORE_GCFLAGS`），并在 Web 与 Android 同时对 `google.golang.org/protobuf/...` 关闭内联（`PROTO_GCFLAGS`）与裁掉 Go buildid（`-buildid=`；标准库、`runtime`、`crypto/*` 与 `circl/*` 照常内联，热路径基准基本不变），CI 也跑 `wasm-opt -O1`；Android 正式包只打 `arm64-v8a`（debug / `.dev` 包保留 `x86_64` 给模拟器），`.so` 在 APK 内以 Stored（不压缩）存放、体积按 APK 内实际占用记，并用 `-Wl,--pack-dyn-relocs=android`（APS2，`minSdk = 26` 原生支持）压缩重定位；后量子原语用 Go 标准库 `crypto/hpke`、`crypto/mlkem` 与 `circl` 的 ML-DSA-65，`crypto/hpke` 初始化注册的 P-256/P-384 混合套件让链接器裁不掉 `nistec` 与 `mlkem-1024`，按不自写密码学组合的原则接受这部分体积。网页每次 `pnpm build` 由 `web/scripts/report-first-paint-size.mjs` 报告首屏 JS、CSS 与 wasm 合计 brotli 体积，只报告、不设门槛
- 依赖与确定性门禁：`clientcore` 与 `shared` 统一使用官方 `google.golang.org/protobuf` 与主 module 生成的 `gen/remoteagent/{v1,core/v1}`（由 `scripts/core/check_proto_gen.py` 校验与 `buf.gen.yaml` 零漂移），需拒绝未知字段的安全与持久化边界统一走 `shared/devicesec.{HasUnknownFields,UnmarshalKnown}` 递归校验 `protoreflect` 消息树。纯计算标准库（`fmt`、`cmp`、`slices`、`sort`、`encoding/binary`、`encoding/hex`、`encoding/json`、`reflect`）不设限制；`shared/deps_test.go` 与 `clientcore/app/deps_test.go` 严格守住 sans-IO 与确定性边界——`shared/deps_test.go` 保持不变（`shared/devicesec` 通过函数钩子接入后量子验签，不直接引入 `circl`、`crypto/hpke` 或 `crypto/rand`）；`clientcore` 非测试代码禁止直接引入 `os`、`os/exec`、`syscall`、`time`（仅 `clientcore/domain/schedule` 受控用于纯日历换算且禁用墙钟与定时器调用）、`net`、`context`、`sync`、`unsafe`、`math/rand*`、`log*`、`runtime` 与主 module `internal/*`，后量子原语与随机源仅允许经受控网关（`clientcore/corebind`、`clientcore/cmd/corewasm` 承接 `crypto/hpke`、`crypto/mlkem`、`crypto/ecdh`、`crypto/rand` 与 `circl/sign/mldsa/mldsa65`；`clientcore/pqverify` 仅做无状态 ML-DSA-65 验签）进入，wasm 闭包继续禁止 `net/*`、`os/exec`、`modernc.org/*`、`github.com/pion/*`、`connectrpc.com/*` 与 `internal/*`
- 性能：一次 `Dispatch` 典型小于 1 ms，`View(home)` 在 1000 个会话时小于 5 ms，聊天按窗口取；一次界面刷新跨边界不超过一两次，禁止在行渲染、比较器里调用核心
- 构建：`clientcore` 直接通过本地 `replace` 复用主 module 的 `gen/remoteagent/{v1,core/v1}` 与 `shared/*`，不 import 会带进 sqlite、webrtc、net/http、connectrpc 的主 module 包，确需复用的先拆出纯逻辑子包；gomobile 经中性路径构建，产物里不留检出路径（见 `scripts/core/build.sh`）
- 独立 module：gomobile 的依赖只进 `clientcore/go.mod`，不影响 daemon 和 server

#### 测试

- `domain`：共享向量（`testdata/projection/`、`testdata/lists/`、`testdata/markdown/` 等），只在 Go 跑
- `screens` 和 `app`：一套 Go 金样测试（`clientcore/app/golden_test.go`）——按 `testdata/screens/*.input.json` 喂入一串 Event，用 `proto.Equal` 核对 `EffectBatch` 和各步 `ViewModel`，并将同一批二进制 protobuf 金样（`testdata/screens/*.golden.pb`）导出给三端壳当界面测试输入；更新金样运行 `cd clientcore && CGO_ENABLED=0 go test ./app -run TestScreenGoldens -update`
- 壳：界面测试从金样 ViewModel 渲染，只验布局和交互，不验规则；执行器各自测与平台 API 的对接；每端一个绑定冒烟测试
- 金样的输入必须与真实 daemon 的返回一致：响应夹具由 `internal/daemon` 的真实 handler 产出或由契约测试核对（`internal/daemon/screen_fixtures_test.go`），不手写 daemon 不会产出的形状（曾因手写的目录列表把文件夹名写成完整路径而漏掉 bug）。三端直接解析二进制 protobuf 金样（`*.golden.pb`），不再维护 JSON 副本或手写 JSON 加载器
- 依赖方向由测试守住：`clientcore` 非测试包不得反向依赖上层（如 `sync` 引用 `screens`），不得引入主 module 的 `internal` 及违反 sans-IO 边界的网络、文件系统、墙钟与全局随机源包
- 端到端：真实 server、daemon 和 CLI 的链路，按 AGENTS.md 执行
- 迁移的验收看产品代码净减少，不只看删了多少：壳里不应出现「把旧类型组装成请求、再把结果转回旧类型」的转换层
- 迁移收尾（2026-12-04）：壳执行层收敛做完 G11 与 G4 里的两项修复后停止，G3 控制面和直连数据面分片（P5-B）留在壳里，靠共享协议向量测试保持三端一致。理由：11-10 到 12-04 `clientcore` 与 `shared` 从零增至约 10.5 万行，三端壳的产品代码却各增加数千行，每轮迁移后的全局审查都查出新的高危问题；数据面在最热的收发路径上，挪进核心收益小、风险大。此后 `core/v1` 契约只为新功能增长，不再为迁移增长

#### 迁移顺序

按依赖从下往上，每一步都让壳直接用核心的视图模型、删掉旧的领域类型和转换层，进度在 [plan.md](plan.md)：

1. 骨架：`app` 的 `Dispatch`/`View` 与 `Text`，home、project、new-session 三个界面的视图模型，删掉三端的列表规则和对应领域类型
2. `sync`：连接状态机与重连、机器和会话目录、分页、事件缓冲与补缺口、偏好、指令生命周期进核心，壳的 Remote 退成传输、密钥、存储和计时器的执行器（与第 1 步一起交付）
3. session 界面：聊天行、审批、提问、队列、计划，复用 `projection`
4. schedules、machine status、quota、settings
5. `security`：信封、成员链、租约、HPKE/加密门、持久安全操作状态机、建号/配对/删除/轮换/交接/恢复流程、统一 v4 本地安全记录管理与退出推送注销均在 `clientcore/security`、`clientcore/app` 与 `shared/devicesec` 中实现；各端仅保留平台安全存储适配、`Key*`/`CryptoBatch` 密钥执行器、本地推送清理与界面，坚持「核心里不自写加密原语」；客户端仅在遇到 S6 之前的历史 `v2`/`v3` 本地安全记录时清理旧记录并提示重新配对，`v4` 起本地安全记录按第 4 节规则保持向前兼容、不再清库重建
6. 附件上传与共享文件下载的状态机（`clientcore/app/attachments*.go`、`shared_files.go`，规则在 `domain/attachments`、`domain/sharedfiles`）；直连选路策略、信令与 DataChannel 字节管道（路径可用性、退回与等待、指令两路同发、在途直连 RPC/推送事件限流与终端恢复重连）均在 `clientcore/transport` 与 `sync` 中实现，三端壳仅保留平台原生 WebRTC / WebSocket / HTTP / Timer / 密钥 / 加密字节执行器
7. Markdown 和终端 SGR 的解析（渲染留在壳）：终端回看历史与 SGR 已在 `clientcore/domain/termhistory`；Markdown 块级、行内与保守 LaTeX 数学公式解析已迁入 `clientcore/domain/markdown`（会话与定时等视图模型预带解析好的 `MarkdownDocument` 保持行渲染零跨边界调用，独立本地 `.md` 查看器经无状态 `ParseMarkdown` 单次解析，三端壳仅保留纯视图渲染器）

同步必须先于各界面进核心：第 1 步曾让同步留在壳里、由宿主把壳的状态翻成 Event，三端宿主各写了 600 到 1100 行翻译代码，产品代码不减反增。界面迁移只在核心已持有它所需的状态之后进行。

## 6. 接入 Codex

Codex 以原生 TUI 跑在 tmux 的 PTY 代理下，由 daemon 结合 rollout 解析、屏幕识别、hook 与会话级 MCP 实现收发、审批、提问、计划、模型切换、压缩、分叉与额度读取。完整接入设计见 [architecture-cli-usage.md](architecture-cli-usage.md#6-接入-codex)（实测见 [codex-notes.md](codex-notes.md)）。

## 7. 审批

`remote-agent hook codex` 作为 Codex 的 `PermissionRequest` hook，通过 unix socket 把请求交给 daemon。daemon 先读完 rollout，按最近一次 `turn_context` 的 `approvals_reviewer` 判断会话的审批方式：

| 会话的审批方式 | hook 的行为 | 用户看到什么 |
|---|---|---|
| 开着 `auto_review`（Codex 的 `Approve for me`） | 不输出、正常退出，交给 `auto_review` | 手机上不弹审批卡；模型在操作前拿不准时会在对话里问你（已实测），直接回复即可；`auto_review` 直接拒绝后模型会不会来问，未验证 |
| 没开 `auto_review` | 把请求转到客户端，等待回复；超时拒绝 | 审批卡片：允许、拒绝（见下文「客户端只允许单次审批」） |

依据：Codex 先调用 hook，hook 不表态时才交给 `auto_review`；hook 只能返回 allow 或 deny 加 message，做不到原生审批框里的「以后不再询问」（notes §3、§4）。

- **hook 的超时**：hook 定义里的 `timeout` 设为 3600 秒，审批超时必须比它短。hook 自己超时的话，Codex 会改为在终端里弹原生审批框（notes §3），就做不到「超时拒绝」了
- **daemon 连不上**：hook 什么都不输出，交给 Codex 在终端里弹原生审批框，仍然由人决定。审批等待中 daemon 重启时，hook 会重试 30 秒，连上新的 daemon 后重新发起审批；旧的那条记为「已取消」

**Claude Code** 的审批走同一个入口 `remote-agent hook claude`，但规则不同，不照搬上面的 `auto_review` 分支：

| | 做法 | 依据 |
|---|---|---|
| 转不转给客户端 | 所有模式下都转：`PermissionRequest` 只在 Claude Code 要弹权限框时才触发，bypass 和 auto 放行的请求根本不会来 | [claude-code-notes §6](claude-code-notes.md#6-审批permissionrequest) |
| 终端里 | 原生权限框和 hook 同时出现，电脑和手机谁先答算谁的 | 同上 |
| 本地先答 | 屏幕上见过的权限框消失、这个工具已经有了结果或这一轮结束时，把卡片记为「已在终端处理」（`APPROVAL_DECISION_TERMINAL`）并让 hook 退出。本地选了「允许」时 Claude Code 不会结束 hook，只能靠 daemon 自己发现 | 同上 |
| 超时 | 照样返回拒绝；原生框随之消失 | 同上 |
| AskUserQuestion、ExitPlanMode | 它们也会触发 `PermissionRequest`，hook 直接不表态，不出审批卡；它们由第 16 节的提问和计划处理 | notes §6、§7、§8 |

### 客户端的审批模式

客户端的模式切换只做各 CLI 都有的 4 种，这样接入新的 CLI 时不用改界面：

| 客户端 | Codex | Claude Code | Antigravity |
|---|---|---|---|
| 询问 | `Ask for approval`（`/permissions`） | manual | Default + `toolPermission: request-review`（启动时定） |
| 自动 | `Approve for me`（`auto_review`） | auto | Auto（部分账户不可用） |
| 计划 | Plan mode（空闲时 `/plan` 进入、Shift+Tab 退出，和权限相互独立） | plan | Plan |
| 完全放行 | `Full Access` | bypass（启动时没允许的会话置灰） | `toolPermission: always-proceed`（只能启动时选，选了不能切回） |
| 不提供 | — | accept edits | accept edits |

各项的实测情况见 [codex-notes §4](codex-notes.md#4-审批模式)、[claude-code-notes.md](claude-code-notes.md) 和 [antigravity-notes.md](antigravity-notes.md)，Antigravity 的做法见第 19 节。

- **客户端只允许单次审批**：「允许」通过 hook 返回 allow；「拒绝」可附说明，通过 hook 返回 deny，不中断整轮。「以后不再问」由用户在原生终端里选择，daemon 不自动按原生审批框的第二项。现有 hook 和屏幕信息不能把这个选项可靠绑定到特定工具请求，同前缀命令、同名文件和留在历史里的文本都可能误匹配。daemon 不声明远程永久审批能力；客户端发来永久审批请求时明确拒绝，保留原审批等待用户处理。
- **「询问」的语义不抹平**：Codex 在工作区内改文件、跑命令本来就不问，只有联网和越界才问；Claude Code manual 每一步都问。客户端按 CLI 实际发来的请求显示
- **Codex 的计划模式**：计划模式和权限是两个开关。选「计划」只打开计划模式、权限不变；选其他三种会先关掉计划模式再切权限
- **以 CLI 为准**：客户端只发「切换」指令，显示的是从 rollout、transcript 或屏幕读回来的结果；在电脑终端里切的，聊天里记一条。终端切到了这 4 种以外的模式（如 accept edits），照实显示
- **会话中途切到完全放行要二次确认，新建会话不确认**：客户端的新任务不指定审批模式（第 13 节），新会话用 daemon 设置里这个 CLI 的默认模式，那是用户在电脑设置里明确选的，按它新建时不弹确认，会话里写在导航栏的状态行。定时任务自己带模式，选完全放行时在定时任务里确认。
  - **新建请求没指定时**：用 daemon 设置里的默认模式，再没有就沿用 CLI 自己的配置。
  - **读出 CLI 的默认模式**：沿用 CLI 配置时，客户端事先不知道它是什么，所以 daemon 把每个 CLI 实际生效的默认模式读出来放进机器元数据（`AgentInfo.default_mode`，只读配置、不改任何文件）：Claude Code 按它的优先级读托管设置、项目的 `.claude/settings.local.json` 和 `settings.json`、用户的 `~/.claude/settings.json` 里的 `permissions.defaultMode`，都没有就是 manual；Codex 读 `config.toml` 顶层和所选 profile 的 `approval_policy`、`sandbox_mode`、`approvals_reviewer`，没写的按 Codex 的默认值。`config.toml` 用 TOML 解析器（BurntSushi/toml）读，不按行猜：`'never'` 这样的字面量字符串、`profiles.x.sandbox_mode = …` 这样的点号键、内联表都是合法写法，Codex 照它们启动，漏读一种就会把完全放行的配置报成询问。读不出来（文件读不了、不是合法 TOML、这几个键的值不是字符串）就标为未知。
  - **客户端怎么用**：新任务不显示它；定时任务的「权限」行在没选时用它写出默认是什么，未知写「跟随 CLI 设置」。默认是自动而所选模型没有自动模式时，新任务不能开始并提示换模型或改默认（第 13 节）。
  - **为什么不拦截**：这些默认值都是用户自己写的配置，算明确选择，所以 daemon 也不据此拒绝新建

## 8. 项目标识

项目按会话工作目录的**绝对路径**判定：路径相同就是同一个项目，不同电脑上路径相同的目录也算同一个项目；项目名是路径的最后一段。分组在客户端完成（`web/src/model.ts`），路径在加密的会话元数据里，server 看不到。同名但路径不同的是两个项目，列表里用路径区分。

会话标题由 daemon 从第一条用户消息生成，写进加密的会话元数据：去掉开头的图片占位（`[Image #N]`），取第一行的首句（到第一个中文标点，或后面跟空格的英文标点为止，前 4 个字符内的断句不算），最多 40 列宽（汉字算 2 列），超出加省略号。理由：整句当标题既不概括内容又必然被截断，而首句不需要调用模型，内容也不出本机。只有图片没有文字的消息不产生标题，由下一条消息命名；还没有标题时客户端显示「项目名 · 开始时间」。

用户可以给会话重命名。自己起的标题存在 daemon 的会话记录（`session.json`）里，优先于自动标题，之后的消息不再改它；留空保存就清掉它、恢复自动标题。标题一行，最多 60 个字，由 daemon 去掉首尾空白并把换行等空白折成空格后校验。理由：标题本来就由 daemon 写进加密的会话元数据，改名走同一条路，所有客户端和通知自然一致，server 仍然只看到密文；代价是电脑离线时改不了。已结束的会话也能改。只改 remote-agent 显示的标题，不动 CLI 自己的会话名（Claude Code 的 `/rename`、Codex 的自动标题），免得为一个显示用的名字去驱动终端菜单。

### 会话列表排序

网页、宽屏侧栏和 Android 使用相同规则：「需要处理」先按审批、问题、计划、终端弹窗排列，同类型按当前待处理请求的开始时间从早到晚；多项审批或问题取仍待处理项中最早的时间，解决后转到下一项。「进行中」包括启动、运行、空闲和离线会话，按会话创建时间从新到旧，离线不改变位置。「已结束」按实际退出时间从新到旧。时间相同使用会话 ID 的字典序；项目排序时间相同时使用项目路径的字典序。分区变化会移入对应列表，当前选中会话继续遵守侧栏保留规则。

等待和退出时间由 daemon 从本地事件日志重建；计划等待从稳定终端画面首次显示批准提示时记录，弹窗从进入对应阻塞状态时记录。时间跟随加密会话摘要传输，server 无需解密或参与排序。后台输出和重连的上传时间只用于最近活动显示，不决定会话或项目列表的位置，也不决定新会话从哪个会话继承配置：继承取列表顺序里最靠前的会话，即未结束的优先（创建时间最新的），否则最近结束的。理由：会话列表按这个顺序分页取回，按它继承，已取到的部分就足以确定继承自谁；按上传时间的话，一个被改名或重传过的旧会话可能排在没取到的页上。会话没有等待或退出时间时用创建时间；摘要未解密时用零和 ID，摘要首次到齐后再按创建时间归位。

### 主页的范围

主页和宽屏侧栏是一条会话时间线：需要处理、进行中，然后是已结束的会话，按今天、昨天、近 7 天和月份分组。它的范围是某个项目或全部项目，由标题切换。理由：按项目分组的主页在只有一个项目时几乎是空的，要找的会话都藏在项目页里；把项目变成范围后，一个项目的人看不到项目这一层，多个项目的人仍然可以按项目看。

- **默认与记忆**：未移除的项目只有一个时范围是它，否则是全部项目。用户选过的范围记在这台设备上（网页 `localStorage`，Android 和 iOS 本机设置），不进账户偏好，因为不同设备常常看不同的项目；记住的项目已移除或不存在时按默认。Android 和 iOS 的本机设置是磁盘上的明文，所以记的不是项目路径，而是用账户密钥对路径算出的标记（第 9 节的 `home-scope`），对照项目列表才认得出是哪个项目；网页记的是路径。宽屏上打开某个项目会把范围换成它
- **范围内有什么**：全部项目列出未移除项目的全部会话；已移除项目的会话只在需要处理和进行中里出现，和上文「从项目列表移除」一致。某个项目的范围里，进行中和已结束只列它自己的会话；需要处理不受范围限制，始终列出账户里全部待处理的会话，免得别的项目的审批被范围挡住，不在范围内的那几行写出项目名
- **行内写什么**：第二行是状态词和预览；项目只在全部项目里写（以及上面说的范围外的待处理项），CLI 只在范围内的会话用过不止一种时写，机器只在账户里不止一台电脑时写。理由：只有一个项目、一种 CLI、一台电脑时，这三项每行都一样，是噪音
- **筛选**：范围内会话超过 8 个时提供按标题筛选，不分大小写的子串匹配，在客户端对已解密的会话摘要做，标题不离开客户端；不搜对话内容（[scope.md](scope.md)）
- **已结束的分页**：先显示 30 个，滚到底再加 30 个；显示到已取到的末尾时再向 server 取下一页，见下文「会话列表分页」
- **没有单独的项目页**：宽屏选中项目后侧栏列出它的会话，主区域是它的新建输入框；手机上范围是某个项目时，新建按钮直接进它的新任务页

### 会话列表分页

客户端不一次取回全部会话。`ListRemoteSessions` 的第一页是全部未结束的会话，加最近结束的 50 个；之后每页是游标之后的 50 个已结束会话，从最近结束的到最早的，结束时间相同按会话 ID。理由：会话只增不减，全量取回的下载和解密都随总数增长；而界面真正需要完整的只有未结束的会话（需要处理、进行中），已结束的只在往下翻时才用到。

- **server 知道什么**：会话状态在加密的元数据里，server 分不出哪些已结束，所以 daemon 在 `PutSession` 里另外用明文告诉 server 结束时间（`ended_ms`，未结束是 0），server 只用它分页和排序。这比原来多暴露了「这个会话已结束、何时结束」；结束的时刻 server 本来就能从这次上传的时间大致看出（[scope.md](scope.md) 第 4 节）。客户端显示和排序仍用加密元数据里的时间，`ended_ms` 只当游标用。取 daemon 上报的值而不是 server 的更新时间，是因为重传元数据不该改变会话在列表里的位置
- **结束时间取值**：元数据里的结束时间；没有记录的取创建时间，和客户端排序的规则一致（上文「会话列表排序」）；都没有时取 1，保证已结束的会话不为 0。会话被恢复后回到 0
- **归在任务下的会话**：daemon 另用明文的 `task_owned` 布尔值说明该会话是否归在任务下；只在已结束分页中用 SQL 排除它；未结束集合和按 ID 查询照常返回，使离线期间出现的审批在冷启动和刷新时也能进入「需要处理」。这多暴露了「这个会话暂未被用户接手」这一点，不暴露任务 ID、标题、触发配置或执行消息。客户端以加密 `Session.task_owned` 为显示依据，从进行中和已结束列表中排除任务会话；审批、提问、计划和弹窗仍进入「需要处理」，并显示项目名
- **推送元数据**：`NOTIFY_KIND_SCHEDULED` 是明文路由类别，定时轮也不再发 `TURN_ENDED`。server 可以据此推断某个会话在运行定时任务、发生过定时结果通知（无法据此区分 Agent 与 daemon），包括未归在任务下的用户对话；结合 `task_owned` 能知道归属变化。任务 ID、标题、消息和通知正文仍加密，缺少推送本身不证明没有运行。
- **分页代价**：已结束查询仍沿 `sessions_ended` 索引扫描，并逐行用集合表主键做 `NOT EXISTS`；隐藏行很多时，凑满一页需要越过更多索引行，当前没有单独的可见会话索引或配额豁免。
- **和 server 不一致时**：daemon 连上后在 `ListSessionHeads` 里看到 `ended_ms` 或 `task_owned` 与本地不同，就重传元数据。`task_owned` 使用独立的集合表 `task_owned_sessions`，启动时 `CREATE TABLE IF NOT EXISTS`；不 ALTER 已有会话表、不改 schemaVersion（仍为 6）、不扫描或改写旧行，因此已有库直接启动，不要求运营者手动升级，也没有数据迁移。没有集合记录就是普通会话，未上报此值的 daemon 不会隐藏会话。集合变更与接受新元数据在同一事务，过旧修订或没有元数据的上传不能改变它；删除账户或电脑档案时同时清理
- **项目从哪来**：项目原来由客户端从全部会话里归出来，分页后只有旧会话的项目会消失。所以每台机器在加密的 `MachineMeta` 里带一份项目摘要：路径、已结束会话数、最近创建和最近结束的时间。它只在会话开始、结束或接手时变化，不随会话运行重传；归在任务下的会话不计入项目摘要。客户端的项目列表是各机器的项目摘要加上已取到的会话；是否有未结束的会话仍看会话本身。用「新项目…」选好目录时，客户端把所选机器写进这个项目的项目设置（第 13 节）；一个项目只在项目设置里出现、还没有会话时也列出来，按添加时间排在所有会话已结束的那一组，这样它在刷新后和账户的其他客户端上都在。项目设置里的机器已不是账户里的机器时不列。选的目录已经是项目时不写，项目设置保持原样。范围里「共 N 个」的 N 来自摘要里的已结束会话数
- **往下翻**：显示到已取到的已结束会话末尾、server 还有下一页时，取下一页。范围是某个项目时，一页里可能没有它的会话，就接着取，直到够显示一屏或取完
- **筛选**：按标题筛选要对全部标题做，所以开始筛选时把剩下的页都取回来，取完之前末尾写「正在读取更早的会话…」。筛选是偶尔的操作，为它在 server 上建索引就得让 server 看到标题
- **响应字节预算**：一次列表响应按 Protobuf 编码上界限制为 32 MiB，逐行读取时先计费再解码信封；第一页的未结束和已结束会话共用预算，按 ID 查询同样计费，重复 ID 也不豁免。超过时返回 `ResourceExhausted`，不静默截断；这不提供未结束会话的分页。
- **按 ID 取**：打开的会话不在已取到的范围里时（通知、链接、分叉来源），用 `session_ids` 单独取它；取不到才显示「找不到这个会话」
- **重新连接后**：第一页重新取回。本地已有而这一页里没有的会话：所属机器的保留行已从 server 消失才删掉（已撤销成员仍可有档案，不能仅凭当前成员列表删除）；已结束、且按游标排在这一页之后的保留（它属于后面的页）；其余的删掉（已不存在，或在别处被取到时再出现）
- **本地缓存**：网页缓存第一页的密文和机器列表，下次打开先显示。事件缓存不再按会话列表清理，只按容量淘汰最久没打开的，因为客户端不再知道完整的会话集合

### 项目列表偏好

项目仍按绝对路径分组。常用、隐藏和项目设置（第 13 节）都属于账户，在客户端之间同步；用独立用途密钥加密后交给 server 存储和转发，server 只能看到不含路径的对象 ID、修订号与密文。客户端解密后按项目路径匹配，不向 server 上传明文项目名或路径。常用按设为常用的顺序稳定排列，其他项目先按是否有未结束会话分组：有未结束会话的项目在前，所有会话已结束的项目在后；各组按项目内最近创建会话的时间从新到旧排列，相同时间按项目路径字典序。运行、空闲、等待处理和离线都算未结束，状态之间切换、输出和重连不改变项目顺序。新建会话可以前移项目，最后一个未结束会话退出时项目移到已结束组。旧会话缺少创建时间时用零，摘要首次解密后按创建时间归位。

偏好写入带预期修订号：冲突时取回最新密文、解密，再重做当前项目这一项改动，保留其他项目的并发改动。界面先显示保存中，server 接受这次 CAS 后更新列表；断线时显示缓存，修改的入口按禁用显示。新设备读取账户偏好；退出或清除本机数据只删除本地缓存，不删除账户的常用项目。

「移除项目」只是隐藏入口，不结束会话、不删除历史、不屏蔽提醒；隐藏项目不出现在项目列表或新建选择器，进行中的会话与待处理项仍照常展示。移除前确认一次，确认后没有撤销，也没有已移除项目的列表：界面上移除就是移除，少一套「恢复」的概念和页面。要再用，把同一个目录加成新项目，客户端发现它在隐藏列表里就取消隐藏，原来的会话、历史和项目设置都还在；从通知或会话进到隐藏项目的页面时可以查看，页面上有「重新添加」，加回来之前不能新建。新增会话不会把隐藏项目自动放回列表。偏好对象的格式没有变，仍是常用、隐藏和项目设置三个列表。

项目在范围菜单、新建时的选项目和项目管理三处是同一个列表：同样的分组和排序、同样的两行（名字；路径加进行中的数量，没有进行中而它的电脑都不在线时写「电脑不在线」）、同样的「新项目…」，只有行尾不同。两端各由一个共用的组件画，免得三处各自演变。

主页和范围菜单见 [client-v69 · 主页](design/client-v69.html#home)，项目管理的布局与具体交互见 [client-v69 · 项目管理](design/client-v69.html#projects)。目标机器离线时由用户选这次用的机器，不改项目设置，也不在输入中途自动更换机器或 CLI。在新建输入框旁切换 CLI 保留草稿，改用项目设置里这个 CLI 的那一套。

## 9. 账户、设备和密钥

账户采用单设备管理权与抗量子安全状态（v4），成员链、设备配对（SAS 核对）、恢复码 48 小时交接、设备移除、租约及断线提示均在客户端与 daemon 之间端到端验证，server 只存密文与公开状态头。完整密钥与配对设计见 [architecture-security-sync.md](architecture-security-sync.md#9-账户设备和密钥)。

## 10. 报文、同步和指令

会话事件、元数据与控制指令封装在 `Envelope` 密文内传输，通过单调序号保证同步不丢不重、通过 `request_id` 保证指令幂等，支持多客户端并发读取与大事件截断。完整信封、同步与指令语义见 [architecture-security-sync.md](architecture-security-sync.md#10-报文同步和指令)。

## 11. 终端视图

客户端打开终端时，通过 Link 发加密 `OpenTerminal`，带随机逻辑流 ID。路径无关的序号、ACK、热备、barrier 与有界恢复统一见 [transport.md](transport.md#终端连续性)，不随路径另开 tmux。RelayPath 中双方仍用流 ID 连 server `/v1/term`，server 配对后原样转发、**不存储、不解析**：一端必须是客户端，另一端是指定机器；先到者最多等 20 秒。当前产品只有此中继路径，逻辑恢复尚待实现。主 WS 更换不关闭健康的独立终端 WS。每个终端绑定打开它的已认证 Client 成员及其密钥，打开前注册授权、建流后再次确认；认证被暂停时不先回成功再关闭。安装成员变更后主动撤销被移除、改角色或换密钥的成员流，且每个输出帧再次检查该绑定；不需要等待该客户端继续输入。全局认证/租约失效关闭既有流，恢复后只允许开新流，旧流不复活。

- **画面来源**：daemon 为每条流起一个 tmux control mode 客户端（`tmux -C attach`），它不参与窗口尺寸的计算。先开始接收 `%output` 里这个 pane 的输出，再用 `capture-pane -e` 和光标位置拼出快照，快照之后把收到的输出全部转发。抓屏前后到达的输出可能已经在快照里，会再画一遍；Codex 用绝对坐标绘制，重画不改变结果，而丢掉它们会让画面缺块。窗口尺寸变化时（`%layout-change`，比如电脑上调了终端大小），重新发快照
- **回看历史**：新建 tmux pane 的保留上限为 100000 行，已有 pane 不追溯扩大。实时画面不留本地回滚：在终端上往上滑（触摸、滚轮、触控板）进入回看，同一块区域换成只读的历史阅读区，没有单独的「历史」入口。首次请求在本机用 `capture-pane -e` 生成固定快照，再按游标倒序取每页最多 200 行、256 KiB 的整行，行内带 SGR 颜色序列；客户端只解析颜色和字形属性，按实时画面的字号和列宽显示，其他控制序列丢弃，不当作终端指令回放。滑近顶端自动加载更早内容并保留阅读位置；回看时新输出不移动画面，只提示有新输出，点提示、滑到底或按任意按键回到实时，按键照常发出。回看不改变远端程序。快照不随输出或窗口尺寸变化而改变，避免分页重叠或漏行；关闭连接后游标失效，再次回看重新抓取。为什么不把旧内容拼进实时终端的回滚：实时流从快照开始，拿不到可靠的对齐点，拼接会重行或漏行
  - 每条流只保留一份历史快照，存在权限为 0600、创建后立即 unlink 的本机临时文件中，不落到中继，也不会在 daemon 崩溃后留文件。单次捕获限 64 MiB、5 秒，超出报错，不悄悄删掉较早记录。单行超出一页预算也明确报错。
  - 历史请求和响应经过现有终端信封加密。独立工作协程抓取快照，输出和输入继续处理；只排队一条请求，洪泛时关闭该客户端的流。三端把历史响应计入积压上限；请求超时可重试，迟到或上一次回看的响应不进入新页面。
  - Codex 用 `--no-alt-screen` 启动，把输出留在 tmux 历史里。已丢弃或 CLI 未写入终端历史的内容不能恢复；完整对话仍看聊天页。
- **加密**：每一帧用当前时期与用途派生的密钥、结合会话种子封成信封，并由发送设备签名；类型分输出和输入，`request_id` 是流 ID，`seq` 是各自的帧序号，业务消费者只接收已验证的连续帧；当前实现的严格递增检查不能直接接收双路广播，替换入口与重复/缺口处理见 [transport.md](transport.md#终端连续性)
- **输入**：客户端敲的键经现有 tmux control 连接的私有输入管道发送 `send-keys -H`，逐条等命令结果，不把按键放进进程参数。整帧输入持有会话控制锁，多个终端流不会交错；命令超时就关闭这条流，避免把迟到的结果认成下一条的结果。按键进入 pane 后走的是和本地键盘相同的路，所以注入消息时对本地按键的暂存同样挡住它们
- **尺寸**：客户端每次连上终端，收到第一份快照后自动适配一次：`resize-window` 到客户端能放下的大小。用户点「还原」或关闭终端时把 `window-size` 设回 `latest`；在这个终端点过「还原」后重连不再自动适配，要手动点「适配」。没适配时客户端按列数缩小字号，最小缩到 6（Android 为 dp、iOS 为 pt、网页为 CSS px，与「字号」可选的最小值相同）；到 6 还放不下整行就保持 6，实时画面和回看都可以左右滑动查看，回看打开时停在实时画面当前的横向位置。手势按起手方向区分：横向是平移，向下拖是进入回看。Android 和 iOS 的「字号」可选 6 到 22。别处改了尺寸不自动抢回，免得两个客户端来回改。网页上已适配的终端在面板宽度变化（调整浏览器窗口、在「终端」和「并排」之间切换）后重新适配，高度变化不触发，所以手机键盘弹出不改远端尺寸。Android 已适配时主动调整字号也重新适配
- **积压**：server 写一侧超过 10 秒写不出去就断开该物理中继管道；逻辑流的恢复/重建边界见 [transport.md](transport.md#终端连续性)，不能把一次路径关闭直接当作用户终端关闭

## 12. 推送通知

server 首次启动时生成 VAPID 密钥对，存在数据库里。客户端订阅时说明要哪几类通知：「等我处理时」（审批、提问、计划、终端弹窗）和「一轮结束时」。网页和 Android 登记订阅时还默认加入独立的定时结果类别；它不受普通轮次结束开关影响。

- **谁决定推送**：server 看不懂事件，由 daemon 在事件上传成功之后调用 `Notify`，只说明会话 ID 和类别。只对两分钟内发生的事件通知，重连后补传旧事件不会推送。server 因推送容量已满而拒绝的通知，以及连接中断、没等到 server 答复的通知，daemon 记着，在这两分钟内每轮同步再发一次，重连后也一样；server 明确拒绝的不再发
- **定时结果**：定时轮次的结束不产生普通轮次结束推送，即使 daemon 重启或补传也一样。Agent 调用 `notify_user`，或启用了任务级「完成后通知」且本次运行尚无通知时由 daemon 补发，已持久提交的通知事件都走原有上传后 `Notify` 链路，使用 `NOTIFY_KIND_SCHEDULED`。每个通知事件以公开序号去重，互不合并；Web Push 的 tag 加入同一个事件键并保持类别在末尾，Android 使用会话与 FCM event 键作为通知 tag，点击用的 PendingIntent 也用这对标识区分，避免只靠数字哈希 ID 时不同会话或事件互相覆盖目标，不同事件各自保留，同一事件重投只更新自己。FCM event 只携带原本已公开的事件去重键，不放任务或运行 ID；不能把任务 ID 暴露到去重键。成功表示已记录以供投递，不保证用户收到；server 在 `Notify` 的响应里带回这个账户登记了推送的设备数（`push_devices`，不分类别），为 0 时 `notify_user` 的结果附一句说明，让 Agent 如实告诉用户没有设备收得到，daemon 也记一条日志。daemon 按[运行来源的标题规则](architecture-daemon-schedules.md#主动通知与客户端发现)在记录通知事件时补齐最终标题，不依赖任务当前目标定义。封装 NotifyContent 时原样使用事件内的最终标题，签名和端到端加密后交给 Android 和网页；冷启动无需先拿到会话元数据，重试也不会被后续改名改变标题。正文是 Agent text 或 daemon 自动摘要；Android 解锁时默认显示任务名和摘要，锁屏规则见 [Android 推送](android-client.md#推送和通知里审批)。网页的锁屏边界见 [scope §4](scope.md#4-信任边界)。两分钟补传窗口及容量重试与其他通知相同
- **网页内容**：仅 `NOTIFY_KIND_SCHEDULED` 附带和 FCM 相同的 NotifyContent 信封密文（base64）；标题、摘要在 server 上始终不可读。完整 JSON（含编码膨胀和路由）最多 3993 字节，为 [RFC 8291 §4](https://www.rfc-editor.org/rfc/rfc8291.html#section-4) 的 4096 字节上限预留 Web Push 加密开销，超限只发通用文案。其他类别仍只有通用文案和跳转会话 ID；普通通知同一会话同一类别 15 秒内只推一次
- **网页本机解密**：SW 从同源 IndexedDB 读取现有 `remote-agent-security-v4` 记录（`readV4RecordForNotify`），将通知信封与记录快照交给 `core.wasm` 的共享安全核心复用完整成员链验证、租约、固定安全域、发送者签名、内容密钥，再由网页端 `CryptoBatch` 执行器完成对称加密与 AES-GCM 校验并核对 Notify 类型、机器/会话、公开事件序号和推送路由。缺密钥、未来状态、过期租约（网页 72 小时未在前台打开即过期，打开一次即续）、移除成员、数据或验证错误都用「定时任务有新结果」，不在后台同步状态。它不使用成员签名私钥、不签管理或控制操作、不写入本机状态、不向中继索取密钥；读取过程中成员状态变化也退回通用文案。此路径可以访问本机内容密钥与不可导出的 X25519 接收密钥，SW 与页面及发布渠道同属信任边界，不构成同源脚本之间的密钥隔离。`web/service-worker.ts` 用现有 Vite 将缓存逻辑与解密模块打成单个经典 `sw.js`，开发和产品构建使用相同入口，不依赖运行时跨文件导入
- **客户端**：网页和 Android 的 `NOTIFY_KIND_SCHEDULED` 不受应用前台抑制，照常弹系统通知；唯一例外是用户此刻正看着目标会话：Android 当前可见页面就是该会话，网页存在可见、聚焦且路由恰为该会话的窗口。首页、其他会话或子页面不算正在看目标会话，后台保存着该会话路由也不算。任务会话不在默认列表；三端在对话中显示独立通知行，在任务列表和运行记录显示最近结果，仍保留上述系统提醒规则。其他通知类型保持前台抑制；点通知打开对应会话。iPhone 上要先把网页添加到主屏幕才能订阅推送。推送服务返回 404 或 410 时，server 删掉这个订阅
  - 网页每次连接成功后按本机保存的推送偏好重新登记订阅，包括设备被移除后重新配对的情况；只在浏览器已有通知许可时恢复，不再次请求许可。
- **推送后端**：`SetPushTarget` 按类型登记推送目标，Web Push 和 FCM 并存，旧的 `SetPushSubscription` 留给网页。server 用 FCM HTTP v1 发送，服务账号文件由 `-fcm-service-account`（`RA_FCM_SERVICE_ACCOUNT`）指定，`deploy/deploy.sh` 发现本机有 `~/.config/remote-agent/fcm-service-account.json` 时把它复制到 server 的数据目录并设好；没配置就不发 FCM，`SetPushTarget` 返回未启用；FCM 说 token 失效时删除。没有可用的 GMS 时静默降级为 App 内查看，不做 UnifiedPush
- **Web Push 出站限制**：订阅端点必须使用公网 HTTPS 的 443 端口；每次连接解析 DNS，拒绝非公网地址并直接连接核验过的 IP，防止 DNS rebinding。请求不用环境代理，也不跟随重定向；失败日志不写可能含订阅凭据的 URL。
- **账户安全通知**：恢复码提交后的 48 小时等待期内，server 直接给管理端发一条通用推送（`NOTIFY_KIND_SECURITY`），不含内容，点开进账户安全页；Android 与网页支持，iOS 暂无后台提醒。客户端离线或关了推送时，下次打开仍能在首页和设置看到待处理的恢复。它不属于上面两类会话通知，但和它们共用容量与去重上限
- **Android**：推送走 FCM，内容是 daemon 加密的密文，通知里可以直接审批，见 [android-client.md](android-client.md)
- **iOS**：原生 App 还没有推送，只能打开 App 查看；要用 APNs，做不做未定，见 [ios-client.md](ios-client.md#还不能做的)

## 13. daemon 设置与远程新建会话

daemon 设置存于本机 `~/.remote-agent/settings.json`（含按电脑启停 CLI、审批超时、空闲关闭与新项目默认值）并端到端加密同步到各客户端；客户端可远程新建会话并按共享规则推导会话状态。完整设置语义、并发控制与状态推导规则见 [architecture-daemon-schedules.md](architecture-daemon-schedules.md#13-daemon-设置与远程新建会话)。

## 14. 适配 Codex 升级

面向 Codex 新版本的探测、回归夹具更新与不保留历史降级分支的适配原则，见 [architecture-cli-usage.md](architecture-cli-usage.md#14-适配-codex-升级)。

## 15. Android 客户端

见 [android-client.md](android-client.md)：选型、模块、同步和生命周期、密钥保管、原生终端、推送和在通知里审批。

iOS 客户端见 [ios-client.md](ios-client.md)。

## 16. 接入 Claude Code

Claude Code 和 Codex 走同一条路：原生 TUI 跑在 tmux 的 PTY 代理下，输出读 transcript，审批和轮次边界靠 hook，屏幕只用来判断状态。客户端能做的操作两者一致（第 7 节的 4 种审批模式就是按两者共有的定的）。具体做法依据 [claude-code-notes.md](claude-code-notes.md) 的实测，随实测补全。

- **会话属于哪个 CLI**：会话信息、新建会话、列模型都带 `Agent`；以前的会话没有这个字段，按 Codex 处理。机器元数据列出本机装了哪些 CLI 和版本，客户端只提供装了的
- **daemon 的分层**：会话生命周期、事件序号、持久化队列、控制锁、审批的竞争处理、同步和终端流是共用的；每个 CLI 各自实现三组接口（`internal/agent`）：启动和恢复（参数、版本、模型列表）、事件来源（绑定 transcript、增量解析、确认消息已提交）、终端控制（认输入框、注入、中断、回答提问、计划、切换设置）。屏幕、菜单、参数和 JSON 格式的知识只留在各自的包里（`internal/codex`、`internal/claude`）
- **环境变量**：和 Codex 共用 `~/.remote-agent/agent.env`（第 6 节），代理这类配置属于电脑，不属于某个 CLI
- **新建会话的默认值**：daemon 设置里每个 CLI 各有一套默认模型、推理强度和审批模式；模型和推理强度是新项目的初值，项目设置（第 13 节）里每个 CLI 的那一套各从对应的默认值开始，审批模式则是所有新任务直接用的
- **工具开始**：Claude Code 会并行调用工具，`ToolStarted` 带上调用 ID 配对，不按先后顺序

下面是 Claude Code 这一侧的具体做法，括号里的「notes §n」指 [claude-code-notes.md](claude-code-notes.md) 的第 n 节。

- **启动**：`claude --settings <会话目录>/claude-settings.json --session-id <uuid> …`，由 PTY 代理启动，来源判定和起点环境见第 6 节（终端开的会话直接执行；客户端开的先经过用户的登录 shell）。settings 文件只放 remote-agent 的 hook（`SessionStart`、`PermissionRequest`，以及只匹配 AskUserQuestion 和 ExitPlanMode 的 `PreToolUse`），命令同样写成 `"$RA_EXE" hook claude`；它和用户自己的 hook 一起运行，不改 `~/.claude/settings.json`，也不需要信任（notes §1、§3）。会话 ID 由 daemon 生成，记作会话的 CLI 会话 ID
- **模型、推理强度、审批模式**：新建时换成 `--model`、`--effort`、`--permission-mode`；没指定就不传，沿用 Claude Code 自己的配置。模型是**具体 ID**（`claude-sonnet-5-5`），来自 Claude Code 自己的模型目录；推理强度是这一行模型自己的档位（目录的 `runtime.effort_levels`），没有档位的模型不传。Claude Code 自己兜底：模型没有档位时忽略 `--effort`，档位超出模型时按上限收窄，认不出的值打印一行警告后忽略。「完全放行」对应 `bypassPermissions`：只有启动时就允许了 bypass 的会话能切过去（notes §5），daemon 按启动参数和 `~/.claude/settings.json` 的 `defaultMode` 判断，不可用时会话信息里标出来，客户端置灰。remote-agent 不替用户加 `--allow-dangerously-skip-permissions`
- **恢复会话**：transcript 已经存在时用 `--resume <id>`，否则（从没发过消息）仍用 `--session-id <id>`；沿用原来的参数（取多个值的选项保留全部的值，少一个就可能放宽限制），再用最近一轮的模型、推理强度和审批模式覆盖，同名选项先从原参数里去掉。Plan 模式下 Claude Code 临时换用的模型不算会话的模型，免得恢复后一直用它。bypass 是否可用按启动时记下的结果，不重新读可能已经改过的全局设置。恢复时 transcript 里的 `permission-mode` 记录是上次的模式（notes §2），所以当前模式以屏幕上的模式行为准。`--bare`、`--safe-mode` 会关掉 settings 里的 hook，不接受
- **启动弹窗**：信任目录的光标默认在 `No, exit`，回车就退出（notes §1），和 Codex 一样留给用户在终端里处理，客户端提示去终端
- **找到 transcript**：`SessionStart` hook 在信任目录后、第一条消息前就触发，带 `transcript_path`
- **解析 transcript**：带 `origin.kind: human` 的用户记录是新一轮的开始和用户消息，`task-notification` 的只开始一轮（后台工作结束后 Claude Code 自己回应）；`turn_duration` 是正常结束，`[Request interrupted by user…]` 是被中断，两者可能先后都有，只记第一个；`isMeta`、斜杠命令、压缩摘要都不算用户消息；运行中并入这一轮的消息（`queued_command` 附件）记为用户消息但不开新的一轮。`tool_use` 记为 `ToolStarted`（带调用 ID），`tool_result` 按调用 ID 配成 `ToolCall`；`thinking` 记为推理（终端里默认折叠，按 ctrl+o 能看到同样的内容）。`compact_boundary` 记为「上下文已压缩」。**模型就是记录里的 ID**（`message.model`，如 `claude-sonnet-5-5`），不再换算；终端里切模型要等下一条回复才出现在 `assistant` 记录里，Plan 模式下的回复又不算数，所以 `/model` 的输出记录也要读：它写的是显示名，用模型目录换回 ID（`Sonnet 5.5` → `claude-sonnet-5-5`），换不出的（目录里没有的名字）照原样留着。上下文占用由 `usage` 算出，窗口大小按 ID 从目录取（notes §2、§13）
- **输入**：和 Codex 相同的排队、暂存本地按键、bracketed paste。输入框的判断按 Claude Code 的画法：两条横线之间只有一行，`❯` 后面没有普通样式的字（光标是反色的一格，占位提示是淡色）才算空（notes §4）。运行中也可以注入，Claude Code 会把它排进当前这一轮；以 transcript 里出现这条用户消息或 `queue-operation` 的 `enqueue` 记录为已提交
- **计划框和菜单的折行**：窄屏时标题和选项会折行，识别时把相邻两行连起来看，选项的续行并入选项。`/model` 菜单末行的提示和切换成功的那句话同样会折行（notes §9），都去掉折行再比，否则模型已经切了却报失败
- **本地先答审批**：除了看到的权限框消失、这一轮结束，这个请求的工具调用完成也算，覆盖状态检测还没看到框就已经在终端答了的情况。调用和请求按完整输入的摘要对应（审批事件和工具调用都带这个摘要，客户端直接比较，不自己算）；几个请求输入完全相同时，一次完成收回其中最早的一个。审批请求一律出卡片，daemon 不预判「调用已经执行过」：
  - **限制**：在终端里答得太快、调用在审批请求登记到 daemon 之前就执行完了，这张卡片不会因为这次完成而收回，要等这一轮结束才收回；在这期间点它不起作用，因为 Claude Code 已经不等这个 hook 的答复了。曾经尝试用「最近完成的调用」提前跳过这类请求，连续几轮都引出了会静默跳过真实审批的竞争，所以放弃：宁可多一张过时的卡片，也不能漏掉一次审批
- **中断**：只在运行中发 Esc。Claude Code 首条输出前被中断时可能不写结束记录（[实测 §10](claude-code-notes.md#10-中断和运行中的输入)）；daemon 只有连续观察至少一秒的非忙碌输入框恢复了本轮原文（比较时忽略两边全部空白，避免中文和长 token 的软折行引入差异）、且本轮尚无 assistant 或工具输出，才在再次补读 transcript 和复查屏幕后补记中断。普通空闲画面、不同草稿或 Esc 写入成功都不够；补记同样先落盘再更新 parser 和轮次，并暂停未发送输入。抓屏无法区分原有空白和软折行，因此只在空白分布上不同的草稿也会匹配；仍须同时满足无输出、稳定画面和 transcript 复查条件。原文和有无输出由事件重放恢复，所以 daemon 重启后仍可确认这次中断。
- **模型提问**：让原生选择框照常出现。问题由 `PreToolUse` hook 报给 daemon（hook 立即返回、不表态），因为 transcript 可能要等回答之后才写入这次调用（notes §2）；transcript 里随后出现的同一调用不再重复。回答时暂存本地按键、确认屏幕上是这个问题（窄屏折行的问题去掉折行再比，认不出或认出多个就报错，不猜），再按选项编号，出现提交页就按 1。屏幕上已经是提交页（在终端里答完、还没提交）时不按任何键，报「问题不在屏幕上」：提交页也列着问题原文，但那里的 1 是提交终端里选的答案，2 是取消整次提问。多选时数字键是切换勾选，所以先读当前的勾选状态，只按和答案不一致的，再按 →。以 transcript 的 `tool_result` 为准，本地先答了就收回卡片。**不用阻塞 `PreToolUse` hook 回答**：那样虽然能直接把答案交给模型，但 hook 等待期间电脑终端里看不到问题，违背「电脑和手机操作同一个会话」（notes §7 两条路的实测对比）
- **计划**：`ExitPlanMode` 同样由 `PreToolUse` hook 报来，记为 `PlanProposed`，屏幕上的计划框让会话处于「计划待批准」。批准（`IMPLEMENT`）按「Yes, manually approve edits」那一项，执行后回到 manual；继续规划（`KEEP_PLANNING`）按 Esc，留在 Plan 模式；Claude Code 没有「清空上下文再执行」，这一项返回不支持。hook 批准计划不起作用（notes §8）
- **认出弹窗和按键之前的检查**（提问和计划共用，屏幕见 notes §4、§7、§8）：
  - 提问按标题行认（`Ask · …`），先于其他弹窗的文字判断：题干里常有「Do you want to …」，会被当成审批。标题被窗口截掉时，才看按键提示和这个弹窗自带的行；题干也看不到时，用屏幕上剩下的选项和这道题的选项逐个核对，和同一次提问里别的题分不开就不答
  - 终端里有草稿、弹窗等在后面时，回答前按一次 Ctrl+S 收起草稿：不收起就只能去终端答，而 Claude Code 会在下一条消息后把它放回来。已经有一份收起的草稿时不按（会覆盖掉它），报「输入框没准备好」
  - 光标停在自填行或按钮上时，先按 ↑ 回到选项再按数字
  - 答完看屏幕定结果：出现下一题、弹窗关闭，或提交页关闭才算成功；等不到就报错，不按固定时间当作成功
  - Claude Code 因参数不对没有显示的提问，看到 `<tool_use_error>` 就记一条没有答案的 `QuestionAnswered` 收掉：客户端先显示最早的提问，留着它会挡住后面真正的那条
- **当前审批模式**：以屏幕上的模式行为准。在电脑终端里用 Shift+Tab 切的，daemon 从屏幕看到后记一条 `TurnContext`（`permission_mode`），不用等下一条消息；会话信息的 `mode` 按第 7 节的对应关系给出，accept edits 这类没有对应的给 UNSPECIFIED，原名在 `permission_mode` 里
- **切换审批模式**：空闲时切到 Plan 用 `/plan`，直接到达。其余用 Shift+Tab 在模式行上一格一格地走到目标模式，每按一次都读模式行确认；转一圈都没遇到目标就报错并回到原来的模式。按放行的范围，模式从严到宽是 plan、manual、accept edits、auto、bypass。运行中也能切（notes §5），但途中（以及目标不可用时回来的路上）只要有一个模式比目标宽，就不切，免得那一瞬间放行了工具调用。是否运行中在拿到终端控制之后才判断（切模型、压缩同样如此）：之前拿着控制的注入可能刚开始了一轮，所以要重新读 transcript，并把「已写入还没确认的消息」和屏幕上的忙碌迹象（输入框上方的转圈行、变暗的提示符，notes §4）也算作运行中。
  - **空闲时途经更宽的模式**（主要是从 Plan 模式切出：Shift+Tab 只能单向走，也没有离开 Plan 模式的命令，notes §5）：
    - **做法**：屏幕上有后台工作（模式行的 `· 1 shell`、输入框上方的 `Waiting for N background agent`、模式行下的后台子代理列表，notes §10）时不切，告诉用户原因；否则先算出整条路径，把要按的 Shift+Tab 一次写完，中间不读屏幕，最后核对模式行。
    - **哪些模式可用**：算路径要知道 bypass 和 auto 可不可用：bypass 按会话启动时记下的能力（`full_access_unavailable`）；auto 按会话当前模型在 Claude Code 模型目录里的那一行（`auto_permission_mode` 为 `unavailable` 的没有，notes §5、§13），或这个会话用这个模型时屏幕上出现过 auto；目录里没有这个模型（老的别名设置）时算未知，未知的按可能可用处理，运行中不走会经过它的路；状态栏的 `auto mode unavailable for this model` 不作依据，它在换到有 auto 的模型之后还会留一阵（notes §5）。已知不可用的目标直接报错，不按键。
    - **唯一的例外**是 auto 可不可用算不出来（还不知道会话的模型、屏幕也没提示）：这时按「不可用」计数，只会少按、不会多按；如果因此停在 auto 上（比目标宽），立即把差的键补上，这是第二次写入。目标实际不可用时回到原来的模式
  - **为什么这样取舍**：一律拒绝的话，bypass 或 auto 可用的会话（本机默认就是）就没法从远程离开 Plan 模式。空闲时这一轮没有工具调用；可能在这一瞬间调用工具的只有后台工作，看得到就拒绝
  - **残余风险**：连按期间 Claude Code 依次经过的宽松模式仍会存在几十毫秒（按键和界面刷新的时间，未精确测量）；屏幕上看不出来的后台工作（比如列表被挤出屏幕、Claude Code 改了提示的写法）挡不住；后台工作在检查之后、连按之前的一瞬间启动也挡不住
- **切换模型和推理强度**：空闲时 `/model`，用方向键移到模型那一行、推理强度按目标相对当前档位的方向按 ← 或 →（不假定循环：2.1.300 两端停住，2.1.284 到 2.1.287 会首尾相接，按方向在两种行为下都能到目标），按 `s` 只改当前会话。**那一行按模型目录的显示名找**（`Sonnet 5.5`）；菜单用短标签（`Sonnet`）时，同时核对目录的 `short_name` 和右侧说明开头的完整显示名，不能只按家族名认模型。不在可见窗口里（窗口矮时只画一部分）就按 ↓ 一行一行找，每走一行核对一次，绕回起点还没有就报「菜单里没有这个模型」，不按 `s`：菜单列哪些模型、按什么顺序都随版本变，不按目录推算位置。弹出 `Switch model?` 时按它的「Yes, switch to」那一项，只在菜单已经消失、确认框和这一项都在时才按，免得把数字按进菜单改掉默认模型。以对话里出现 `Set model to … for this session only` 为成功。数字键、回车，以及 `/model <ID>` 都会改全局默认值，不用（notes §9）。目录里要求更新版本（`min_claude_code_version`）的行，装着的 CLI 不列，daemon 按 `claude --version` 先滤掉；会话开始时还没有目录（刚装好、没跑过 Claude Code），或中途目录换了新模型，解析 transcript 时遇到认不出的名字或 ID 就重读目录，最多每分钟一次。在 2.1.300 上核对过完整显示名和短标签两种列法，更早版本不算已验证版本。
  - **可选的模型**：可选的模型来自 Claude Code 的模型目录，有两份，取较新的那一整份，不把两份的行拼在一起（旧的那份多出来的行可能是已经下架的模型）：一份是 Claude Code 自己缓存的（notes §13），daemon **只读**它，不写；另一份是编进 daemon 的 `internal/claude/builtin-catalog.json`，是 Claude Code 公开发布的目录裁剪后的副本。要内置这一份，是因为 Claude Code 在只发必要流量（`CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC`）时不再取目录，缓存会一直停在关掉之前，之后发布的模型都选不到（notes §13）。daemon 运行时**不联网取目录**：内置的那份在每次发版前由 `scripts/model_catalog.py` 经本机代理检查和更新（`release-task.sh` 里跑，过期就停下），两次发版之间出的新模型要等下一版。取到的目录再按两条去掉 CLI 不会提供的行：`min_claude_code_version` 高于已装 CLI 的，和 `offered_on` 不含当前渠道的（渠道看 daemon 环境里的 `CLAUDE_CODE_USE_BEDROCK`、`_VERTEX` 等，都没有就是 `first_party`）。会话信息里的模型就是目录里的 ID，两份目录用的是同一套 ID，不拿别处的名字去猜。
    - **列出的模型不一定都能在会话里切换**：新建会话用 `--model`，目录里的模型都能启动；会话中途切换要在 `/model` 菜单里找到那一行，而 Claude Code 没有取到目录时菜单用的是编译在 CLI 里的清单，只有各家族当前的一个模型（notes §9，2.1.322 和 2.1.354 实测四个）。菜单里没有的模型按上一条报错，不会落到别的模型上。
  - **上下文窗口**是项目设置里独立的一项（`ProjectSettings.standard_context`，新建时随 `CreateSessionRequest.standard_context` 交给 daemon），只对 Claude Code 有意义，默认 1M：这是 Claude Code 自己的默认值，所以没设置过的项目行为不变，用默认模型时也能选。
  - **选标准时**：选标准时 daemon 在会话环境里加 `CLAUDE_CODE_DISABLE_1M_CONTEXT=1`，固定为 200k（notes §2）；环境随会话保存，恢复时不变，会话信息里的窗口也按 200k 报告。
  - **选 1M 时**：什么都不用做：具体 ID 下窗口本来就是模型自己的（目录的 `runtime.max_input_tokens`），`[1m]` 后缀只是让 `/context` 把模型名写成 `…[1m]`，不影响窗口，所以不再加。没指定模型时不改参数。
  - **为什么不编码进模型名**：不把窗口编码进模型名：那样默认模型下没法选，也会让已有项目的含义悄悄改变。窗口在启动时就定了，会话里切换模型不涉及它。
  - **模型列表**：模型列表带每个模型最大的上下文窗口（`ModelInfo.context_window`，取自目录）和它有没有 auto（`ModelInfo.auto_unavailable`，即目录里 `auto_permission_mode` 为 `unavailable` 的行，如 Haiku 4.5；客户端据此置灰自动模式，不再按模型名判断）。Codex 不填窗口，因为 `models_cache.json` 里的窗口和会话实际报告的不一致（codex-notes §1），它的实际窗口在会话的上下文占用里看；auto 对 Codex 一律为否（不适用）。
- **压缩**：空闲时 `/compact`，以屏幕出现 `Compacting conversation` 或 transcript 出现 `compact_boundary` 为开始
- **额度**：从状态栏命令的输入采集，见下节

### 账户额度

电脑页「额度与用量」组按这台机器上已启用的 CLI 摘要账户额度，点开进入「账户额度」二级页显示登录账户的完整用量；它与会话上下文占用、累计 token、remote-agent 的附件存储配额分别展示。不同 CLI 不相加，不按模型或会话切分账户额度；不同机器也不凭套餐名推断为同一个账户。界面见 [client-v69 · 账户额度](design/client-v69.html#quota)。

Codex 读这台电脑上所有运行的 rollout 额度字段，不限于 remote-agent 管理的会话：其他终端直接开的会话、其他 Agent 调用的 `codex exec` 用的是同一个登录，也写同样的 rollout。daemon 每分钟扫一次 `$CODEX_HOME/sessions` 下自上次以来修改过的 rollout（启动时回看 8 天，单次最多读 16 个文件，每个只读末尾 1 MiB），取上报时间最新的一条，只读本地文件，不向任何服务查询；只含额度、没有 token 统计的 `token_count` 也采集，沿用之前的 token 计数且保留来源时间。Codex 用 rollout 的额度字段（[codex-notes §1](codex-notes.md#1-数据从哪读)）。Claude Code 的 transcript 没有账户额度，额度只在状态栏命令的输入里（[claude-code-notes §2](claude-code-notes.md#2-transcript)）。

- **采集**：daemon 在会话的 `--settings` 里把状态栏设成 `"$RA_EXE" statusline claude`（不改用户的设置文件）：它把输入转给 daemon（500 毫秒超时，失败也不影响状态栏），再用同样的输入运行用户原来的状态栏命令（启动会话时按 Claude Code 的优先级读出、存在会话目录里），输出和退出码原样交回，`padding`、`refreshInterval` 也照搬，所以终端里看到的状态栏不变。
- **读不到时**：托管设置里定了状态栏时它会盖过 daemon 的，额度就读不到，报「不支持」。
- **区分账户**：账户用 `~/.claude.json` 里 `oauthAccount` 的账户和组织 ID 算一个短指纹来区分（ID 本身不离开电脑），套餐取 `organizationType`，有 `oauthAccount` 才标为订阅登录；读不出账户时不合并，按来源会话分开。
- **保存**：额度按账户存在 `~/.remote-agent/quota.json`，重启后只沿用当前登录账户的记录，看到新账户的数字就清掉旧账户的。状态栏不提供额度的来源时间，空闲时会重复同一份数据；新鲜度按下文的会话上报规则判断，重复数据不刷新记录时间。即使确实重新获取了相同数字，也保守地显示上次记录。解析状态栏失败时显示不含原文的原因，保留上次成功的额度与时间；成功解析后清除失败状态。
- **上报**：结果放在 `MachineMeta.quotas`，每个 CLI 一项或几项，状态分等待（还没收到额度）、正常、失败和不支持。
- **边界**：Codex 和 Claude Code 只读取 CLI 已有数据；Antigravity 作为唯一例外，在被动发现 `~/.gemini/antigravity-cli/log/` 有新活动或启动时无已存记录时，执行 `agy -p /usage --output-format json`（0 token 内部配额命令，不给模型发消息）。各端均不把登录凭据交给 server，不调用未公开的账户接口。额度元数据端到端加密同步，server 只收密文，日志不记录额度或账户 email。

客户端按来源提供的窗口显示剩余百分比（「剩 N%」）、重置时间和最近收到时间。重置时间写两部分：还有多久（一天以上写到小时，一天以内写到分，按客户端时钟算）和重置的时刻（当天写「今天 14:10」，其他日子写出日期和星期，如「10月8日 周四 14:10」）。只写星期分不清是哪一天，只写时刻又要自己算还剩多久。时刻统一转换为北京时间（`Asia/Shanghai`，UTC+8），日期和星期也按北京时间判断，最近收到时间也一样，页面底部说明一次「时间按北京时间显示」。Claude Code 的 5 小时、7 天分别可缺失；只有真实收到其他限额窗口时才显示该窗口，不承诺按模型额度或额外用量。套餐名未知就省略，读到的内部代号换成名称显示（`prolite` 写 Pro Lite，`claude_max` 写 Max）；API 计费须由可靠的登录方式信息确认，不能从 `rate_limits` 缺失推断。API 用量和账单到服务商控制台查看，不把会话估算费用当成账户余额。

- 有效数据：已用到 80%（剩 20% 及以下）起橙色提示，100% 标「已用尽」；不自动切换 CLI 或模型，不拦截发送。缺重置时间只省略时间，缺用量则标「未获取」，不补成 0%。
- 尚未收到任何额度：显示「暂未获取额度」。明确不支持读取时显示「暂不支持读取额度」。单个窗口缺失不清空其他有效窗口；账户没有的窗口（CLI 根本没上报）不显示，不占一行「未获取」。「最近收到」的时间每个 CLI 只写一次。
- 机器离线、记录已满 30 分钟、记录时间缺失、重置时间已过或来源确认数据陈旧：旧数值标「上次记录」，显示时间与原因，数值和条形降低强调，显示距记录时间已过多久；缺时间时明确说明未知，非当天的最近收到时间带日期。即将用尽/已用尽提示写明 CLI，紧贴该 CLI 卡片之后、先于最近收到时间；旧数据不发当前额度警告。重置时间过了只标「等待更新」，不自行归零；客户端时间用于展示，不作为 CLI 已恢复可用的证明。
- 读取失败：说明失败并保留带时间的上次记录；「重新读取」只重读本机已采集数据，不能保证向服务商刷新，机器离线时置灰。额度页不提供跳转终端的入口，不支持读取时只提示可在本机 CLI 里查看 `/usage`。
- 确认换登录账户后清掉旧账户快照；无法可靠识别账户变更时不复用持久化缓存，显示未获取。多会话的账户额度不累加，只有能确认同一账户的数据才能合并，取最新的：Codex 按 rollout 里的上报时间；Claude Code 的状态栏输入不带时间，空闲会话会一直重复它上一次回复时的数字，因此 daemon 在内存中记住每个会话上一次原始上报的窗口。任一窗口的百分比或重置时间变化，说明该会话有了新回复，整份上报都采用，包括同重置时间下变低的比例和其他未变窗口；额度上限调高、服务商赠送或换套餐等都可能使一个窗口内的已用比例下降，不能把历史最高当作最新。重复该会话自己的上报不采用，也不刷新「最近收到」。新会话或 daemon 重启后的第一份上报无法判断新旧，才逐窗口保守合并：重置时间更晚的赢，相同则已用比例更高的赢。任何合并都保留更晚的重置周期和缺失的有效窗口/字段；历史高值可在活跃会话的上报变化后自愈；状态栏输入也不带账户，所以换登录账户后，某个会话原样重复它在旧账户下报过的数字时不算新账户的（那是它上一次回复时旧账户的额度），等它的数字变了才计入；未知账户归属时保留来源会话区分。

## 17. 会话里的图片和文件

见 [session-images.md](session-images.md)：从 CLI 的记录里取图、两种尺寸、加密上传、保存期限和配额，以及从客户端发图片、注入、失败处理和存储清理。

任意文件的上传和 CLI 文本引用见 [session-files.md](session-files.md)；与图片和共享文件下载共用对称的 `BlobTransfer` 加密分块指令（`BeginBlobWrite` / `WriteBlobChunk` / `GetBlobWriteStatus` / `CommitBlobWrite` / `AbortBlobWrite`、`ReadBlobChunk`）及 `blob_chunk_bytes`（768 KiB 零填充、未压缩信封）和电脑上传配额。分块传输按 `WriteBlobChunk.kind` 与 `ReadBlobChunk` 无状态选路，由 [transport.md](transport.md) 负责；server 的 30 天离线会话图片显示副本（`MachineService.PutImage` / `ClientService.GetImage`）与历史保留不变。下载不写接受日志的传输约束见 [transport.md](transport.md#2-路径与资源隔离)。

Agent 用会话 MCP 的 `send_file` 把电脑上的文件交给客户端：daemon 复制一份放在会话上传目录里，挂在那次工具调用的事件上，客户端用只读指令按固定长度的块取回，中继不保存文件，见 [session-files.md](session-files.md#agent-给客户端发文件)。

## 18. 定时任务

定时任务由所属电脑的 daemon 本地保存与调度，经托管会话工具入口（MCP）和加密机器指令管理，支持定时上下文准入、主动通知推送与重启恢复。完整模型、调度与协议规则见 [architecture-daemon-schedules.md](architecture-daemon-schedules.md#18-定时任务)。

## 19. 接入 Antigravity

多 CLI 通用接入抽象及 Antigravity CLI 的独立适配（启动、brain 解析、hook、工作区信任、提问、工件审批与协议扩展），详见 [architecture-cli-usage.md](architecture-cli-usage.md#19-接入-antigravity)（实测见 [antigravity-notes.md](antigravity-notes.md)）。

## 20. 界面语言与文案资源

### 阶段 0 的边界

`i18n/messages/<domain>.json` 是产品文案的唯一源，`messages.schema.json` 规定结构，`locales.json` 规定支持语言和平台标识，`glossary.json` 维护术语。首批为 `zh-CN` 和 `en`。阶段 0 只接入公共操作与图片失败数量句：语言入口不开放，三端始终默认中文，英文只通过测试的显式 locale 呈现；英文初稿标 `draft`，不能冒充人工审校。开启语言选择前，生成器要求所有条目达到 source/reviewed。文案与本地语言偏好不改变协议版本。

用户输入、CLI 原文、终端和已有纯文本历史保留原文，不按 UI 语言翻译，也不推断、重建旧历史。语言偏好按安装独立保存，不进入账户、设备元信息或同步内容。server 不解析文案，不增加包含内容参数的日志。

### 语言匹配契约

语言解析器支持「手选优先，否则按系统有序列表查找」：精确手选 `zh-CN`/`en` 优先；自动匹配忽略大小写、地区、脚本、编码后缀，中文各地区落简中、英文各地区落 en；跳过未支持的语言，整列无匹配时回退 zh-CN。非法偏好按自动处理。共同向量在 `i18n/locale-vectors.json`，网页、Android、iOS 和 Go 都验证同一份数据；网页副本由生成器维护。

网页用 `localeStore` 与 `useLocale()`，监听 languagechange 和跨标签 storage，偏好存 localStorage；Android core 的 `MessageLocale` 不依赖 Context，app 用本地 SharedPreferences scaffold；iOS 偏好存 UserDefaults，不改 AppleLanguages。阶段 0 显示门控独立于匹配算法：保存英文也仍显示中文。网页测试可用 `overrideForTesting`，Android 可在测试提供 `LocalMessageLocale`，原生包装器均可显式传 locale。后台与系统 App 语言、SW 偏好共享和切换状态保留尚未接入；未来开放入口时再实现，不把阶段 0 当作全端语言切换已完成。

### 编译与运行时

`scripts/i18n.py` 只依赖 Python 标准库，按 key/参数稳定排序，不含时间戳。产物入库并禁止手改，`i18n/generated-files.json` 记录精确列表。`generate --check` 在临时目录重建比对，也拒绝过期和多余旧产物。生成器校验重复/缺失/空译、参数类型与例值、跨语言参数和选择结构、复数类别、平台资源及方法名碰撞；lint 校验未定义、孤儿和跨端误用。源数据只允许文本、命名参数、单层 plural 或 select，不支持嵌套选择、任意 HTML 或 printf。复数 selector 必须是 integer；当前语言元数据使用 CLDR 的中文 other、英文整数 one/other，增加不能以有限整数集合表示的规则时必须扩展编译器，不能猜测。

- **网页**：生成 MessageKey、逐 key 参数类型和本地字典，`t()` 同步返回文本，React 按文本节点转义；复数用 Intl.PluralRules。所有语言随现有资源包缓存，不下载语言包。
- **Android**：生成完整中文 values、values-b+zh+Hans、values-en 的 strings/plurals，所有格式参数为位置参数；app 在明确 locale 的 Configuration Context 中读取资源。纯 JVM core 只提供 typed `UiMessages` 工厂与 `UiMessage(key,args)`，在 app 显示边界 resolve，不引入 R/Context。图片错误推导保持原逻辑，只有混合失败汇总在显示边界解析数量消息。
- **iOS**：生成手工管理的 String Catalog，以及同源的原生 `.strings`/`.stringsdict` 给 SwiftPM（命令行 swift test 不编译 Catalog）。Catalog 在 iOS 检查中经 xcstringstool 验证；SwiftPM 用 defaultLocalization 与 Resources 处理，wrapper 始终找 RACore 的 Bundle.module 对应 lproj。原生位置参数支持重排；阶段 0 数字保留原始无分组十进制，格式 locale 用 en_US_POSIX，简中资源只有 other、英文资源用整数 one/other。扩展其他语言/数字格式前要补充对应契约，不能直接沿用这个限制。
- **Go**：`internal/i18n` 内嵌生成表并提供有类型的函数参数。Resolve 使用同源规则，现有 CLI 输出尚未抽取，也不修改子进程的语言环境。
- **共享核心（`clientcore`）的按语言数字格式例外**：核心默认只输出 `corev1.Text` 的 key 与参数，由各端渲染；唯一例外是按语言区分缩写单位的数字字面量（如模型用量的 token 紧缩格式：中文「万/亿」、英文「k/M/B」）。三端壳在启动与语言切换时通过 `LocaleChangedEvent` 传入当前 BCP 47 界面语言，核心按语言族（中文 / 非中文）直接输出最终的 `Text.literal`，并在语言族变化时刷新受影响屏幕。理由是：紧缩数值的进位、小数位数与分档规则属于跨端一致的业务口径，集中到核心可防止三端漂移；同时用核心状态 `ui_locale` 替代在 proto 上按语言平铺多份字面量字段，后续新增语言时无需改动协议结构。

生成的语言资源嵌入现有二进制/网页资源，不新增压缩包成员或独立语言包。i18n 源和编译器计入产品变化；公开扫描也检查译者说明与源数据。release-task、Release checks、build-dist 和 iOS 流水线拒绝过期产物或新增写死文案。用法与抽取步骤见 [development.md](development.md#文案生成与检查)，文案和译审规则见 [design-system.md](design-system.md#8-文案)。


## 21. 电脑状态与磁盘保护

按需采样电脑 CPU、内存压力、磁盘占用与进程/会话排行，并在磁盘空间紧张时提供提醒、清理入口与状态卷保护。完整采样口径、共同交互、实时曲线动效与能力协商见 [architecture-daemon-schedules.md](architecture-daemon-schedules.md#21-电脑状态与磁盘保护)。

## 22. 模型用量与输出速度

daemon 被动采集本机各 CLI 落盘记录，按 `(agent, model)` 独立统计 token 消耗构成、缓存命中率、输出速度（`tok/s`）与首字延迟（不折算金额），本机保留 90 天并加密查询。完整指标定义、样本门槛、各 CLI 来源与分桶规则见 [architecture-cli-usage.md](architecture-cli-usage.md#22-模型用量与输出速度)。
