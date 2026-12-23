# 当前状态和计划

本文写现在做到哪了、接下来做什么、哪些问题还没定。做过哪些验收、用的什么版本和环境，见 [acceptance-notes.md](acceptance-notes.md)；怎么做和为什么，见 [architecture.md](architecture.md)；做不做，见 [scope.md](scope.md)。

状态分四级，含义见 [acceptance-notes §1](acceptance-notes.md#1-验证等级)：自动测试、演示页或示例数据、真实 CLI、真机。「已实现」只表示已有代码，不表示后面几级都通过；未合入 `main` 或未发布的功能另行标明。

## 当前状态

MVP（[scope.md](scope.md) 里「做」的全部内容）已经完成，四端都已发布并在日常使用。协议现为 `RelayVersion` 18、`PeerVersion` 19（v0.119.0 起），升级规则见 [architecture §4](architecture.md#4-协议设计要点)。

**真机和多环境的验收不单独排期**，由用户日常使用覆盖，出了问题再查；没有逐项走过的流程仍列在「待确认」，不因此算作通过。为此客户端在本机记录连接质量汇总（直连成功率与候选、中继断开与恢复、审批往返、回前台与换网恢复，14 天），用户反馈问题时从连接检测页复制摘要即可复盘，口径见 [transport §6](transport.md#6-stun-与诊断)。

| 部分 | 状态和证据 | 还缺什么 |
|---|---|---|
| Codex | 全部操作可用，真实 CLI 走过（[记录](archive/acceptance-notes-through-2026-11.md#2-本地和端到端p0-到-p2)）；0.166.0 通过 `remote-agent doctor` | 「待确认 › Codex 待实测」 |
| Claude Code | 和 Codex 同等的全部操作，另有账户额度；2.1.354 通过 `doctor`，端到端见[记录](acceptance-notes.md#适配-claude-code-21354-的端到端验收2026-12-22) | 「待确认 › Claude Code 待实测」 |
| Antigravity | 三端多 CLI 界面和 daemon 已整合（[architecture §19](architecture.md#19-接入-antigravity)），1.6.3 通过 `doctor` | 源会话退出后的 MCP 定时派发、API 计费来源、`send_file` 的自然发现和远程审批 |
| CLI 升级 | daemon 自动检查没验证过的版本，失败时首页提醒（[architecture §14](architecture-cli-usage.md)） | 检查覆盖不到的功能：图片、压缩、分叉、恢复、审批 |
| server 和端到端加密 | 登记、密文存储转发、配对、推送、图片配额、多账户；抗量子 v4 安全状态（[设计](post-quantum-draft.md)、[验收](acceptance-notes.md#抗量子能力版v3-账户原地升级到-v4-的隔离端到端验收2026-12-20)） | 多账户由别人走一遍「试用」；恢复完成与管理权交接的端到端；Go 标准库公开 `crypto/mldsa` 后替换 `circl` 子包，并重新评估被攻破成员设备的边界 |
| 网页、Android、iOS | 界面稿 [client-v68](design/client-v68.html) 的画面；最近一次三端验收见[记录](acceptance-notes.md#新配色审批卡与宽屏表面的界面验收2026-12-22) | iOS 没有系统推送和在通知里审批（[ios-client](ios-client.md#还不能做的)）；下面两组「小缺口」 |
| 会话历史 | 三端共同规则、E2EE 历史快照与向上分页（[契约](architecture-daemon-schedules.md#客户端状态推导的共同规则)） | 真实长会话下的快照恢复、向上分页和断线补齐 |
| 文件和图片 | 从客户端发图、文件和相册视频，Agent 用 `send_file` 交付文件（[session-files](session-files.md)、[session-images](session-images.md)） | 「待确认 › 文件附件」「Agent 发文件」 |
| 定时任务 | daemon 调度、CLI/MCP 和三端界面（[architecture §18](architecture.md#18-定时任务)） | 「待确认 › 定时任务」 |
| 电脑状态与磁盘保护 | 采样、磁盘保护和三端界面（[architecture §21](architecture.md#21-电脑状态与磁盘保护)） | 磁盘提醒的 iOS 系统通知；Linux 与多台电脑的真实使用 |
| 传输与直连 | 中继恢复、直连、指令和终端双路热备都已发布，默认自动 | 见[直连实施与验收](#直连实施与验收) |
| daemon 更新 | 手动和定时更新、失败回滚（[记录](archive/acceptance-notes-through-2026-11.md#daemon-更新)） | Linux user timer 的实际触发 |

## 下一步

按顺序做：

1. **推送送达**。2026-10-02 起 Android 只检查、不请求通知权限，Android 13 及以上默认收不到推送。改为打开 App 时请求一次，并让 `notify_user` 在没有设备登记推送时告诉 agent。验收标准：用户的手机更新后中继上有它的 FCM 登记，一次审批和一次 `notify_user` 都在手机上弹出
2. **CLI 升级自动检查**，规则见 [architecture §14](architecture-cli-usage.md)。验收标准：下一次真实升级后 daemon 自己跑完检查，结果和手动 `doctor` 一致
3. **偶发失败的测试**。余项：iOS 给「drain 时正在执行的操作被提升」补测试，`PriorityEscalatingSerialQueue.drain()` 的 DEBUG/Release 两份加锁代码合一；Go `TestLateProbePreservesEstablishedRealPionSession`、Android `DirectTransportTest`、iOS `DirectEngineBehaviorTests` 在负载高时的偶发超时。验收标准：找到依赖真实时间的等待并改为按事件或可控时钟推进，在并行负载下连跑 20 次不失败
4. **清理被登录 shell 取代的机制**。客户端开的会话由登录 shell 现算环境（[architecture §6](architecture.md#6-接入-codex)），`agent.env`、`daemon.sh install` 写进服务的 `PATH`、用户自己的 `~/.local/shims` 包装脚本都是在那之前补环境用的。确认从手机新开的会话能直接用到新装的命令和升级过的 CLI 后，删掉 daemon 读 `agent.env` 和 install 写 `PATH` 的逻辑，并同步 README 和 architecture §6
5. **共享核心迁移的遗留**（迁移本身已于 2026-12-04 收尾，不再开新批次；体积上限见 [architecture · 体积与性能预算](architecture.md#体积与性能预算)），碰到相关改动时一起做：
   - 测试：屏幕金样全部从 `seedDemoWorld` 起步，不覆盖真实中继路径，`sync_reconnect_catchup` 名不副实；网页还有二十多个测试文件依赖 `web/src/dev/demo.ts` 假中继；直连大文件吞吐测量与 Android 加解密基准需按生产路径补回；iOS 集成测试的机器节点以客户端核心启动，核心若要求自身必须是 Client 需改用 Go 夹具；`TerminalView` 不带 header 的兜底只剩测试在用
   - 行为：退出前检查的「管理端/未完成操作」应取存储与内存的并集；Android 判断可重试的引导失败借用了 `canReset`，应改为视图模型里明确的标志；补发的安全状态 effect 没有经过文案装饰；推送独立退订仍由壳自己拼请求；中继断开时聊天底部卡片把原因说成电脑合盖睡眠或 daemon 没在运行；桌面网页断线时首页主区域一直是「读取中」骨架；iOS 会话页压入其他页时 `onDisappear` 会停掉新建会话翻页；最后一步提问答完后若 CLI 实际没接受，界面停在「已回答」没有退路
   - 结构：草稿和目录选择按 key 区分（宽屏双栏和多弹层会串状态）；壳里按显示文字做逻辑的地方改成结构化字段

### 直连实施与验收

第 0a 到第 3 期（结果契约、只有 RelayPath 的重构、中继活性与换网、只读与分块、指令双路热备、终端双路热备）已全部合入并发布，设计、预算和理由由 [transport.md](transport.md) 维护，过程和测量见[验收归档](archive/acceptance-notes-through-2026-11.md)。剩下第 4 期：代表性两机、运营商与双栈、多客户端/多 daemon，以及 30 分钟资源与生命周期测试，在真实设备和网络上复验下列门槛，失败样本如实报告，较差用途留在中继；未证明收益前不引入原生 QUIC。

以下门槛后续相关改动继续回归：

- **首条与隔离（0b 验纯 relay 开销；第 1 期起验其余全部）**：UDP 全丢、候选洪泛、信令限流下，对照纯 relay 首条 p95 增量 <5 ms；两个真实端点同机/千兆 LAN 连续至少 64 MiB 文件目标 ≥20 MB/s，同时每 20 ms 小包的交互 p95 增量 <10 ms。不能用纯传输原型或 M1 CPU 充作手机产品指标。
- **选路（第 1 期验只读/bulk，第 2 期加指令，第 3 期加终端）**：按 [升级与热备](transport.md#升级与热备) 的就绪即优先、退回条件与退回后等待核验；150 ms relay、10–40 ms direct 下报告真实交互 p95、bulk 吞吐、直连收益及退路耗时，而非仅 RTT；另测直连比中继慢的情形能按规则退回且不振荡。
- **恢复（0c 验 relay，第 1 期加 direct/bulk，第 2 期加指令，第 3 期加终端）**：按 [恢复目标](transport.md#可测的恢复承诺) 分别记录单路故障的最大连续应用间隔和双路换网的 relay/direct 可用时间。无 hint 单独计发现时间；限流风暴、超 RTT、超 replay 的不达标情况单列。0c 在恢复预算内保持原 ID 的在途操作，试探不清掉健康独立终端的画面、不重打未知按键；真实终端腿丢失沿用新流+快照。第 3 期再验有界输入缓存与旧流续接，不能绕过 fail-stop。bulk 另测软期限与持久 offset。
- **安全与资源（0a 验结果/持久预算，第 1 期验信令/撤销/池，第 2/3 期加对应负载，第 4 期验真机 30 分钟）**：按 [安全绑定](transport.md#5-协议与安全绑定) 测重放窗口边界/重启、信令与 SDP fuzz、仅收输出撤销、Install/Touch 和租约关闭时间、机器策略远程关闭及重启保持；多客户端/多 daemon 达资源上限及 30 分钟传输内存不持续增长。中继扣留撤销的租约边界不得伪装成短时撤销保证。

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

- **接受记录完整性**：本期仅逐条校验和与时间水位，不能检测整行删除或整库回滚；全表 manifest/额外完整性证明另行实现和验证，边界见 [transport](transport.md#接受记录保留与时序)。

1. **目标的实测校准与移动预算**：恢复、撤销、心跳/重连、选路滞后、信令/peer/执行池、ACK/replay、精简记录 16 MiB 和 30 秒输入缓存都按 [transport.md](transport.md) 的初始值实现。尚未证明真机上能同时满足，特别是高延时中继热备时单路故障「至多增加一个包间隔」、双路换网恢复、3% 丢包误试探及有限输入窗口。若物理时延使目标不可达，由负责人决定接受分网络目标还是限制启用条件，不能放宽口径
2. **STUN 容量**：独立受限服务已上线（UDP 3478，仅 IPv4），容量、防放大/限流与监测参数未定。官方中继的轻量服务器不支持 IPv6，换机时选支持 IPv6 的机型；在那之前桌面浏览器连家里电脑的 IPv6 靠电脑侧防火墙放行 daemon 的固定直连端口（[transport](transport.md#2-路径与资源隔离)）
3. **真实 NAT/运营商/IPv6 成功率与两机 LAN**：未测代表性网络对、公司 UDP 策略、双栈、真实两机局域网；2026-10 NAT 采样不能推导百分比
4. **审批尾延迟**：Android 客户端热路径停顿已修，待在 iMac 上复跑 `ApprovalLatencyE2ETest` 按实测收紧 p99 上限（临时上限 350 ms，见[测量记录](archive/acceptance-notes-through-2026-11.md#transport-1d-approval-2026-11-16)），并补网页与 iOS 的同条件数字
5. **Safari/iOS PWA、原生后台与锁屏**：未测消息上限、真实网卡变化、锁屏/挂起/进程回收、Doze、前台安全同步及恢复；后台不承诺实时交付，不增加伪音频/VoIP 保活
6. **长时间能耗与内存**：未测真实手机 30 分钟上传/下载加交互、稳定空闲、后台/锁屏的电量/CPU/内存/温度与持续 ICE 重试；M1 双端合计 CPU/RSS 不能充作手机预算
7. **发布包复核**：16 KiB 页真机、WebRTC 依赖的完整 notices 与供应链复核没有记录
8. **直连审查的余项**：冻结的 1a 候选向量仍按旧分批规则（测试夹具用兼容开关）；Android libwebrtc 无「候选结束」接口，失败轮次靠核心超时兜底

**需要用户手机配合的测量步骤**（没排期，要数字时照这个做）：

1. 待前述阶段可运行后，建立自控、可公网访问的隔离 relay/STUN，独立 `RA_DEV_DIR`、临时账户、临时 daemon/tmux 和真实 CLI；手机用测试账户或独立开发包，不用日常会话。记录 App/浏览器/库/协议版本及匿名网络标签，不记录地址/SDP/密钥/内容。
2. 两种家宽、移动/联通/电信 SIM 各至少两个地点/时段；获准的公司测试网分别允许/禁止 UDP。每对网络分别 IPv4、IPv6、默认双栈，确认所选 candidate 的 family 和端到端可达性，不由 5G/IPv6 标志猜测。
3. 每网络对至少 30 次冷启动，记 3 秒/10 秒内直连 k/n、Wilson 区间、首条 relay 延迟、升级耗时、candidate type/family 与失败类别；同 NAT 重复次数不算独立运营商样本。加两机千兆 LAN 基线，Safari、iOS PWA、Android/iOS 原生分别记录。
4. 双向各至少 100 MiB，同时 20 ms 间隔小包并在真实 CLI 输入/审批/观察输出；切 Wi-Fi↔蜂窝、同接口 Wi-Fi/DHCP、电脑换网、UDP blackhole/恢复，校验最终哈希、连续输出、实际输入次数、request ID 与 unknown。对照关闭直连同流程，分别记直接 UI 操作和调试触发。
5. 前后台、锁屏 30 秒/5 分钟、解锁、系统回收后恢复；核实原画面/焦点、租约刷新、在途结果、文件 offset 和终端 replay/快照；两路都断开时不能误报送达。再做 ≥30 分钟有/无直连的能耗/内存/温度对照，只保留本机有界聚合数据。
6. 结果写入验收文档，未测网络继续保留未验证标记；完成后清理临时账户、环境和数据，手机测试状态也清除。

**文件附件**

- 会话用过的文件在会话结束前不可回收，可能填满默认 1 GiB 附件配额；目前接受这一限制，之后要不要增加显式管理和容量策略未定（[设计](session-files.md#保留配额与恢复)）。

- 尚未实测：网页真实系统选择器与移动拖放；三端从相册选视频发给真实 CLI；Android / iOS 真机及云文档提供器的下载、授权跨重启；六个 100 MiB 文件的浏览器和设备内存峰值；混合图片／文件及图片按文件发送的完整真实链路；传输中断网、进程回收、跨真实 daemon 重启恢复和两台真实机器切换。各端既有覆盖与限制见 [网页](archive/acceptance-notes-through-2026-11.md#文件附件phase-a2026-10-28)、[Android](archive/acceptance-notes-through-2026-11.md#文件附件android-phase-b2026-10-28)、[iOS](archive/acceptance-notes-through-2026-11.md#文件附件iosphase-b2026-10-28) 验收；自动测试不能代替这些流程。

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

- 聊天滚动卡死：根因是 `LazyVStack` 在一次布局里反复改写屏幕外行的高度，v0.56.3 起改用 `UICollectionView`（[ios-client](ios-client.md)）；是否彻底解决由日常使用确认，再次发生时取[本机卡顿报告](development.md#ios-卡顿诊断)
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
