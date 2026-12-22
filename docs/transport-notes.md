# 传输与网络切换实测

本文保存 2026-11-12 可行性验证中支持传输设计的观察、证据边界与复现入口，不定义产品选路策略或验收承诺；设计见 [transport.md](transport.md)，实施与待实测事项见 [plan.md](plan.md#传输模块与直连)。本次为原型和既有中继基线，不是 DirectPath 产品验收。

## 证据与复现口径

测量日期为 2026-11-12（America/Los_Angeles，原始数据为次日 UTC）。产品基线提交 `f8518f4f9944de01b596f8fb695065f9ce0b2c3f`、协议 12；设计任务 checkout 的协议为 13，不能把旧基线当作当前性能复验。环境为 macOS arm64、M1 Pro 10 核/16 GiB、Go 1.26.11、HeadlessChrome 157.0.0.0；Pion WebRTC v4.2.26 / SCTP v1.12.0、quic-go v0.65.0。MB/s 为十进制，MiB 为二进制。

证据来源是负责人提供的 `spike-report.md`（A–H 及「网络切换」）及配套 `data/`：`validation.json`、`network-validation.json`、各 JSONL 和库检查元数据。原型仅在本地 `wt/p2p-spike`，提交 `f871936515abd0db62d633f0671b28c721f90a8d` 和补测 `c3b85279f3db3bbfe75c41bd80ba939404d1e3ee`；原始材料未随本文入库，也没有可公开下载的归档。本文保留文件名和汇总便于核对，不链接本机绝对路径；没有这些本地对象/材料的 checkout 无法直接复跑。

有原型提交时，在独立 checkout 读取 `spike/p2p/README.md`；`run-suite.py` 跑回环/整形，`run-browser.py` 跑 Chrome，`run-network.py` 跑黑洞/迁移/隔离，`run-chrome-migration.py` 跑显式 ICE restart，`run-relay-network.py` 跑旧中继故障。入口自建临时账户、独立数据库/状态、tmux socket 与浏览器 profile；构建当前 checkout 的 server/daemon，不用日常会话，结束清理。suite 的结果目录由操作者提供，端口自动分配。

“实测”指上述数据，“源码结论”指指定基线的代码审计，“推断”不算测量。回环一般三次、每向 64 MiB，表中值为各次统计量中位数；整形每组合一次、每向 3 MiB。整形用包级固定延时和独立随机丢包，没有物理限带宽、突发丢包或真实运营商路径；中继 TCP 是用户态栈，Pion 用 vnet，QUIC 用真实 UDP 整形，拓扑不同，不能据此宣布生产协议性能胜负。

## 1. 既有中继与网络失效

**实测（协议 12 基线）**：本地 HTTP/WS、保留产品端到端加密，真实 server/daemon/tmux；终端执行 raw PTY 的 `/bin/cat`，不是 AI 模型回合或屏幕渲染。只读 GetSettings 的 p50/p95 为 0.856/1.139 ms，终端标记回显为 0.756/1.194 ms；768 KiB 块上传（含签名、加密和 fsync，不含 Begin/Complete）为 26.66 MB/s。现有 `GetImage` 的 237.09 MB/s 是预置 server 密文对象验证解密，不是 daemon 文件下载（`relay-{1,2,3}.jsonl`）。

网络故障使用真实旧网页 Remote 状态机和真实加密 Forward；浏览器 provisioning、token、安全/历史同步有 stub，不是完整 React UI 手工验收。代理仅让旧 TCP 流 RST/黑洞，新连接始终可用；黑洞代理继续本地 ACK，用于隔离应用 watchdog，不是真实手机 TCP 行为。每场景一次：

| 故障 | 察觉 / 主流 Ready | 在途 Forward | 同 ID 重试 |
|---|---|---|---|
| RST，无网络 hint | 约 0 / 1.18 秒 | 立即 unknown | 取得认证结果 |
| 黑洞，显式网络 hint | 约 0 / 11 ms | 约 45 秒后 unknown | 取得认证结果 |
| 黑洞，无 hint | 约 60 / 61.2 秒 | 约 45 秒后 unknown | 取得认证结果 |

Forward 用已执行的 RenameSession 截断回复，结果验证的是未知与缓存重试，不证明操作被取消。新 HTTP 调用约 2 ms 可用不表示旧主 WS/终端已恢复（`net-relay-*.jsonl`、`net-relay-browser-*.json`）。

**源码结论（同基线，原生端未经真机测量）**：网页无 `navigator.connection.change` 监听，静默 watchdog 60 秒，独立 Forward HTTP 约 45 秒不被主连接换代加速；Android 有默认网络 available/lost 回调、20 秒 ping 和 45 秒 API readTimeout，但终端不是可迁移逻辑流；iOS 只比较 available 与接口名，同接口换 Wi-Fi/DHCP 不触发重连，20 秒一次 ping 且等下一次检查前次 pong，静默故障可能等 20–40 秒；daemon 每 25 秒 ping、等 20 秒，没有本机接口变化订阅。这些都是恢复设计要处理的缺陷，不是既有恢复保证。

## 2. 吞吐与排队

**实测（上述库版本）**：纯传输不含产品鉴权、压缩、磁盘或 UI，不能按与产品上传的比值承诺加速倍数。

| 同机回环，默认 16 KiB 片 | 上传 / 取回 MB/s | 说明 |
|---|---|---|
| Pion Go↔Go | 68.38 / 61.90 | 双端合计平均约 4.14 核，RSS 高水位 57.57 MB |
| Chrome↔Go | 54.99 / 45.20 | 六次 setup 170–346 ms；实测 `maxMessageSize` 为 262,144 B |
| quic-go Go↔Go | 163.36 / 126.06 | 双端合计约 3.74 核，RSS 35.90 MB；假定 UDP 已可达，不含打洞 |

| 整形 RTT / 每向独立丢包 | Pion 上传 / 取回 MB/s | QUIC 上传 / 取回 MB/s | Pion / QUIC 1 KiB 回显 p95 ms |
|---|---|---|---|
| 40 ms / 1% | 0.302 / 0.340 | 1.881 / 0.529 | 44.329 / 46.413 |
| 40 ms / 3% | 0.162 / 0.191 | 0.331 / 0.283 | 212.584 / 44.118 |
| 150 ms / 1% | 0.079 / 0.094 | 0.324 / 0.136 | 153.544 / 153.628 |
| 150 ms / 3% | 0.046 / 0.051 | 0.099 / 0.086 | 1197.274 / 159.215 |

数据为 `dc-*`、`quic-*`、`browser-*`。1 KiB 为 stop-and-wait 回显，不是连续终端或键盘到屏幕延迟。两机 LAN/WAN 未测；150 ms 中继、10–40 ms 直连可少等 110–140 ms 只是条件估算。

**实测**：同 SCTP association 内另开 DataChannel，bulk 时控制 p95 约 11–15 ms，空载约 0.16–0.27 ms（`mixed-*.jsonl`）；更大的缓冲、zero checksum 没有明确回环收益。单分 DataChannel 不等于队列/拥塞隔离。16 KiB 分片的机制依据见 [RFC 8831 §6.6](https://www.rfc-editor.org/rfc/rfc8831#section-6.6)；较大消息与上限须按协商能力处理。

## 3. 网络切换与热备

**实测（Pion/vnet）**：6 MiB 文件与 20 ms 间隔小包，direct 黑洞后经预连接 OS TCP 备用续传；备用只有固定延时、无丢包，未接产品 server/终端/设备身份门。共享逻辑序号与 ACK 的原型校验了完整文件哈希和小包数量/连续性，不等于产品已接入。

- 默认 ICE 实际约 6.9 秒才切换。共享 association 在 3% 丢包的健康 30 秒窗口中，多个 100–1000 ms 应用期限发生误切；不能把更短的 probe deadline 当链路死亡证明。
- bulk 独立 PeerConnection 后，40/150 ms RTT × 250/500 ms 期限各 30 秒，合计 120 秒未观察误切。250 ms 配置的六次切断约 200–235 ms 检测，文件/流校验通过；500 ms 隔离配置只测健康窗口，没有断路恢复时延。250 ms 是所测窗口通过的最短值，未穷举更短值，不是长期零误判率（`net-isolated-*`）。
- 同逻辑序号的小包从一开始热备双发，在 direct 3% 丢包、40/150 ms RTT 条件下，最大应用间隔的三次中位数为 34.3/30.0 ms，所有运行范围为 27.8–43.4 ms，哈希及流序号/数量均通过（`net-mirror-*`）。这证明受控前台热备能绕开故障判断等待，不证明两路同时断开仍可即时工作。
- Pion 虚拟 IPv4 变化后显式 ICE restart，同一 PC/DC 的新业务回显中位数约 205/389/509 ms（模型 RTT 0/40/150 ms）；不是物理换网。Chrome 黑洞远端 ICE socket 后，被动 8 秒的三次运行均无自主 SDP 协商；显式 restart 的 SDP 完成不等于业务已恢复。同一个 DC 连续序号校验通过，不证明手机本地 NIC 变化行为（`net-pion-migrate-*`、`net-chrome-migrate-*`）。

**源码结论**：旧终端计数器每次开流从 0 初始化、发送前自增，首帧为 1；拒绝 `seq <= last`，只检查严格递增而非连续；两路直接广播会关流，跳号可能静默漏输出。旧 endpoint 在已开始未完成时返回 unknown，不自带跨路结果等待；每连接各建 endpoint 会破坏共享至多一次接受。只读命令绕过持久去重，不能用 ping 证明副作用至多执行一次。现有接受日志 8,192 条/16 MiB、relay 8 个执行槽；上传须按 durable 偏移推进，原型八块在途窗口不能原样移植。

## 4. NAT、移动库与验证边界

**2026-10 采样事实**：一类 IPv4 UDP 路径为端点无关映射、地址和端口依赖过滤；另一类同 socket 访问同 server 不同端口时公网映射端口变化，符合端点相关映射，过滤类型未定。仅代表采样路径，不能推导全国/运营商成功率、全部 CGNAT 或 TCP 行为。映射与过滤机制见 [RFC 4787](https://www.rfc-editor.org/rfc/rfc4787.html)、[ICE RFC 8445](https://www.rfc-editor.org/rfc/rfc8445.html)。

**推断**：同一可达 LAN 或双方全球 IPv6 可达时机会较大；对称映射不等于必定失败，也不能从 CGNAT 名称判断结果。双方严格端点相关映射、多重 NAT 或禁止 UDP 时更依赖中继；有 IPv6 地址不等于端到端可达。loopback ICE 不增加真实 NAT 成功率证据。

**依赖归档检查（2026-11-12，不是 App 运行）**：Android `io.github.webrtc-sdk:android:150.7871.04` 标准 AAR 49.07 MB，四 ABI 的 `.so` 合计 48.00 MB，arm64 12.27 MB；当前通用 APK 暂估增量 49–51 MB，arm64 包 13–14 MB，stripped 版本接入及压缩方式未验。iOS `stasel/WebRTC 157.0.0` 的真机 arm64 二进制 12.59 MB，ZIP 成员 5.82 MB，安装/下载暂估 +13–16/+6–9 MB。均为依赖成员推算，不能当实际 APK/IPA/App Store 结果；渠道是社区分发，不声称 Google 官方维护保证（`library-evidence.json`）。

**平台资料推断，未经手机实测**：Android 后台调度/Doze 与 iOS 挂起不能由 DataChannel 保活保证；NWPathMonitor/Android NetworkMonitor 不会替应用恢复业务。资料见 [Android 网络状态](https://developer.android.com/develop/connectivity/network-ops/reading-network-state)、[Doze](https://developer.android.com/training/monitoring-device-state/doze-standby)、[Apple data-only WebRTC 后台答复](https://developer.apple.com/forums/thread/799259)、[NWPathMonitor](https://developer.apple.com/documentation/network/nwpathmonitor)。本次没有操作真机、真实 Wi-Fi/蜂窝、Safari/PWA，也没有原生 SDK 运行、商店归档、30 分钟耗电/内存或生产身份绑定验证；这些项目统一列入 [待确认](plan.md#传输模块与直连)。

## 5. 设计前源码基线的核对

本节是协议 13 的历史审计快照，不描述当前分支的所有权、结果定案或安全同步实现；当前规则见 [architecture §10](architecture.md#10-报文同步和指令)，本地验收范围见[验收记录](archive/acceptance-notes-through-2026-11.md#传输-0a-前三步本地实现2026-11-13)。

**源码证据，未运行行为测试（2026-11-12，复核提交 `d38905f4`、协议 13；相对 `3dd329d5` 仅文档变化）**：本次只核对代码，不将旧原型数据当新基线复验。

- `internal/daemon/rpc.go:rpcErr` 将 context 错误映射成 canceled/deadline_exceeded；`internal/relay/handle.go:handleCall/execute` 把它装进 CommandResult，回调 marshal 返回 nil error；`internal/deviceauth/endpoint.go:Accept/finishAccepted` 因此可能记录 Done。代码足以支持取消被当最终答复的风险；是否已发生重复副作用及各后端取消行为未经本任务测试，由独立正确性任务验证。
- 同 ID in-progress 的 `lookupAccepted` 返回 ErrUnknown，`securitySession.accept` 把它和未知 epoch 一起触发同步；`hub.forward` 把 ForwardReply.Error 统一映射 Aborted。Android/iOS 的网络重试集合包含 Aborted，网页网络集合没有；网页 `uncertain()` 又承认 aborted，不能把“没有自动网络重试”写成“网页所有调用都会当确定失败”。
- `finishAccepted` 结果超限保留 in-progress；其他新准入触发的到期剪枝可删除尚在运行的条目，此后完成返回 ErrInvalid。不是无限保存 unknown：过期后缺少记录的原请求不能再获准执行，但也没有过去未执行的证据。
- `session()` 打开安全 endpoint，其 defer 等 workers/terminals 再关闭；执行和终端挂在 conn 上。四端终端重复序号会关流，但只检查递增，未保证连续（跳过缺口仍能被接受）。计数器初始化为 0，发送前自增，首帧为 1。终端 Input 按 256 字节送 tmux，`TermStream.command` 单次期限 5 秒，超时/管道写失败会 end 流，不能推导整帧原子性。普通 tmux 命令错误返回给 Input；`readTerminal` 对 Input/Resize/History 回调错误只记日志并继续读，只有成功才推进 last。不能把普通命令失败、超时、History 容量拒绝都写成同一种关流行为。
- `ParseHeader → Header.validate` 已检查 Purpose/kind、ID 格式、请求 ID 最短 16 字节；`codec.validID` 已限最长 128 字节。`Header.Scope` 也已核对角色与目标 Machine 成员。缺的是本机 Machine 等值及特定流 Session/Request/绑定 Sender 的上下文检查，不是所有范围检查都在 Accept 外。共享入口要保留这些已有检查并补齐上下文。
- `shared/devicesec/codec.go` 的 MaxClockSkew 是 **5 分钟**；Accept 允许的最大未来截止时间是 **10 分钟**，二者不是同一参数。接受日志开销为 key 长度 + 结果长度 + 128 字节；16 MiB 不全是结果空间。
- agent 发文件任务分支 `wt/send-file`（核对提交 `7766a145`）已有 `Command_GetSharedFileChunk`：`readOnlyCommand` 白名单、relay handler 和共享副本设计。它不缓存块结果；“约 21 块填满日志”只适用于错误地将下载接成普通持久指令的假设，不能当成该分支的实际瓶颈。当前设计 checkout 没有该接口，不能说产品已经具备。
- 上传 `uploads.put` 在 RECEIVING 状态核对归属、重叠字节并 fsync 后保存进度；完成后的晚到块在范围内直接回状态，不重新比较每个字节。因此“所有重叠重复都比较”过宽；已完成对象的最终哈希及不再写入仍保护内容。Put 仍持全局锁，fsync 对交互公平性的影响未测。
- `CommandResult`（`proto/remoteagent/v1/remote.proto`）只有 error_code/error_message 与结果 oneof，`ForwardReply` 只有 result/error；两者都没有显式结果类别。`rpcErr` 默认 unknown；网页 `uncertain()` 接受字符串 unknown/aborted，Android/iOS 只将 unknown_outcome 或来自 daemon 的 aborted 识别为 unknown。`schedule.go` 的 expected revision、`files.go` 的 generation/文件身份冲突确实使用 aborted；Android `core/Schedules.kt` 单独按该码恢复编辑冲突，不能统一抹成 unknown。
- server `hub.forward` 在找不到电脑或 send 入队失败时返回 Unavailable；`services.Forward` 与 RPC 额度入口也可在转发前拒绝。Android Forward 对 Unavailable 报 unknown，网页按 mayHaveRun 区分，iOS `notSent` 闭包同样保留先前可能执行的状态。这些分支当前没有统一的 attempt 未转发证明。网页仅 `sendMessage` 对 deadline_exceeded 尝试新槽，仍沿用 Send 的 sendId；不能推广为所有指令都会换 ID。
- `accepted` 表及 `acceptedChecksum` 不含载荷 hash，存储 generation 为 3、路径 `security-v3.db`。`Accept` 在截止检查处返回 ErrInvalid，尽管较底层 `startAccepted` 已有 ErrExpired；只改底层映射不能区分“过期缺记录”与“无效信封”。已知结果在 finishAccepted 失败时被丢弃；回调接口只有 bytes/error，不含“不定案”。
- `readForwardCalls` 在读取下一个帧前同步等 `Relay.calls` 的槽，确会形成读循环阻塞；8 槽本身已由 Relay 持有，并非每 conn 另建。只把槽改为 2/4/2 不能解决读取/排队次序。
- server 主 WS 的 `peer.out` 共享 ForwardCall、广播和心跳；`sendFrame` 超预算会 cancel 接收 peer。当前 proto 无定向信令/投递回执，尚不能从“未来信令超额拒绝”推导已有队列能安全复用。
- `securitySyncLoop` 是 60 秒 tick、同步限 15 秒、随后串行 ensurePublished 最长 60 秒；安全 HTTP client 使用 session 登录 token。`pull` 每页最多 8 条并逐页 Install，只有追平 head 才 InstallLease；不能用现有循环声称 21 秒撤销或主 WS 外独立续 token。本次未测各后端 ctx 响应、SDK 原串或最大候选数；信令恢复预算是设计核算而非实测。

上述是 [transport.md](transport.md) 前提与改造位置的依据；新目标和决策仅在那里维护，阶段验收结果仍需另行取得。

## 6. 信令重试与缺口期限的模型验证

**虚拟时钟模型，非 SDK/产品实测（2026-11-14，v0.76.2、协议 15 基线）**：
[可复跑模型](https://github.com/Lewin671/remote-agent/tree/a82a942f4/spike/transport-1a/README.md)（历史提交 `a82a942f4` 中留存）落实负责人裁定：接收缺口从首次乱序帧到达起
固定 2.5 秒、重发不刷新；每方向最多 32 个未确认序号。重试点仍为初发后 500/1500 ms，
总期限仍 10 秒。Signal/Control 为独立假路径，身份与认证有效作为前提。

| 模型场景 | 观察 |
|---|---|
| Offer 前两份丢失、候选 50 ms 先到 | 1500 ms 补齐并按序处理，未退休代次；原 1050 ms 提前换代反例已消除 |
| 候选批 seq=2 前两份丢失、seq=3 先到 | 1550 ms 补齐，候选不越过缺口；每帧只处理一次 |
| ACK 丢失 | 重发同一逻辑帧只重复确认，不重复处理 |
| limited 两次、retry_after 为 800/900 ms | Offer 实际发送点 0/800/1700 ms，仍三份，同序号、同字节 |
| retry_after 超过总期限 | 不越过 10 秒补发；不能宣称建立成功 |
| 每代 Offer 前两份丢失 | 第一代已能补齐，只建一代 |
| Offer 三份全丢 | 零成本立即重开的有利模型中，10 秒内最多开始 4 代、退休 3 代，未处理 SDP；总期限不变 |
| 64 条合成消息、ACK 延迟 600 ms | 未确认窗口峰值 32，等待 ACK 才继续；这不是允许每代 64 个候选批 |

2.5 秒是接收方故障期限，与发送方重试重叠，成功补齐时不额外等待。因此不额外给原算术
1.25 秒节流 +1.5 秒重试 +3 秒 relay +1 秒引导 +3 秒 ICE/DTLS 的 9.75 秒加一次 2.5 秒；
完整引导须同时满足第 8 节的整轮丢失前提，不能把逐消息三份尝试当作无条件恢复上界。
最后重试未在缺口期限内到达、缺口到期后的新代次及超长 retry_after 须另列失败/耗时，
不沿用此成功预算或延长 10 秒。当前只有模型结果，不是四端 SDK 或 16 PC 恢复实测。

## 7. 四端 SDK 原串与独立实验

**SDK 运行与离线向量实测（2026-11-14，v0.76.2/协议 15 工作树；无产品接入）**：
历史提交 `a82a942f4` 中的 `spike/transport-1a` 实验源码单独运行 Pion v4.2.26、Chrome 157.0.8103.52、
Playwright 1.65.1 的 WebKit 27.2（build 2388）、Android `io.github.webrtc-sdk:android:150.7871.04`
和 iOS `stasel/WebRTC 157.0.0`。移动端是独立空壳 App，分别在自建 API 36 arm64 / iOS 27 模拟器运行；
不是主工程、手机或 Safari/iOS PWA 的验收。

每个实现均产生原始 Offer/Answer/Restart，固定 negotiated ID 0/1，业务通道可靠有序、探测通道 maxRetransmits=0，
同 SDK 两端收到测试消息；未创建音视频 track 或配置 STUN/TURN。原串经过实验验证器后直接传入 SDK，
输入未裁剪或重编码。跨 SDK 时浏览器 getter 即使在追加候选前也可能规范化 Pion SDP；应用核对传入参数与验证原串相同，hash 不取 getter。
正常协商未产生额外 DCEP 回调；后续恶意通道、候选负例和跨 SDK 证据见第 9 节。

[共享原串与正负向量](../testdata/transport/sdp/manifest.json)有 15 份 SDK 原串、1 份相同指纹继承正例和 29 份负例，
共 45 项；Go、JavaScript、Java/JVM 与 Swift 验证器消费同一 vectors.tsv。
覆盖 BOM/LF/裸 CR/末尾缺失、NUL、无效 UTF-8、额外音频/application/未知媒体、ice-lite、指纹缺失/算法/长度/冲突/同 scope 重复、
重复 ufrag、尺寸超限，以及 session/媒体级单个、65 个、错误 ufrag、过长/无值候选和 Answer/Restart 的内嵌候选。SDP 在候选收集前取得，只含临时实验凭据与公用占位地址；没有用户身份、私钥或实际网卡候选地址。
这些有限向量不是完整 RFC 语法/fuzz 或密码学认证证明。

候选数（每侧）Pion/Chrome/WebKit 为 1，Android 为 2，iOS 为 4。
Android 第一次独立运行触及 10 秒 SDK 期限，没有足够诊断定位；后续两次消息传递成功；最后一次已修复夹具释放顺序，先注销 DataChannel 回调再释放对象。
iOS 最初空壳未采用 iOS 27 scene 生命周期，启动崩溃；修正夹具后运行成功。这些中间失败不计入成功数，不能用最后一条耗时冒充恢复分位或稳定性保证。

**同构空壳包体对照**：Android arm64 未压缩 JNI、16 KiB ZIP 对齐、相同临时签名，空包 8,585 B，SDK 包 12,505,571 B，
增量 12,496,986 B。它是独立 debug 空壳、未跑 R8 的打包增量，不是产品 release APK 测量或设备安装空间。
iOS 真机 arm64 目标编译成功，但没有运行/安装真机：未签名 App 从 75,643 B 到 12,959,436 B（增量 12,883,793 B），
相同 ZIP 参数的未签名 IPA 从 9,032 B 到 5,957,625 B（增量 5,948,593 B）；不是 App Store thinning/加密后的下载量。

负责人已采纳实验阶段选型为 Pion v4.2.26、浏览器原生、Android 标准 webrtc-sdk 150.7871.04 和 iOS stasel 157.0.0，
均不加入主工程。Android prefixed/stripped、自建 data-only libwebrtc、iOS webrtc-sdk/Specs 是尚未运行的备选，不能按归档大小推荐发布。
Pion LICENSE 为 MIT；Android Maven POM 声明 BSD-3-Clause，分发仓库脚本 LICENSE 为 MIT；iOS XCFramework 附 WebRTC 三条款许可与 PrivacyInfo。
Android arm64 ELF 的三个 PT_LOAD 对齐均为 16 KiB，APK ZIP 对齐检查通过；未在 16 KiB 页设备运行。完整第三方 notices、Android R8、iOS 商店/本地网络权限和供应链签名复核仍属于产品依赖冻结门槛。
来源：[Pion 固定版本](https://github.com/pion/webrtc/releases/tag/v4.2.26)、[Android 分发](https://github.com/webrtc-sdk/android)、
[stasel 固定 Package.swift](https://github.com/stasel/WebRTC/blob/157.0.0/Package.swift)。固定下载 URL、SHA-256 及包体摘要另存实验 manifest；
SPM zip 校验值已与 Package.swift 一致，不把下载 hash 当作独立的发布者签名证明。

## 8. 完整引导链的串行重试下界

**虚拟时钟反例，非 SDK 时延实测**：历史提交 `a82a942f4` 的 `spike/transport-1a/handshake-budget.py`
把原来“双方 challenge 已知”的前提展开，主场景采用 Probe 请求、Challenge 应答的冷引导。Signal/Control 为独立假路径，Control 健康，
确定较小 device ID 的客户端作 Offerer；成员/head/租约有效。relay 恢复用允许的 3 秒，
密码学、传播、调度、SDK 和 ICE/DTLS 全部设为零成本。每条 Probe、Challenge、Offer、Answer、Confirm 各丢前两份，
第三份送达，其他帧不丢；**不是整轮只丢两帧**。

| 最早时刻 | 必须完成的依赖 |
|---|---|
| 3000 ms | relay Ready；Probe 初发 |
| 4500 ms | Probe 第三份到达，接收方才生成相应 Challenge |
| 6000 ms | Challenge 第三份到达，Offerer 取得当前接收方 boot nonce，才能发绑定的 Offer |
| 7500 ms | Offer 第三份到达，Answerer 安装后才能产生 Answer |
| 9000 ms | Answer 第三份到达，Offerer 才知道两个 SDP hash 并能发 Confirm |
| 10500 ms | Offerer Confirm 第三份最早可送达；已越过固定 10000 ms 总期限 |

Answerer 的 Confirm 已允许与 Answer 重试并行；不要求 Confirm 等 ICE，不能再通过重叠它消除 Offerer 的因果依赖。
2.5 秒缺口从首次乱序到达起算，重传不刷新；该模型没有任何 gap 超时或 generation 重开。
8 客户端×2 PC 的初发每方向 120 帧（≤128），未确认窗口峰值 7、乱序缓冲峰值 5，候选每 PC 64 个/4批；
截至 10 秒，客户端方向发送 184 帧、daemon 方向 200 帧，均低于各自 384 帧含重试预算，却是 **0/16 Ready**。
每条关键消息只丢初发的对照与无丢包对照均 16/16 Ready。

模型分别载入五个 SDK/引擎的原串，均复现相同时序；仍是同一个 Python 模型，不冒称五套 SDK 信令状态机。
它只统计原始 payload 字节，不包含当时模型未包含的加密/wire 编码，所以不判 3 MiB 生产帧预算通过。
即使把这些开销免费处理，下界 **3+5×1.5=10.5 秒**仍大于 10 秒。

这证明“每条逻辑信令最多丢两份”不能由只加一次 1.5 秒的算术保证本次 10 秒成功。
r5 复核发现先前的主动 Challenge 变体漏记 Probe，结果实际停在关联检查，原先的 0/16 Ready 不能作为重试/ICE 时序证据。**2026-11-15 已修正并重新测量**：明确假设计时前已经发送、记录并收到一条仍有效的 Probe，daemon 仅从这条 Probe 获得客户端 nonce，Challenge 绑定它的原 hash；客户端仍通过正常 Challenge 才学习 daemon nonce。没有跳过关联检查，也没有把该假设当成冷启动。五组 SDK 原串都得到：无丢包对照 16/16 Ready、6,050 ms；每条关键消息丢两份时，Offer/Answer 各安装 16 个、引导拒绝为 0，16 个 ICE 完成事件排在 10,500 ms，因此在 10 秒截止为 0/16 Ready。该变体才实际支持 `3+3×1.5+max(1.5,3)=10.5 秒` 的乐观下界；它超出整轮最多丢两帧前提，不是实际 SDK 时延或无 Probe 的主动 Challenge 规则。

负责人已裁定成功前提为整轮合计最多丢两帧；上面的逐消息丢两份保留为超出前提的退路场景。每条最多三份、2.5 秒缺口、32 条窗口、10 秒总期限及 128 帧/3 MiB 均保留。超时释放本轮资源，保留防重放依据并按全抖动退避，不能因新网络通知延长本轮或清零退避。


**裁定后的有限事件枚举（2026-11-15，含 r3 冷启动）**：历史提交 `a82a942f4` 的 `spike/transport-1a/round-loss-matrix.py`
从空的对端进程信息开始。Probe 明确标记接收方未知，Challenge 绑定 Probe hash 并传回自身实例/nonce；
这个关联 Challenge 同时确认 Probe，模型不再生成早于身份学习的独立 Probe ACK。
即时 ACK、Control ACK 晚 10 ms 两种顺序各 14,402 例，加 r2 指定时序共 **28,805 例**（两个固定 Offerer 角色及八 peer 对照均覆盖），
最多两帧丢失均 Ready，最慢 **8560 ms**。数量变化来自 wire 依赖改变后的事件集合，不沿用旧计数冒充新协议证明。
r2 时序仍为 Offer 4000 ms 获准、7050 ms Ready，显式 Challenge ACK 5510 ms 到达；禁用隐式证明的负对照仍超时。
发送重试、到达、缓冲出队检查原期限与当前代次/nonce，缺口取 first_seen+2.5s 与原期限的较小值；
`audit-models.py` 再单独检查模型的过期、身份和代次路径。每方向初发仍为 120 帧，八 peer×两 PC 均 Ready。
这些是有限虚拟时钟检查，仍不代表任意连续网络时延、真实 16 PC 并发或产品端到端验收。

## 9. 四端信令、真实封装与跨 SDK 互连

**独立实验，2026-11-15；仍非产品直连验收。** Go、浏览器 WebCrypto（Chrome/WebKit）、Java/JVM（Bouncy Castle 1.85）
和 Swift/CryptoKit 各实现同一 wire codec（现已冻结为协议 16）、信令接收器、发送窗口及候选汇集器。
[共享 sealed 轨迹](../testdata/transport/signal/scenarios.tsv)分 Signal/Control 两条可乱序、重放或丢失的假管道，
141 个共享场景、2,005 个断言包含 Probe/Challenge、Offer/Answer、候选/End、Confirm、Restart/Close、glare 角色门、
旧 SDK callback token、未来代候选先到、同序号冲突、固定缺口期限和未知类型认证 Unsupported。
Probe 只可触发受限 Challenge；等待显式 ACK 的接收方也可用合法首份 Offer 的当前 nonce 证明解除引导门，详见第 12 节。
单独收到重放 Probe 不能进入 SDK；接收器返回的 action 才是 SDK 调用许可，计数不是实际 API 调用次数。
Close 与缺口退休分开：前者终结连接，后者允许固定 Offerer 开下一代，沿用整轮期限与防重放缓存。

四种实现的七组发送/汇集测试覆盖 32 在途背压、0/500/1500 ms、ACK 释放、limited、10 秒清空、退避不被换网重置，
以及 50 ms/16 条/64 个/4 批和旧代候选回调。时钟是虚拟时钟；代码没有用真实睡眠冒充重试精度。
[27 项密码学向量](../testdata/transport/wire/vectors.json)验证真实 X25519/HKDF-SHA256/AES-256-GCM/Ed25519，
错误身份、nonce/head/scope、拼接、畸形编码和签名不能推进状态。Java/JS/Go 的固定随机输入可逐字节比对；
CryptoKit 签名可能采用随机化，密文和 AAD 一致、签名交叉验签一致，不要求签名字节相同。
Apple 对此有[明确说明](https://developer.apple.com/documentation/cryptokit/curve25519/signing/privatekey/signature(for:))；重试必须冻结整包，不能重新调用签名器。
固定测试身份由公开种子产生，ID 仍按既有成员公钥摘要规则生成；这些材料不能用于账户。

容量实验以 8 客户端×2 PC、每候选**编码后恰 1,024 B**、每代 64 个/4 批构造实际加密帧。
候选使用文档地址，只测编码，未交 SDK。每 PC 每方向 1 引导+1 SDP+4批+End+Confirm，正好 128 个初发帧/方向。
采用 Android 原串的客户端方向 1,144,716 B、Pion 方向 1,146,964 B；最大整帧 17,078 B。
每包保留原字节送三份，为 384 帧、分别 3,434,148/3,440,892 B；ACK 每方向 384 帧、261,120 B，最大 680 B。
均小于设计 3 MiB 初发、9 MiB 三份及 1 KiB 单 ACK。Go 对五类 SDP 原串全部核算通过。
同一双向容量语料经 Chrome/WebKit/Java/Swift 自己的 crypto **重新封装、解密并经 sender 送三份**，
各得到 256/768 帧、2,291,680/6,875,040 B。墙钟包含编码/验签开销，Chrome 331 ms、WebKit 660 ms，
Java 566 ms、Swift 547 ms；它们是主机测试耗时，不能加成手机性能或端到端 Ready 保证。

真实 SDK 互连的另一层实验由本机 Pion 充当对端，Chrome、WebKit、Android API 36、iOS 27 分别实际交换原始 SDP 和候选。
HTTP 夹具是有权看到自身 SDP 的 **peer**，只监听 loopback、随机 token 认证；不是 server 密文转发实现。
Android 使用模拟器 host gateway，并由其主动 ICE 检查让 Pion 学习 peer-reflexive 候选，不让主机探测模拟器私网地址。
每个客户端各四组：自身 Offerer、Pion Offerer+真实 ICE restart、额外 DCEP、未声明 negotiated SID 2。
候选错误 ufrag/代次在 AddICECandidate 前拒绝；探测通道收到业务不分派；额外 DCEP 立即关闭 PC；
未声明 SID 不产生应用回调或业务交付。Pion 接收侧另有实际 SDK 通道负例测试。

两次信令交换后 ufrag 确实改变，可靠/探测通道可恢复，但本机 restart 时延不稳定：
Android 一次 1,189 ms；最终浏览器轮次 Chrome 6,391 ms、WebKit 5,971 ms，2.5 秒新代次探测均超时。
iOS 早一轮完整四组通过、restart 5,929 ms；新增探测曾超时，最终四组重跑通过、restart 2,593 ms，保留所有失败样本，不能据最终成功声明稳定性。
这些运行没有远端公网 STUN、真实移动换网或统计采样；不定位为单一 SDK/网络原因，不声称加探测就解决 SCTP 恢复。
设计的 ICE/DTLS 分项是成功前提，超过时须保持 relay 并在整轮 10 秒截止，不能改总期限。
故障轨迹状态机与真实 SDK 互连分别运行，尚非四端产品信令适配器的密码学闭环，也不是 16 PC 并发 SDK 性能验收。

## 10. 终端假路径与最小字段验证

**Go 有限状态实验，2026-11-15**：历史提交 `a82a942f4` 的 `spike/transport-1a/terminal/`
复用现有 deviceauth 的真实成员状态、租约、业务信封和 RequestIdentity；两条路径与 tmux 注入后端是测试替身。
39 组场景输出在[共用预期](../testdata/transport/terminal/expected.json)。未调用产品 Endpoint.Accept 或真实 tmux，
Accept 观察点只在重组、认证、绑定和连续序号通过后触发；不能作为持久接受日志/CLI 端到端验收。

覆盖整密文重组后认证、双路乱序/重复/冲突、5 秒碎片清理、10 秒缺口恢复、渲染后 ACK、20 ms/16 帧合并、
输出 replay 与输入依据分离、64 KiB/30 秒输入背压、部分 600 B 输入的已知 256/可能 512 B 前缀及后续 blocked，
Resize 失败不 fail-stop、换密钥仅重新加密原业务字节且只注入一次、物理断路不取消正在注入、
AttachPath 不调用 OpenTerminal、旧腿回调不能关新腿、实例变更要求核对、认证 InputStatus/分页回复/最终 Barrier/ACK、
先核清再补发旧流、旧流最终停止准入后才重新授权明确未应用输入、16 活流+16 退休条目/30 秒清理。

最小字段已落在 [wire 契约](transport-wire-draft.md)：应用 seq/原 deadline/原信封、path generation、整密文长度/hash、
processed/input_success/failed_seq、每条原授权 hash 和 outcome/注入前缀区间、查询关联 ID/不可变 snapshot token/分页完成标志、
最终 stop-admission barrier、Attach 的旧 stream/实例/新腿绑定。输出 replay 失效不传播成 Input fail-stop。
四端 codec 可承载这些固定 type ID 与有界 protobuf；当前终端语义轨迹只在 Go 跑，Java/Swift/JS 终端移植尚未执行。
其移植不要求端上模拟 tmux：将后端结果作为显式输入事件，以同一事件时钟和预期 JSON 核对即可；产品阶段仍须接真实后端。
本模型在明细满时保守背压，未模拟健康长流已确认摘要的回收优化；生产实现须接现有接受记录与水位保留策略，不能直接复制实验 map。


## 11. 冻结前复核 r1 的六项修复

**回归实测，2026-11-15，重定基到 v0.77.0 / 协议 15；未接产品路径。**
负责人采纳的六项缺陷均有命名回归；字段与规范由 [wire 契约](transport-wire-draft.md)和 [transport §5](transport.md#5-协议与安全绑定)维护。

| 复核项 | 回归与结果 |
|---|---|
| PolicyReply 缺原请求/作用范围 | 实际 sealed 请求/回复中，同 revision 的 machine/peer 正例通过；跨请求、seq/hash、scope、peer、connection 错配与旧三字段回复均拒绝。四语言共用 10 个判断；匹配对象是冻结原发送记录，不是回复自身的 Context.seq |
| stale-instance Challenge 被拒 | 字段 5=true 到达处理器，重复不重复处理；false 与省略通过，数值 2/bytes wire type 拒绝；原身份/nonce 绑定不放宽 |
| 零散候选超过四批 | 5/63/64 个候选每 100 ms 到一条、每条后 50 ms flush；中途只发整批，收集结束发尾批，分别为 1/4/4 批，顺序与内容逐字节一致；旧代与结束后的回调拒绝 |
| 后一缺口继承前一期限 | seq2@0、seq4@2000、seq1@2100 后剩 seq3：期限为 4500 ms，4400 ms 到达可继续；重发不刷新，未补齐在 4500 ms 退休。另验 seq4@0、seq2@2000、seq1@2100，剩 seq3 仍用原 2500 ms，不能无条件重置计时 |
| 分片只按声明计费 | total=1/count=128/body=16 KiB 在存入前拒绝；累计超过 total 拒绝且旧缓存不变；peer 实际保留达到 2 MiB 后再加一字节拒绝，5 秒清理归零。缓存复制片段，调用方大 backing array 或后续修改不能改变保留内容；重复不重复收费 |
| 输出重复未比身份 | 待渲染、已渲染、replay 正文清理后三处异 hash 同 seq 均拒绝；同授权重新加密仍只渲染一次；输出摘要独立保留至原 deadline。模型保守限制待渲染/摘要合计 512 条，满则背压、不提前驱逐；摘要过期后未知旧 seq 拒绝，且不改变输入水位/fail-stop。这是实验资源门，不是新增产品性能承诺 |

共享轨迹由 Go、JS/Node、Java/JVM、Swift，以及 Chrome 157.0.8103.52/WebKit 27.2 的实际 WebCrypto 全部通过，均为 20 场景/523 断言。
终端仅有 Go 原型，新增四组回归进入共用 expected.json；原有 20 组结果逐项保持，合计 24 组。
`verify.py` 已纳入 JS 共享轨迹检查并完整通过；14,884 个整轮丢失模型用例最慢仍为 8,550 ms，真实封装容量未超预算。
本轮不重跑移动 SDK 安装或 ICE 时延采样，保留第 9 节原有失败边界；未运行产品端到端验收或宣布 wire 已冻结。


## 12. 冻结前复核 r2 的五项修复

**回归实测，2026-11-15，沿用 v0.77.0 / 协议 15 基线。** 规则见 [transport §5](transport.md#5-协议与安全绑定)与 [wire 契约](transport-wire-draft.md)。

| 复核项 | 观察与共享回归 |
|---|---|
| Offer 先于 Challenge ACK | PC 用途 1/2 均可凭有效首份 Offer 的当前 nonce 证明准入，重复两次不增加 SDK 动作；迟到的合法 ACK 接受，错 nonce/错误角色/无效 SDP 不开引导门。模型显式执行同一门，结果见第 8 节 |
| ACK 误用接收 PC 上下文 | 保存发送时完整 Challenge Context/hash；共享 CHALLENGE 事件携带原 sealed 包供四端核对，不再直接赋一个 hash。use=0 正例通过，use=1、generation、seq、hash、purpose 错配拒绝；首份 Offer 已准入后也不能接受错标 ACK。普通 Probe ACK 仍可交发送窗口处理，但不标记引导就绪 |
| SDP 绕过候选门 | 四种校验器拒绝所有内嵌 `a=candidate`；新增 8 份负例，15 份真实 pre-gather SDP 原串仍全部通过。另在共享状态机中验 Offer/Answer/Restart 均不产生 SDK 动作；未重跑移动 SDK 安装或 ICE 时延采样 |
| 输出缓存越过字节预算 | 512 KiB 输出编码后为 524,665 B；seq1 缺失时第一份可留，随后两份均在插入前拒绝，实际计费保持一份。相同副本不重复计费，渲染逐帧扣费并恢复容量 |
| 输出缺口无期限 | 独立输出期限在 10,000 ms 进入网络恢复，输入推进/重发不刷新，不触发 Input fail-stop；缺口先补齐则即使尚未渲染也不误报。两个先后缺口各保留首次发现时间，11,999 ms 补齐或 12,000 ms 到期分别验证 |

Go、JS/Node、Java/JVM、Swift 共用 **29 场景/636 断言**，四端 SDP 共 **41 项**；Chrome 157.0.8103.52 和 WebKit 27.2 也在各自引擎中通过同样的场景及 SDP 向量。
终端新增四组命名预期，原有 24 组结果不变，共 28 组。完整 `verify.py`、更新后的丢失矩阵、Pion 实验包测试与容量封装检查通过。
本轮修复与验证只在实验模块，不表示产品 DirectPath、完整四端适配闭环、手机性能或真实 CLI E2E 已验收，也未冻结 wire。


## 13. 冻结前 r3 与三类系统自查

**2026-11-15，v0.77.0/协议 15 基线；当时实验 wire 尚未冻结；r5 已冻结，见第 15 节。** 不再只按单个复现修补，
[覆盖清单](../testdata/transport/audit/parity.json)逐项关联共享场景、实现与模型；报告另列四语言一致性表。

- 冷启动：四端 Signal 构造时只保留成员身份、公钥和角色，peer instance/boot 为空。Context 24 只允许 Probe 表示未知接收方；Challenge 6 的 Probe hash 与有效本地原包匹配，才安装对端进程信息。未知表示出现在其他类型、无 Probe 的 Challenge、错 hash、过期 Probe 均拒绝。
- 延迟路径：信令原包在出队与 SDK 动作交付前重验；传输队列、发送重试/limited、候选尾批、outgoing Probe/Challenge 记录及策略回调覆盖 expiry/identity/generation。JS 异步 sender 串行化并在 await 后复查，防止 rebind/到期后回填旧队列。发送写入口再次检查原期限和绑定；普通网络 hint 不产生新授权。
- 双向缺口：信令、终端输入和终端输出都以各缺口自己的首次证据与等待帧原期限计算截止；前缀补齐不继承或刷新别的缺口。缓冲重发不加时，59 秒到达、原 60 秒到期的终端帧在 60 秒恢复，不等 69 秒。
- 终端延迟：重组末片核对 5 秒期限与腿代次；Admit、输入队列、渲染、replay、缓存补发及 query/barrier 回调检查原期限与当前逻辑流/daemon 实例/成员授权。物理腿切换不取消已准入后端。模型将后端动作固定在准入时，迟到 completion 只记录已完成证据，不再执行；过期/新实例等待者不收到新 owner 的回复。
- 校验一致性：候选重复 ufrag（含相同值）、大小写变体及非 ASCII token 拒绝；SDP 非 CRLF 分隔符拒绝；Codec 检查未知标记、身份/角色、nonce、Purpose、整数/长度与 deadline 边界。真实原串保持不变，所有规则使用同一份向量。

最终四语言及 Chrome 157.0.8103.52/WebKit 27.2 共享 **74 场景/929 断言**；SDP **45 项**、crypto **27 项**。
终端为 **39 组**，其中 11 组系统审计覆盖双向时序、身份、重组、缓存及完成证据边界；终端没有另外三套实现，不能把 Go 通过写成四端终端引擎通过。
完整 `verify.py` 的 29 项与新丢包矩阵通过。Cold Context 字段和 Challenge hash 增加的封装已计入第 9 节容量数值，仍在 128 帧/3 MiB 初发预算内。
本轮不接产品 Link/Router，不重新采样移动 SDK/ICE，不把实验时钟、mock 后端或一致性测试当作完整安全审计/真实 CLI 验收。


## 14. 冻结前 r4：默认值、完整校验与发送授权

**2026-11-15，沿用 v0.77.0/协议 15 基线，实验 wire 字段未变。** [覆盖清单](../testdata/transport/audit/parity.json)新增 (d)/(e)/(f) 列，完整语义见[编码契约](transport-wire-draft.md#缓存与延迟交付契约)。

| 审计类 | 四语言观察 | 模型及补充证据 |
|---|---|---|
| (d) proto3 默认值省略 | 36 种 schema 各自接受省略/显式默认值，拒绝非最短整数、非法字段与重复单值字段；真实加密包验证省略 Context/Challenge 字段与空 Close 正文；Challenge 接收和记住均通过 | 517 条结构向量与 72 条已知正文向量由两个模型的独立 Python 边界读取；模型不实现密码学 |
| (e) 先完整解析再改状态 | 9 种 Signal、13 种 Control 的坏正文都不增加 Seen/Pending、不推进 next/generation、不调用 SDK、不关闭；已知控制消息另核对字段间约束，Restart 拒绝错用途、错代次、重复/空目标 | 原始反例 `ff`、坏未来代次、默认 reason=0 正例；终端控制发送入口在封装/计数/回调前拒绝畸形正文 |
| (f) 每次延迟发送重查授权 | 四端 Signal reply gate 与 Sender 最终 write gate 覆盖租约、成员、授权 revision、generation；真实密文 ACK/Unsupported/InputStatusReply/BarrierReply/PolicyReply 在失效后不得写出或重试 | 两模型分别覆盖准入前和准入后撤销；Go 终端使用真实租约/成员校验，覆盖截止瞬间、移除成员、密钥变化、实例/逻辑代次、分页中途失效与有效续租 |

`verify.py` **30 项通过**；Go、Node、Java/JVM、Swift、Chrome 157.0.8103.52、WebKit 27.2 均通过 **141 场景/2,005 断言**，浏览器另跑 45 项 SDP。27 项密码学向量及 Swift→Go 交叉验签通过。终端 **48 组**通过；已准入成功/失败的完成证据在回复被抑制后仍保留，未再次注入。终端只有 Go 引擎，其他语言只验证共享控制编码与发送门，不能写成四套终端执行验收。

重跑 **28,805 例**即时/晚 10 ms ACK 矩阵，整轮最多丢两帧全部 Ready，最慢 **8,560 ms**；r2 指定时序仍为 Offer 4,000 ms 准入、Challenge ACK 5,510 ms 到达、7,050 ms Ready。超前提按 10 秒结束、保留 relay、清理资源并退避。第 9 节真实封装预算不变。

本轮使用独立 /tmp 状态、固定依赖和 CGO_ENABLED=0；仅重跑独立原型及浏览器，没有重装移动 SDK、测移动性能、接入产品 Link/Router 或做真实 CLI E2E。真实成员同步、策略持久化、peer-scope 多 PC 协调与应用生命周期仍是产品整合职责。模型中的实时授权是可撤销前提，不能替代真实租约验签。协议 16 仍是已采纳的整合建议，没有改生产常量、产品版本或生成物。


## 15. r5 冻结收尾与浏览器互连复跑

**2026-11-15，负责人裁定 7：wire 已冻结（协议 16）。** 本轮没有修改 wire 字段；整合时若协议号已占用则顺延。冻结后的扩展边界及两项产品硬性要求由[冻结契约](transport-wire-draft.md)维护；1a 完成，下一步产品实现。

- 主动 Challenge 的旧关联缺失已修正，§8 已明确撤回旧模型输出作为时序证据，替换为有已记录 Probe 前提的真实复跑。五组原串的无丢包对照都在 6,050 ms 达到 16/16 Ready；逐消息丢两份的对照确实安装全部 Offer/Answer、无引导拒绝，ICE 排在 10,500 ms，按 10 秒截止退出。
- 两个浏览器入口共用 allowlist，静态依赖图检查覆盖 10 个模块，防止再次漏掉 schema 依赖。**实际执行 README 的 cross-browser 命令**，携带容量 corpus、共享 trace 和独立本地 Pion peer；Chrome 157.0.8103.52、WebKit 27.2 均执行原生 WebCrypto 容量、150 场景/2,103 断言及四组 SDK 互连。不是用 check-browser-signal 代替跨 SDK 入口。
- P3 回执：四语言及模型分离已接受原 hash 的幂等回执与当前 PC 准入。Close、显式换代、缺口退休和整轮结束均有共享回归；原期限/成员/实例/revision 失效、冲突、未见旧包拒绝，SDK dispatch 仍关闭，无 ACK 回环。
- P3 快照：Go 终端在第一页之前冻结完整双向 FlowState 并计算 token。新共享预期在两页之间真实调用 render，页面输出水位仍是 `[0,0]`；后续查询是 1 且 token 改变；最终 BarrierReply 包含冻结的双向状态。终端仅有 Go 引擎，不宣称四端终端执行已完成。

| 本次 Pion 互连 | Chrome | WebKit |
|---|---:|---:|
| 客户端 Offerer 全流程 | 608 ms | 289 ms |
| Pion Offerer + restart 全流程 | 8,143 ms | 6,279 ms |
| 其中 restart 诊断完成 | 6,478 ms | 5,969 ms |
| 新探测在 2.5 秒内完成 | 否 | 否 |
| 额外 DCEP 关闭 / 未声明 SID 不交业务 / candidate 负向门 | 通过 | 通过 |
| 原生 WebCrypto 容量计算墙钟 | 344 ms | 679 ms |

两端 restart 的 2.5 秒探测目标均未满足，保留失败观察；后续诊断完成不授权延长产品期限，也不证明真实恢复性能达标。其余三组 SDK 检查完成；双方应用传入 SDK 的 SDP 原串保持，SDK getter 的格式化单列记录。浏览器容量均为双向初发 256 帧/2,291,680 B、三份合计 768 帧/6,875,040 B；重试时钟为虚拟时间，非这些 SDK 互连的传输统计。

独立 check-browser-signal 另外复跑两端共享轨迹与 45 项 SDP；verify.py 含模块图检查共 31 项，覆盖四语言、49 组终端预期、27 项密码学与完整 28,805 例矩阵。模型成功前提内最慢仍为 8,560 ms。隔离状态、固定依赖、CGO_ENABLED=0；未碰日常 daemon/手机/线上账户，未改生产协议常量或生成物，未作产品端到端验收。

## 16. Pion 作 controlling 方时放弃地址对后不再复查

**2026-11-25，手机经 IPv6 直连连续多轮卡在连通检查。** 现象：手机这边多个 IPv6 地址对检查成功（RTT 个位数毫秒），双方 ICE 状态却一直是 checking，10 秒截止后整轮失败，退回中继；同一网络前后几分钟又能在 1 秒内连上。

- **原因在 Pion（ice v4.4.8，上游 master 同样如此）**：每个地址对最多发 8 次检查（默认 `MaxBindingRequests` 7，检查间隔 200 ms，约 1.4 秒），收不到回应就标成 failed，之后收到对端在这一对上的检查也只回复，不重新检查（RFC 8445 §7.3.1.4 要求触发检查，libwebrtc 会做）。daemon 是 Offerer，也就是 controlling 方，只有它能提名。
- **触发条件**：手机前面有状态防火墙，手机没先发过包的地址发来的包都丢掉。手机按节奏逐对检查，电脑的地址多（macOS 会留多个过期的临时 IPv6 地址），有的地址对手机发第一个包时已经超过 1.4 秒，Pion 早已放弃。之后手机的检查能拿到回应，但没有任何一方提名，双方一起等到截止。
- **复现**：Pion controlling 对 Pion controlled，后者的套接字丢掉未先发过包的地址的来包，并推迟开始检查。推迟 1.2 秒以内能连上，1.5 秒以上必然卡住；把检查上限调到 50 后，对端一开始检查就能连上。回归测试 `TestComputerNominatesPeerWhoseFirewallOpensLate`（`internal/transport/direct`）等电脑的 8 次检查全部被丢掉后才让对端开始检查。
- **处理**：daemon 设 `SetICEMaxBindingRequests(50)`，让地址对在整轮 10 秒内都不被放弃。代价是连上之前，每个还没回应的地址对每秒多发约 5 个检查包，连上后停止。诊断页把“有地址对回应但没有一对被提名”单列为一句结论，不再归为加密握手或 STUN 被挡。

## 17. Pion 一收到回应就提名 IPv4，手机还在 IPv6 上发

**2026-12-04，同一 Wi-Fi 下手机直连连上 3–4 秒就断，或整轮卡在连通检查。** 手机诊断：选中线路是 IPv6（对端发现 → 本机网卡），断开原因是存活探测连续 3 次无回声。电脑日志：这些路径选中的都是 `v4host-v4host`，探测都收到并回了，回声一直积在 SCTP 里没被确认；没连上的轮次里 IPv4 那一对发了约 50 次检查只有 1–2 次回应，而 IPv6 的对端发现地址对全部成功却没被选。当天电脑选中 IPv6 的路径没有这种断法。

- **两边各用各的地址对**：daemon 是 controlling 方。手机的 IPv6 包从另一个地址发出（Android 上 libwebrtc 按网络绑定套接字，源地址由系统选），和它公布的本机候选对不上，所以 IPv6 在电脑这边只能配成对端发现候选，按 RFC 的类型优先级排在 IPv4 本机候选之后。Pion 默认本机候选一有回应就提名（等待 0），对端发现候选要等 1 秒，于是 IPv4 只要在第一秒里回应过一次就被选中，并且之后不再改。libwebrtc 一侧在 IPv6 通了就开始用 IPv6 发，只有自己在被提名的那一对上检查成功后才换过去。换过去之前，电脑往 IPv4 发、手机往 IPv6 发；出问题的轮次里电脑发往 IPv4 的包在最初不到 1 秒之后就再没有得到回应，回声全部丢失，3 秒后手机判定探测超时。IPv4 为什么只通开头一小段没有抓到包确认（同一时段 ICMP 和 IPv6 正常；此前测到这台手机会丢弃不是它先发起的入站 UDP），两边都用 IPv4 的轮次能正常维持几十秒。
- **提名后不回头**：Pion 的 controlling 选择器一旦定下提名对象，就只对它重发带 USE-CANDIDATE 的检查，不再检查别的地址对，也不因长时间没有回应而改提名，所以提名的那一对不再回应时整轮只能等到截止。
- **处理**（daemon）：本机、服务器反射和对端发现三类候选的提名等待统一为 500 ms，到点再在已经成功的地址对里选；交给 Pion 的对端 IPv4 候选把优先级的类型字节减 40，使任何 IPv6 地址对（含对端发现）都排在 IPv4 之前，和 libwebrtc 自己先用 IPv6 的做法一致。只有 IPv4 可用时行为不变，建连晚约 0.3–0.4 秒；原先靠对端发现候选连上的情形早约 0.5 秒。回归测试 `TestComputerNominatesIPv6ThoughIPv4AnswersFirst`：对端 IPv4 先回应，IPv6 稍后才通且只以对端发现形式出现，去掉等待或去掉降级都会选到 IPv4。
- **顺带**：Android 的 `PeerConnectionFactory.Options` 默认不忽略任何网卡（原生默认忽略回环），手机因此把回环地址也当候选发出，双方各多出一倍以上永远不通的地址对；现在 Android 忽略回环网卡，daemon 也拒收回环和未指定地址的对端候选。客户端把「有地址对回应过但没选定线路」的轮次不再归为两边网络隔开。
- **未覆盖**：提名对象之后不再回应时 Pion 仍不会改提名；选中线路中途失效时也不会换到别的地址对，只能断开重连。
