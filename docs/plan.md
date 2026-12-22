# 当前状态和计划

本文写现在做到哪了、接下来做什么、哪些问题还没定。做过哪些验收、用的什么版本和环境，见 [acceptance-notes.md](acceptance-notes.md)；怎么做和为什么，见 [architecture.md](architecture.md)；做不做，见 [scope.md](scope.md)。

状态分四级，含义见 [acceptance-notes §1](acceptance-notes.md#1-验证等级)：自动测试、演示页或示例数据、真实 CLI、真机。「已实现」只表示已有代码，不表示后面几级都通过；未合入 `main` 或未发布的功能另行标明。

## 当前状态

MVP（[scope.md](scope.md) 里「做」的全部内容）已经完成。**所有功能都还没有在真手机上验收过**，这是目前最大的缺口。真机验收改为用户日常使用中覆盖；为此客户端在本机记录连接质量汇总（直连成功率与候选、中继断开与恢复、审批往返、回前台与换网恢复，14 天），用户反馈问题时从连接检测页复制摘要即可复盘，口径见 [transport §6](transport.md#6-stun-与诊断)。这些日常数据补充、但不替代下方「待确认」里需要分网络对照的测量。

| 部分 | 已实现 | 验证到哪 | 还缺什么 |
|---|---|---|---|
| 电脑状态与磁盘保护（协议 14，v0.73.0） | daemon/macOS/Linux 采样、磁盘保护、四端轮询与通知接收逻辑 | 自动测试和隔离原生 CLI 取数，见 [验收记录](archive/acceptance-notes-through-2026-11.md#电脑状态核心复核2026-11-13)；约束见 [architecture §21](architecture.md#21-电脑状态与磁盘保护) | iOS 的状态视图、主页提醒、启动失败卡和应急预留行已按界面稿接好（模拟器示例数据与界面测试，没连真实电脑，真机未验），真机与真实电脑验收仍缺；网页和 Android 的状态视图、主页提醒、启动失败卡和附件存储的应急预留行已按界面稿接好并随 v0.73.0 上线（Android 另在 Pixel 3 上连隔离的真实电脑验过，系统推送的真实投递未验）；iOS 系统推送传输适配仍未实现（磁盘提醒的系统通知 iOS 没做） |
| daemon 和本地命令（Codex） | 托管会话、注入、rollout 解析、审批、提问、计划、中断、切换模型和模式、压缩、恢复、`doctor`；事件提交错误返回调用方，存储故障与持久解析诊断仅本机可查询；命令结果已按 `CommandExecution`、`exec` 结构化 JSON 与直接 `exec_command` 头行解析失败状态、退出码、超时转后台和未知兜底 | 真实 CLI（`scripts/acceptance.sh`，[记录](archive/acceptance-notes-through-2026-11.md#2-本地和端到端p0-到-p2)）；命令结果解析为 `0.142.0-alpha.1` / `0.166.0` rollout 结构核对与自动测试 | Codex 0.166.0 的完整 `remote-agent doctor` 与三端真机/界面复验 |
| daemon（Claude Code） | 和 Codex 同等的全部操作，外加账户额度采集、退出结算和首条输出前中断恢复；模型列表、档位、上下文窗口和 auto 是否可用都读 Claude Code 的模型目录（它自己的缓存和编进 daemon 的副本取较新的），模型按具体 ID 选择 | 真实 CLI（`scripts/acceptance-claude.sh`，[记录](archive/acceptance-notes-through-2026-11.md#3-claude-code)） | 网页和原生客户端的直接界面操作；图片、auto 模式、审批超时、压缩、分叉 |
| Antigravity（agy） | daemon 与协议 14、网页/Android/iOS 的多 CLI 界面已整合完成（[architecture §19](architecture.md#19-接入-antigravity)） | agy 1.5.0 真实加密端到端与 doctor；本机 Chrome 直接操作的新建、消息、审批、额度及会话设置；三端自动检查，见[整合验收](archive/acceptance-notes-through-2026-11.md#antigravity-三端整合与网页直接验收2026-11-04) | 原生客户端真机与直接界面操作；源会话退出后的 MCP 定时派发、API 计费来源仍待验证。审计修复的真实双图与自然计划流程见[复验](archive/acceptance-notes-through-2026-11.md#antigravity-审计修复复验2026-11-04) |
| server 和端到端加密 | 设备登记和登录、密文存储和转发、配对、Web Push 和 FCM、图片存取和配额、会话列表分页、信封内层压缩；一台中继上的多个账户、开放注册和账户管理（[architecture](architecture-security-sync.md#一台中继上的多个账户)） | 自动测试，加线上 server 的手动验收；协议版本 3 的分页和压缩在线上账户里用网页走过一遍（[记录](archive/acceptance-notes-through-2026-11.md#8-v9-以后的界面改动)）；多账户：自动测试，加一次旧库迁移的本地演练 | 协议版本 3 在 Android、Safari、多项目和断线重连下的验收；多账户在公共中继上由别人走一遍「试用」流程 |
| 网页 | 界面稿 [client-v58](design/client-v68.html) 的全部画面，手机和宽屏（[验收](archive/acceptance-notes-through-2026-11.md#网页按-client-v58-重画2026-11-11)） | 到 v7：真实 CLI 加逐屏对照；v8：真实 CLI，没有逐屏对照；v9 以后的改动大多只过自动测试（[记录](archive/acceptance-notes-through-2026-11.md#8-v9-以后的界面改动)） | 真机上的键盘、系统选图、分享面板、推送和扫码；Codex 生成图只用演示数据看过 |
| Android App | 界面稿 v58 的手机和宽屏画面；原生终端、FCM 推送、在通知里审批 | 模拟器上的真实 CLI 直接点按（[v58 验收](archive/acceptance-notes-through-2026-11.md#android-按-client-v58-重画2026-11-11)）；各画面用示例数据对照过亮色和暗色 | 真机验收；聊天开头的「开始时间 · 目录」一行；平板和横屏布局；下方「Android 的小缺口」 |
| iOS App | 界面稿 v58 的手机和 iPad 画面，界面层用系统组件；原生终端；从 App 发图、文件和看大图。没有推送，也没有在通知里审批（[ios-client · 还不能做的](ios-client.md#还不能做的)） | 模拟器真实 CLI：文件选择/发送已由 XCUITest 点按真实系统选择器（[记录](archive/acceptance-notes-through-2026-11.md#ios-原生选择器实测2026-10-28)），其余链路主要由调试信号触发（[记录](archive/acceptance-notes-through-2026-11.md#11-ios)）；各画面用三组示例数据看过亮色、暗色和特大字号 | 0.55.0 已于 2026-11-06 在美区 App Store 上架；手工手势、VoiceOver 朗读、硬件键盘、iPad 横屏都没验证；下方「iOS」一组待确认 |
| 客户端状态推导 | 三端共同规则与共享事件向量（[契约](architecture-daemon-schedules.md#客户端状态推导的共同规则)）；E2EE 历史快照与按需向上分段分页（v0.110.0） | 网页真实 CLI（独立无头 Chrome 手机宽/宽屏）；原生自动测试与历史快照/分段分页全栈自动测试（[记录](archive/acceptance-notes-through-2026-11.md#客户端状态推导共享向量)） | 真实长会话与真机下的快照和向上分段加载联合验收 |
| 客户端文件附件 | 协议、daemon 与网页、Android、iOS 三端已整合：文件选择、原样上传、文件条目、草稿恢复和逐请求能力检查；尚未发布 | [网页](archive/acceptance-notes-through-2026-11.md#文件附件phase-a2026-10-28)、[Android](archive/acceptance-notes-through-2026-11.md#文件附件android-phase-b2026-10-28)、[iOS](archive/acceptance-notes-through-2026-11.md#文件附件iosphase-b2026-10-28) 的自动测试与隔离真实 CLI；原生模拟器的系统文件选择器已操作 | 真机、云文件提供器、大文件内存与故障恢复的联合验收，见「待确认 › 文件附件」 |
| Agent 发文件 | 协议、daemon、`send_file` 工具及三端文件卡和下载已整合，iOS 文件界面随 v0.73.0 合入（[设计](session-files.md)） | 自动测试；隔离真实 CLI 的电脑端链路见[记录](archive/acceptance-notes-through-2026-11.md#agent-发文件电脑端整合2026-11-12未发布分支)，网页/Android 下载状态的自动回归见[传输验收边界](archive/acceptance-notes-through-2026-11.md#传输-0a-前三步本地实现2026-11-13) | 三端直接界面与真机的下载恢复/大文件联合验收；Antigravity 自然工具发现及远程审批 |
| 会话里的图片 | 显示、从客户端发图、存储限额和清理 | 真实 CLI（[记录](archive/acceptance-notes-through-2026-11.md#7-会话里的图片daemonserver)） | 初始取值待调（见「待确认」） |
| daemon 更新 | 本机手动更新、显式开启的 macOS/Linux 定时更新、兼容性门槛、独立恢复副本、失败回滚 | 自动测试、真实子进程替换与恢复、macOS 隔离 LaunchAgent 触发（[记录](archive/acceptance-notes-through-2026-11.md#daemon-更新)） | Linux user timer 的实际触发；生产机器首次安装与开启 |
| 定时任务 | daemon 调度、本地 CLI/MCP、加密机器指令；网页、Android、iOS 的独立入口、新建/编辑、运行历史、对话定时条与静默轮折叠、加密离线快照和修订订阅；任务级完成通知与接管说明已实现；网页按运行显示未读，打开详情或对应对话已读，界面按 client-v54 | 三端本地真实 Claude Code 链路：网页与 Android 为界面操作，iOS 为 DEBUG 动作；自动检查与各端证据边界见[整合记录](archive/acceptance-notes-through-2026-11.md#定时任务三端整合2026-10-24)和 v52 改版记录 | 真机界面及推送送达、iPad、多台真实电脑、实际睡眠/DST 和客户端 Codex 路线，见「待确认 › 定时任务」 |
| 传输模块与直连 | 协议 15 的 0a/0b 已随 v0.75.2 发布；0c 四端活性与换网恢复及 iMac 正式恢复测量完成；1b 分类队列、2/4/2 池与完整审批隔离完成本地验收；S4 已将直连选路、诊断状态与终端恢复重连状态机合入 `clientcore`，第 2 期（有副作用指令双路同 ID 热备）与第 3 期（双路终端重组、ACK/replay/`InputStatus`/barrier/`AttachPath` 无损切路）状态机、线协议、daemon `internal/relay` 与网页/Android/iOS 三端薄执行器均已合入 `main`（含 `1c/1d/1e` 统一「连接」组、人话排障与共享 WebRTC/终端执行器）；第 4 期真机与长时扩展仍待推进 | [0b 正式首条测量](archive/acceptance-notes-through-2026-11.md#重定基与-imac-正式测量2026-11-14)、[0c 本地恢复验收](archive/acceptance-notes-through-2026-11.md#传输-0c-中继活性与换网2026-11-14)、[0c 正式恢复测量](archive/acceptance-notes-through-2026-11.md#0c-imac-正式恢复测量2026-11-14)、[1b 分类调度验收](archive/acceptance-notes-through-2026-11.md#1b-分类调度与完整审批验收2026-11-15) 与 `1c/1d` 本地测试；第 2 期 10,000 次跨路故障注入与第 3 期 Pion 双路、3% 丢包及单路切换零非注入 fail-stop 自动测试通过；S4 三端隔离真实 CLI 验收（网页直接 UI、Android 模拟器直接 UI、iOS 模拟器由启动参数与调试信号驱动）见 [S4 验收记录](archive/acceptance-notes-through-2026-11.md#s4-共享核心直连与终端恢复接线验收2026-11-21) | 0c 真机网络验收、Pixel 3 及 iPhone 真机移动网络下的直连与第 2/3 期交互验收、第 4 期，以及「待确认 › 传输模块与直连」 |
| 测试与开发夹具 | 实例状态目录、共享准备步骤、受限并行与正确的增量输入依赖 | 各端完整前后对照与五轮 CPU 高负载复跑，用例和断言保留，见[第二轮记录](archive/acceptance-notes-through-2026-11.md#测试提速第二轮2026-11-04) | 改动仍在任务分支；机制审计候选尚未决定，未自动改隐私、协议或存储格式 |
| 抗量子安全状态（PQ State，v4，清理版瘦身） | `MLKEM768-X25519` 混合 HPKE 内容密钥分发与 `ContentCommit`、`Ed25519 + ML-DSA-65` 管理/恢复双签、预承诺混合 KEM 配对（`e2e.Version=2` + DEFLATE）、`peerwire` 时期 PSK 叠加、本地启动快速验链；清理版已退役中继/daemon/三端壳的 v3 经典状态写入、`e2e.Version=1` 配对、经典 `0b0000` 恢复码、非 PSK `peerwire` 与 v3→v4 升级卡，按规则递增 `RelayVersion=18`、`PeerVersion=19`，保留已升级 v4 账户历史 v3 前缀只读验链与回溯解密（不丢身份、不清库）（[设计](post-quantum-draft.md)） | 能力版四端原地升级验收见[隔离端到端](acceptance-notes.md#抗量子能力版v3-账户原地升级到-v4-的隔离端到端验收2026-12-20)与[四端验收](acceptance-notes.md#抗量子能力版网页androidios-与电脑四端原地升级与-v4-功能验收2026-12-20)；清理版已通过四端全量自动检查（含 `ios/scripts/check.sh app`）与隔离端到端验收（待用户确认后发布） | iOS 真机、网页推送送达与 Service Worker 解密、恢复完成与管理权交接的端到端；待 Go 标准库公开 `crypto/mldsa` 后评估替换 `circl` 子包及被攻破成员设备威胁边界 |

当前分支协议为 19（`RelayVersion` 为 18，`PeerVersion` 为 19，在抗量子清理版退役 v3 经典写入路径与 `e2e.Version = 1` 配对后按规则同步递增，尚未发布；此前 `main` 为 `RelayVersion` 17、`PeerVersion` 18，含端到端细粒度能力协商、已认证业务载荷前向兼容与未知指令签名拒绝，以及协议 17 的按电脑 CLI 启停开关与被动模型用量/输出速度统计，三端均已接入）；仅升 `PeerVersion` 时 server 保持兼容无需同升，本次同时递增 `RelayVersion` 与 `PeerVersion`，中继、daemon、网页和 App 需同步升级，不同协议版本互相拒绝。14→15 的安全状态手动升级见[开发说明](development.md#安全状态-v3-到-v4-的一次性手动升级)；0b 不改变协议或存储格式。定时任务的升级搭配见 [architecture §18](architecture-daemon-schedules.md#协议版本与升级)。v0.44.0 已包含管理端签名链、独立租约、持久安全操作、当前 checkpoint、到期暂停上传及移除保留档案。任一 Client（网页、Android、iOS）可成为唯一管理端，Machine 不能。任意客户端管理的 core、生命周期和网页界面已在独立工作树实现，三端完整有向交接矩阵、真实 CLI 产品链路和真机通知仍待联合验收，不能视为全能力发布完成。已有协议 10 账户不需重建；旧协议 9→10 的 Android 重建/离线固定路线独立保留。设计见 [architecture §9](architecture.md#9-账户设备和密钥)，边界见 [scope](scope.md#设备加入与移除)，已安装版本以 Release 为准。

## 下一步

电脑状态核心和三端视图已整合，接下来补 [下列界面差异](#电脑状态界面) 的裁定及联合实测：直接界面操作验证离线/恢复、清理和多机器通知，不把核心单测当成真机验收。


**迁移收尾（2026-12-04）**：壳执行层收敛以 G11（图片准备策略，v0.110.43）和 G4 的两项修复（`StreamClosedEvent` 改为结构化关闭原因、Android 字段 11/12 信令快车道，v0.111.1）结束，G3 控制面和 P5-B 不做，不再开新的迁移批次。之后的整理以三端壳产品代码净删行数验收；核心库体积已按当时大小冻结。理由与上限见 [architecture · 体积与性能预算](architecture.md#体积与性能预算)。

**当前主要工作：客户端逻辑迁进共享 Go 核心与全栈架构收敛。** 架构和分层见 [architecture · 客户端共享核心](architecture.md#客户端共享核心)。迁移顺序第 1–7 步已全部合入主线：骨架与各界面视图模型、同步、会话、定时/电脑状态/用量/设置、安全（S5/S6）、附件上传与共享文件下载状态机、直连（S4）、终端历史与 SGR 解析（`clientcore/domain/termhistory`）、Markdown 块级/行内与保守 LaTeX 解析（`clientcore/domain/markdown`，会话与定时视图模型预解析 `MarkdownDocument` + 独立 `.md` 文件无状态 `ParseMarkdown`，三端删除重复解析器与数学转换代码，仅保留薄视图渲染器）。随后已完成第一阶段架构治理：退役 `protoc-gen-go-lite` 与 `clientcore/gen/`，全仓统一至官方 `google.golang.org/protobuf` 与 `gen/remoteagent/{v1,core/v1}`（未知字段校验收归 `shared/devicesec.{HasUnknownFields,UnmarshalKnown}`，漂移检查统一至 `scripts/core/check_proto_gen.py`）；跨栈信封/载荷/审批校验合并入 `shared/devicesec`，`app/security.go` 去除进程内 `SecurityWorkflow*` protobuf 往返胶水直接调用类型化 Go API，手写 JSON/hex/varint 替换为标准库；删除 9 条死核心契约分支（含 `PingMachine*`），`SeedDemoWorld` 演示模式在核心内自闭环结算流、终端与会话图片；三端 `CoreHost` 按执行器子域拆分为独立模块；daemon 侧 CLI 模型/推理强度规则收归 `agent.Adapter` 并加 AST 边界守护，`session.go` 按职责拆分为 5 个文件并固化锁序，中继 `turnSharedFileCount` 改为按轮次反向有界扫描。历史批次记录：第 1 批清理（v0.101.6）；P2-1/P2-2（v0.101.8）；P2-3/P2-4（v0.103.0）；P2-5/P2-6（v0.104.0）；P3-1（v0.105.1）；P3-2（v0.106.0）；P3-3（v0.107.0）；P4（v0.108.0）；壳执行层收敛 P1（G1 直连 PC 失败退场、G6 连接检测 `/healthz` 探测、用量裁剪/分桶/切机重置及日历与分页默认值）已完成 `clientcore` 与网页/Android/iOS 三端迁移并清理全部 `core/v1` 过渡契约。剩余跟进：屏幕金样全部从 `seedDemoWorld` 起步，不再覆盖真实中继路径，`sync_reconnect_catchup` 名不副实；`SeedDemoWorldEvent` 的测试场景字段可收敛；`web/src/App.tsx` 的 `?demo` 已解耦 `DemoRemote`，仅余 21 个测试文件依赖 `web/src/dev/demo.ts` 假中继，可逐步改用共享核心夹具；删掉的直连大文件传输吞吐测量与 Android 加解密基准需按生产路径补回；iOS 集成测试的机器节点是客户端核心以机器成员记录启动，核心若要求自身必须是 Client 需改用 Go 夹具；退出前检查的「管理端/未完成操作」应取存储与内存的并集；Android 判断可重试的引导失败借用了 `canReset`，应改为视图模型里明确的标志；补发的安全状态 effect 没有经过文案装饰；推送独立退订仍由壳自己拼请求；中继断开时聊天底部卡片把原因说成电脑合盖睡眠或 daemon 没在运行（Android 标题还写成电脑不在线）；桌面网页断线时首页主区域一直是「读取中」骨架；网页 `TerminalView` 不带 header 的兜底只剩测试在用；iOS 会话页压入其他页时 `onDisappear` 会停掉新建会话翻页；最后一步提问答完后若 CLI 实际没接受，界面停在「已回答」没有退路。每批的验收标准：

- 三端界面直接渲染核心的视图模型，删除对应的旧领域类型和规则；壳里没有请求组装和结果回转的转换层；产品代码净减少，并在验收记录里写明三端各自的增减
- 规则测试只在 Go；三端检查总耗时不比上一版明显变长（不超过 10%）；wasm 和原生库体积在预算内
- 隔离环境用真实 CLI 走完该步涉及的界面，三端各一遍；发版并上线

第一次全局架构审查（2026-11-17）的整理项，在会话、定时、设置三个界面的核心合入后集中做：`sync` 只出结构化原因、文案由 `screens` 生成；草稿和目录选择按 key 区分（宽屏双栏和多弹层会串状态）；金样导出二进制并改用真实 daemon 产出的夹具；壳里按显示文字做逻辑的地方改成结构化字段。自定义 `protoc-gen-go-lite` 已退役，统一使用官方 `google.golang.org/protobuf`；体积预算见 [architecture · 体积与性能预算](architecture.md#体积与性能预算)。

**直连传输、终端恢复、安全原语与安全流程已迁入共享核心并完成三端接线（S4 / S5 / S6）**：
- S4：Go 共享包（`shared/linkcore`、`shared/peerwire`）、`clientcore/transport`（直连状态机、退避/选路、诊断、终端重连恢复，退避熵改用壳通过 Effect 注入的操作系统 CSPRNG 字节池）与三端（S4a 网页、S4b Android、S4c iOS）均已完成接线并拆除过渡桥接。WebRTC、socket、计时器执行和私钥留在各端，签名、密钥协商、HPKE 封装走 Effect 由壳执行；核心里不自写加密原语。
- S5（安全原语与安全门，已合入发布）：`shared/devicesec` 与 `clientcore/security` 承接信封封解、成员链验证、租约检查与内容密钥解密，三端安全门改为调用共享核心，`CryptoBatch` 对称批量加解密与 `Key*` 私钥操作走 Effect 由各端原生 WebCrypto / Keystore+Bouncy Castle / Keychain+CryptoKit 执行，保留「核心里不自写加密原语」原则。
- S6（安全流程与统一安全存储，已合入发布）：持久化安全操作状态机、建号/配对/移除/X 轮换/恢复码轮换与否决/管理权交接/紧急恢复与独立 CLI/App 安全门控均已迁入 `clientcore/security`，彻底移除 `SecCall` 过渡桥并改为 `app` 直接调用类型化 Go 工作流 API。三端本地安全记录由核心定义统一 `v4` 格式（仅遇到 S6 前的历史旧格式记录时清理并提示重新配对；`v4` 起按 [architecture §4](architecture.md#4-协议设计要点) 保持向前兼容、不再清库升级），详见[S5+S6 验收记录](archive/acceptance-notes-through-2026-11.md#s5s6-安全原语安全门与安全流程进核心验收2026-11-22)与 [architecture §5](architecture.md#迁移顺序)。
- 体积：2026-12-04 起核心库按当时大小冻结，`scripts/core/build.sh` 检查上限；抗量子清理版瘦身后实测 `core.wasm` brotli 质量 6 为 `4,866,490 B`（清理前 `4,902,901 B`，`-36,411 B`）、Android arm64 `libgojni.so` `15,942,224 B`（清理前 `16,056,400 B`，`-114,176 B`）、iOS `ios-arm64` 切片 `21,716,928 B`（清理前 `21,884,336 B`，`-167,408 B`），上限与取舍见 [architecture · 体积与性能预算](architecture.md#体积与性能预算)；网页首屏只报告不设门槛。
- 三端直连行为已按 [transport.md](transport.md) 在 `clientcore/transport` 统一：就绪即优先 + `1.5× + 20 ms` + `60 s` 起指数等待；一轮最后一条路径关闭即退役；换安全 head 不记为失败；主连接恢复、网络换代、打开开关使现有轮次整体失效；后台关闭全部直连；不支持 WebRTC 不发起；状态带「确有重试排定」；退避熵不足时取满上限；STUN 列表由核心随 Effect 给出；「重新尝试」2 秒冷却、不清失败计数、证明过期先授权；信令步骤在 20 秒新鲜期内不再重复同步；并移除 `clientcore/sync/recovery.go` 中与 `shared/linkcore` 重复的退避与活性逻辑。

下面的事项在迁移间隙照常推进。

按顺序做；第一项是当前的主要工作。

1. **三端按 [client-v58](design/client-v68.html) 实现新界面**。网页已完成（[验收](archive/acceptance-notes-through-2026-11.md#网页按-client-v58-重画2026-11-11)）；iOS 已完成（[验收](archive/acceptance-notes-through-2026-11.md#ios-按-client-v58-重写界面层2026-11-11)）；Android 已完成（[验收](archive/acceptance-notes-through-2026-11.md#android-按-client-v58-重画2026-11-11)）。剩下的是三端真机验收和各验收记录里标为未验证的流程。规则见 [design-system.md](design-system.md)，功能和行为不变。iOS 的界面层改用系统组件重写（NavigationStack、系统弹层与菜单、系统材质、SF Symbols），不再自绘（[ios-client · 选型](ios-client.md#选型)）。验收标准：每端逐屏对照 v58 的亮色和暗色，按 design-system 第 9 节自查；现有自动测试通过；在隔离环境用真实 CLI 直接操作一遍新建、审批、提问、计划、定时和设置，未覆盖的流程标为未验证
2. **相册里图片和视频一起选**。「＋」的相册入口同时列出图片和视频，视频按文件发送，规则见 [session-files.md](session-files.md#从相册选视频)。只改三端的选择器和草稿显示，不改协议。随新界面一起做。验收标准：三端各从相册选一段视频发给真实 CLI，CLI 收到文件路径；超过 100 MiB 的视频在选中时提示；电脑不能收文件时相册只列图片
3. **Agent 发文件的联合验收**。电脑端和三端文件卡已整合，设计见 [session-files.md](session-files.md#agent-给客户端发文件)。直连复用同一共享对象与只读 `GetSharedFileChunk`，不开放客户端任意路径，待确认事项见「待确认 › 传输模块与直连」。验收标准：Claude Code、Codex、Antigravity 各在隔离环境里真实调用一次 `send_file`，三端在直接界面操作下下载并核对哈希；电脑离线、会话结束、本机副本与断点恢复按共同状态规则显示。
4. **文件附件的三端联合验收**。按 [session-files.md](session-files.md) 和「待确认 › 文件附件」，在独立测试环境补真机、云文件提供器、大文件内存峰值及断连恢复。验收标准：逐项记录环境、直接界面操作与调试触发的区别、真实 CLI 结果及资源占用；修复确认的问题，未覆盖的流程继续明确标为未验证。
5. **任意客户端管理的联合验收**。按 [architecture §9](architecture.md#9-账户设备和密钥) 和 [AGENTS.md](../AGENTS.md)，在独立 `RA_DEV_DIR` 从无账户环境开始，用网页新建账户、加入真实电脑并经 server → daemon → tmux 操作真实 CLI。验收三端六条有向交接、设备移除/档案重接/删除、创建及恢复断点、72 小时租约与 48 小时否决；网页手机宽/宽屏及亮暗主题、iOS/iPad 与通知/锁屏分别核实，未验证部分保留限制。
6. **真机验收**。在自己的 Android 手机和 iPhone（PWA）上走一遍，清单在「待确认 › 真机」。验收标准：清单里每一项有结论，问题修掉或记进本文
7. **Codex 命令结果与 0.166.0 复验**。daemon 解析、共享核心与三端未知状态展示已完成（已按 `0.142.0-alpha.1` / `0.166.0` rollout 核对 `CommandExecution`、`exec` 结构化 JSON 和 `exec_command` 头行，失败命令带 `failed` 与退出码、让出 PTY 记超时转后台、拿不到退出码记 `unknown`，见 [codex-notes §1](codex-notes.md#1-数据从哪读)）。剩下：在隔离环境对 `codex-cli 0.166.0` 跑通完整 `remote-agent doctor` 并在客户端实看失败与未知命令显示，再把 0.166.0 列为已验证版本。
8. **定时任务的联合验收**。三端功能已在整合分支实现；按「待确认 › 定时任务」补真机、跨电脑、睡眠/DST 与 Codex 路线。验收标准：各项有环境、操作方式和结果，修复已确认问题；尚未覆盖的项目继续明确标为未验证。设计见 [architecture §18](architecture.md#18-定时任务)，现有证据见[整合记录](archive/acceptance-notes-through-2026-11.md#定时任务三端整合2026-10-24)
9. **历史快照与向上分段分页的真实长会话验收**。v0.110.0 已在 daemon、server、`clientcore` 与三端落地 E2EE 历史快照（`shared/sessionproj` 确定性归约 + 压缩密文单槽快照）与按需向上分页（`before_seq` / `include_snapshot` / `has_earlier`），冷打开不再需要从序号 1 拉完整历史，本地缓存按机器撤销一并清理。剩下：真实长会话与真机下的快照恢复、向上分页及断线补齐联合验收。三端共同规则和共享向量见 [共同规则](architecture-daemon-schedules.md#客户端状态推导的共同规则)
10. **v8 以后的界面改动补验收**。两端逐屏对照 client-v38（网页的 v8 改动也没有逐屏对照过），并连真实 CLI 走一遍设置类页面
11. **清理被登录 shell 取代的机制**。客户端开的会话现在由登录 shell 现算环境（[architecture §6](architecture.md#6-接入-codex)），`agent.env`、`daemon.sh install` 写进服务的 `PATH`、以及用户自己的 `~/.local/shims` 包装脚本都只是为了在没有这步之前把环境补上。先在真实使用里观察一段时间：从手机新开的会话能直接用到新装的命令和升级过的 CLI，不需要重装服务或改 `agent.env`；确认后删掉 daemon 读 `agent.env` 和 install 写 `PATH` 的逻辑，并同步 README 和 architecture §6
12. **偶发失败的测试**。v0.108.1–v0.108.3 按根因修掉一批 CI 与高负载下的偶发失败（含四处产品缺陷、Android/iOS/Go 注入时钟或明确信号、iOS 存储队列 `drain()` 优先级反转修复及 CI xcresult 摘要）；v0.109.0 修复 `TestCoordinatorUnsupportedAndTerminalReopen` 退避固定熵；v0.110.6 及后续提交三端再清理一批 `setTimeout`/`Thread.sleep`/`realSleep` 等待，并查明修复了 iOS `RemoteTests.streamsTheTerminal` 的 CI 120 秒超时（等待 `FakeDaemon` 就绪、提高测试 HTTP 连接数上限并在断连时关闭终端 socket 与传播错误）以及 `SecurityScreensTests` / `MachineStatusScreenTests` / `ChatScrollWorkTests` 的轮询等待。余项：iOS 给「drain 时正在执行的操作被提升」补测试、`PriorityEscalatingSerialQueue.drain()` 的 DEBUG/Release 两份加锁代码合一；Go `TestLateProbePreservesEstablishedRealPionSession`、Android `DirectTransportTest`、iOS `DirectEngineBehaviorTests` 在负载高时的偶发超时尚未复查。验收标准：找到依赖真实时间的等待并改为按事件或可控时钟推进，在并行负载下连跑 20 次不失败。
13. **连接检测耗时拆分：真机弱网补验**。网页、Android 与 iOS 均已接入同一视图模型（只读指令 `probe_latency`，规则在 `clientcore`，界面见 [client-v68](design/client-v68.html#conncheck)），旧 `PingMachine*` 已从核心与契约删除。剩下：线上用真实弱网各看一次慢在网络、慢在电脑和改走中继三种显示。
14. **抗量子后续原语替换与威胁边界复评**。清理版（退役 v3 写入路径、`e2e.Version = 1` 配对并升级 `RelayVersion=18`/`PeerVersion=19`）已在分支实现并等待发布确认；后续在 Go 标准库公开 `crypto/mldsa` 后原地替换 `circl/sign/mldsa/mldsa65` 依赖，并重新评估「被攻破成员设备 + 量子计算机」边界。

### 直连实施与验收

依赖顺序为 **0a → 0b → 0c → 1 → 2 → 3 → 4**，每期 daemon + 网页 → Android → iOS，阶段完成须涵盖四端。已发布产品四端都已带直连且默认自动，真机移动网络尚未验收；0a/0b 已随 v0.75.2 发布，0c 已实现，本地全量、真实 CLI 与 iMac 正式恢复测量通过；1b 分类调度与 1c daemon/网页只读、bulk 直连完成本地验收；1d/1e 原生移动 DirectPath、网页直连及第 2 期（有副作用指令双路热备）、第 3 期（终端双路重组与无损切路）核心状态机、线协议与三端薄执行器均已合入 `main`，完成确定性与 Pion 集成验证（iPhone/Pixel 3 真机移动网络验收与第 4 期仍待完成）；设计、初始资源/时间预算与决策理由只由 [transport.md](transport.md) 维护。各期可独立发布，但只能在同一协议内关闭直连，不能退回上一期旧协议。第 0a 冻结最终结果格式并按规则升级；第 1 期先以四端实际 SDK 验信令/SDP/候选、以假路径跑终端状态机，再冻结其余 wire。第 2/3 期只启用已有能力；可扩展类型与协议升级边界见设计。

| 期次 | 当前状态与下一步 | 验收标准 |
|---|---|---|
| 0a：正确性前提 | 已完成并随协议 15 发布；四端核心、iOS App 与 UI 检查及真实链路已补齐，历史记录见[验收记录](archive/acceptance-notes-through-2026-11.md#传输-0a-最终结果-wire2026-11-13未发布本地分支)；v3→v4 手动迁移保留配对，见[开发说明](development.md#安全状态-v3-到-v4-的一次性手动升级) | 按 [证据矩阵](transport.md#结果类别与证据矩阵第-0a-期最终契约) 覆盖本地/server/daemon、所有错误码和此前尝试组合，签名 unknown、identity/business 冲突、离线/队列满/配额未转发均四端一致；瞬时拒绝后迟到副本不能被签为 rejected，原 ID 最多执行一次，同 ID 异载荷 conflict 不泄露/覆盖原结果；取消/超时/关闭、等待表满/超时、过期缺记录与无效信封分开测。验证截止+10 分钟前可查类别、正文驱逐、精简 65,536 条/16 MiB 满时不提前驱逐且不执行；过期缺记录永久 unknown；回调越过保留期、结果超限、写盘失败、kill -9 残留立即 unknown 且不进等待表。主 WS 断开仍独立登录/续 token、同步不被慢发布阻塞；协议四处同值，手动迁移安全状态、保留配对并丢弃旧接受记录的升级说明可执行。先通过再缩短活性预算 |
| 0b：只有 RelayPath 的重构 | 四端 full、iOS UI 与 iMac 正式 p95 对照通过，已随 v0.75.2 发布。详见[验收记录](archive/acceptance-notes-through-2026-11.md#重定基与-imac-正式测量2026-11-14) | 三端操作/按钮不直接依赖主连接与 server machine online，能力经 Link；socket cleanup 与产品终端生命周期隔离；daemon session/workers/terminals 不再拥有执行和安全状态。纯 relay 下真实 CLI、历史先存后推、通知和图片语义不变，同环境全链路 p95 增量 <5 ms |
| 0c：中继活性与换网 | 四端网络代次、1 秒/3 次活性、原 ID Forward 恢复及令牌桶/抖动已实现，协议保持 15；恢复资源复核已修复，四端 full、六包 race 与 iOS UI 证据保留；原生网络基线/Forward 期限复核及本轮原生 full 通过，首次交付的真实 CLI 证据保留；iMac 正式恢复测量已完成，其共享八槽基线在全满时仅恢复 Ready；1b 分类隔离见下阶段，真机网络待安排。证据见[本地验收](archive/acceptance-notes-through-2026-11.md#传输-0c-中继活性与换网2026-11-14)与[正式测量](archive/acceptance-notes-through-2026-11.md#0c-imac-正式恢复测量2026-11-14) | RST、静默黑洞、通知风暴、同接口地址变化、daemon 换网、3% 丢包、调度暂停及 bulk 分别记录发现和认证 Ready +真实调用；长 handler 不阻塞新 relay，安全与执行配额不变。无重复/无丢失适用于原 request ID 的 Send/Command；主流试探保留健康独立终端、已有画面且不重打未知按键，真实终端腿丢失仍新流+快照，旧流续接属于第 1/3 期 |
| 1：验证及冻结协议、只读与分块 | **1a wire/SDK 已冻结；1b 调度已验收；1c 本地完成**：四端协议 16、认证编解码和 Unsupported，server 定向转发与独立 STUN，daemon/网页只读和 bulk DirectPath、能力快照、选路/退路与网页设置；移动端仅协议层，1d/1e 接入原生 DirectPath。复用 v0.72 起的共享文件接口与三端下载。见[1c 验收](archive/acceptance-notes-through-2026-11.md#transport-1c-2026-11-15) | SDK 正负向量覆盖 SDP 原串/继承指纹、候选合并、glare/restart；假路径验证终端序号/失败状态和未知类型认证 unsupported。定向帧 delivered/offline/limited、丢回执、FIFO/跨类乱序、500 ms/1.5 秒重试与总 10 秒超时可测；洪泛只丢信令不断主 WS，8 客户端×2 PC 同时重建满足帧数/字节预算并在整轮关键信令及 ACK 合计最多丢两帧、各分项时延预算内 ≤10 秒；超前提在 10 秒截止、保留 relay 并退避。实例公告/探测、旧 nonce Challenge、重启旧 Control 拒绝；重放/拼接/head 差异/伪指纹/额外通道与 fuzz。撤销 **21 秒、已 Install 1 秒**及租约关闭门槛；负面用例为整轮同步超时（含多页）、server 不可达、发布耗时 60 秒，分别验暂停/不误报成功/不阻塞。普通与 bulk 同时占满时，三端快照→审批完整流程 p99 ≤100 ms（调度口径），覆盖超期输入仍占槽及快照洪泛，并报告获槽/完成比例，健康无洪泛时须成功；无槽不留 in-progress，违反后端期限不假释放槽。下载三端端到端覆盖、连续 >16 MiB 不进接受日志、过期块换 ID 与 offset/哈希正确；本期开始必须达到下列吞吐/交互隔离门槛 |
| 2：有副作用指令热备 | **代码与自动验证已合入 `main`，待补真机移动网络验收**：已在 0a 协调器、`clientcore/transport`、daemon `internal/relay` 及网页/Android/iOS 薄执行器上启用双路、同 ID、同密文指令并保留 unknown；已完成 10,000 次跨路故障注入与双路调度回归，真机移动网络联合验收待补 | **同 ID 跨路至少 10,000 次故障注入**：创建、消息/输入、Interrupt/审批、丢结果、两路反序、密钥轮换与 daemon 重连均无重复副作用；不能用只读代替。一条路 unknown 而另一条仍执行就继续等；日志/精简表/等待表与槽边界、审批 **p99 ≤100 ms**（调度口径，含获槽/背压与成功比例）在双路+bulk 压力下继续满足，交互单会话上限及 5 秒占槽上限不得失效 |
| 3：终端热备 | **代码与 Pion 验证已合入 `main`，待补真机移动网络验收**：双路终端重组、ACK/replay/`InputStatus`/barrier/`AttachPath`、按密文 hash 合并验签与无损单路切换均已在 daemon `internal/relay`、`clientcore/transport` 及网页/Android/iOS 薄执行器合入 `main`；已完成 Pion 真实 DataChannel 双路切换及 3% 丢包与单路切换零非注入 fail-stop 自动测试，真实 CLI 真机移动网络验收待补 | Accept 前重组、日志剪枝后水位有效；乱序/冲突/过期缺口、部分 256 字节注入与 daemon 失败水位正确。Resize/History 失败推进处理水位而不 fail-stop；**3% 丢包及单路切换下，非 daemon 注入原因的 fail-stop 次数为 0**。全断/输出 replay 越界且实例未变，认证查询旧输入水位并自动续接；daemon 重启/水位不可得暂停并用户确认，注入 fail-stop 后确认放弃旧队列、新流+快照、不默认重打未知输入。AttachPath 不调用 OpenTerminal/新开 tmux；旧腿迟到、小/大输出、30 秒输入窗/超额、barrier 串行闭流最终水位均测。真实 CLI 直接操作核对画面/焦点及按键次数；单路和双路恢复分别量化 |
| 4：性能与覆盖面 | 代表性两机、真手机、运营商与双栈，多客户端/多 daemon、30 分钟资源与生命周期测试；必要时评估原生 QUIC | 在真实设备/网络上复验下列全部门槛，不能到本期才补前期正确性与吞吐门槛；测试 peer/PC/终端上限、超额、公平性、重启/唤醒/回收及能耗/内存，失败样本如实报告；较差用途留 relay。QUIC 另验手机集成和打洞 socket 复用，未证明收益不引入 |

以下门槛从标明的期次开始必须通过，后续相关改动继续回归，第 4 期扩展到真机和代表性网络；资源/时间约束由 transport 维护，此处规定验收归属：

- **首条与隔离（0b 验纯 relay 开销；第 1 期起验其余全部）**：UDP 全丢、候选洪泛、信令限流下，对照纯 relay 首条 p95 增量 <5 ms；两个真实端点同机/千兆 LAN 连续至少 64 MiB 文件目标 ≥20 MB/s，同时每 20 ms 小包的交互 p95 增量 <10 ms。不能用纯传输原型或 M1 CPU 充作手机产品指标。
- **选路（第 1 期验只读/bulk，第 2 期加指令，第 3 期加终端）**：按 [升级与热备](transport.md#升级与热备) 的就绪即优先、退回条件与退回后等待核验；150 ms relay、10–40 ms direct 下报告真实交互 p95、bulk 吞吐、直连收益及退路耗时，而非仅 RTT；另测直连比中继慢的情形能按规则退回且不振荡。
- **恢复（0c 验 relay，第 1 期加 direct/bulk，第 2 期加指令，第 3 期加终端）**：按 [恢复目标](transport.md#可测的恢复承诺) 分别记录单路故障的最大连续应用间隔和双路换网的 relay/direct 可用时间。无 hint 单独计发现时间；限流风暴、超 RTT、超 replay 的不达标情况单列。0c 在恢复预算内保持原 ID 的在途操作，试探不清掉健康独立终端的画面、不重打未知按键；真实终端腿丢失沿用新流+快照。第 3 期再验有界输入缓存与旧流续接，不能绕过 fail-stop。bulk 另测软期限与持久 offset。
- **安全与资源（0a 验结果/持久预算，第 1 期验信令/撤销/池，第 2/3 期加对应负载，第 4 期验真机 30 分钟）**：按 [安全绑定](transport.md#5-协议与安全绑定) 测重放窗口边界/重启、信令与 SDP fuzz、仅收输出撤销、Install/Touch 和租约关闭时间、机器策略远程关闭及重启保持；多客户端/多 daemon 达资源上限及 30 分钟传输内存不持续增长。中继扣留撤销的租约边界不得伪装成短时撤销保证。

**直连界面已按 v63 新设计与共享核心接线重构（待补真机验收）**：直连设计已在 v63 定稿为「顶栏轻气泡 + 人话排障单」（规则见 [transport · 界面规则](transport.md#7-界面规则)、[design-system · 「连接」组](design-system.md#6-组件)，手机与宽屏界面稿见 [client-v68 · 直连](design/client-v68.html#direct)），主路径使用统一 `ConnectionGroupView` / `DirectDiagnosticsViewModel` / `SessionDirectChipView` 视图模型。仍须按下列标准补齐真机验收（含手机与宽屏亮暗主题、辅助功能、本地化及真机直连；路径切换不弹提示，关闭后无 STUN/ICE；隔离 server → daemon → tmux → 真实 CLI 分别记录直接界面操作与调试触发，不使用日常账户）。

**Android 的小缺口**（没排期，碰到相关改动时一起做）：

- 带方向标记的原图以最高画质重新编码，不是无损旋转（网页已是无损），界面上有注明
- API 26 到 28 上保存图片要请求存储权限，还没做
- 大图过期、校验失败这两种状态没有在真实数据上看过
- 设备列表、客户端详情、添加设备和开源许可页在平板上没有限制列宽
- 终端输出积压后断开重连，没有用真实的大量输出触发过

**网页的小缺口**：终端自动按宽度缩放字号，没有 Android 那样的 A− / A+。

## 待确认

所有还没定的问题和待实测的行为都列在这里，有了结论就写进对应的文档，再从这里删掉。

- Codex 命令中心在进程内新建会话也会使用 StartupDraftPump；此入口的完整真实消息链路尚未验收。本次有界等待仅保护托管 CLI 进程的首次确认阶段，后续内部切换仍依靠逐条提交证据和图片失败清理，见 [codex-notes](codex-notes.md#10-屏幕和输入) 和[本轮验收](archive/acceptance-notes-through-2026-11.md#codex-loading-有界等待与清理2026-11-06)。


### 传输模块与直连

- **1d/1e 原生移动 DirectPath**：Android 1d 与 iOS 1e 的直连状态机、用途选路、统一诊断视图与终端恢复均已在 `clientcore/transport` 共享核心之上完成三端接线并拆除过渡桥接（Android/WebRTC 与 iOS/RAWebRTC 各自保留平台 WebRTC/Timer/密钥/加密执行器）。Android 模拟器与 iOS 模拟器（其中 iOS 由启动参数与调试信号驱动）均已与隔离 server、daemon 走通直连、终端及中继重启自动恢复，**Pixel 3 及 iPhone 真机直连与真实移动网络尚未验证**（见 [S4 验收记录](archive/acceptance-notes-through-2026-11.md#s4-共享核心直连与终端恢复接线验收2026-11-21)）。审批 p99 按[调度与端到端两个口径](transport.md#2-路径与资源隔离)分别写门槛，Android 端到端在 iMac 模拟器上的测量与上限见[验收](archive/acceptance-notes-through-2026-11.md#transport-1d-approval-2026-11-16)，网页与 iOS 的真机端到端数字仍待补测；1c 的本地边界见[验收记录](archive/acceptance-notes-through-2026-11.md#transport-1c-2026-11-15)，不将网页或 Pion 结果替代真机验收。

- **0c 真机网络验收**：[iMac 正式恢复测量](archive/acceptance-notes-through-2026-11.md#0c-imac-正式恢复测量2026-11-14)已完成；仍需安排 Android/iPhone/PWA 真机 Wi-Fi↔蜂窝、同接口地址更新与后台/前台测试，故障注入不能代替真实移动网络。纯中继下普通池饱和的交互隔离已完成 [1b 本地验收](archive/acceptance-notes-through-2026-11.md#1b-分类调度与完整审批验收2026-11-15)，不代替真机网络验收。

- **接受记录完整性**：本期仅逐条校验和与时间水位，不能检测整行删除或整库回滚；全表 manifest/额外完整性证明另行实现和验证，边界见 [transport](transport.md#接受记录保留与时序)。

以下按阻塞程度排序；设计已确定的事项不在此重议。

1. **取消任务的补充验收对齐**：独立分支 `wt/cancel-result` 的取消语义补充测试结论仍由负责人核对，本任务不触碰该分支；按当前已实现的 0a 结果契约核对后端分类与 final/undetermined 证据。共享文件接口与三端下载已经在主线，后续只补传输路径验收，设计见 [session-files.md](session-files.md)。
2. **目标的实测校准与移动预算**：恢复、撤销、心跳/重连、选路滞后、信令/peer/执行池、ACK/replay 和输入上限已在 [transport.md](transport.md) 定初始值，不再列为未定。精简记录独立 16 MiB、30 秒输入缓存及新的信令重试/帧预算也已定为初始值。尚未证明真机上能同时满足这些目标：特别是高延时 relay 热备时的单路故障“至多增加一个包间隔”、双路换网恢复、3% 丢包误试探及有限输入窗口。建议先对照不同 RTT、丢包/调度暂停、洪泛和移动能耗验收；若物理时延使目标不可达，由负责人决定接受分网络目标还是限制启用条件，不能偷偷放宽口径。结果向量在 0a 完成；信令 wire 须先验 Go/浏览器/Android/iOS 实际 SDK，终端 wire 须在第 1 期以假路径落成四端向量，再冻结。资源预算只在验收依据下调整。
3. **STUN 生产接入**：自建方向已定，已作为独立受限服务上线（UDP 3478，仅 IPv4），地址仅作短期内存限流键，不进入持久日志，不依赖第三方服务；容量、防放大/限流与监测参数未定。官方中继的轻量服务器不支持 IPv6，换机时选支持 IPv6 的机型；在那之前桌面浏览器连家里电脑的 IPv6 靠电脑侧防火墙放行 daemon 的固定直连端口（[transport](transport.md#2-路径与资源隔离)）。
4. **真实 NAT/运营商/IPv6 成功率与两机 LAN**：未测代表性网络对、公司 UDP 策略、双栈、真实两机局域网；2026-10 NAT 采样不能推导百分比。建议按下方手机步骤报告分层 k/n 与区间；LAN 先排除访客隔离/VPN/主机防火墙，再验双向文件与交互，不以同机回环替代。
5. **Android 审批尾延迟的客户端停顿**：已修复客户端热路径停顿（Vault 写穿缓存、单事务 `isDeviceLocked` 去重、临时密钥无锁路径、CPU 封装独立调度器与 `OkHttpClient` 复用、`CoreHost` 锁外编解码）；待在 iMac 模拟器上复跑 `ApprovalLatencyE2ETest` 按实测收紧 p99 上限（当前临时上限 350 ms，见[测量记录](archive/acceptance-notes-through-2026-11.md#transport-1d-approval-2026-11-16)），并补网页与 iOS 的同条件数字。
6. **产品 SDK 与性能冻结门槛**：负责人采纳实验使用 Pion 4.2.26、浏览器原生、Android 150.7871.04、iOS stasel 157.0.0；wire 已冻结为协议 16（整合时已占用则顺延）。1a 的 [45 项 SDP、跨 SDK 互连与信令/终端模型](transport-notes.md#7-四端-sdk-原串与独立实验)不替代产品四端密码学信令适配闭环、16 PC 并发或真机恢复验收；本机 Chrome/WebKit/iOS restart 有超分项预算样本，继续按 10 秒超时保留 relay。产品接入前补正式 R8、data-only/精简变体、完整 notices/供应链复核、16 KiB 页真机、iOS 签名归档/商店包体及权限说明，确认 CPU/温度/包体后冻结产品依赖。
7. **Safari/iOS PWA、原生后台与锁屏**：未测消息上限、真实 NIC 变化、锁屏/挂起/进程回收、Doze、客户端前台安全同步及恢复；建议按下方步骤实测，后台不承诺实时交付、不增加伪音频/VoIP 保活。
8. **长时间能耗与内存**：未测真实手机 30 分钟上传/下载+交互、稳定空闲、后台/锁屏的电量/CPU/内存/温度与持续 ICE 重试；建议同机同网络与关闭直连的对照，先定手机资源预算及可接受探测成本。M1 双端合计 CPU/RSS 不能充作手机预算。
9. **开关的保存范围与路径显示口径**：本机 off/auto 和默认开已定；设置在电脑列表中的呈现是否按目标电脑独立保存仍需确认。建议本机按电脑保存，避免一台特殊网络的电脑影响其他电脑；检查页分用途显示，副标题按交互主路径，热备仍如实说明。
10. **v0.101.2 直连审查的遗留项**：iOS 壳 5 项遗留与 Android 开关 Wi-Fi 时 IPv6 晚到补充均已修复；高频终端输出 daemon 内存留存已定位并修复 `pruneReplay` 切片归零与 retired `Stop` 缓冲释放（单测验证收敛，如需长时/真机数据仍待对照浸泡复测）。输出帧改为沿用原信封截止时间（daemon 发的终端输出不带截止时间，由客户端 10 秒缺口超时和 daemon 30 秒重放窗约束，不让客户端用自己的钟判电脑填的墙钟时间），删掉 60 秒兜底；密钥协商失败后立即回收待启动轮次并按退避重试。仍余：冻结的 1a 候选向量仍按旧分批规则（测试夹具用兼容开关），以及 Android libwebrtc 无「候选结束」接口、失败轮次仍靠核心超时兜底。

**需要用户手机配合的测量步骤（未执行）**：

1. 待前述阶段可运行后，建立自控、可公网访问的隔离 relay/STUN，独立 `RA_DEV_DIR`、临时账户、临时 daemon/tmux 和真实 CLI；手机用测试账户或独立开发包，不用日常会话。记录 App/浏览器/库/协议版本及匿名网络标签，不记录地址/SDP/密钥/内容。
2. 两种家宽、移动/联通/电信 SIM 各至少两个地点/时段；获准的公司测试网分别允许/禁止 UDP。每对网络分别 IPv4、IPv6、默认双栈，确认所选 candidate 的 family 和端到端可达性，不由 5G/IPv6 标志猜测。
3. 每网络对至少 30 次冷启动，记 3 秒/10 秒内直连 k/n、Wilson 区间、首条 relay 延迟、升级耗时、candidate type/family 与失败类别；同 NAT 重复次数不算独立运营商样本。加两机千兆 LAN 基线，Safari、iOS PWA、Android/iOS 原生分别记录。
4. 双向各至少 100 MiB，同时 20 ms 间隔小包并在真实 CLI 输入/审批/观察输出；切 Wi-Fi↔蜂窝、同接口 Wi-Fi/DHCP、电脑换网、UDP blackhole/恢复，校验最终哈希、连续输出、实际输入次数、request ID 与 unknown。对照关闭直连同流程，分别记直接 UI 操作和调试触发。
5. 前后台、锁屏 30 秒/5 分钟、解锁、系统回收后恢复；核实原画面/焦点、租约刷新、在途结果、文件 offset 和终端 replay/快照；两路都断开时不能误报送达。再做 ≥30 分钟有/无直连的能耗/内存/温度对照，只保留本机有界聚合数据。
6. 结果写入验收文档，未测网络继续保留未验证标记；完成后清理临时账户、环境和数据，手机测试状态也清除。

**文件附件**

- 会话用过的文件在会话结束前不可回收，可能填满默认 1 GiB 附件配额；目前接受这一限制，之后要不要增加显式管理和容量策略未定（[设计](session-files.md#保留配额与恢复)）。

- 尚未实测：网页真实系统选择器与移动拖放；Android / iOS 真机及云文档提供器的下载、授权跨重启；六个 100 MiB 文件的浏览器和设备内存峰值；混合图片／文件及图片按文件发送的完整真实链路；传输中断网、进程回收、跨真实 daemon 重启恢复和两台真实机器切换。各端既有覆盖与限制见 [网页](archive/acceptance-notes-through-2026-11.md#文件附件phase-a2026-10-28)、[Android](archive/acceptance-notes-through-2026-11.md#文件附件android-phase-b2026-10-28)、[iOS](archive/acceptance-notes-through-2026-11.md#文件附件iosphase-b2026-10-28) 验收；自动测试不能代替这些流程。

### 电脑状态界面

v61 整理时按当前代码核对，网页主视图 `MachineStatus.tsx` 曲线窗口已改为 `DEFAULT_WINDOW_MS = 116_000`（与 Android、iOS 及裁定一致，仅演示数据 `web/src/dev/machine-status-demo.ts` 保留 118 秒范围）；实时曲线统一回放规则与 5 秒物理滞后上限（[architecture §21](architecture-daemon-schedules.md#实时曲线与动效)）也已在 daemon、核心及网页、Android、iOS 三端壳对齐。以下实现仍偏离负责人裁定，尚未改代码；共同规则继续以 [architecture §21](architecture-daemon-schedules.md#电脑状态的共同交互) 为准，需负责人决定修实现还是改规则：

- 网页内存主图 `Hero` 把压力位置缺失也当成没有压力等级，隐藏压力文字；裁定要求有等级就保留文字。网页内存小卡、Android、iOS 已把等级和位置分开。
- 辅助功能字号要求三只环纵排、两张小卡各占一行。iOS 已有对应布局；Android 的 `MachineRingsCard` 与小卡仍固定 Row，网页 `.ms-rings` 与 `.ms-grid` 也没有字号触发的纵排分支。

这些是源码核对结论，未运行客户端界面或真机验证。

**Agent 发文件**

- Codex 在自动 / 完全放行下调用 `send_file` 的审批表现仍未实测；询问模式及 rollout 结果识别已验证（[codex-notes](codex-notes.md#send_file-mcp-工具)）。
- Antigravity 的自然工具发现和 MCP 远程审批：1.5.8 已复现首轮返回本地链接、补充原生工具指令后显示 MCP 菜单；本地候选增加原生 MCP plugin、直接暴露 `send_file` 的元数据和六项菜单识别。全部可用模型族额度耗尽，三条自然请求、反例和远程允许/拒绝的真实链路仍未验收通过，待额度恢复继续；Claude Code / Codex 的新建、恢复、自然发送及命令审批回归已通过，见[跨 CLI 回归](archive/acceptance-notes-through-2026-11.md#antigravity-发文件改动claude-code--codex-回归2026-11-13未发布)（[antigravity-notes §14](antigravity-notes.md#14-send_file-mcp-工具1572026-11-12)）。
- 工具声明 `readOnlyHint` 会不会让各 CLI 跳过询问（现在不声明）；Claude Code 自动和完全放行模式下的表现。
- 旧 Android / iOS 实际收到带 `shared_files` 的工具调用事件时照常显示：按 protobuf 规则会忽略新字段，未在真实客户端上验证。
- 100 MiB 文件经中继逐块下载的耗时、连续大块 Forward 在每账户并发和 WebSocket 发送预算下的表现。

**真机**

- Android：终端里系统字体的中文、回退的符号和 emoji 显示；字号调节、键盘弹出和旋转；中文输入法在终端里输入、在输入框里多行输入；终端方向键；设了锁屏时通知里的「允许」「拒绝」要先解锁；FCM 在国内网络和省电策略下的到达；连续使用一天没有 ANR 和崩溃（模拟器上只验证了英文输入和没有锁屏的情况，见 [android-notes.md](android-notes.md)）
- 两端：断线提示（v30）在真机上的表现：飞行模式、信号满格但不通、切换 Wi-Fi 和蜂窝时会不会误报「连不上服务器」、服务器停掉后 10 秒的提示和详情
- 网页：终端视图的按键栏、键盘弹出、系统选图和分享面板、推送（iPhone 要先添加到主屏幕）、扫码配对，都只在本机 Chrome 上验证过

**定时任务**

- 升级前已被接管且没有持久接管来源的任务，不能保证原 MCP 会话仍能识别；不推断或迁移归属。若需恢复它们的来源说明，须由用户一次性手动处理，具体范围待确认。

- 网页 Web Push 与 Android FCM 的真实服务送达、通知点击和锁屏隐私；“通知了你”只证明持久请求通知。Android 独立开发包未启用 Firebase；iOS 目前仅有 App 内结果，没有 APNs
- 三端真手机的任务创建/编辑、时间选择、运行记录跳转、接手与离线操作；Android TalkBack、系统 200% 字号和 iOS VoiceOver、手势/硬件键盘。现有截图和布局测试不能替代真机；iOS 的真实 CLI 验收由 DEBUG 动作触发，未直接点按
- iPad 的定时页、横屏和多任务交互；Android 已有顶层侧栏和定时页阅读列，其余平板/横屏缺口仍保留
- 多台真实 daemon 的任务聚合、远端并发修改冲突、权限变化、满额和不确定结果的完整界面链路；目前主要由自动测试覆盖。iOS 未额外跑两次真实静默自动轮，静默折叠有投影和变异测试
- 电脑实际睡眠后补跑、跨实际夏令时切换和跨时区的日历触发；目前只有时钟注入/日期换算等自动测试，不能视为系统睡眠或真实 DST 验收
- 三端客户端的 Codex 创建、自动触发、通知、恢复回复与接手路线；本轮客户端真实链路使用 Claude Code，后端既有 Codex 记录不能代替客户端验收

**范围和产品**

- 协议 10 的交接管理权走签名交接，管理端丢失的恢复在诚实中继等待 48 小时；后续需要补真实手机验收
- 协议 10 的租约参数（72 小时、前台距签发满 6 小时即续）是初始值，按实际使用中的电量、流量和“多久开一次 App”再定
- 状态更新当前靠 60 秒轮询和未知状态即时拉取；传输改造的短时撤销预算与轮询规则见 [transport.md](transport.md#撤销寿命与关闭直连)。是否增加只含 epoch/哈希的 server 提示以减少轮询成本，仍未定；建议先以定时同步保证上界，提示只加速，不替代租约
- 客户端暂时没有结构化的会话存储故障或「已持久受理但记录失败」状态；同步 RPC 能返回明确错误文字，但三端仍按通用错误呈现，新建会话也不能同时返回会话结果和记录警告。本地 send 对此仍以非零退出报告记录错误。是否增加独立的协议字段及客户端呈现，未定。现有 `StatusDetail` 只承载 CLI 状态说明，不能拼入诊断（[architecture · 事件提交](architecture.md#10-报文同步和指令)）
- 损坏的会话事件记录目前会阻塞后续读取，daemon 重启也可能跳过该会话。需要设计保留原日志的损坏记录隔离、可确认序号的占位、状态不确定性和恢复流程，再统一处理日志索引、批次与 checkpoint；本轮暂不修复。
- Android 通知的系统布局可能截断未被 daemon 截短的审批正文，现有 `truncated` 不能证明已显示全文。要不要把所有「允许」改为「查看全文」，或改用能确认全文已显示的自有审批界面，未定（[android-client · 按钮](android-client.md#推送和通知里审批)）
- 新会话首条附件没有绑定到该首条消息的持久待确认记录；创建响应没有首条消息的队列请求 ID。要不要在协议里返回该 ID 后接入待确认记录，或先保留为可恢复的草稿、只在用户移除时释放，未定；文件恢复时没有本机副本必须提示重新选择（[session-images.md](session-images.md)、[session-files.md](session-files.md)）
- Codex 让一条命令先返回、转到后台继续跑时，聊天里是一次「已完成」的工具调用加一次名为 `exec` 的调用，读起来像两件事。要不要把这两条并成一条，未定（在 Codex 0.162.0 上看到）
- 额度页的「重新读取」和「API 计费」状态在界面稿和 [architecture · 账户额度](architecture.md#账户额度) 里有，网页和 Android 都还没有实现。Antigravity 1.5.0 的状态栏、当前 settings 和 binary 内嵌说明检查未找到能可靠证明当前会话为 API 计费的信号；三端暂不显示该状态，缺 quota 仍是「暂未获取额度」，不能推断为 API。需要先确认 CLI 提供的可靠登录来源，再补 daemon 和三端投影；未实测 API key 登录。
- Android 的会话和项目页在平板与横屏上仍是手机布局，要不要做网页那样的侧栏加主区域未定
- 客户端切换 fast 模式是否要做（优先级低）
- 运行中的会话要不要也能分叉（比如主任务跑着，另开一支问别的）。现在只允许空闲和已结束的会话（[architecture §13](architecture.md#13-daemon-设置与远程新建会话)）；要做得先实测两个 CLI 怎么处理停在一轮中间的记录，再定复制来的历史在哪里收尾
- 连接检测里「较慢」的界线是初始取值（服务器 500 ms；电脑分段：网络往返直连 500 ms、经中继 800 ms，电脑处理 500 ms，本机处理 500 ms，等直连回应 500 ms，总耗时 1500 ms，见 [design-system.md](design-system.md)），用一段时间后按实际延时再定
- 会话图片的保存期限（30 天）和配额（1 GiB）、预览长边 320px、显示版 2048px、加密后整个信封不超过 1 MiB 都是初始取值（[session-images.md](session-images.md)），要用实际截图和一段时间的用量看清晰度、流量和空间再定
- server 的过期图片仍保留状态行，SQLite 空间用于后续复用；是否需要定期压缩数据库及历史元数据期限未定
- 图片过期后要不要支持从电脑重新取（daemon 从 rollout 或 transcript 里重新编码上传）；需要机器在线，也要一个新的指令

**iOS**

- 聊天滚动卡死：iOS 18.5 的 v0.54.2 Release 再次发生 watchdog 终止；真机 Debug 程序压力追踪未复现，根因和非收敛路径仍未证明。本机数值诊断已实现、尚未发布；下一步集成到日常使用的开发签名 Release，等待自然复发后取回本机报告和系统栈。真机 XCTest 控制通道仍未打通，不能把程序压力或 iOS 27 基线通过当作修复验收。已核对的反馈路径与证据边界见[复查记录](archive/acceptance-notes-through-2026-11.md#聊天滚动卡死复查2026-11-06)。
- 推送：要用 APNs，server 要加一种推送目标和 APNs 的凭据；做不做未定
- 在通知里审批：iOS 没有「锁屏上整条不出现」的办法，锁屏上显不显示内容由系统的预览设置决定（[scope.md](scope.md) 第 4 节）；要做得先决定接不接受
- `ios/` 的改动现在不算产品变化，不触发发版，CI 也不构建它（没有可分发的产物，GitHub 的流水线里也没有 macOS）；有了分发渠道后再定
- SwiftTerm 固定在 1.11.2，升级要另装 Metal Toolchain 或跳过插件校验（[ios-client · 终端](ios-client.md#终端)）
- 终端仿真器的应答 iOS 不发回电脑，网页和 Android 会发；三端要不要统一未定
- Codex 0.162.0 上切换审批模式超时（`timed out waiting for Codex to confirm the permissions`）：iOS 发的指令和其他端相同，手动在终端里切是成功的，问题在 daemon 等确认的那一步。2026-10-16 在 Codex 0.163.0 上找到一个原因并修复：选的正是当前模式时 Codex 不再输出确认句，daemon 现在按菜单里的 `(current)` 标记确认（[codex-notes](codex-notes.md)）；iOS 当时是否就是这种情况没有复现，下次在 iOS 上切换审批模式时确认后删掉这条
- 真机上要看的：手势（下拉收键盘、长按菜单、捏合和下滑关闭大图、边缘返回）、中文输入法在终端里、硬件键盘、旋转、VoiceOver、iPad

**Codex 待实测**

- `auto_review` 直接拒绝时，模型是否会在对话里请求批准（目前没复现出来）
- 模型提问：多个问题时按编号是否逐题前进；`None of the above` 加备注怎么按；非 Plan 模式下模型会不会用这两个工具
- `[notice]` 下除 `hide_rate_limit_model_nudge` 以外的几个开关是否有效

**Claude Code 待实测**

- `PermissionRequest` hook 能否直接返回「以后不再问」的规则（`updatedPermissions`）。能的话，永久授权就能可靠绑定到具体请求，[architecture §7](architecture.md#7-审批) 里「客户端只允许单次审批」的限制可以重新讨论
- auto 模式下被分类器拦下的请求会不会弹权限框、触发 `PermissionRequest`（分类器放行的不触发，已实测；拦下的情况没能复现）
- 以 bypass 启动时的风险确认弹窗（本机设置跳过了它）
- API 出错时一轮怎么结束：transcript 里有没有 `turn_duration` 或其他结束记录；没有的话会一直显示运行中
- AskUserQuestion 的选择框里按 Esc、选 `Type something.` 和 `Chat about this` 的结果
- 2.1.293 忽略项目设置里的 bypass 默认值（[notes §5](claude-code-notes.md#5-权限模式)），daemon 读出的默认模式（[architecture §7](architecture.md#7-审批)）这时仍报「完全放行」。被忽略后是退回用户级的 `defaultMode` 还是直接 manual、托管设置里的算不算，都没测；测清后再改读法
- Plan 模式里会话的模型会被临时换掉（回复用 sonnet），这时 Shift+Tab 的循环按哪个模型算（Haiku 4.5 的会话在 Plan 模式下有没有 auto）没测

**Antigravity 待实测**

- 本地 brain / 日志里是否记录每次模型请求的输入、缓存读写、输出与推理 token 以及起止和首字时间戳，供 daemon 被动统计模型用量、缓存命中率与输出速度（当前 statusline 仅见会话累计 `context_window`，未拆分单次请求与缓存读写/时间戳；采集器已按 [architecture §22](architecture.md#22-模型用量与输出速度) 标为 `UNAVAILABLE`）

**Android 待验证**

- 平台 JCA 能否导入导出原始 32 字节的 X25519、Ed25519 密钥（现在一直用 Bouncy Castle）

## 已完成的里程碑

每个阶段做了什么以代码和 git 历史为准，这里只留一行。

| 阶段 | 内容 | 完成 |
|---|---|---|
| P0 本地打通 | 一个 `remote-agent` 二进制在 tmux 里托管 Codex：注入输入、解析 rollout、处理审批 hook，用本地命令模拟手机 | tag `p0` |
| P1 端到端打通 | 协议、server、端到端加密和最简单的网页：看消息、发消息、审批 | tag `p1`，2026-09-29 |
| P2 可以日常使用 | 终端视图、切换模型和压缩、按项目分组、推送、配对、网页部署到 Cloudflare Pages | 2026-09-29 |
| A Android 原生 App | 纯 Kotlin 的原生客户端：原生终端、富通知、在通知里审批 | 2026-09-29 在模拟器上验收，真机未验 |
| C 接入 Claude Code | daemon 抽出每个 CLI 的接口，Claude Code 和 Codex 同等支持 | 2026-09-29 |
| W 网页改版 | 网页按 v1 界面稿重做，手机和宽屏 | 2026-09-29 |
| 客户端 v2 | 统一输入区、steer 和 queue、项目设置、设备目录和来源、账户额度、会话里的图片 | 2026-09-30 起陆续完成，之后的界面改动随产品版本发布 |
| 定时任务 | daemon 调度、本地 CLI/MCP、加密机器指令及网页/Android/iOS 客户端 | 2026-10-24 三端整合；验收范围见当前状态 |
| 接入 Antigravity | daemon 与三端多 CLI 界面整合，网页直接操作真实 agy 通过 | 2026-11-04；剩余验证见当前状态 |
| 设置页与电脑页重设计 | `client-v64` 信息架构收敛（设置 4 组+退出卡、纯客户端/通知/存储/用量二级页、电脑页 4 模块+CLI/直连弹层），`clientcore` 投影与 Web/Android/iOS 三端落地 | 2026-11-19，见[验收记录](archive/acceptance-notes-through-2026-11.md#设置页与电脑页重设计2026-11-19) |

网页少见的未知审批结果重试仍有限制：如果原提示已从电脑的新鲜快照消失，重试会显示不可操作，不能重新取得缓存答案；不会重新发起该操作。后续补齐与原请求绑定的缓存结果查询。
