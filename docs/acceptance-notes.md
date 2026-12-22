# 验收记录

本文记录 remote-agent 自己的功能做过哪些验收：哪天、用什么版本和环境、走了哪些操作、哪些没覆盖。它回答「这件事验证到什么程度」，代码和提交说明里查不到这些。

不写的内容：外部工具的行为（见 [codex-notes.md](codex-notes.md)、[claude-code-notes.md](claude-code-notes.md)、[android-notes.md](android-notes.md)、[browser-notes.md](browser-notes.md)），设计和理由（见 [architecture.md](architecture.md)），还没做和还没验证的事项（见 [plan.md](plan.md)）。

每条记录只代表当时的版本。之后改过的功能不因为这里有记录就算仍然通过；已经撤掉的功能不留记录。

## 传输 0c 中继活性与换网（2026-11-14）

基线为 v0.75.2，协议保持 15。四端实现网络代次、主流活性、受限重拨、认证后换路和原 ID Forward 恢复；没有新增 wire、存储格式、界面布局或文案。负责人裁定的终端边界见 [transport](transport.md#当前实现与目标边界)。编码前发现的终端协议分期冲突已按此裁定解除。

最终检查：Go full、deviceauth/relay/remoteclient/server/daemon/transport 六包 race 通过；Linux amd64 交叉编译通过，未做 Linux 运行时验收。网页类型检查及 5,482 项通过（1 项既有 opt-in 跳过）；Android core 574、App 797、terminal 7 项及 lintVitalRelease 通过；SwiftPM 三个运行器报告 792、17、2 项通过（1 项既有真实环境 opt-in 跳过）；文案生成/lint、iOS full 与 App 487 项、iOS UI 9 项通过。运行时修复提交为 `9486bba1`，后两次提交只调整测试夹具与注释。

47 组有效撤销对照，另复跑了两项最终形态控制，均恢复源码后验收。race 发现并修掉 macOS 路由表的未对齐解析；旧解码调用在固定数据回归中重现运行时指针检查失败。既有 Go 分叉测试首次超时后，原断言/期限未改，单独及完整复验通过。网页缓存 token 夹具固定 jitter，Android 终端清理夹具改用无法验证的回复，避免把合法的独立恢复任务算作 reader 泄漏；去掉实际 terminal finish 仍能检出泄漏。

真实 Claude Code 2.1.322 与 Codex 0.166.0 已在独立账户、数据库、状态目录与 tmux socket 中走通：每种 CLI 各有主 WS 断开、客户端/daemon 模拟换网、daemon 暂停后恢复、relay 重启五个在途 Send；准入后暂停实际 handler、注入故障、等真实 Link 可用再释放，原调用返回签名结果、同 ID 结果相同、handler 和原生输入各一次。另有 daemon 重启前已完成的 Send 结果查询与重启后新 Send，各通过。

这些操作由生产 Web Remote 的受保护调试入口触发，经实际 relay、daemon 到原生 tmux CLI，再核对回复和输入事件；不是直接客户端界面点击。前四种主流故障中独立终端快照保持一次、关闭回调为零且持续输出；relay/daemon 重启造成真实终端腿丢失后重新开流取得快照，不自动重打按键。启动阶段以调试 tmux 按键处理已知信任/初始设置，没有自动批准工具调用；故障期间未用终端按键作测试输入，不声称证明旧流 ACK、未知输入续接或任意 CLI 崩溃点的 exactly-once。验收环境已停止并删除认证副本、原始日志和数据库；没有访问日常 remote-agent 状态或部署线上。


恢复测量在 Apple M1 Pro、10 核、16 GiB、macOS 26.6.2 上，完成所有构建并删除本任务模拟器后运行；候选 `a111e2a6`，未提交差异仅为本节等三份文档。每场景 20 样本；以下为发现 / 发现后到认证 Ready +一次签名 Link 调用的 p95（ms）：RST 0.22 / 1,016.53，静默黑洞 3,095.28 / 29.84，daemon 换网 0.01 / 1,013.99，同接口地址变化替身 0.01 / 1,011.94，1,000 次通知风暴 0.07 / 1,012.92，调度器暂停后 0.02 / 18.14，占用六槽 0.01 / 974.07。七组调用均 20/20 成功，保留了令牌耗尽后的延迟样本；当时静默发现按旧 3 秒阈值满足 ≤5 秒目标，其他恢复及发现后调用在本机 ≤3 秒。八槽全满时 Ready 20/20、调用 0/20，业务恢复目标未满足，没有增加 worker 或取消已准入执行。（注：现行活性规则已调整为 15 秒下限 + cadence/stall 自适应、最高 60 秒，手机与 daemon 静默黑洞发现变为 ≥15 秒，`recovery_measure_test.go` 黑洞样本等待放宽至 25 秒，见 [transport](transport.md#第-0c-期活性与重连)；上述 2026-11-14 数据仅代表当时版本，未按新阈值重跑。）

健康丢包模型观察 120.00 秒：按下行帧的 1,460 字节单位独立抽取 3%，200 ms 重试并保持顺序，共 124 个传输单位、4 次丢失，误发布离线 0、额外拨号 0，末次签名调用成功。它是可靠传输替身，未改内核 TCP，不代表 WAN、功耗或长期 ≤6 次/小时的上界。定量路径是本地真实 server、生产 daemon Link/endpoint 与计数后端，不是三种客户端各自的网络分位；bulk 是实际共享执行槽占用，未测大文件吞吐。调度暂停计时只暂停恢复调度器并排除 3.5 秒不可调度时间；整个 daemon 的暂停另由上面的真实 CLI 流程验证。

方法及正式一小时运行命令见[恢复测量说明](../scripts/measure-recovery/README.md)。上述首次本机验收没有连接 iMac、真机或线上；后续 iMac 正式结果见[下文](#0c-imac-正式恢复测量2026-11-14)。实际手机 Wi-Fi↔蜂窝、后台/前台、同接口 DHCP、Linux 网络以及终端旧流输入续接未验证。本任务的模拟器已 shutdown/delete 并查询确认不存在，DerivedData、Swift scratch、Web/Android 构建产物已删除；只有本地提交，没有 push、发版或部署。


### 恢复资源复核（2026-11-14）

两轮复核后，重定基到 v0.75.3 主线 `a8e68fda`，保留 Antigravity 与 iOS picker 焦点修复；协议仍为 15。本轮运行时代码 `87bb1bdf` 修复安全接口拒绝 token 后不更新、失败 wake barrier 不释放、resume 不退休旧 HTTP 轮次与共享 pull 无独立期限，并补齐四端同类的凭据和成员目录期限/退休路径。所有权与期限约束由 [transport](transport.md#第-0c-期活性与重连) 维护。

本轮 24 项新回归对应 24 组有效撤销对照（Go 2、网页 9、Android 6、iOS 7），全部由运行时断言检出，源码恢复后跑完整检查。覆盖旧 token 被拒且尚未开流、迟到拒绝不能丢新 token、Touch 失败后的重试/同步解除及代次隔离、共享 owner 超时清槽、首次 Ready 前暂停再恢复、停下期间重启的网络轮次、成员目录立即退休和有效调用加入后继。iOS 登录测试让两次鉴权重试各自低于单次期限但合计超过整轮期限，确认外层 owner 期限有效；R1 的等待者取消与 compare-and-clear 回归也随全量检查重跑。

重定基后的 Go full、六包 race、网页类型检查及 5,505 项（1 项既有 opt-in 跳过）、Android core 590／App 797／terminal 7 项与 lintVitalRelease、RACore 811 项及其他 SwiftPM 运行器、i18n generate --check/lint 均通过。SwiftPM 保留既有真实 CLI opt-in 跳过。Android 文案预览组收尾曾出现一次后台状态通知触发 Robolectric UI 线程检查，随后该组 44 项及完整 Android 检查在未改源码、断言和期限的情况下通过；保留这次偶发失败记录，未据此判断既有或新增归因。

iOS full 在本轮新建的 iPhone 18 Pro／iOS 27 模拟器上通过，App 488 项、UI 一次运行 9 项均零失败/跳过，协议生成与文案编译核对通过。该模拟器与 Swift/Xcode、Web/Android 构建产物在收尾时删除；没有借用其他任务的模拟器。

本轮没有重跑原生 CLI 和恢复分位数；本节前文的真实链路与 160 个恢复样本只代表首次交付。后续正式测量见[下文](#0c-imac-正式恢复测量2026-11-14)，真机网络和执行槽全满时的业务恢复边界仍见 [计划](plan.md#待确认)。没有 push、发版或部署。


### 原生网络基线与重试期限复核（2026-11-14）

在 v0.75.3、协议 15 的本地分支上修复 Android/iOS 的网络基线接入与 Forward 无界换路等待。`fca78200` 保存账户加载前的网络观察，接入引擎时先播种签名；首次观察晚于 Ready 也只记录基线。`3d1e2b60` 用原 deadline + daemon 结果保留期约束 Forward，并让过期 iOS waiter 退出共享授权等待，保留 owner 与原错误类别。设计约束见 [transport](transport.md#第-0c-期活性与重连)。

12 组撤销对照全部得到运行时断言失败：Android 4、iOS 7、共享常量生成 1。覆盖 Ready 前的阻塞登录在真实签名变化时退休、首次观察的两种接入顺序和晚于 Ready 的情形、持续换路与无下一次 Ready 的黑洞、共享授权取消隔离及登录超时的错误类别。Go remoteclient 的 Forward 没有 Ready 自动重试循环，无需改运行时；仅扩展常量生成器并核对三端与同一 Go 策略一致。网页和 internal 源码保持原样。

Go full、Android full（core 603、App 802、terminal 7，零失败/跳过，lintVitalRelease 通过）、RACore（运行器报告 823 项，另有 17、2 项运行器及 XCTest 1 项；保留既有真实 CLI opt-in 跳过）、i18n generate --check/lint 全部通过。iOS full 在本轮自建的 iPhone 18 Pro／iOS 27 模拟器上通过 App 492 项，零失败/跳过；源码摘要确认额外撤销对照恢复后的 iOS 内容与 full 验证时一致。未改 iOS UI，本轮未运行 UI 自动化。

本轮不把其他任务的真实 CLI 或性能测量计入自己的验收。独立模拟器、DerivedData、Swift scratch 与 Android 构建目录在收尾时删除，共享 checkout 输出及其他任务的测试环境保留；仅本地提交。


### 0c iMac 正式恢复测量（2026-11-14）

证据来自 0c 第 5 轮后发布前验收及 `recovery-metrics-imac.json`；1b 任务核对原始 JSON 后补入本节，没有重跑这批样本。被测提交 `7bc403a878990eba7ab623c0cd6f392df5672a38`，工作树干净，协议 15。环境为 Intel Core i7-10700、16 逻辑核、32 GiB 内存的 iMac，macOS 12.6、darwin/amd64，Go 1.26.11。独占测量队列锁、预编译并静默 60 秒后，使用 `scripts/measure-recovery.py`，每场景 30 样本、丢包观察 3,600 秒。监控未记录竞争重负载。

单位为 ms；“总计”包括故障发现、认证 Ready 和一次签名 Link 调用，分位数只统计成功调用：

| 场景 | Ready / 调用成功 | 发现 p99 | 总计 p50 / p95 / p99 |
|---|---|---:|---|
| TCP RST | 30/30；30/30 | 0.12 | 1000.01 / 1003.74 / 1019.33 |
| 静默黑洞 | 30/30；30/30 | 3095.62 | 3079.91 / 3101.06 / 3101.13 |
| daemon 换网通知 | 30/30；30/30 | 0.21 | 999.79 / 1001.88 / 1001.91 |
| 同接口地址变化替身 | 30/30；30/30 | 0.01 | 999.79 / 1002.51 / 1012.08 |
| 1,000 次通知风暴 | 30/30；30/30 | 0.07 | 999.64 / 1002.40 / 1003.03 |
| 调度器暂停后恢复 | 30/30；30/30 | 0.03 | 6.66 / 7.18 / 7.21 |
| bulk_six：占用六个共享执行槽 | 30/30；30/30 | 0.01 | 971.80 / 976.34 / 978.77 |
| bulk_eight：占用八个共享执行槽 | 30/30；0/30 | 0.00 | 无成功调用，全部触及 3 秒等待 |

3% 丢包模型实际观察 3,600.000123062 秒，3,700 个传输单位中丢失 100 个，误发布离线 0 次，额外探测 0 次/小时，结束后的签名 Link 调用成功。换网通知后 relay 恢复 ≤3 秒、当时 3 秒阈值下的静默断路发现 ≤5 秒以及本次一小时丢包模型的误报/探测目标达标；八槽全满的业务调用未恢复，未用额外 worker 绕过执行上限。（现行活性规则已改为 15 秒下限与自适应放宽，静默黑洞发现变为 ≥15 秒，`recovery_measure_test.go` 黑洞等待上限为 25 秒，见 [transport](transport.md#第-0c-期活性与重连)；尚未按新规则重跑一小时 iMac 测量。）

边界：本地真实 relay 和生产 Link/安全入口，后端为计数替身；bulk 场景用长 Send 占实际共享槽，未测真实文件吞吐。RST 操作实际本地 TCP socket，黑洞和丢包在传输替身中注入；换网/地址变化是通知替身，不改系统网络。调度暂停排除不可调度时间，不能当作整个 daemon 的暂停恢复分位。不是三种客户端各自的网络分位，也不代表真机 Wi-Fi↔蜂窝或任意 WAN 的上界。测试使用独立临时账户、状态和工具链；原任务已核验测量进程、临时目录和 tmux 清理，未触碰日常 daemon。


### 1b 控制队列容量反例（2026-11-14）

基线 v0.76.2（`123418d1`）、协议 15。独立临时状态目录、CGO_ENABLED=0，通过 Go build overlay 运行一次离线反例；生产代码未改。用现有 daemon 测试会话建立普通待审批事件，携带当前 observedEventSeq 和客户端 origin 调用真实 ResolveApproval RPC handler，拒绝理由为固定种子生成的 384 KiB 文本。原 handler 成功，测试 hook 收到完整拒绝理由，持久 ApprovalResolved 事件内容一致。业务 protobuf 为 393,265 字节，控制子队列全局预算为 262,144 字节；即使该 peer 没有任何排队项，仍不满足全局预算。

反例成功编译并在“合法请求能进入空控制队列”的运行时断言处失败，不是编译失败，也不是已实现调度器的回归结果。未经过签名网络往返或原生 CLI；客户端 origin/事件观察沿用既有 remote-answer 安全测试夹具，不声称完成完整审批链路。该容量问题已通过控制队列 4 MiB 及各执行队列的容量下限规则解决，规范见 [transport](transport.md#2-路径与资源隔离)。

### 1b 分类调度与完整审批验收（2026-11-15）

本地运行时 `e8c0907b`、`bc0699a7`，三端增强测量夹具 `6827e9c7`，基于 v0.76.2，协议保持 15；没有发布。分类调度与后端执行所有权在纯中继下启用，设计见 [路径与资源隔离](transport.md#2-路径与资源隔离)。以下为本地验收，不包含 DirectPath 或真实移动网络。

普通四槽与 bulk 两槽同时保持占用，另一个 Send 超过 5 秒仍未退出、持续占原槽，并发起同 peer 四路快照负载。分别由生产 Web Remote.command、Android Remote.command、RACore command 发起完整快照→审批流程，经过实际本地 server、daemon 认证/调度及签名结果返回。后端为有界计数夹具，20 次预热后每端测 100 次；计时从命令入口到完整结果返回，包含生产观察比较。测试没有预填 observedEventSeq，也没有跳过重新核验。环境为 Apple M1 Pro、16 GiB、macOS 26.6.2、Go 1.26.11 darwin/arm64。

| 客户端 | p50 / p95 / p99（ms） | 新快照 / 审批执行次数 | 审批获槽 / 完成 |
|---|---|---|---|
| Web | 7.202 / 9.253 / 11.990 | 100 / 100 | 100/100，100/100 |
| Android | 10.443 / 13.662 / 26.787 | 201 / 100 | 100/100，100/100 |
| RACore | 8.669 / 9.844 / 13.228 | 101 / 100 | 100/100，100/100 |

三端没有失败或背压；释放负载前池占用均为 [1,4,2]，四个快照负载 worker 均仍在运行；Web/Android/RACore 实际执行负载快照 1,909/2,490/1,936 次。每路是最多 10,000 次请求的有界负载，结束时取消。Android 生产路径核验两次，两次都计入；快照计数还包括该会话同期的额外 owner 读取。审计三端审批、问答、计划、中断、取消/恢复输入的命令入口：前三者依赖 GetLiveSnapshot，后三者没有额外同步读取依赖。前置快照仍是控制最低优先级，可使用审批预留容量，同一 peer 最多一个快照占槽，槽空出时审批优先；其余控制/Send 仍合计最多占一个交互槽；没有修改客户端产品代码。

`TestApprovalSnapshotPrerequisiteSurvivesOrdinaryAndBulkSaturation` 将先前反例转成正式回归。撤销快照分类后，两个池未释放期间新快照和审批各执行 0 次，目标隔离断言失败；释放后两个加密 RPC 各执行一次。上一轮 49 个有效生产代码撤销对照覆盖配额/字节例外、公平/优先级、会话上限、占槽期限、认证/同步/重复等待隔离、原字节和身份、只读在途共享、迟到结果，以及 callback/contextio 实际退出前的原槽保留。对照均成功编译并触发运行时断言；最初夹具取消返回值导致的 panic 未计为有效对照。


本轮独立审查后的回归覆盖 Send 期限内与超期仍持槽时的完整快照→审批；快照每 peer 并发上限及审批优先；callback 返回后阻塞在 endpoint 锁、此时先放弃的场景；以及发布先成立后迟到放弃的反向场景。放弃和发布在同一把运行记录锁下作一次性决定，发布方先取得 endpoint 锁；决定锁不跨持久化 I/O。副作用和只读回归都拒绝迟到成功，已放弃副作用的数据库 final 行数为零。本轮 5 个撤销对照全部成功编译并在目标断言处失败：恢复旧准入会拒绝前置快照，移除 peer 限制/优先级会违反调度断言，把决定移回 endpoint 锁前会让调用、重复等待、Lookup 及数据库再次出现 success，允许重复决定则会破坏已发布结果。没有把编译失败算作对照。

上一轮输入洪泛测量（本轮未重跑）：普通 4 槽、一个长 Send 加 64 次额外输入，100 次直接审批均获槽并完成，授槽 p99 0.007542 ms、背压 0。撤销非审批并发限制后仅 37/100 完成，回归因可用性不足失败；此项不替代三端完整流程数字。

以下恢复结果保留上一轮 `5b580cfe` 证据，本轮未重跑。恢复脚本每场景 30 样本。bulk_six/eight 现为 6/8 个普通 Rename 请求，四个实际执行、其余排队，探测为交互 Send：

| 场景 | 0c Ready / 调用 | 0c 总计 p50 / p95 / p99（ms） | 1b Ready / 调用 | 1b 总计 p50 / p95 / p99（ms） |
|---|---|---|---|---|
| bulk_six | 30/30，30/30 | 971.80 / 976.34 / 978.77 | 30/30，30/30 | 966.90 / 983.51 / 985.11 |
| bulk_eight | 30/30，0/30 | 无成功样本，3 秒等待 | 30/30，30/30 | 963.65 / 979.04 / 993.24 |

0c 数字来自上文 iMac 正式测量；本轮为 M1 Pro，本轮负载与探测命令已按分类池调整，不能把毫秒差解释为同硬件性能提升。有效结论是两个场景的交互调用均恢复可用。本轮附带丢包段仅 1 秒，不替代 0c 一小时正式测量。

真实 CLI 结果保留上一轮 `e5976cfd` 证据，本轮未重跑。使用隔离账户、数据库、状态、tmux 与当前 checkout 构建的 server/daemon，由受保护调试 helper 触发生产 Web command；不是直接界面点击。Claude Code 2.1.322 / Haiku 5.5、Codex 0.166.0 / gpt-6.1-sol，在四个实际普通回调保持占槽时，各完成两次 Send、两次真实工具审批、两次 Interrupt，共 12/12。每个操作 handler 只执行一次；输入核对真实 userMessage/回复，审批核对批准前无文件、批准后一次写入及一次 approvalResolved，中断核对原生运行 turn 和 aborted turnEnded。没有绕过 CLI 的工具拒绝或自动同意未知请求；未提交测试输入通过加密 CancelInput 取消，需独立上下文的轮次使用新的隔离会话。

本轮重新运行 Go full（31 个有测试的包）、daemon/relay/deviceauth/server/transport 五包 race、三端增强审批测量（各 1 项）、Web 类型检查及文案生成核对/lint，全部通过。上一轮 Web 全量 5,521 passed / 2 skipped、Android core 604 项及 RACore 全量主 runner 824 项的证据保留，本轮未重跑完整客户端测试集。未修改客户端产品代码或 UI，未使用模拟器、真实 CLI 登录材料或线上环境。测量 harness 已通过控制接口正常退出，本任务构建目录、合成账户材料和临时状态均已清理；全局缓存与日常环境未动。真机 Wi-Fi↔蜂窝与 DirectPath 未覆盖。


## 1. 验证等级

下文和 [plan.md](plan.md) 用同一组说法，它们不能互相替代：

| 说法 | 含义 |
|---|---|
| 自动测试 | `go test ./...`、`cd web && pnpm test`、`cd android && ./gradlew test` 或仪器测试通过 |
| 演示页 / 示例数据 | 网页的 `/?demo`、Android 的 `V8Gallery` 等用固定数据渲染，没有连 daemon |
| 真实 CLI | 连着真实的 Codex 或 Claude Code 走过操作，客户端是本机 Chrome 或 Android 模拟器 |
| 真机 | 在真手机上走过。**目前没有任何一项做过真机验收** |

## 2. 本地和端到端（P0 到 P2）

**P0 本地打通**（tag `p0`）：`scripts/acceptance.sh` 用真实的 Codex 检查发消息、事件顺序、审批的允许 / 拒绝 / 超时、中断、模型提问、重启 daemon 后会话和事件接续（需要已登录的 codex，会消耗少量额度）；rollout 解析由 `go test ./...` 的脱敏 fixture 覆盖。attach 后的使用体验和「本地先答提问」是在终端里手动确认的。

**P1 端到端打通**（tag `p1`，2026-09-29）：

- 自动测试（`internal/relay`、`internal/server`、`internal/e2e`，`cd web && pnpm test`）：加密格式在 Go 和浏览器两边一致（测试向量 `internal/e2e/testdata/vectors.json` 由 Go 生成，网页校验）；事件按序号上传和推送，daemon 断线重连后不丢不重；同一请求 ID 的指令只执行一次，daemon 重启后也一样；过期、被篡改、用别的账户密钥加密的指令被拒绝；机器离线时立即失败，重连后也不执行；没有 setup token 不能建账户，不是账户密钥签名的设备不能登记，一台机器不能写另一台机器的会话
- 本机 Chrome 对线上 server 和真实 Codex 手动走过：粘贴账户密钥后看到机器和会话，发消息后回复实时出现；审批允许后命令执行，拒绝时附的理由 Codex 能看到，不回复超时自动拒绝；中断；模型提问点选回答；daemon 停掉时显示机器离线、发消息立即失败，期间终端里的对话在 daemon 重启后补到网页上；server 的数据库和日志里搜不到消息、命令、路径和机器名的明文

**P2 可以日常使用**（2026-09-29，没有打 tag）：

- 自动测试：模型、审批模式、计划、压缩的菜单操作每一步先确认画面，认不出就按 Esc 退出，有草稿时不动输入框（`internal/daemon/control_test.go`，按实测画面模拟 Codex）；终端流的快照、输出、输入、调整尺寸，重放的帧被拒绝，终端内容不进 server 数据库（`TestTerminalStream`）；配对两端 emoji 和密钥一致，被替换的承诺在揭示前被发现，拒绝后拿不到密钥，码的次数和全局限流，Go 和网页按测试向量一致；推送只发给订阅了对应类别的设备，相同通知合并，失效的订阅被删除；移除的机器连同会话一起删除、登录失效；超大的事件被截断而不是卡住同步；取消排队的消息后它不会再写入终端
- 本机 Chrome 用真实 Codex（GPT-6-Luna，低档位）手动走过：从网页新建会话，在终端视图里用按键栏确认信任目录后第一句话自动发出；切换模型和 effort、审批模式、进出计划模式，Codex 的菜单和状态栏随之变化，`~/.codex/config.toml` 不变；计划卡片批准后开始执行；压缩后上下文从 3% 降到 0%；电脑发起、浏览器扫码加入，以及浏览器发起、电脑输码加入，两个方向都成功，两端 emoji 相同；暗色和亮色下各页面和当时的界面稿一致；从官方网页连 server 不受 AdGuard 影响
- 没覆盖：手机上的终端按键栏、推送和扫码

## 3. Claude Code

**daemon 侧**（2026-09-29，Claude Code 2.1.284 haiku，本机手动）：send 和本地有草稿时排队；`events --follow` 按顺序输出一轮；approve、deny 附理由、超时拒绝；终端里先答时收回卡片；interrupt；单问、两问、多选提问的远程回答和本地先答；计划的远程批准；切换模型和审批模式（不可用的模式报错并回到原模式）；压缩；stop 后 resume 接着同一段对话；重启 daemon 后序号接着走；`remote-agent doctor claude` 全部通过。Codex 这边 `scripts/acceptance.sh` 照常通过。

**网页上**（2026-09-29，Claude Code 2.1.284 haiku，隔离的 daemon 加入同一账户）：新建时选 CLI 和模型；信任目录的弹窗去终端处理；收发消息；审批允许和附理由拒绝；单选和多选提问；切到计划并批准；切换模型；压缩；中断；结束和恢复（恢复后接着同一段对话）；在终端里切到 accept edits 后照实显示，再切回询问；「完全放行」按会话信息置灰；haiku 的自动模式和推理强度不提供。

**daemon 侧，2.1.300**（2026-10-17，macOS，Claude Code 2.1.300 haiku；用当前 worktree 构建的二进制，独立的 `REMOTE_AGENT_HOME`、tmux socket 和临时工作目录，直连本地 daemon 的 CLI，没有连线上 server、日常 daemon 或账户）：

- `remote-agent doctor claude`：全部通过。首轮曾在「识别空输入框」超时一次，之后连续 14 次（含 8 次全新目录）全部通过，未能复现；当次据以判断的现象是 tmux 会话已随 CLI 退出而消失。手工验证到信任提示只要在它画出来之后再按 ↓、回车就不会退出（先按会落到默认的 `No, exit`）；验收脚本据此等提示出现后再按键。2.1.300 的两处适配差异见下。
- `scripts/acceptance-claude.sh`：新增的隔离入口，连续 3 遍全部通过。覆盖新建会话、发一轮并从 `events` 读回（事件顺序和回复正文）、审批允许和拒绝、单选和多选提问的远程回答、切换审批模式（ask↔plan）、切到 Plan 并批准计划、中断运行中的轮次、本地有草稿时排队再清空草稿后发出、stop 后 resume 接同一段对话（用一个暗号回问确认）、重启 daemon 后会话保留且事件序号连续无重复。
- `/model` 菜单：2.1.300 全窗口和 90×20 小窗口的真实抓屏各存进 `internal/claude/testdata/model/`，由回归测试核对整份行的解析（小窗口首尾行的 `↑`/`↓` 标记行不能被丢掉、光标行带标记也要认出）。另外用 npm 装到临时前缀的 2.1.287 抽查了 `/model` 的推理强度 ←（会两端循环）和末行的 `↓` 标记，不动用户全局 claude。
- 未覆盖：网页、Android 和 iOS 的直接界面操作；图片；auto 模式和推理强度切换；审批超时；压缩；分叉；线上 server 和日常账户。

**模型改为按具体 ID，2.1.300**（2026-10-17，macOS，Claude Code 2.1.300，Max 账户；当前 worktree 构建的二进制，独立的 `REMOTE_AGENT_HOME`、tmux socket 和临时工作目录，用**用户正常的 Claude Code 配置和登录**，没有 `CLAUDE_CONFIG_DIR` 隔离；直连本地 daemon 的 CLI，没有连线上 server、日常 daemon 或账户）：

- 逐条实测模型目录和它的行为（[notes §13](claude-code-notes.md#13-模型目录)、§1、§2、§5、§9）：`~/.claude/cache/model-catalog/…-cc.json` 的命名、字段和刷新时间；`--model <完整 ID> --effort <档位>` 照常启动（无档位的 Haiku 4.5 也接受，档位留着给之后切到的模型；超出模型的档位按上限收窄，认不出的值打印警告后忽略）；`/model <完整 ID>` 和 `/effort <档位>` 都**改全局默认**（写 `~/.claude/settings.json`），只有菜单加 `s` 只改当前会话；transcript 的 `message.model` 就是目录里的 ID（`--model claude-sonnet-5-5[1m]` 记录的也是 `claude-sonnet-5-5`），`perTurnEffort` 跟着会话的档位。测试写坏了本机 `~/.claude/settings.json` 两次（`/model <ID>` 的 `model` 键、`/effort high` 的 `modelSettings`），都用 CLI 自己的路径改回来了（菜单里的 `Default (recommended)`、`/effort auto`）；文件语义与测前一致，只留下一个空的 `modelSettings` 对象
- `scripts/acceptance-claude.sh`（用具体 ID `claude-haiku-5-5`，新增第 8 步）：全绿——新建会话、一轮收发、审批允许和拒绝、单选和多选提问、中断、草稿排队、**切换模型和推理强度（`claude-sonnet-5-5` + `low`）并核对 `~/.claude/settings.json` 未变**、切换审批模式、计划批准、stop/resume、daemon 重启后序号连续
- `remote-agent doctor claude`（私有的 daemon、状态目录和 tmux socket，工作目录在临时状态目录里；实际登录和目录）：全部通过，新增的「读模型列表」一步读到 12 个模型，「切换模型和推理强度」用目录里两个较旧的模型（`claude-sonnet-4-6` → `claude-opus-5-5`）来回切换通过
- 隔离的 `dev-env.sh` 环境（独立 RA_DEV_DIR、临时账户、server 数据库、daemon 状态目录和 tmux socket，Go 调试客户端经加密 server/daemon 操作真实 CLI）：新建会话选 `claude-haiku-5-5` + `low`（pty-host 的实际参数是 `--model claude-haiku-5-5 --effort low --permission-mode default`，终端标题写 `Haiku 5.5 with low effort`）→ 发一轮，transcript 记 `model=claude-haiku-5-5`、`perTurnEffort=low`；**中途切到没有档位的 `claude-haiku-4-5-20251001`**（菜单里 `s`，屏幕写 `Set model to Haiku 4.5 for this session only`，事件 `settingsChanged.model` 是完整 ID）→ 再发一轮，transcript 记 `claude-haiku-4-5-20251001`、`perTurnEffort=null`。全程 `~/.claude/settings.json` 校验值不变（两次切换前后各比对一次）；`model claude` 列出的 12 行与目录一致（Haiku 4.5 无档位，Opus 4.6、Sonnet 4.6 无 xhigh）
- 未覆盖：网页、Android 和 iOS 的直接界面操作（换模型、自动模式置灰仍待三端界面验收）；`standard_context` 的两种窗口在真实会话里的差别；auto 模式在具体 ID 下的 Shift+Tab 循环；目录缺失时的退化路径（只由单元测试覆盖：`TestModels` 断言无目录时报错、`TestLoadCatalogMissing`）；目录取不到时 CLI 自己的内置清单（只对着二进制和一次 `CLAUDE_CODE_MODEL_CATALOG=1` 的启动核对过）；线上 server 和日常 daemon。测试环境、tmux 和临时进程已清理；只本地提交，不推送、不发版。

## 4. 网页

**按 v1 界面稿**（2026-09-29）：本机 Chrome 上逐屏对照过 390 宽和 1280 宽、亮色和暗色；用真实的 daemon 和 Codex（GPT-6-Luna，低档位）走过配对加入、在项目里新建、信任目录的弹窗停靠后去终端处理、适配和还原终端、发消息、结束和恢复、切换审批模式。`pnpm test` 覆盖状态优先级、停靠区顺序、消息发送状态和 Markdown 渲染。

**v2 的画面，到 v7 为止**（2026-09-30，Claude Code 2.1.285 haiku，Codex 0.159.0 GPT-6-Luna low，隔离的 server、daemon 和 tmux）：

- 自动测试：`web/src/model.ts`（工具运行与待确认、队列、切换 CLI、来源）、`prefs.ts`（项目偏好的操作与冲突重做）、`devices.ts`、`quota.ts`、`attach.ts`（待发图片）、`imageview.ts` 和 `images.ts`（选图处理：转正、去元数据、压缩、JPEG 无损旋转，对 jpegtran `-perfect` 逐个系数比对）的规则，以及对 Go `v2-vectors.json` 的签名、新用途密钥与信封
- 逐屏对照：本机 Chrome 上 320 / 390 / 900 / 1280 宽、亮色和暗色；v7 另对照了设计稿的手机画面（304 宽）亮暗两套和宽屏 1176 / 900 宽截图，并查了 320 宽和放大 30%
- 真实 CLI：新项目选目录后新建两个 CLI 的会话，信任弹窗用按键栏处理；耗时 Bash 在结果返回前显示命令和计时；Claude Code `Read` 与 Codex `view_image` 的预览和大图（显示版解密后按文件头核对）；带方向标记和 GPS 的 JPEG 以原图发出后，电脑上是转正且没有 EXIF 的文件，模型读出图案；新建会话第一条消息带图；终端里留着草稿时消息排队，从队列取消；两个网页客户端（不同来源即不同设备）用配对码加入、改名同步、另一端发的排队消息显示发送者和全文、另一端取消后本端提示、另一端允许的审批显示「已允许 · 第二浏览器」、项目偏好改动实时推到另一端；本地 `remote-agent send` 的消息标为「本地终端」
- v5 的复查见 [browser-notes](browser-notes.md#v5-界面复查)

**网页动效**（2026-11-10，按 design-system §4 动效）：本机 Chrome，390×844 和 1440×900，亮色、暗色和「减少动态效果」；隔离的 server、daemon 和 tmux，Claude Code（Haiku）真实会话走发消息、审批停靠区出现和处理完消失、工具行、「本轮用时」、「回到最新消息」，另用演示页（`?demo`、`?demo&history=200`）走输入框多行增高、附件托盘、弹层、宽屏菜单、选中滑块、状态图形换形。逐帧证据是页面里每帧（rAF）记下的位置、透明度、位移和滚动余量，外加间隔 60–80ms 的截图；时长和曲线用 `getAnimations()` 核对。已确认：发送时输入框回落、新气泡上移淡入、状态小字收拢，停靠区出现和消失时聊天区同步让位且贴底余量每帧不超过 1px，弹层 280ms 升起、224ms 落回，减少动态效果下只剩 120ms 以内的淡入淡出，打开真实会话和 200 条的长会话时没有行播放进入动画（向上加载更早记录只有 `motion.test.tsx` 的单元测试，没有在浏览器里翻过分页）。没覆盖：触屏真机；停靠区出现的最初一两帧只有数字没有截图；会话行的增减重排只有淡入，没有位置过渡。

**网页刷新后的列表滚动**（2026-11-11，同一台本机、隔离环境和真实 Claude Code 会话：30 个事件、199 个事件、384 个事件各一，手机 390×844、宽屏 1440×900 和「并排」，直接刷新、从主页点进、每次响应延迟 300ms 的慢网）：修复前刷新一个长会话，列表要落到底部 4 到 10 次，最大一次位移约 11000px，中间有两段没有任何行的空白帧；原因是历史分页补进来时虚拟列表重算估高，条数过 100 时把普通列表换成虚拟列表，以及从缓存读出的「电脑不在线」卡片换成输入框使可视高度变化 76 到 98px。修复后不管哪种视口、入口和网速，可见的帧里都没有位置变化（每帧 rAF 数字和截图条见 `tmp/ra-redesign/motion-web/reload-*`）；加载未完成时显示骨架。没覆盖：触屏真机；带图片的会话（图片高度未在这个环境里复现）。另有一个与滚动无关的现象：约十分之一的刷新里，第一轮历史加载在重连时被放弃，`loaded` 一直不为真（缓存内容照常显示），列表靠「静止 1 秒后显示」的兜底露出（已在后面的「网页性能审计」一节修掉）。

**网页换新版本**（2026-10-15）：本机 Chrome，用开发模式构建两版演示页（入口脚本不同），放在本地静态服务器上替换。页面只改地址的 `#` 部分（相当于切回前台，不重新加载）时不会自动发现；点设置页「检查更新」后首页侧栏和设置页都显示「新版本已下载」，点「重新加载」一次就跑上新版；再查显示「已是最新版本」；停掉服务器再查显示「没能下载，稍后再试」。慢速和卡住的下载只有 `web/src/sw.test.ts` 的单元测试（超时重试、并行、取不全不换页面），没有在真实慢网下验证；手机 PWA 切回前台的自动检查没有真机验证。

## 5. Android

都在模拟器（API 36，Google Play 镜像）上做，实测细节见 [android-notes.md](android-notes.md)。

**A1 到 A5**（2026-09-29，本机独立的 server 和 daemon）：

- 自动测试：`cd android && ./gradlew test` 跑 `vectors.json` 和反向向量 `kotlin-vectors.json`（Go 的 `internal/e2e`、网页的 `kotlin-vectors.test.ts` 也校验它）；`:core` 的集成测试在 JVM 上起真实的 Go server 和假 daemon，覆盖同步和推送、指令转发和机器离线、终端流、配对、server 重启后不丢不重
- 模拟器上走过：输码配对（电脑发起）和 App 发起、电脑输码加入，两边 emoji 一致；会话列表、项目页、聊天；发消息收到回复；审批在停靠区允许、附理由拒绝，在通知里允许和拒绝，推送点开直接进审批页；Claude Code 的多选提问；中断；结束和恢复；切换审批模式；在项目里新建 Codex 和 Claude Code（haiku）会话，信任目录的弹窗去终端用按键栏处理；终端的输入、按键栏、键盘弹出和旋转不改远端尺寸、适配和还原；server 停掉再起，断线期间的事件补齐且不重复；App 进程被杀后收推送、重开后先显示缓存；移除设备；亮色和暗色
- 推送：用真实的 Firebase 项目联调，server 用 FCM HTTP v1 发送，App 在后台和进程被杀后都收到并解密；通知默认只写通用文案，设置里打开后才有命令和按钮
- R8：`minified` 构建类型（release 加允许明文 HTTP）走过同样的流程
- 终端字体与字号的模拟器验收见 [android-notes §2](android-notes.md#2-termux-终端组件)
- 没覆盖：终端输出积压后断开重连的逻辑没有用真实的大量输出触发过；中文输入法、设了锁屏时的通知按钮

**v2 的画面**（2026-09-30，Claude Code 2.1.285 haiku，Codex 0.159.0 GPT-6-Luna low，隔离的 server、daemon，包名 `.v2dev` 的副本，debug 和 R8 的 `minified` 各走一遍）：

- 自动测试：`:core` 的 `Model.kt`（工具与队列状态）、`Prefs.kt`、`Images.kt` 有 JVM 测试；集成测试对真实 Go server 验了图片存取、两个客户端并发改项目偏好、客户端改名同步
- 真实 CLI：工具开始即显示和计时、并行调用、Claude Code 自己转到后台的命令标为待确认；独立中断入口；审批停靠和允许；Claude Code 多选「提交 N 项」、计划「继续规划」、Haiku 不提供自动模式；常用、移除和撤销、恢复，隐藏项目的会话仍在主页；设备目录、客户端改名、设备默认模型、额度页；Claude Code `Read` 的图片预览、大图、保存和分享；从手机给两个 CLI 各发两张图（带方向标记的 6.7 MB 照片压成 669 KB 并转正）、原图 8.9 MB 分块上传后转正且没有 EXIF、新建会话第一条消息带图、进程被杀后待发图片从加密存储恢复并重传
- 实测见 [android-notes §6](android-notes.md#6-v2-客户端)；v5 的复查见 [android-notes §7](android-notes.md#7-v5-界面复查)

**v7 的画面**（2026-09-30，示例数据）：仪器测试 `V7Gallery` 以固定示例数据渲染 29 个手机画面的亮暗两套，在 304×644 dp 的模拟器显示上截图，与设计稿同一画面并排核对，并在字号 130% 下检查不溢出，见 [android-notes §9](android-notes.md#9-v7-界面还原)。没有连真实 CLI。`V7Gallery` 之后删除：它的画面都在 `V8Gallery` 里，旧的「详情」按钮用例也早已失效。

**v8 的画面**（2026-09-30，示例数据）：JVM 测试覆盖待发状态、模式与项目设置冲突重做；`V8Gallery` 在 API 36 模拟器上通过 33 个亮暗画面测试，130% 字号下抽查截图，见 [android-notes §10](android-notes.md#10-v8-界面还原)。连真实 CLI 的部分见下一节。

## 6. 网页和 Android 同时操作（v8）

2026-09-30，隔离的 server、daemon 和 tmux，网页（本机 Chrome）和 Android（API 36 模拟器，`.v8e2e` 副本，配对码加入）同一账户，连真实 CLI（Codex 0.159.2 GPT-6-Luna low，Claude Code 2.1.285 haiku）：

- 新项目在项目设置里选 CLI、模型和「询问」后发第一句话直接新建，默认完全放行时不再确认；项目设置改动同步到另一端
- 运行中点 ↑ 插入这一轮、长按（网页 Alt+Enter）排到这一轮结束后，回复分别落在同一轮和下一轮
- 待发气泡就地取消（网页、Android），另一端的消息标出来源
- 中断后排队的消息暂停，点「发送」发出
- Claude Code 运行中收进它自己队列的消息（`HELD_BY_CLI`）用命令行撤回，确认之后没有发出；网页上这条路径与排队消息的取消用同一个指令

## 7. 会话里的图片（daemon、server）

2026-09-30，隔离的 server、daemon 和 tmux，Codex 0.159.0 GPT-6-Luna low，Claude Code 2.1.285 haiku，测试客户端是 `internal/remoteclient`：

- 两个 CLI 各新建一个第一条消息带图的会话；Codex 空闲时发两张图，Claude Code 运行中发两张图
- 3.8 MB 和 4.3 MB 的图显示版都在 1 MiB 以内；11.6 MB 带 GPS 的原图在两个 CLI 的记录里都没有 EXIF
- 电脑终端里显示 `[Image #N]`，模型都读出了图里的字
- Codex 的 `view_image`、生成图，Claude Code 的 `Read`，以及两个 CLI 在终端本地粘贴的图都带预览和大图
- 第二张图丢失时不提交并清空输入框；粘贴中途杀掉 daemon，重启后清空并记为失败；注入期间本地敲的键在提交后出现在新输入框里
- 18.9 MB 的 rollout 行照常解析
- server 数据库和 WAL 里没有正文、路径和图片明文

## 8. v9 以后的界面改动

这些改动两端都已实现，但验证只到下表的程度，没有逐屏对照界面稿，也没有连真实 CLI 复验。

| 改动 | 网页 | Android |
|---|---|---|
| 会话标题取首句并单行；「＋」直接选图片，模式、模型和上下文移到 ⋯ 菜单；额度、图片存储和外观精简；宽屏设置页限制列宽（v0.8.1 到 v0.8.6） | 本机 Chrome 1488 宽暗色下看过设置首页，其余只过自动测试 | 模拟器上跑过 `LayoutTest`，其余只过自动测试。只有设置、电脑详情和额度页限制了列宽 |
| 项目设置各子页的「完成」直接保存并关闭（v0.8.11） | 自动测试 | 自动测试 |
| 默认模型可以单独选推理强度 | 自动测试 | 自动测试 |
| 会话重命名（v20）。daemon 和中继只过自动测试，没有连真实 CLI 和线上 server 走过 | 自动测试，加演示页上点过：菜单、预填并全选、保存后导航栏更新 | 只过自动测试 |
| 分叉会话（v25）。daemon 在隔离环境里连真实 CLI 走过（2026-10-03，Codex 0.159.2 GPT-6-Luna low、Claude Code 2.1.287 haiku，本地命令 `remote-agent fork`）：没发过消息和运行中时拒绝；分叉后历史完整、不重复，新会话记得原对话，两边各自继续互不影响；分叉的分叉；结束后恢复；对已退出的会话分叉；Claude Code 分叉后没发消息就重启 daemon，再发消息历史仍不重复。没覆盖：经线上 server 从客户端发起、带图片的历史、推送 | 自动测试，加演示页上用 DOM 操作走过（宽屏 1680，暗色）：菜单项、置灰原因、「正在分叉…」、跳到新会话、分隔行链接回原会话、列表里的「分叉」；没有截图比对，手机宽度没看 | 单元测试和 lint，没有上模拟器 |
| 额度的重置时间写成「还有多久 · 哪一天几点」（v20） | 自动测试，加演示页上看过 | 只过自动测试 |
| 后台推送不可用时静默降级，状态写在通知设置分组下方 | 不涉及 | 本地夹具和模拟器布局，见 [android-notes §4](android-notes.md#4-fcm) |
| 新会话设置摘要改成按钮，只有完全放行标红 | 自动测试 | 自动测试 |
| Claude Code 的上下文窗口是项目设置首页的一行，默认 1M、可选标准 200k | 演示页点过 | 只过单元测试 |
| 客户端被移除后整屏提示「已被移出账户」，停止重连（v24）。没有在真机和线上 server 上走过 | 自动测试（假的登录回答），加演示页 `?demo&conn=removed` 上看过布局 | 自动测试：连真实 Go server，由另一个客户端移除后进入该状态；画面只编译过，没在模拟器上看 |
| 新建时在输入框旁选 CLI，项目设置里每个 CLI 各存一套（v26）。没有连真实 CLI 和线上 server 走过，两端之间的偏好同步也没有实测 | 自动测试，加演示页上走过（2026-10-04，手机 390 宽和宽屏 1200，暗色）：切换后摘要和导航栏跟着变、草稿保留，项目设置按 CLI 分标签，只装一个 CLI 的机器不显示切换；亮色没看 | 单元测试，instrumented 测试只编译，没有上模拟器 |
| 主页和宽屏侧栏改成按范围列出的会话时间线，带按标题筛选（v27）。没有连真实 CLI 和线上 server 走过 | 自动测试，加演示页上看过（2026-10-04，宽屏 1280 和手机 390，暗色）：全部项目和单个项目两种范围、范围菜单和弹层、宽屏主区域跟随范围；亮色、200% 字号和滚到底加载没看 | 单元测试，instrumented 测试只编译；没有上模拟器，范围标题、弹层、筛选框和大字号都没目测，演示画面（Gallery）没有加 v27 的画面 |
| 新会话的设置摘要：只写审批模式、机器和模型，只有一台机器时不写机器名，放不下时先省略机器名，宽屏上和 CLI 切换同高（v28） | 自动测试，加演示页上量过布局（2026-10-04，宽屏 1680，暗色）：摘要高 36；把机器名换成超长的，只有机器名被省略，模型完整（量的时候摘要里还有推理强度，之后才去掉）；手机宽度、亮色和 200% 字号没看 | 只改了拼接规则，单元测试；没有上模拟器 |
| 图标全部换成 Lucide，状态点画成实心圆（v29）。只换画法，没有连真实 CLI | 自动测试，加演示页上看过（2026-10-04，本机 Chrome）：手机 420 宽暗色的主页、设置、运行中的会话、排队的消息、终端按键栏、项目设置，宽屏 1280 亮色的侧栏和终端；手机亮色、200% 字号、图片查看器和配对页没看 | 单元测试和 lint；`Icons.kt` 的路径数据和 lucide-react 1.52.0 逐条比对一致；API 36 模拟器上用 `V8Gallery` 截图看过亮暗两套的主页、设置、项目设置、项目管理、运行中的会话和终端按键栏。`V8Gallery` 的 `terminal` 和 `queueSendMenu` 两项没通过（找「终端」找到两个节点、找不到「发送」），涉及的代码这次没有改，没有在改动前的版本上复跑确认；其余画面和大字号没看 |
| 协议版本 3：会话列表分页、信封内层压缩。线上升级走过一次（2026-10-05，v0.24.0）：已有数据库手工加列后新 server 正常启动，daemon 重连后 157 个会话里 151 个已结束的都补上了结束时间 | 自动测试：分页、按 ID 取、重连对账、取页与重列的先后、失败退避，用假的 server；压缩往返和 Go、Kotlin、浏览器之间的互通向量。线上账户里走过（2026-10-05，本机 Chrome，宽屏 1280，暗色，一个项目 81 个已结束会话）：第一屏 30 个并写「共 81 个」，滚到底取完全部；按标题筛选取完后给出结果；打开一个近 7 天前结束的会话能看到历史；运行中的会话照常更新。按 ID 取不在已取范围内的会话、多个项目、断线重连、Safari 都没看 | 单元测试，其中分页的 9 个连本仓库构建的 Go server 跑（120 个已结束加 2 个未结束）；压缩只在 JVM 上验证，没有在 Android 运行时上跑；没有上模拟器，「正在读取更早的会话…」「正在读取这个项目上次的设置…」等新文案没目测 |
| 断线提示分清本机网络不通、连不上服务器和电脑不在线（v30）。没有连真实 CLI 和线上 server 走过，也没有在真机上断网试过 | 自动测试（假的 WebSocket 和定时器：刚断开不下结论、10 秒后算连不上服务器、没网立即提示、状态词变「未连接」），加演示页上读过页面文字（2026-10-06，本机 Chrome 宽屏，`?demo&conn=nonetwork\|noserver\|reconnecting\|fail`）：提示条、侧栏状态词、导航栏第二行、详情展开和电脑不在线的会话；没有截图看样式，手机宽度没看 | 自动测试：连真实本地 Go server，停掉后先是等待、过了宽限算连不上服务器、状态变「未连接」，重启后恢复；系统报告没网时立即提示；解析失败的错误归为本机网络不通。提示条、详情弹层和状态卡只编译过，没有上模拟器或真机 |
| 会话的视图记在本机；宽屏会话顶栏并成一行；聊天开头只留一行「开始时间 · 目录」 | 已实现 | 只有视图记忆（没有宽屏布局，也没有会话开头这一行） |
| Android 已有更新或已下载时再次检查（v42）。四个状态见界面稿 #update-recheck | 不涉及 | 单元测试：`UpdaterTest` 覆盖换掉旧更新但不删除系统可能仍在读取的包、同一发布版保留已校验的包、失败保留原状态并只对手动检查写原因、重试、自动检查保持沉默、检查中不换屏幕上的版本、6 小时间隔；`UpdateTextTest` 覆盖文案。Pixel 3 上独立 `.updatetest` 应用的七个更新状态测试通过（含暗色 200% 字号），`V8Gallery` 四种画面亮暗共八张截图已生成并抽查；使用注入状态，没有连日常账户、覆盖安装正式 APK 或真实系统权限往返。权限返回等待检查及丢弃过期请求由单元测试和代码审查验证 |

## 9. 定时任务（daemon）

Go 测试覆盖绑定轮次、创建幂等、修订冲突、重启、dispatch 边界无法确认、遗漏周期、次数限制、取消和输入暂停；MCP 协议测试验证工具发现、参数传递及没有 server instructions。真实 Codex 和 Claude Code 上的执行验收见 [codex-notes.md](codex-notes.md) 和 [claude-code-notes.md](claude-code-notes.md)。

## 10. 复现时用得上的办法

- **网页的演示页**：`cd web && pnpm dev` 后打开 `/?demo`，用假数据看所有画面和状态，不连 server，不进构建。`&conn=`、`&term=closed`、`&empty=`、`&prefs=fail|unsupported`、`&devices=unsupported` 等参数切换各种情况，见 `web/src/dev/demo.ts`
- **在真实 CLI 上造出排队的消息**：先在终端里敲一段不发送的草稿，再从客户端发消息。daemon 不覆盖草稿，消息留在队列里
- **隔离环境**：验收用独立的 server、daemon（另一个 `REMOTE_AGENT_HOME`）和 tmux socket，不动日常使用的那一套；Android 用改了包名的副本
- **模型**：Codex 用 GPT-6-Luna 低档位，Claude Code 用 haiku，额度消耗最少

## 断网重连（2026-10-06，协议 4）

自动故障测试：Go relay 在本地 HTTP 升级成功但收不到 `Ready` 时超时重连，并补齐事件；server 在无账户活动时持续发送应用心跳。网页模拟不返回关闭回调、终端握手超时与取消、旧连接迟到帧、网络恢复时替换假在线连接、静默断线、历史补齐阻塞时心跳仍到达、登录和历史 RPC 不返回后超时恢复。Android 对真实本地 Go server 和本地 WebSocket 故障夹具验证就绪超时、登录超时、重复网络回调只留下一个当前流、在线换流后事件不丢不重。

在修复前版本运行新增测试，确认缺少就绪期限、网页关闭回调缺失、静默断线、登录及历史请求挂起和终端握手挂起均能被检出；Android 的重复网络回调测试实际打开 5 条流，修复后为 1 条。

通过 Go 全量测试及 relay/server race 测试、网页 428 项测试与构建、Android core 179 项、terminal 1 项、app 91 项测试及 debug APK 构建。上述自动故障由本地夹具模拟；线上验收见下文，真实手机 Wi-Fi/蜂窝切换尚未验证。

**线上端到端验收**（2026-10-06，v0.25.0，`ea7ba92`）：server 部署到官方中继的现有容器，正式网页部署到 Cloudflare Pages，本机 daemon 安装并重启。三端运行版本与源提交均核对一致；已有 tmux 会话重新挂接并继续运行。server 的旧镜像保留用于回退。

本机 Chrome 已配对客户端 → 线上 server → 本机 daemon → 真实 Codex 0.159.2（GPT-6-Luna low），专用空目录会话：

- 网页发送只要求回复标记的消息，收到 `RA-E2E-BASELINE-OK`。
- UTC 13:21:18–13:22:38 暂停 relay 容器 80 秒：TCP 保持但无应用帧，未切断电脑 Wi-Fi。期间本地 CLI 发消息并产生 `RA-E2E-DURING-OUTAGE-OK`。网页显示重连中，daemon 的 ping 超时使旧流失效；恢复容器后 daemon 在 13:22:56 连回，网页无刷新补齐离线回复。
- 网页再次发送，收到 `RA-E2E-AFTER-RECOVERY-OK`。另重启 relay，server 日志确认新终端流建立；从 Chrome 终端输入，收到 `RA-E2E-TERMINAL-OK`。
- 截止最后一轮结束，本地 37 条事件序号连续、无重复；四个标记回复在本地记录与网页中均各一次。

Android 正式 APK 的 SHA256SUMS 校验通过。现有模拟器的旧应用签名与正式 APK 不一致，保留应用数据并升级到同源码的 debug APK（versionCode 72）；没有卸载旧应用。模拟器窗口无法由当前 UI 工具控制，因此 Android 界面端到端、正式签名 APK 真机安装、真实手机 Wi-Fi/蜂窝切换均未验收，不能把此次 Chrome 结果当作这些项目通过。

**回复正文按 design-system 第 7 节重画**（2026-10-08，界面稿 v31）：两端改成同一种读法，由 `testdata/markdown/cases.json` 约束（块 43 条、行内 36 条、数量列 29 条、加粗小标题 9 条），网页的 `markdown.cases.test.ts` 和 Android 的 `MarkdownCasesTest` 逐条比对。

- 网页：`pnpm test` 558 项通过，构建通过。本机 Chrome 里用真实的 `Markdown` 组件和样式表渲染日常、拥挤、边界三组内容，看过 390 宽亮色和暗色、760 宽亮色，点过「展开全文」和「收起」。
- Android：`:app:testDebugUnitTest` 97 项通过；API 36 无窗口模拟器上 `MarkdownOnDeviceTest` 3 项（设备自己的正则读法和网页一致）和 `MarkdownTableLayoutTest` 10 项通过，看过亮色整页、嵌套和宽表格的截图。
- 没覆盖：没有连真实 CLI 的会话逐屏对照；复制按钮没有在真机和网页的真实点击下验证剪贴板内容；200% 字号只有表格的仪器测试覆盖；Android 上行内代码的底色不占排版宽度，紧贴字母时会伸到相邻字符下面。

**回复正文在真机上看过，并加大会折行的列表的项间距**（2026-10-08，v0.27.0 的正式 APK 装在 Pixel 3、Android 11 上，界面稿 v32）：配对后打开一个真实的 Claude Code 会话，看过标题、段落、列表、表格和行内代码，亮色。发现各项折成两三行的列表读起来像一整段，于是改成这类列表项间距 8，由共用样例里新增的 `looseList` 一组（20 条）约束；改后网页 `pnpm test` 579 项、Android `:app:testDebugUnitTest` 98 项通过。真机上仍没看过代码块、任务列表、diff 和暗色。

**新项目选好目录后就列出来**（2026-10-09，界面稿 v33）：只过自动测试。网页 `flows.test.tsx` 用演示数据走「新项目… → 选目录」，核对项目设置里存了所选机器、清掉页面内存后项目仍在选择器里、项目页写「这个项目还没有会话」，以及选已有项目的目录不改它的项目设置；`paging.test.ts` 和 Android 的 `SessionPagingTest` 核对列表规则（有会话的项目不受影响、机器已不在的不列）。没覆盖：真实 server 上刷新和另一端同步、Android 界面。

**项目列表统一、移除不可撤销、连接检测**（2026-10-10，界面稿 v34）：

- 网页：`pnpm test` 587 项通过。`flows.test.tsx` 核对三处列表的分组、行文字和「新项目…」逐字相同，移除要先确认、取消不移除、确认后没有撤销，项目设置里的移除走同一个确认并回到主页，已移除的目录用「新项目」再加回到列表，断线时两项操作禁用；`conncheck.test.tsx` 核对三次取居中、慢的标「较慢」、服务器没回应时不测电脑。演示页（本机 Chrome，手机 390 宽，暗色）看过项目管理、⋯ 菜单、确认框、范围菜单、选项目、项目设置和连接检测；宽屏、亮色和 200% 字号没看
- Android：`:core:test` 和 `:app:testDebugUnitTest` 通过。API 36 模拟器上 `V8Gallery` 的 `scopeSheet`、`pickProject`、`manage`、`manageMenu`、`manageRemove`、`hiddenProject`、`newSettings`、`connCheck` 八项通过，看过亮色截图；连接检测在示例数据下只能看到服务器连不上的样子
- 真机（v0.28.0 的正式 APK 覆盖安装在 Pixel 3、Android 11 上，连线上 server 和真实账户，亮色）：范围菜单和项目管理列出 11 个项目，带搜索，没有常用项目时不写分组标题；⋯ 菜单和移除确认框打开正常，确认框点了取消，没有真的移除；设置 › 连接检测测出服务器 50 ms、电脑 146 ms。「再测一次」按钮在弹层里看不出底色，没有查原因
- 没覆盖：真机上真的移除再加回、从项目管理里加新项目；两端在另一客户端同时改列表时的表现；连接检测在弱网和服务器真的很慢时的读数；网页没有部署到线上，线上只核对了 `/healthz` 对网页域名带跨域头

## 11. iOS

### CLI 的标（2026-11-11，v0.63.0 之后的任务代码）

Xcode 27.0、iOS 27 的 iPhone 18 Pro 模拟器，示例数据（`-demo crowded`，没有连 server、daemon 和真实 CLI），亮色和暗色。截图是启动参数直接打开的画面，不是手指点出来的。

- 看过：主页范围下的会话行第三行（Codex、Claude Code、Antigravity 三个标，标与文字基线、间距、大小），单一 CLI 的范围不出标也不写 CLI 名；新任务页的 CLI 胶囊；项目页底部选 CLI 的分段条；会话 ⋯ 菜单的第一行；设置里电脑卡的三行额度。标都跟着文字变色，暗色可读。
- 自动测试：SVG 路径解析（相对命令、数字连写、圆弧标志位、不认识的命令给 nil），三个标各自落在自己的 viewBox 内且铺满，`sessionRowText` 的 CLI 与读屏文案；`swift test`（RACore 等共 654 项）和 `xcodebuild build test` 全部通过。
- 没看：新任务页 CLI 胶囊点开后的系统菜单（菜单项里的标是模板图片，没有手指点开，没有截图）；大字号（辅助功能字号）和真机；暗色只看了主页、设置，新任务页和 ⋯ 菜单只看了亮色。没有连真实 CLI 和线上 server。没加标的地方（网页也没加）：定时任务里选 CLI 的分段条和「CLI」行、电脑详情和额度页里的 CLI 名、各处正文里提到的 CLI 名。

### Release 本机卡顿诊断（2026-11-06）

自然复现仍未取得，决定在正常使用的 Release 中保留最小本机数值诊断，以取得下一次卡死前的输入与更新序列；这不是聊天卡死修复。设计和隐私边界维护在 [iOS 客户端设计](ios-client.md#本机卡顿诊断)，文件取回步骤见 [development](development.md#ios-卡顿诊断)。本轮未使用手机，不重新做真机复现，也未安装 Release 包。

验证覆盖缓冲回绕、并发追加与快照、后台布局 scope 不污染主线程 scope、五秒计数不随环形数据淘汰、相对时间、非有限数值标记、假主线程停顿只生成一个文件、恢复更新原文件、旧 ping 不影响新请求、暂停与五份保留。报告 JSON 的所有值都为数值、数组、对象或空值，接口不接受消息正文或字符串标识。

在 Apple Silicon Mac 上，`swift test --package-path ios/RemoteAgentCore -c release --jobs 4 --filter ChatDiagnosticsTests/appendMicrobenchmark` 预热 10,000 次、测量 300,000 次：追加约 35 ns/条。事件槽 80 B，4,096 槽为 320 KiB，另有固定计数桶；不代表 iPhone 的实测开销。主线程追加不分配字符串，不编码 JSON、不写磁盘。模拟器原有混合行／历史补齐／变高回复基线继续通过。

iOS 27 模拟器验证默认路径位于 App 数据容器内，目录确实排除备份。实际启动示例 App 后，后台 ping 正常且没有报告；使用调试器允许其它线程运行、受控阻塞主线程约四秒，后台在未回复约 2.16 秒时生成一份报告，恢复后同一文件记录约 4.05 秒持续时间，保存 4,096 条事件，JSON 仅含数值。这是诊断线路的受控验收，不是原卡死的复现。假报告已移出容器，本次启动的模拟器已关闭。

完整检查：`swift test --package-path ios/RemoteAgentCore --jobs 4`，Markdown 17 项、RACore 646 项（含一项 opt-in 跳过）通过；`xcodebuild -quiet -collect-test-diagnostics never -parallel-testing-enabled NO -jobs 4 -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent -destination 'platform=iOS Simulator,name=iPhone 18 Pro' build test`，App 构建与 423 项 / 468 次运行通过。独立 DerivedData 的 `Release` / `generic/platform=iOS` 开发签名构建通过，检查 entitlements 确认 `get-task-allow = true`；没有安装到设备。

对先前收集的 runner / diagnose 日志再次核对：testmanagerd 控制服务连接成功，随后 runner 的 IDE DTX 控制通道请求被拒绝，并在测试函数之前退出 code 74。日志的 `automation mode = 1` 位于 `XCTCapabilities` 能力协商字典，不是「Enable UI Automation」设置快照；未找到开关关闭或授权拒绝的明确记录。已有 Developer Mode 为 enabled 的记录也不能证明 UI 自动化开关开启。**把 code 74 归因于该开关关闭仍是猜测，不是已证明的原因。**

### 聊天滚动卡死复查（2026-11-06）

基于 v0.55.0 的任务代码，重新检查包含 v0.54.2 的七份 iPhone 13 / iOS 18.5 watchdog 报告。新增报告的主线程在 `DynamicPreferenceCombiner` → AttributeGraph → `ViewGraph.updateOutputs` → `_UIHostingView.layoutSubviews`，旧报告还包含 lazy stack 的放置与索引解析。报告没有提供连续的几何值、状态写入或视图失效记录；它们支持继续调查布局路径，但**不能证明哪个值反复变化，也不能区分布局反馈、SwiftUI 内部计算不收敛和一次耗时很长的布局**。原始报告不入库。本轮未改产品代码，没有把另一条可疑路径当作已经证明的根因。

对当前实现逐条作了静态核对；下表中的「可能」均不是永久卡死的复现：

| 路径 | 写入和后续读取 | 本轮确认的边界 |
|---|---|---|
| 每行 `InSight` | 行相对 scroll view 的 frame → `tracker.inSight`；`Keeping.mark` 在 body 中遇到新的 joins 时读取 | 字典有 `@ObservationIgnored`，写 frame 本身不使 body 失效；不能据此排除 SwiftUI 几何依赖自身的问题 |
| `Keeping` 的 scroll geometry | offset / content size / viewport → 普通 `Place.sight`；有历史目标时调度修正，再写 `ScrollPosition` | sight 不是 observable；修正 → 滚动 → 新 geometry 的闭环仍在，已有 8 次上限和 1 秒结束逻辑，本轮未新增或改动这些机制 |
| 整个 lazy stack 的 global frame | height / maxY → tracker 普通字段 → follow 请求 → `scrollTo` | 布局输出确实能再请求滚动；v0.54.2 已把请求排到布局事务外，并在执行时复查，不等于证明 lazy layout 内部会收敛 |
| 底部 inset 的 minY | → `tracker.floor` → 同一 follow 入口 | 和 content frame 分别送达，未取得真机卡死时两者的时序和值 |
| `fresh` / `away` | tracker 的几何判断 → observable 值 → jump pill | pill 在 overlay 中，不占聊天高度；只有阈值状态变化才发布。后续真机记录到收敛的 `away` 往返，没有不收敛证据 |
| `paneHeight` | pane 的 size.height → State → `chatHeight` 环境 → `PendingDock.room` | 行不读取该环境；dock 的高度上限会影响 inset 和 viewport，未证明 pane 自身高度因此反复变化 |
| dock body 的高度 | 内容高度 → `bodyHeight` → 内层 ScrollView 的 frame.height | 这是测量后再布局；内层内容沿滚动轴测量、宽度由外部给定，未观察到不收敛 |
| 键盘 | safeAreaInsets → `KeyboardTrack.inset`；UIKit layout guide → overlap / base → lag → 底栏 offset | offset 不占布局空间；真机测到 guide / inset 先后到达时底栏短暂往返，交互式手势仍未覆盖 |
| 计划行 `CutText` | shown / whole → `cut` binding → `PlanCard` 的展开按钮 → 行高度 | 确有第二次布局；lazy 行离屏回收后测量状态可能重建，尚未证明回收与高度变化构成振荡 |
| Markdown 表格 | 横向 ScrollView 的 width → viewport → 列宽和行高；横向 geometry → more → mask | width 来自外部视口，不是表格内容宽度；mask 只影响绘制，未观察到宽度振荡 |
| `EndAnchored` / `scrollPosition` | initialOffset、sizeChanges、alignment 和绑定参与系统的位置计算 | 包含框架自己的估算和锚定，报告无法说明内部依赖是否成环；未把它归罪于某个 App 状态写入 |
| 手势、消息和定时跳转 | scroll phase → interaction；rows / joins / pending → tracker；跳转输入 → `scrollTo` / appliedScheduledJump | 手势期间推迟前缀安装；定时跳转由 run ID 防重入。这些入口保留，未用示例数据声称验证真实 CLI |
| 其他被怀疑的折叠组件 | `ClampedCode` 的自测量；`ScheduleResultBody` 的 block heights | 前者用于首页 attention card，后者用于定时结果卡；两者都不是 `ChatPane` 中的聊天行。`ScheduledChatRow` 自身只随用户展开，无几何回写 |

新增 `mixedRowsSettleAfterHistoryStreamingAndViewportChanges` 基线：480 条计划、表格、回复和工具记录，分批补齐前缀，固定行 ID 的回复增量追加，开启问题 dock，改变视口大小，分别用普通字号和辅助字号。停止外部输入后检查 content size / offset 静止。它直接挂载 `ChatPane`，但以 `setContentOffset` 驱动，**不是手指或惯性滚动，也不是已知失败用例的回归**。初版 fixture 没有提供 live snapshot，未显示问题 dock；修正 fixture 后才计入该项覆盖。

检查环境为 Xcode 27.0、iOS 27.0 的 iPhone 18 Pro 模拟器。`swift test --package-path ios/RemoteAgentCore --jobs 4` 通过：Markdown 17 项，RACore 报告 637 项，其中 opt-in 的 `realDaemonCliRoundTripAndRemovedMachineArchiveRejoin` 跳过。`xcodebuild -quiet -collect-test-diagnostics never -parallel-testing-enabled NO -jobs 4 -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent -destination 'platform=iOS Simulator,name=iPhone 18 Pro' build test` 构建与测试通过，421 项，含参数化共 466 次。相关滚动实现与 v0.54.2 相同，因此这是**现有实现的基线通过，没有修复前后对照**。

另从当前 checkout 启动隔离 server、daemon、临时账户和独立 tmux，运行真实 Codex 0.166.0 / GPT-6-Luna。账户创建、配对和第二条草稿由现有 DEBUG 入口准备；第一条草稿由临时 XCUITest 键入，两次发送均由 XCUITest 点按可点击的发送按钮。daemon 的两个用户事件均标为 `ORIGIN_KIND_CLIENT`，两次回复的末尾标记都返回。第一条回复约 10,900 字符，包含 80 个编号段落和表格；第二条请求 100 个编号句子和表格。

临时 XCUITest 的有效手势测试通过：第二次发送后，在屏幕上部的可见聊天区域做 30 次快速往返拖动，五次聚焦输入框后再做慢速下拖，并检查草稿没有被手势改写。初轮使用整个 scroll view 的辅助功能 frame，截图显示部分手势误入键盘，不计作可靠手势覆盖；另一次用输入框 frame 限定范围的驱动因无效坐标断言失败，也不是卡死。最终有效驱动避开这些坐标，截图可见键盘和回看位置上的新消息 pill。另一个临时 XCUITest 直接点按该 pill，确认第二次回复末尾标记可见且可点击；两项分别单独运行通过。临时账户的本机存储已退出清理，隔离 server、daemon、tmux 和本次启动的模拟器均已停止；临时 UI test 工程与结果仅保留为本地证据，不入库。

同日后续在解锁的 iPhone 13 / iOS 18.5 上运行独立 RA dev，设备阶段约 50 分钟。使用独立 DerivedData、自动开发签名，设备 `Debug build-for-testing` / `build` 成功；另构建保留 DEBUG 条件的 `SWIFT_OPTIMIZATION_LEVEL=-O` 包，它不是正式 Release。每轮开始检查解锁状态。日常 Release App 和另一台设备均未安装、启动或控制。iOS 18.5 simulator runtime 仍不可下载。

临时诊断用 8,192 条环形记录保存所有已列出的几何写入、跟随请求、滚动写入、body / 模型更新和主循环轮次；不记录消息正文或密钥。对聊天所在 hosting view 的 `layoutSubviews` 计数并计时，后台每秒原子写 App 容器文件，另存同一 host 布局内 A→B→A 的窗口及超过两秒的布局快照。这里的「事件」包含 begin/end 和诊断标记，「几何回调」仅指被追踪路径；hosting view 一次布局不等同于 SwiftUI 的每个内部 layout pass。初版诊断后台闭包的 MainActor 断言导致一次 SIGTRAP，修正后才开始下列压力统计；它不是原 watchdog 的复现。

真机使用至多 3,695 条合成事件，含工具调用、表格、附加长计划和同一 ID 的变高回复，从尾段分批补齐前缀，切换 dock 与键盘焦点。两轮程序滚动还触发折叠状态和回到底部；另一轮保持底部跟随，不主动滚动。所有事件都在本地构造，**没有经过 server / daemon / CLI**：

| 场景 | 增量快照输入 | 程序定位 / 跟随执行 | host 布局数 | 单布局最多诊断事件 / 几何回调 | 最长 host 布局 |
|---|---:|---:|---:|---:|---:|
| Debug、普通字号，五分钟程序滚动 | 1,600 | 2,645 次定位 | 16,038 | 41 / 未单独统计 | 未单独统计 |
| Debug `-O`、辅助字号，约五分钟程序滚动 | 1,293 | 3,193 次定位 | 15,938 | 39 / 21 | 295 ms |
| Debug `-O`、普通字号，保持跟随 | 1,195 | 974 次跟随执行，1,115 次请求 | 3,333 | 91 / 67 | 52 ms |

三轮分别累计 210,782、170,637、45,766 条诊断事件，环形文件仅保留各自末段；后两轮 host 最大嵌套深度均为 1。普通字号程序滚动记录到四次底栏 A→B→A；辅助字号记录到两次底栏和四次 `away` 往返，均收敛。辅助字号保存的一个完整窗口显示：先前 `inset = 336`，guide 报告 `overlap = 0 / base = 34`，旧 inset 使 `lag = 302`；底栏位置从 723 变为 1025，随后安全区回调写入 `inset = 34`，lag 归零，底栏回到 723，body 在其间重算。该次 host 布局约 33 ms 后返回。这证明键盘测量先后到达会产生短暂回写，**没有证明它会持续振荡，更不能据此认定为永久卡死的根因**。未取得两秒布局告警文件，程序任务持续推进，没有永久卡死。空闲等待时 `stallSeconds` 也会增长，不能单独当作挂死；上述耗时仅描述带诊断的场景，插桩可能改变触发时序，不作为 Release 性能基准。

真机 XCUITest 共四次在执行测试函数之前失败：Wi-Fi 两次、USB 两次（含显式指定被测 App 的交叉检查）。runner 都以 code 74 退出，诊断显示 IDE 控制通道被拒绝；因此没有实际执行快速手势、惯性滚动、交互收键盘或 pill 点按。设备 Developer Mode 已启用，但 UI 自动化授权状态没有核实。`xctrace` 成功对 RA dev 录制过 10 秒 Time Profiler；另一次活动期按 PID 附加未找到进程，尽管 devicectl 仍列出该进程。没有卡死现场可供取栈。

手机的 LAN 真实链路未建立：隔离中继仅绑定私有 LAN 地址，客户端最初因 HTTP 地址校验拒绝请求；临时 Debug 私有地址放行后仍报网络不可用，未完成建账户，未启动测试 daemon / CLI。没有确定网络错误的底层原因。此前模拟器的真实 CLI 记录不能替代手机验收。

设备工作结束后，临时账户本机存储已退出清理，RA dev 和 UI-test runner 均已卸载并查询确认不存在，隔离环境已停止并删除。该轮 14 个临时修改文件按原始字节还原，新增诊断文件删除；临时 host hook、压力驱动、HTTP 放行、ATS 变化均未保留。后续保留的最小诊断见[本机诊断验收](#release-本机卡顿诊断2026-11-06)。本地仅保留追踪、profile、失败诊断与可重放补丁。还原后重新执行上述两条完整检查：App 构建和 421 项 / 466 次测试通过；Markdown 17 项、RACore 637 项（含一项 opt-in 跳过）通过。Package 首轮与模拟器检查并行时，`aBadCachedPrefixIsDroppedWhileTheNewerReadIsStillInFlight` 等待 1,100 个事件超时；随后产品代码不变、单独重跑全量通过，未确定该次超时的原因。

证据边界：**没有复现永久卡死，没有证明完整的非收敛循环，也没有证据解释间歇性或 iOS 18.5 与 27 的差异**；不能据此宣称修好。真机程序压力和模拟器窗口基线覆盖前缀补齐与同一行增长，真实 CLI 链路未构造大规模历史前缀；定时跳转没有新做直接界面验收。下一步应先打通真机 XCTest 控制通道，重复真实拖动、惯性及交互收键盘场景，取得卡死时的连续几何值、失效链和主线程栈，再决定共享层改法；不应把已收敛的往返改成另一条猜测性修补。未决状态见 [plan](plan.md#待确认)。

### 聊天滚动的布局反馈（2026-11-05）

基于 v0.54.1 的任务代码，Xcode 27.0、iOS 27 的 iPhone 18 Pro 模拟器；未发布。只读检查 iPhone 13 / iOS 18.5 的六份系统终止报告：四份来自 v0.53.0，两份来自 v0.54.0。主线程都在 SwiftUI / AttributeGraph 布局路径，其中包含 `LazyStack.collectBackwards`、`resolveIndexAndPosition` 和 `place`。v0.54.0 的两份都是退出时超过 5 秒的 watchdog 终止；这些栈没有显示 App 自己的锁或网络等待，不能仅凭单次栈排除其他卡顿路径。原始报告不入库。

自动回归 `estimatedHeightChangesAtTheEndDoNotFeedAnotherScroll` 在原代码上失败：底部保持对齐，100 次懒加载高度估算变化仍产生 100 次滚动请求。修复后不再产生这些请求。调度测试覆盖布局回调不立即滚动、合并最新请求、取消后重新调度，以及执行前复查手势、历史定位和底部位置。实际 `ChatPane` 的窗口测试从 600 条变高消息的最新 60 条开始，分批补齐前缀，再追加回复，期间设置 80 次滚动位置；它在 iOS 27 的修复前后都通过，**不是永久卡死的复现**。

检查通过：`swift test --package-path ios/RemoteAgentCore --jobs 4`，报告 635 项，其中需专门启用的 `realDaemonCliRoundTripAndRemovedMachineArchiveRejoin` 跳过；`xcodebuild -quiet -collect-test-diagnostics never -parallel-testing-enabled NO -jobs 4 -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent -destination 'platform=iOS Simulator,name=iPhone 18 Pro' build test`，418 项（含参数化共 462 次）。补上窗口测试的资源清理后重编译，并重跑滚动相关三个测试套件，18 项通过。

隔离的本地 server、daemon、临时账户和 tmux，加真实 Codex 0.166.0：用已有调试入口创建账户、配对，App 的 `session.draft` / `session.send` 经中继发送；daemon 事件确认消息来自客户端，真实 CLI 生成 40 条编号内容，末尾标记完整返回 App。输出期间用调试信号反复回看、回到底部及开合键盘，结束后仍可定位到回复末尾。临时环境和本次启动的模拟器均已清理。

证据边界：确定存在多余滚动的反馈路径，且与真机栈中的布局计算相符；未在相同系统上复现并验证永久卡死消失，不能断言这是全部真机报告的唯一原因。Xcode 无法下载 iOS 18.5 runtime；真机只读取报告，没有安装或启动 App。模拟器窗口控制不可用，程序滚动和调试信号不能替代手指拖动、惯性滚动和交互式收键盘。大规模历史补齐只覆盖自动窗口测试，未在真实 CLI 链路构造大规模历史。

### 消息文字选择（2026-10-10）

Xcode 27.0、iOS 27 的 iPhone 18 Pro 模拟器，从当前任务代码构建。聊天长按菜单使用最多四行的预览；「选择文字」打开 large sheet，标题固定，单个只读 `UITextView` 同时负责选区和滚动，不套在 `kitSheet` 的外层 `ScrollView` 里。

自动回归覆盖：320、390、744 pt 宽度下的长文视口与末段定位滚动；跨段落复制中文、组合字符、emoji 和 Markdown 原文；刷新颜色方案后保留选区和滚动位置；最大辅助字号；长回复的菜单预览高度。复制通过 UIKit 的 `copy` 实际读回模拟器剪贴板，不只是比较字符串。

检查通过：Go 全量测试、Swift Package 409 项、App 271 项（含参数化共 304 次），生成的协议代码无差异。界面测试通过共享窗口门锁串行使用前台 scene，避免选字、布局和隐私遮挡测试互相干扰；刷新时允许 TextKit 不到一行的布局调整，但不允许丢选区或跳回顶部。

隔离的本地 server、daemon 和真实 Codex（GPT-6-Luna low）：App 用 `session.draft` / `session.send` 发出消息，daemon 事件确认来自客户端，收到 20 段中文与 emoji 回复；用 `session.select` 触发和「选择文字」相同的函数，亮色、暗色截图确认回复内容与全高选字页面。测试结束退出临时账户，停止并清理隔离环境。

未覆盖：真机、手指长按菜单、拖动选区手柄越过屏幕边缘时的自动滚动、系统复制菜单的位置，以及 iOS 17。调试信号打开选字页面和程序设置 `selectedRange` 的验证不能替代这些手势验收。

### 客户端基础验收

2026-10-09，Xcode 27.0，iOS 27 模拟器（iPhone 17、iPhone 18 Pro、iPhone Air），没有真机。每一块各用一套隔离的 server 和 daemon（`ios/scripts/dev-env.sh`），连真实的 Codex（0.162.0，daemon 提示这个版本没验证过）。**这台机器上没有往模拟器注入触摸的工具**：下面的操作都是用调试信号触发和按钮相同的函数（清单在 `ios/RemoteAgent/App/Launch.swift` 开头），不是手指点的。

自动测试：`ios/scripts/check.sh` 通过。Swift Package 389 项（`RACore` 372 项，其中同步、配对、分页、指令和登录连本仓库构建的 Go server 跑；`RAMarkdown` 17 项，含共用的 `testdata/markdown/cases.json`），App 208 项。加密读 Go 和 Kotlin 写的三份向量。

走通的：

- **加入和设备**：用密钥加入、两个方向的配对码配对和取消；加第二台设备再移除；重命名本客户端；退出账户后钥匙串条目、缓存目录和偏好都清空
- **登录**：重启后沿用上次的 token，server 的 `tokens` 表里始终一行；手工删掉这一行后重启，App 丢掉旧的、重新登录
- **主页和项目**：浏览电脑上的真实目录，新建、移除、设为常用，改审批模式和强度，重启后都还在；启动一个会话后进入会话页，第一句话先显示成待发气泡
- **会话**：发消息、看回复和工具行；审批（停靠区出现请求，允许后收回，工具行记「已允许」）；中断；排队和取消；重命名；从 ⋯ 就地打开项目设置
- **终端**：画面、输入、中文和宽字符对齐；进入时适配一次，键盘弹出不改远端尺寸；还原和再适配；字号；进后台断开、回前台重连；server 和 daemon 各停一次后的提示和恢复；会话结束后切回聊天
- **图片**：一张 6016×6016、9.2 MB 的 HEIC 准备成 2047 px、不带位置信息的 JPEG 并传到电脑；带图新建会话和带图发送；重启后草稿从加密存储恢复并重传；看大图、保存到相册、分享
- **设置**：连接检测（服务器 1 ms、电脑 25 ms）；改审批超时后 daemon 的 `settings.json` 跟着变

示例数据：各画面用日常、拥挤、空白三组数据看过亮色、暗色和特大字号的截图；iPad 竖屏和 iPhone 横屏只看过主要画面。

没覆盖：

- 所有手势：下拉收键盘、拖离底部、长按菜单、左滑、边缘返回、大图的捏合、双击、平移和下滑关闭
- 系统选图器里真的选图之后的读取、从剪贴板粘贴图片
- 终端的硬件键盘、长按的选择 / 复制 / 粘贴菜单、真实旋转、真实拼音键盘；积压重连和不执行 OSC 52 只有单元测试
- 真实数据下的：在主页卡片上审批、回答提问、确认计划、分叉、结束和恢复、切换模型、agent 那边产生的图片、图片过期
- 切换审批模式在 Codex 0.162.0 上超时没切成（见 [plan.md](plan.md) 的「待确认 › iOS」）
- VoiceOver 实际朗读、减弱动态效果、iPad 横屏、iOS 17（部署目标）上的表现
- 真机：没有签名身份，没有装过


### 终端历史回看（2026-10-14）

- 真实 tmux、隔离 socket：进入终端前输出 2500 行，初次快照和改变尺寸后的快照均保留首尾行。
- 本地临时 server、账户、会话和真实 shell/cat：Go 客户端经加密中继打开 daemon 终端，读取旧历史，发送输入并收到进程输出，重连后仍能读到这些内容（`TestTerminalHistoryThroughRelay`）。没有连接日常账户。
- Chrome 扩展、本地 `?demo&term=history`：示例的 150 行历史可通过终端翻页操作回到 `history-001`；这是演示数据，不代表真实 CLI 的界面验收。
- iOS 27、iPhone 18 Pro 模拟器：`TerminalHostTests` 通过，组件加载超过一屏的历史后，程序设置回看位置并继续喂输出，位置保持；重新加载快照回到实时画面。没有验证手指滑动和真机。
- Android 11、Pixel 3：独立 `.termhistory` 测试应用的 `TerminalHistoryTest` 通过，组件回看时保留同一段文字，实时位置继续跟随输出。位置由测试代码设置，没有验证手指滑动。

边界：只恢复 tmux 仍保留且在快照预算内的输出，不是完整对话存档。Codex 的 inline 参数只影响之后启动或恢复的进程。


### 终端历史分段读取（2026-10-14）

- Go：本地临时 server、账户、daemon、tmux socket 和真实 shell/cat，经加密客户端逐页读取 2500 行，首尾、行数和顺序一致。读取中同时发输入并改变窗口尺寸，已打开的历史快照不变；重连重新捕获，能读到刚才发到进程的内容。分页 UTF-8、单页字节限制、超大单行、空历史、过期游标和文件生命周期另有回归测试。
- Chrome 扩展、本地演示数据：桌面和 390×844 手机宽度，第一段从最新记录开始；向上滚动从 `history-1001` 补到 `history-0801`、`history-0601`，保留当前文字位置，返回实时终端后恢复按键栏。示例总计 1200 行；不是网页连接真实 CLI 的验收。截图保存在工作区 `outputs/remote-agent-terminal-pages/`。
- Android：分页状态、超时重试、旧响应隔离及历史响应的积压计量通过自动测试；界面编译通过。未在真机上用手指验证新的历史阅读区，也没有对日常应用执行卸载测试。
- iOS 27、iPhone 18 Pro 模拟器：分页模型、空历史、只读输入拦截、历史响应与实时输出分离、补入旧内容后可见文字位置不变的测试通过。Swift Package 的 411 项测试通过，包含终端帧顺序和积压计量。没有真机手势验收。

协议版本为 5；daemon、中继和客户端需一起更新。已有 tmux pane 继续沿用创建时的历史保留量，新建 pane 才使用 100000 行上限。已丢弃历史无法恢复。

### 终端往上滑回看（2026-10-14，v40 界面稿，协议版本 6）

本地临时 server、账户、daemon 和隔离 tmux socket（`ios/scripts/dev-env.sh start --daemon`），真实 Claude Code 2.1.293 会话；在会话里打印 1500 行带颜色的输出后，三端分别打开终端。没有连接日常账户。

- 网页（本机 Chrome，1180×820，Vite 开发服务器，中继加 `--allowed-origins`）：按键栏的方向键和回车处理信任提示并发出命令，输出回到网页。滚轮向上进入回看：颜色和中文两格对齐与实时画面一致，滑到顶自动补齐并停在「已经是保留的最早记录」；空闲会话里胶囊保持「回到实时」，有输出时变为「有新输出」；滑到底继续往下、按按键栏的键都回到实时。触摸只用页面里合成的 TouchEvent 验证（往下拖进入回看，拖动被拦下不发给 CLI），没有真机触摸；iPad Safari 没看。
- Android（Pixel 3 真机，`.v2dev` 调试包，`adb reverse` 到本地中继）：手指往下拖进入回看，最新行在底部、上移几行打开；连续往上滑读到最早记录；滑到底再往下滑回到实时，胶囊回到实时。首轮真机测试发现阅读区行序颠倒，修复后复测通过。中文两格对齐、滚轮、首页失败重试只有自动测试。
- iOS（iPhone 18 Pro 模拟器，iOS 27）：`term.read` / `term.leave` 调试信号代替手指，回看的顺序、颜色、工具条和胶囊正确，`term.dump` 确认回到实时。没有验证手指拖动、触控板和真机。
- 自动测试：Go 抓取历史保留 SGR；三端按 `testdata/terminal/history-sgr.json` 解析颜色；首页失败留在实时画面并可重试、小幅拖动不进入回看、行序与快照一致。

协议版本为 6；daemon 和客户端需一起更新，旧客户端会被拒绝并提示更新。

### 比屏幕宽的终端（2026-10-15，v41 界面稿）

本地临时 server、账户、daemon 和隔离 tmux socket（`ios/scripts/dev-env.sh start --daemon`），真实 Claude Code 会话的 tmux 窗口里打印 30 行「wide NN x… ENDNN」的长行，用 `tmux resize-window` 把窗口改成 165、120、40 列；没有连接日常账户。

- Android（Pixel 3 真机，`.v2dev` 调试包，`adb reverse` 到本地中继）：165 列时字号停在 6，实时画面左右滑能看到行尾，往下拖进入回看；回看打开时停在实时画面的横向位置，平移到最右时 END 和实时画面在同一位置，底部出现横向滚动条；平移中途把窗口改窄不露出空白；键盘弹出和收起不丢横向位置；长按回看文字后横向拖动仍是选择。远端程序打开鼠标上报（DECSET 1000）时，点按发出鼠标序列，平移不发任何字节。横向滚轮和触控板没有设备能模拟，只有单元测试。
- 网页（本机 Chrome，Vite 开发服务器的演示数据）：滚轮横向平移，横向起手、中途往上漂移的一次滚动不会打开回看；回看从实时画面的横向位置打开；远端打开鼠标上报时横向滚动仍能平移（去掉修复对照过，会滚不动）。手机触摸没有真机验证。
- iOS：单元测试和 iPhone 18 Pro 模拟器上的 App 测试，`term.panLeft` / `term.panRight` 调试信号代替手指；没有验证手指拖动、触控板和真机。
- 自动测试：三端字号下限 6、按起手方向区分平移和回看、回看宽度不小于实时网格、滚轮方向锁定到停顿为止。

只改客户端，协议版本不变，旧客户端照常可用。


## daemon 更新

2026-10-15，macOS，本地隔离环境：自动测试覆盖清单/版本/平台/协议/存储/渠道校验、HTTPS 降级拒绝、附件大小和哈希、压缩包路径及链接拒绝、互斥锁、忙碌与持续空闲门槛、服务 PID 核对、失败目标单独持久化、回滚、更新前/替换后/提交中断的恢复，以及自动恢复次数上限。

`TestUpdateWithRealProcesses` 从独立测试程序构建两个版本，用真正的进程、Unix HTTP 健康接口和候选程序探测，走过下载、替换当前文件、重启并核对新版本/PID，以及新程序启动失败后恢复旧程序。服务管理器由测试适配器替代，没有使用日常账户、会话或中继，也没有启动真实 Codex/Claude Code。这是更新器流程验收，不是 Agent 端到端验收。

`RA_TEST_LAUNCHD=1 go test ./internal/updater -run TestLaunchAgentLoads -v` 在本机 GUI domain 加载独立测试 label，用生成的 plist 触发无副作用的记录程序，确认生成配置可加载并执行；测试主动 kickstart，未等待凌晨日历事件。测试 label 已卸载，不改日常 daemon/定时器。Linux 配置生成有自动测试，尚未实际运行 Linux user timer；没有验证真实断电、睡眠唤醒或长时间崩溃后恢复。自动更新默认关闭，本次未开启生产机器定时更新。

## 2026-10-16：daemon 退出结算与首条输出前中断

在独立 worktree 的修复代码上，用 `ios/scripts/dev-env.sh start --daemon` 启动隔离本地 server、daemon、账户、数据库、状态目录和 tmux socket，未连接线上环境或日常 daemon。真实 CLI 为 Claude Code 2.1.300 / haiku。Go 调试客户端注册到临时账户，通过 server 加密转发发送、中断、QUEUE 消息，并解密读回事件和会话元数据；未直接操作网页、Android 或 iOS。启动目录信任和每轮清空已恢复草稿由 tmux 调试触发。

先在未修代码上复现首条输出前中断：原生输入框恢复本轮原文，没有 transcript 结束记录，daemon 持续报 running。换成修复代码、重启隔离 daemon 后，旧轮次结算为空闲；通过调试客户端连续三次发送并立即中断，每次都在原生恢复输入框后收到唯一的 ABORTED 结束事件，来源保留客户端身份。随后发送 QUEUE 消息，收到真实模型的 `LIFECYCLE_RECOVERED` 回复和 COMPLETED 结束事件，客户端元数据为 IDLE。

退出无结束记录、退出标记先落盘的恢复快照、最终事件写入失败重试、Claude 持有输入的最终状态和持久化顺序由正式 Go 回归测试覆盖，两个 CLI 的遗留轮次都验证重放后不再阻塞。移除相应修复时，回归断言失败。验收命令为 `go test ./...` 和 `go test -race ./internal/daemon/... ./internal/claude/... ./internal/codex/...`。

未覆盖真实 Codex 的异常退出注入、真实 daemon 崩溃注入、API 错误、图片或超长原文恢复，以及浏览器和移动客户端界面。测试结束后清理隔离环境。

**软折行补验收（同日，Claude Code 2.1.300 / haiku）**：隔离环境将 tmux 终端调为 44 列、55 行，发送一条不含空白的中文长提示，首条输出前中断。原文在中文字之间折成五行；未修比较规则时仍报 RUNNING，修复后 daemon 重启恢复为 IDLE。Go 调试客户端再经本地 server 发送同样长提示并中断，读回 ABORTED（input restored by CLI）；随后 QUEUE 消息收到真实回复和 COMPLETED。清空多行恢复草稿由 tmux 调试触发，没有直接操作浏览器或手机。中文、长 token、原有空格和换行的多行提示均补了适配层和 daemon 回归测试，原比较规则下全部失败；全量 Go 测试及 daemon/Claude race 测试通过。仍未覆盖超过输入框识别行数范围的超长草稿和图片。

## 客户端状态推导共享向量

2026-10-16，macOS arm64，基线产品版本 0.36.5 的本地任务分支（未发布）：[`testdata/projection/`](../testdata/projection/README.md) 的 37 个场景、50 个观察点、183 个批次切点通过网页、Android core/app、iOS core 的共享检查。原生端核对完整重放、每个切点的 reducer 追加、EventProjection 更新和旧结果值的独立性；网页使用完整重放。异步问题还核对了三端 timeline/buildChat 中保留的聊天记录。Go remoteclient 没有领域 reducer，只检查相同输入的 protobuf JSON、序号和切点。共同规则见 [架构](architecture.md#客户端状态推导的共同规则)。

最终检查全部通过：`GOMAXPROCS=2 go test -p 2 ./...`；网页 `pnpm typecheck`、`pnpm test --maxWorkers=2`（716 项）及 `pnpm build`；Android `ANDROID_HOME=~/Library/Android/sdk ./gradlew --max-workers=2 -PappIdSuffix=.v2dev :core:test :app:testDebugUnitTest :app:lintDebug`（core 214、app 203 项单测，全部无跳过，lint 通过）；iOS `swift test --package-path ios/RemoteAgentCore -j 2`（421 项、63 个 suite）。检查按顺序执行，构建并发限制为 2。

8 处行为修正按提交分别撤掉生产代码后，共 16 次共享 runner 检查都因指定向量失败；随后恢复代码重新跑上述全套检查。覆盖入队边界、明确来源认领、工具 ID 配对与迟到追补、退出/分叉状态、含未决请求的 digest 消歧、显式后台状态及无起点后台结果。

本次只到自动测试：没有启动模拟器、没有直接界面操作或调试信号驱动的真实 CLI 链路；没有连接线上或日常会话。没有验证持久快照、序列化 continuation 恢复、导出裁剪/图片冻结或历史分页，不能把内存切点测试当成这些能力的验收。


### 反馈后的网页真实链路（2026-10-16）

在负责人 rebase 后的本地任务分支上，从本 worktree 构建隔离 server、daemon 和网页，用 `ios/scripts/dev-env.sh start --daemon` 的临时账户、独立数据库/状态/tmux socket。Playwright 1.64.1 启动独立无头 Chrome 155.0.8059.80，分别看 390×844 和 1440×1000；未连接用户 Chrome 或线上环境。真实 CLI 为 Codex 0.163.0 / GPT-6.1-Sol、Claude Code 2.1.300 / Opus 5.5。

两端均通过网页走了普通对话、审批批准与拒绝各一次、同步提问并回答、运行中插入及排队、中断后继续对话、压缩、停止后恢复和分叉后发送。批准的临时文件实际生成，拒绝的未生成；Claude 真实出现 HELD_BY_CLI → SUBMITTED；后台结果记录了 Codex STILL_RUNNING 和 Claude REQUESTED；压缩注解分别显示 2% → 3%、3% → 0%。两个独立浏览器客户端与本地 CLI 分别发送，网页正确区分当前客户端、另一客户端和本地终端。会话最初由隔离本地 CLI 创建，信任目录由隔离 tmux 按键处理；其余上述用户操作由 Playwright 点击真实网页或键盘快捷键触发，审批/回答/发送经过 server、daemon、原生 CLI 后回到网页。本地来源这一项的输入由本地 CLI 触发，不冒充网页操作。

46 个不同状态各保存手机/宽屏的刷新前后截图，另有最后 8 组一致性检查，共 200 张截图。最终两个源会话和两个分叉会话在两个视口下，完整页面 reload 前后的最后 30 行聊天记录及待处理状态严格相等，8/8 通过；不是逐像素比较。当前运行状态和复制历史的未知/后台注解没有混用。Codex 还观察到轮次结束后才到的结果，但它使用不同 call_id，保留独立记录；同 call_id 跨轮追补没有在本次真实 CLI 中命中，仍由共享向量覆盖。

冒烟发现并修正两项 Codex 0.163 适配问题：页脚 Plan mode 后带快捷键/警告而被旧的行尾识别漏掉；选择带 (current) 的现有权限不会再输出新的确认句。行为实测见 [Codex notes §4](codex-notes.md#4-审批模式)，分别有屏幕向量、脚本终端回归和共享事件向量，撤掉对应生产修复后测试失败。修正后在同一隔离网页环境连续完成重复 Ask、进入 Plan、离开 Plan，SettingsChanged 记录 ASK、PLAN、ASK。

恢复生产修复后，完整检查通过：Go 全量；网页 typecheck、718 项测试和 build；Android core 214、app 203 项及 lintDebug；iOS core 421 项、63 个 suite。共享语料为 39 场景、53 观察点、194 切点。构建并发限制为 2。测试结束调用 dev-env.sh stop，server、daemon、tmux、预览服务和独立 Chrome 均停止，临时账户状态和浏览器密钥状态文件已清理，保留截图/事件证据供审查。

本轮没有启动 Android/iOS 真机或模拟器，原生端仍只过自动测试；没有验收真实网络故障、持久快照、序列化 continuation 或历史分页。以上结果来自未发布的任务分支，不代表线上部署。

## 2026-10-16：daemon 事件提交与解析诊断

macOS、Codex CLI 0.163.0、当前 checkout 的 dev 构建；通过 `ios/scripts/dev-env.sh` 创建独立 server、账户、daemon、tmux socket 和 Codex home。操作由 Go `remoteclient` 调试程序发起，经过 server 的加密转发、daemon 和真实 CLI，再读取客户端解密后的结果与元数据；没有直接操作网页或原生 App。启动信任提示通过隔离 tmux 的按键处理。

将测试会话的事件日志放进独立 16 MiB 磁盘镜像并填满：远程排队返回「队列已保存，但事件没能记录，不要换 ID 重发」；切换推理强度在终端已变成 high，远程返回「电脑上已生效但没能记录」，元数据仍保留已提交的 low。释放磁盘后取消测试消息、恢复记录。只在该隔离 Codex home 的 rollout 追加一条字段类型错误和一条未知类型记录，再远程发送短消息：真实 CLI 回复、轮次结束继续同步，解析计数重启后不变。没有按无输出时间推断结束。存储和解析诊断的本机查询与客户端隔离验收见下文。

未覆盖：Claude 的真实故障注入、真实审批等待中的磁盘故障、网页/Android/iOS 的错误呈现和手势操作。它们的 daemon 提交边界由回归测试覆盖；本次不代表这些客户端的直接界面验收。

### 诊断仅本机可见（反馈修正）

相同的隔离 dev-env、Codex CLI 0.163.0 和 Go `remoteclient` 调试链路重新验收：先远程收发一轮，再向隔离 rollout 追加一条字段类型错误和一条未知类型，随后再远程收发一轮。客户端解密元数据的 `statusDetail` 仍为空，本机 `ls -a` 的独立诊断列显示 `parse failures=1 unknown=1`、最近位置和类型；客户端累计读到两次真实回复及两次正常轮次结束。停止后客户端元数据的 `statusDetail` 精确为 `stopped`，本机诊断仍可查。测试账户、进程、tmux 和 Codex home 均已清理。

自动回归覆盖带存储故障及解析诊断时 `info()` 的全部元数据不变、空状态/弹窗标题/`stopped` 原样保留、本机存储快照的保存/清除、诊断文件不可写时的限频日志，以及未知类型不告警、不唤醒同步。`go test ./...` 和指定 daemon/Claude/Codex race 检查通过；六组反向验证在撤掉对应修复后均以测试断言失败。未直接操作客户端界面，本轮未重复磁盘镜像注入；整个文件系统无法写入时，本机存储快照也可能无法保存，日志是其回退途径。

### 存储失败时的拒绝与已受理消息（第二轮反馈）

macOS、Codex CLI 0.163.0、`e9ccf793` 的 dev 构建，沿用独立 dev-env 的临时账户、数据库、tmux 和 CODEX_HOME。事件日志单独放在 16 MiB HFS+ 磁盘镜像，填充到真实 ENOSPC；队列和本机诊断留在另一文件系统。

- 通过真实 `remote-agent hook codex` 命令向正在管理的测试会话发 PermissionRequest（调试触发，不是模型原生发起的审批）。事件追加失败时，命令仍以 exit 0 输出 `behavior: deny` 的 JSON，没有因 RPC 错误丢掉拒绝 payload。请求、超时、退出、远程拒绝四种分支的 handler 回归也验证 payload 成功返回。
- 加长测试请求 ID 至 128 KiB，使排队和 SUBMITTING 事件跨过文件已有预分配块，稳定触发追加失败；实际发给模型的文本只有 34 字节。通过 Go remoteclient 加密转发受理消息后，磁盘上的队列仍为 WAITING、Inflight 为空；释放磁盘后只观察队列文件，没有重发、重启 daemon 或发送唤醒指令，该消息自动提交。客户端解密事件确认该请求的原生 UserMessage、SUBMITTED 和预期模型回复各出现一次，没有 UNCONFIRMED；含基线的一共两轮正常结束。

未知记录、坏 JSON、错误的 task_complete / turn_aborted 字段和诊断保存失败重试，均有组件回归验证之前暂存的 ImageView、用户图片仍正常发出。逐项换回修复前源码的反向测试都以断言失败确认。满盘复测发现的通用 inject 重复警告已另外去重，限频日志由最终代码的真实注入循环测试覆盖。全量 Go 与 daemon/Claude/Codex/tail race 检查通过。

已停止测试进程和 tmux、卸载并删除镜像、清理 dev-env 和临时认证副本。未直接操作客户端界面；本轮未验证模型原生审批界面在满盘时的完整交互，也没有 Claude 原生 CLI 故障注入。标记已经持久化而终端写入结果未知的崩溃窗口继续沿用原有保守恢复，不自动重发。

### 统一投影与队列提交（第三轮反馈）

系统检查了全部运行期直接提交、fork 初始化写入及 queue.json 保存路径。组件故障回归确认：两个真实 permission 调用的等待时间按请求事件设置、按解决事件切换和清除；推断结束与 transcript 结束各只投影一次，重启结果一致；首次图片阶段追加失败时，文件和内存均保持 WAITING，修复事件日志后图片和文字各提交一次，没有 restarted 或 UNCONFIRMED；解除暂停和 held 释放的通知失败后，持久 ready 状态仍会唤醒投递。暂停队列文件保存失败时，运行期和重启恢复都保持安全暂停，不写未保存的暂停通知，下次恢复重新保存。事件与队列保存错误共用本机限频诊断。

独立 dev-env、macOS、Codex CLI 0.163.0，当前工作区构建：Go remoteclient 经加密 server/daemon 向真实 Codex 完成一轮消息收发。随后通过生产 hook 命令调试触发审批；远程解密元数据确认待审批时 AttentionSince 非空，远程拒绝后清空，hook 成功返回 deny。不是客户端界面操作或模型原生审批触发。图片阶段与 held 故障由真实队列文件、事件存储和替身终端的组件测试验证，本轮未重复磁盘镜像或 Claude 原生 CLI 故障注入。

全量 Go 与 daemon/Claude/Codex/tail race 检查通过；八组反向验证均在撤掉相应修复后以断言失败。测试账户、进程、tmux、Codex home 和临时认证副本均已清理。

### 持久受理的调用方（第四轮反馈）

macOS、Codex CLI 0.163.0、当前 worktree 的 dev 构建；独立 dev-env 的账户、数据库、状态目录、tmux socket 和 CODEX_HOME。Go remoteclient 调试程序经 server 的加密转发、daemon 和真实 Codex 先完成一轮正常收发，再创建定时消息。没有操作网页或原生 App。

事件日志移入独立 16 MiB HFS+ 镜像；为排除文件预分配对满盘测试的影响，停止测试 daemon 后向日志追加一条无正文、无业务 kind 的元数据事件，以 JSON 空白补到 64 KiB 边界，再填满磁盘并启动测试 daemon。队列、任务文件和本机诊断留在另一文件系统。派发时消息队列保存成功、排队事件实际 ENOSPC：任务仍为 queued，active run 的请求 ID、会话 ID 和游标保留，reason 明确说明已排队但记录失败；立即再运行被拒绝。故障期间再重启测试 daemon，上述跟踪信息完全一致。

释放磁盘后没有重发或再次重启 daemon，消息自动进入真实 CLI。客户端解密事件确认定时输入的 UserMessage 和预期回复各一次，没有 UNCONFIRMED；任务记录一次 completed，恢复下一次调度。镜像、临时账户、进程、tmux、Codex home 和认证副本已清理。

组件回归覆盖新建会话首条消息受理后不被清理、图片不退回 pending、恢复输入和 held 释放统一受理标记、真实 MCP/HTTP 工具读取 queued 警告并拒绝重复执行、本地 send 输出原请求 ID。首条消息和 held 取消的精确提交边界使用 protobuf 编码失败注入，不代表真实 CLI 的这两条故障链路。全量 Go、daemon/Claude/Codex/tail/schedulemcp race 检查通过；九组反向验证均在撤掉修复后以断言失败。

未覆盖 Claude 原生 CLI 故障注入或三端直接界面验收。普通 RPC 目前不能同时携带成功结果和记录警告：三端仍按通用错误呈现，本地 send 仍以非零退出报告记录错误；本轮依约不改协议，该限制与后续协议设计见 [plan.md](plan.md#待确认)。

### 损坏诊断恢复与 transcript 水位（第五轮反馈，2026-10-17）

macOS、Codex CLI 0.163.0、当前 worktree 构建；通过 dev-env.sh 使用隔离的 server、账户、daemon、tmux socket 和 CODEX_HOME。Go remoteclient 经加密 server/daemon 操作真实 CLI，没有操作三端界面。先正常收发，再停止测试 daemon 并把 parse-health.json 写成截断 JSON；重启后会话仍可控制，远程发送得到真实回复，本机记录不含正文的诊断读取警告。之后追加一条未知记录，下一次诊断保存覆盖了坏文件。

将同一隔离 transcript 截短为一条字段类型错误记录：原诊断 End 为 105722，新错误 End 为 76，累计 unknown=1、failures=1，新位置/类别和本机警告均更新。再重启测试 daemon，诊断次数和最新位置保持不变，证明旧的持久事件 checkpoint 没有让这次截断被再次计数。最后回填隔离 transcript 并再次发送，真实 CLI 回复继续可读；回填重新导入了部分历史事件，因此该阶段不作为消息投递次数或历史无重复的验收。最终事件汇总包含五条用户/助手事件，而实际调试程序只发送了三条消息。

自动回归覆盖坏 JSON、截断 JSON、字段类型错误和不可读目录不影响会话恢复及发送/取消；同 inode 截断、同路径短/等长/更长文件替换；空文件重置持久化；重置保存失败后文件增长的重试；旧 checkpoint 加无关 daemon 事件后重启去重，以及新 transcript checkpoint 恢复使用。全量 Go、daemon/Claude/Codex/tail/eventlog/schedulemcp race 检查通过，七组反向验证撤掉相应修复后均断言失败。

已清理隔离环境、测试进程、tmux 和临时认证副本。没有验证 Claude 原生 CLI 或三端界面；没有覆盖 daemon 停机期间的等长替换，或同 inode 在两次读取之间截断后又长过旧位置的识别。这些没有 reader 重置信号的情况不在本轮保证内。

## 2026-10-17：Codex 首次进入 Plan

macOS、Codex CLI 0.163.0、当前 worktree 构建；`ios/scripts/dev-env.sh` 的独立 RA_DEV_DIR、临时账户、server 数据库、daemon 状态目录和 tmux socket。Go remoteclient 调试客户端经 server 加密转发请求，daemon 驱动真实 CLI，再由客户端接收结果；终端 capture-pane 保存状态变化。没有操作浏览器或原生 App，也没有连接线上服务或日常 remote-agent 账户。

未修复时，两组新建会话的首次进入分别为 4/5、9/10，两个失败都在约 4.2 秒后超时、重试成功。另用测试 MCP 的 initialize 回复闸门控制初始化：闸门关闭时稳定复现超时，释放后立即重试成功。外部 CLI 的具体行为见 [codex-notes.md 第 4 节](codex-notes.md#4-审批模式)。完整修复后，在相同的关闭闸门条件下约 281 毫秒内确认 Plan，确认之后才释放 MCP 回复；自然启动的 10 个新会话连续进入 Plan、退出到 Ask 全部成功，进入 10/10、退出 10/10，没有重试。

`testing/synctest` 与明确的命令接受/屏幕呈现同步点覆盖 MCP 初始化期间的切换和等待确认；另覆盖已在 Plan 时不写键、写入错误向上传播、带警告但无快捷键提示的 footer。分别撤掉命令修复和识别修复，对应回归均以断言失败。`GOMAXPROCS=2 go test -p=2 ./...` 与新增 Codex 用例的 race 检查通过。测试环境和临时进程、tmux 已清理；保留本机探针源码、终端快照、时间线和测试日志供复核。

未覆盖：网页/Android/iOS 直接界面操作、模型生成中的切换、MCP 仍在初始化时退出 Plan，以及其他 Codex 版本；没有向模型发送任务或验证后续同步提问流程。本次只本地提交，不推送、不发版。

### 运行中切换与本地草稿（反馈补充）

相同 macOS 与 Codex CLI 0.163.0，新的独立 RA_DEV_DIR；本轮同时隔离 CODEX_HOME，只复制登录凭证和模型缓存，使用最小配置，结束后删除凭证副本。由 Go remoteclient 经本地 server/daemon 发起，真实 CLI 执行 `time.sleep(40)` 的只读命令；本地草稿通过隔离 tmux 输入，不发送回车。没有直接操作客户端界面。

先在反馈修正前的构建各验证一次：普通模式运行中进入 Plan，原生提示 `/plan` 在任务运行中不可用；Plan 运行中退出时快捷键无效。两次请求都超时，输入框为空，客户端和原生记录均未多出 `/plan` 用户消息。具体 CLI 行为归属 [codex-notes.md 第 4 节](codex-notes.md#4-审批模式)。

增加运行状态检查后，两轮任务的原生回合时长分别为 44.616、44.193 秒；每轮工具确认已开始后，连续请求 5 次。运行中进入、退出各 5/5 立即返回 CLI 忙碌、保留原模式和空输入框；这是安全拒绝率，不是运行中切换成功率。草稿场景分别重复 5 次进入、5 次退出，全部拒绝，逐字保留草稿且模式不变。每个方向是在同一真实会话中连续重复，未声称五个独立模型回合。两个长任务各完成一次，客户端只有两条测试用户消息；原生 transcript 除启动上下文外也只有这两条任务，没有 `/plan`、steer 或排队的新增用户消息。任务结束后正常进入、退出均成功。

组件回归覆盖两个方向在 running 下零键写入、草稿在空闲/运行中均保留、已经处于 Plan 时的无操作请求、普通权限档位仍可在 running 下操作，以及拒绝后不投影 SettingsChanged；撤掉运行检查后，两方向的 adapter/daemon 回归均断言失败。原有 MCP 启动和 footer 识别回归继续通过。全量 `GOMAXPROCS=2 go test -p=2 ./...` 以及相关 Codex/daemon 用例的 race 检查通过。

本轮补齐了模型运行中和本地草稿的验证；其他 Codex 版本、直接手机/网页界面，以及 MCP 未初始化时退出 Plan 仍未覆盖。测试 session、server、daemon、tmux、数据库与 CODEX_HOME 均已清理；只本地提交，不推送、不发版。

## 2026-10-17：客户端开的会话经过登录 shell

macOS arm64，本 worktree 构建的隔离环境（`ios/scripts/dev-env.sh`，RA_DEV_DIR 放在 /tmp 下的短软链接后以满足 socket 路径长度），独立 server、临时账户、数据库、daemon 状态目录和 tmux socket；未连接线上服务、日常 daemon 或日常账户。客户端身份用本地 socket 的测试调用（Connect JSON 加协议头，不带 `Env`，与 relay 转发后的新建请求一致），从终端开的会话用 `dev-env.sh cli new`。测试 daemon 在 `agent.env` 里放 `ZDOTDIR` 指向临时 zsh 配置，CLI 用把环境写进文件的假脚本；真实 CLI 一节用真实的 Codex 0.163.0 和 Claude Code 2.1.300。

daemon 故意用过期 PATH 启动（`/tmp/ra-ls-stale/bin` 在前，里面放一个只在老位置的假 codex）。客户端新开的会话里，CLI 是登录 shell 按自己的 PATH 解析出的另一个假 codex，进程的环境里有测试配置 export 的标记变量和新 PATH，没有 daemon 的过期目录；daemon 日志按会话记下「the login shell resolved a session's CLI」。改测试配置的值后不重启 daemon 再开一个会话，新值生效，先前的会话不受影响。终端开的会话仍带发起终端的变量，看不到登录 shell 的测试标记。

失败两例：配置里 `exit 3` 时，会话立刻以「the login shell did not start the CLI」结束；配置里 `read` 等待输入时，daemon 在 1 分钟后（`ShellStartTimeout` 默认值）结束会话，原因为「the login shell did not start the CLI within 1m0s」。两次客户端读到的都是 EXITED 加该原因，没有停在「启动中」，对应的 tmux 会话也已消失。

用真实登录 shell 配置（不设 ZDOTDIR）：从客户端各开一个 Codex 和 Claude Code 会话，两个 CLI 都由 shell 解析到用户自己的 `~/.local/shims`，codex 进程跑在 `/Users/workstation/.nvm/versions/node/v22.23.3/bin/node` 上（`lsof` 读到的可执行文件，与新登录 shell 的 `node` 一致；daemon 自己 PATH 里的 node 还是升级前的 v22.17.0）。Codex 会话进入空闲并画出界面；Claude Code 停在信任目录的弹窗，界面已画出。没有发送任何消息，没有消耗模型额度。

回归测试覆盖起点环境（PATH 换成系统默认、身份和 locale 保留）、argv 与固定脚本、在真实登录 shell 里跑一遍脚本（找到和找不到两条路）、登录 shell 的取法（dscl 与 passwd 解析）、来源判定（带环境变量走直接启动、不带走登录 shell）、恢复和分叉沿用最初的启动方式、定时任务沿用来源会话的方式、学到 CLI 路径后版本检查与已装列表跟着走、卡住与找不到 CLI 的结束原因，以及 pty-host 的 `--clean-env` 只给出文件里的环境。六次反向验证（撤掉起点环境、来源判定两个方向、看门狗、退出原因、pty-host 的环境）都让对应回归断言失败。

未覆盖：fish（本机没装，脚本按 fish 的 `$argv` 惯例写，未实测）和 csh/tcsh 登录 shell；Windows；真实 iOS、网页或 Android 的界面操作，以及真实 CLI 发消息后的完整链路；daemon 重启时恰好停在启动中的登录 shell 会话（恢复路径的看门狗逻辑有单元测试，没有做成端到端）。测试 session、server、daemon、tmux 与临时配置均已清理；只本地提交，不推送、不发版。

## 2026-10-17：从终端开的会话按终端的 PATH 找 CLI

macOS arm64，本 worktree 构建的二进制，独立的 `REMOTE_AGENT_HOME`（/tmp 下短路径）、tmux socket 和 HOME，只起 daemon，不连 server；未碰日常 daemon、账户或 `~/.local/shims`。三个假 codex（`--version` 输出 `codex-cli 0.163.0`，其余情况把 `FROM=<标识>`、`$0` 和环境写进文件后 `exec sleep 600`）：daemon PATH 里一个（daemon），只在「终端 PATH」里一个（terminal），测试 HOME 的 `.zshrc` 加进 PATH 的一个（shell）。新建请求走本地 socket 的 Connect JSON 调用和本 worktree 的 `remote-agent new`，属于调试触发，没有经过 server 和客户端界面。

- 带 `env.PATH=<终端目录>:<daemon 目录>:/usr/bin:/bin` 的请求：会话跑的是 terminal 那个（`$0`、pty-host 的 argv 都是终端目录的路径），环境里有请求带的标记变量；daemon 日志记下「a session resolved its CLI」。从 PATH 只含终端目录的 shell 里跑 `remote-agent new`，结果相同
- 不带 `env` 的请求（客户端）：仍经登录 shell，跑 shell 那个，`shell-bin` 记的是它
- 请求的 PATH 里没有 codex：会话照常启动，用 daemon 当时记着的 CLI（这时已学成 shell 那个），日志有「the session's PATH has no such CLI; starting the daemon's」警告
- 停掉终端会话，先开一个客户端会话让 daemon 学到 shell 那个，再 `remote-agent resume`：恢复后跑的仍是 terminal 那个，按 `env.json` 里的 PATH 重新找到

单元测试覆盖 PATH 里第一个可执行的普通文件胜出（空项、相对路径、不可执行文件、同名目录都跳过）、显式配置的路径不被当成命令名查、找不到时回退、`doctor` 的会话（`agent.env` 设了 PATH 也）不变、恢复和分叉按保存的 PATH 找、定时任务从终端会话派生的新会话按来源的 PATH 找；逐项撤掉对应的判断后这些测试都会失败。未覆盖：分叉和定时任务的端到端（假 CLI 不产生 transcript，不能分叉）；Claude Code（同一段代码，只测了 codex）；Linux。测试进程、tmux 和临时目录均已清理。

## 2026-10-17：终端会话找不到 CLI 时失败

macOS arm64，本 worktree 的 Go 自动测试，加一轮本 worktree 构建的隔离环境（`ios/scripts/dev-env.sh start --daemon`，独立 `RA_DEV_DIR`、server、账户和 tmux socket；没有连日常 daemon 或账户）。dev-env 默认给 daemon 传 `--codex <绝对路径>`，属于「配置了路径」，不走 PATH 查找，所以端到端那一轮把 daemon 换成不带 `--codex` 重启（与 `daemon.sh install` 装的服务一致）。

- 从终端新建、恢复、分叉和从终端会话派生的定时新会话，在终端 PATH（或 `env.json` 里保存的 PATH）中找不到 codex 时直接失败，错误为 `codex was not found in the terminal's PATH; install it there or set REMOTE_AGENT_CODEX`（恢复、分叉和定时任务为 `the session's saved PATH`）。没有创建 tmux 会话；新建和分叉也没有留下会话目录。
- 没有 PATH 的环境与 PATH 里没有 codex 一样失败；定时任务连源会话的 `env.json` 缺失也按失败记录。
- 定时任务把失败记进执行历史，`reason` 是 `could_not_start_session: ` 加同一句错误。
- 反向验证：临时把 `terminalCLI` 改回返回 daemon 的 CLI，上述用例全部失败；恢复后 `go test ./...` 通过。
- 端到端：在 `PATH=/usr/bin:/bin:/usr/sbin:/sbin` 的 shell 里跑 `remote-agent codex`，终端打印 `remote-agent: codex was not found in the terminal's PATH; install it there or set REMOTE_AGENT_CODEX`，退出码 1，没有会话目录也没有 tmux 会话；PATH 前面放一个假 codex 再 `remote-agent new`，pty-host 的 argv 和画面都是这个假 codex，而不是 daemon 启动时找到的 `~/.local/shims/codex`。
- 未覆盖：客户端界面上恢复和分叉的报错展示、定时任务的实际派发链路（这几条只有单元测试）；Claude Code（同一段代码，只测了 codex）；Linux。测试 server、daemon、tmux 和临时目录均已清理。


## 设备加入批准（协议 8，2026-10-18 UTC）

隔离临时账户、独立数据库和 daemon 状态目录、独立 tmux socket；中继和网页使用动态分配的 loopback 端口，未连接日常账户。直接在本机 Chrome 的网页表单填配对码，网页与 Go CLI 的四个图案一致，CLI 明确允许后网页登记成功；数据库只新增相应候选身份，准入记录已消费。随后从网页选择临时目录并启动真实 Codex，会话收到固定验收消息并将固定回复返回网页。此流程由界面操作触发，未向日常会话注入消息。

自动检查包括保留根密钥但更换设备身份的再次登记攻击、候选身份/类型替换、过期、取消、批准方撤销、并发 bootstrap、响应丢失的原样重试、登记回滚以及服务重启后取消持久批准；Go、Web、Android 和 iOS 使用共同的固定合成向量验证批准签名与身份绑定的配对 transcript。

这些结果只证明设备加入门禁及其正常链路，不证明未来密文的密码学撤销。未在 Android/iOS 真机直接完成新流程的界面验收；原生核心通过真实临时 Go server 的集成测试验证。内容密钥世代与不可信中继下的撤销完成条件尚待实现，见 [plan](plan.md#设备撤销的加密边界)。

配对批准重试额外验证：网页模拟服务端提交后响应丢失，重试必须发送相同的批准及配对密文；Go server、Android、iOS 实测交付后的同一次批准仍可确认。iOS 另外在真实临时中继下模拟交付确认网络失败，候选方返回的已登记身份仍可登录。

批准失败界面补充自动检查：Web 直接点击允许和失败条的重试按钮，Android/iOS 调用界面使用的状态模型，均确认网络失败后重用同一批准且不取消旧操作；过期后明确换码并取消旧操作，不沿用上次同意。Web 另覆盖断网重连保留操作；原生状态模型覆盖退出与换码，Android 另覆盖迟到回调不能完成新操作。未在原生真机点击这些失败按钮。

## 设备安全域（协议 9，发布前验收）

2026-10-18，未发布工作树。固定授权端、随机成员时期密钥、完整对象授权与自动执行隔离的设计见 [architecture §9](architecture.md#9-账户设备和密钥)。下面记录已实际验证的范围，不代表已部署。

- Go 全量通过（20 个包、1011 个测试及子测试），核心授权和中继的定向 `-race` 并发检查通过；包含空闲执行端同步隔离、删除完成证明、伪造旧 root 控制、持久受理、时钟回拨、真实处理器的去重与撤销后拒绝。`govulncheck` 未发现代码调用到的已知漏洞。
- 网页类型检查、构建、依赖审计及 760 项测试通过，包含未知请求重新授权失败时仍保留同一请求、旧图片单独标记未验证的回归。使用真实 Go 授权端生成签名和 HPKE；模拟恶意中继提供假授权域时，候选端未经本机图案确认或明确拒绝都不会保存信任状态。
- Android 核心 228 项、终端 7 项、App 206 项、正式构建的 lint 与编译通过。独立测试包在 Android 11 真机运行 3 项实际 Keystore 测试，验证账户包装、计数器跨实例持久化、通知子密钥修复和损坏安全状态拒绝覆盖；没有覆盖日常使用的应用数据。
- iOS 核心 437 项通过；iPhone 18 Pro / iOS 27 模拟器 App 310 项通过，含本机图案确认的等待与拒绝、真实 Keychain 中的计数器和通知子密钥、损坏状态拒绝覆盖。统一设备入口、旧图片标记、跨时期重试及测试窗口激活后，全套 310 项再次通过。
- 本机 Chrome 扩展直接操作隔离的本地中继、daemon、独立 tmux 与真实 Codex 0.163.0。候选浏览器和 CLI 核对相同四个图案，先在候选端确认，再由发起方批准。网页终端输入到达真实 CLI；网页聊天发送后收到 `SECURITY_E2E_WEB_OK`。
- 同一环境增加两台临时执行电脑。网页一次点击删除其中一台，显示等待保留电脑；另一台保留电脑上线后后台自动安装隔离，页面变为“设备移除已完成”，没有逐台人工确认。核对被移除设备登记已清除、墓碑存在，该设备的本地 CLI 重新登录被拒；原会话在新时期继续收到 `SECURITY_E2E_AFTER_REMOVAL_OK`。

手动升级另用旧版二进制建立格式 3 的临时账户与一条会话，再执行文档中的 3→4→5 SQL；设备公钥、登记签名与会话行保持不变。新版拒绝未手动升级的第 1 代状态；手动改为第 2 代并执行安全初始化后，原 root、设备 seed 与身份全部保留，新的公开创世状态成功固定到中继。这个存储演练使用占位程序，真实 CLI 链路由上一组独立验收覆盖。

四端 473 份生成文件与 proto 完全一致。全部运行材料和截图保留在任务工作区的验收输出，不含入库的真实账户密钥。完整改动的独立审查与正式产物状态以对应源码提交和 Release 记录为准。本轮没有验证真实恶意服务器入侵、硬件失陷或备份回滚；这些也不能由一次端到端操作证明。管理权转交与灾难恢复未实现，旧格式历史仍只读且未验证。


## 协议 10：A–H 结构调整（2026-10-18，本地候选）

本记录针对尚未提交、尚未发布的协议 10 工作树。设计见 [architecture §9](architecture.md#9-账户设备和密钥)，默认升级路线见 [self-hosting](self-hosting.md#upgrading-to-the-phone-authority-protocol-10)。

- Go：`gofmt -l internal cmd` 无输出；`go vet ./...`、`go test ./... -count=1` 通过。保留持久受理日志、最多一次执行、执行 gate、严格链延伸和恢复测试。
- 网页：`pnpm typecheck`、`pnpm test`（774 项）、`pnpm build` 通过。
- Android：核心 265 项、App 209 项通过；`:app:lintDebug`、`:app:assembleDebug`、`:app:assembleMinified` 通过。并行构建曾耗尽临时磁盘空间，清理本工作树的增量编译缓存后，以单 worker、关闭 Kotlin 增量编译完成同一组检查。
- iOS：`ios/scripts/check.sh` 的核心测试与 `buf generate` 通过；洁净检查因本次协议生成文件尚未提交而失败。本任务禁止提交，因此保留这些改动，并单独执行脚本的 App 构建与测试步骤；复用现有 iPhone 18 Pro 模拟器，301 项 App 测试通过。
- 新增回归覆盖独立租约的 72 小时上限、续期不增长成员链且不影响待恢复请求、发布响应丢失与配对批准后重启、等候候选确认收件、当前 checkpoint 的密文持久化与无历史前缀读取、租约到期暂停内容发布并在续期后恢复、吊销保留档案与显式删除，以及跨四端的普通手机交接向量。Android 交接另经真实 Go 中继与合成客户端走过一遍。

这些是隔离的自动测试和模拟器测试。新功能没有额外做真实 CLI 与手指操作的端到端验收，没有操作真手机、日常 daemon、生产中继或现有部署。高级账户保留路线未做手工迁移演练。界面稿源文件已核对；Chrome 的本地文件预览被浏览器 URL 策略拒绝，未完成亮暗主题和 200% 字号的浏览器目视验收，也未切换内置浏览器。

## 任意客户端管理：网页批次 C（2026-10-20，本地候选）

当前 checkout 的网页管理界面接入批次 B 的 API，协议仍为 10。本记录不代表三端联合功能已发布。

- `pnpm install --frozen-lockfile`、`pnpm test --maxWorkers=4`、`pnpm build` 和 `go test ./...` 通过。界面回归覆盖管理端/普通 Client/Machine 的入口，换码和交接 offer 的离线保存确认、保存失败、未完成操作、配对取消响应丢失及管理端退出提示。
- 本机 Chrome 扩展与 `playwright-cli`：用 `?demo` 核对 390 与 1440 宽、亮暗主题、管理/非管理/Machine、配对码与二维码/SAS、账户安全、交接准备、档案、恢复待处理及未登录入口。新 v48 管理界面稿核对亮暗；账户安全页另用调试注入把字号放大到 200%，不等同于系统字号真机验收。
- 产品链路从独立 `RA_DEV_DIR` 的 `dev-env.sh start --no-account` 开始：临时账户/数据库/状态目录/tmux socket/自动分配端口，显式允许临时网页 origin。Chrome 直接操作创建账户、确认恢复码保存、发配对码；CLI 先确认 SAS，网页再批准，测试电脑加入并启动 daemon。会话由测试 CLI 创建，网页直接发送无文件操作的简短消息，经本地 server → daemon → tmux → 真实 Codex 0.163.0，网页收到约定回复。没有用调试调用代替消息发送或配对批准。
- 同一临时账户在网页移除电脑，确认原档案仍可进入重接；再经单独确认删除记录，中继电脑记录数为 0。网页退出时核对唯一管理端的针对性提示，再清除临时浏览器密钥。测试结束关闭测试标签并清理隔离环境；未操作生产中继或日常 daemon。

未覆盖：档案实际重接、六条跨端有向交接、Android/iOS 真机、48 小时恢复的真实等待及全部重启矩阵、真实 Web Push 的允许/拒绝/后台投递、浏览器部分/全部存储损坏和操作系统字号。保存失败等故障由自动测试注入；demo 是视觉检查，不能代替上述真实链路。界面与文案规则见 [design-system](design-system.md#8-文案)，当前界面稿为 [v51](design/client-v51.html)。


## Claude 模型菜单短标签（2026-10-23，本地候选）

macOS、本 worktree 构建的 daemon、Claude Code 2.1.300；使用 `scripts/acceptance-claude.sh` 的独立状态目录、tmux socket 和临时工作目录。通过本地 CLI socket 驱动真实 tmux 会话，没有经过 server，也没有直接操作网页、Android 或 iOS，没有操作日常 daemon 或会话。

- 基线复现模型切换、切换事件记录和切回失败，实际错误为 `timed out waiting for the cursor on Sonnet 5.5`；菜单画面与外部行为见 [claude-code-notes §9](claude-code-notes.md#9-切换模型和-effort)。修复后的两次完整脚本均为 `all checks passed`，第二次包含移动后再次核对完整模型名的保护。
- 最终脚本覆盖消息和事件顺序、批准/拒绝、单选/多选、中断、本地草稿排队、模型与 effort 切换和切回、设置文件校验值不变、权限模式切换、计划批准、停止/恢复及 daemon 重启。模型切换事件和切回是脚本的无输出断言，失败会计入结果。
- `TestSetModelShortLabels2_1_300` 和 `TestModelRowShortLabels2_1_300` 使用两张真实菜单 fixture 和现有目录 fixture，验证短标签、最后一行说明保留、Default 行排除及同家族不同版本不混淆；`TestSetModelRechecksShortLabelDetail` 验证移到目标行后名称不符时不确认。分别撤掉对应修复后测试失败，恢复后通过；新控制流程测试使用 `testing/synctest`。
- `go test ./internal/claude -count=1`、`go test ./...` 和 `git diff --check` 通过。临时 daemon、tmux 和状态目录已清理；未修改协议或存储格式，没有推送、发布或部署。未验证其他 Claude Code 版本、短标签菜单的小窗口折行，或 CLI 本次未列完整缓存目录的原因。

### 定时任务第一阶段

2026-10-24，macOS，协议 11；当前 worktree 构建，未发布。后端和协议范围见 [architecture §18](architecture.md#18-定时任务)。

- 自动测试：`go test ./...`；`go test -race ./internal/daemon ./internal/server ./internal/relay -run 'TestSchedule|TestCalendar|TestMCP|TestTaskOwned'`。覆盖纽约春季不存在时刻、秋季两次相同时刻只取早一次、上海、工作日、补跑、截止及每天一次；任务会话隐藏和接手、退出与恢复、运行中不关 CLI；通知的可用条件、三次上限及跨重启计数、final 摘要；MCP 递归委托和周期最小间隔；现有布局 6 库直接启动、默认分页排除/按 ID 查询、旧修订不能改归属，以及 heads 不一致后重传。
- 网页：`cd web && pnpm typecheck && pnpm test`，84 个文件、1065 项通过。Android：`cd android && ./gradlew :core:test :app:testDebugUnitTest` 通过。iOS core：`cd ios/RemoteAgentCore && swift test`，83 个 suite、527 项通过。iOS App：`xcodebuild -quiet -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent -destination 'platform=iOS Simulator,name=iPhone 18 Pro' -parallel-testing-enabled NO build test`，328 项通过，零失败。三端验证新字段解析、通知白名单和既有列表对任务归属的处理，没有新增定时界面。
- iOS App 验收修正了终端测试的传输替身：原来的真实 socket 指向拒绝连接的端口，会在首次发送后停止，导致后续帧断言失败；改用只接受帧的内存 socket 后，保留的行为断言及全套 App 测试通过。默认并行模拟器测试启动曾停在 Xcode 收集诊断，最终以串行方式完成；本次启动的模拟器已关闭。
- 上一轮变异验证的范围：当时只检查了日历解析、截止、关闭方法内部、接手、通知次数及重放、MCP 周期下限及运行期禁令、结束标注、server 排除和 relay 推送抑制这 11 个指定位置，没有删除实际创建路径的归属赋值，也没有断开生产调度循环的关闭调用。因此它不能证明创建和自动关闭的接线已经覆盖；这两个缺口由下方第一轮反馈的生产路径测试补齐。编译错误不算检出。
- 真实 CLI：`ios/scripts/dev-env.sh start --daemon` 在独立 `RA_DEV_DIR` 启动本地 server/daemon、临时账户、数据库、状态目录和 tmux socket；`RA_DEV_DIR="$RA_DEV_DIR" go run ./scripts/acceptance-schedule` 再建立可控的临时管理客户端和测试电脑，用原生 Claude Code 2.1.300、`claude-haiku-5-5` 走加密 Forward → server → daemon → tmux → CLI → 加密事件回读。创建约两分钟后运行的 UTC 日历任务，CLI 实际调用一次 `notify_user`，运行记录标记已通知，结束后 CLI 退出；默认分页里没有该会话，按 ID 能解密读到会话和历史、通知事件与结束标注；再用客户端恢复并发送一条消息，接手后出现在默认列表。最终一次完整验收通过，环境已停止并清理。
- 操作边界：这是 Go 协议客户端的自动验收，不是网页、Android 或 iOS 的直接界面操作。Claude 的该次 MCP 工具审批在隔离终端里单次允许，没有持久添加免审批规则。没有接线上中继、日常 Remote Agent 账户或既有会话；真实 CLI 使用已登录的 Claude 凭据并消耗少量额度。
- 未覆盖：真实 Codex 的这套新增流程、真手机、FCM/Web Push 实际送达、真实夏令时切换及休眠；失败/中断关闭与 daemon 重启补传由自动测试覆盖。`notify_user` 成功只证明已持久记录供投递，不证明用户收到。

复现时从当前 checkout 在同一个 shell 执行，需已登录的 Claude Code、tmux 和 Go：

```sh
export RA_DEV_DIR=$(mktemp -d)
trap 'ios/scripts/dev-env.sh stop' EXIT
ios/scripts/dev-env.sh start --daemon
go run ./scripts/acceptance-schedule
```


### 定时任务第一轮反馈

2026-10-24，协议仍为未发布的 11，产品版本未改。此轮只在任务 worktree 提交，没有推送、发布或部署；设计现状见 [architecture §18](architecture.md#18-定时任务)。

| 反馈 | 修法与回归测试 | 实际检出的变异数 |
|---|---|---|
| 1 | 自动派发按 ScheduledAt 的当地日期占用，skipped 不占；下一次只依据 LastCalendarDate。`TestCalendarCatchupOccupiesOccurrenceDateOnly` 覆盖跨午夜补跑、跳过及重启 | 2 |
| 2 | 手动日历试跑保存自动游标，不消耗自动日期或次数，达到自动 max_runs 后仍可手动试跑；until 仍是硬截止。`TestCalendarManualRunPreservesAutomaticOccurrence` 使用 max_runs=1 | 5 |
| 3 | 创建/修改拒绝过去的 until，过期任务不能立即运行，改钟点后马上公布真正下一次。`TestCalendarDeadlineAndEditBoundaries` | 3 |
| 4 | 无用户消息的 CLI 后续轮继承持久上下文、MCP 禁令和结束标注；后续通知仍更新原运行记录。`TestScheduledBackgroundFollowupKeepsContext`、`TestHumanInterjectionEndsMCPRestrictionAndFollowupNoticesRemainRecorded` | 1 |
| 5 | 只认 CLIENT/LOCAL，明确恢复由真实 ResumeSession RPC 写带来源的恢复事件，接手可重放。`TestTakeoverNeedsVerifiedHumanOrExplicitResume`、`TestExplicitResumeRPCClaimsScheduledSession` | 2 |
| 6 | 用户中途插话清上下文和本轮定时标注，该轮恢复普通结束推送规则。`TestHumanInterjectionMakesScheduledTurnOrdinary`，relay 的无标注事件规则由既有推送测试覆盖 | 1 |
| 7 | transcript 未成功读完就推迟关闭。`TestScheduledClosureWaitsForReadableTranscript` | 1 |
| 8 | 用户受理和关闭共用生命周期顺序，先受理就接手，关闭已开始就等待并恢复；失败后退避五秒，新提交事件可提前唤醒。`TestScheduledCloseAndHumanAdmissionHaveOneOrder`、`TestScheduledCloseBacksOffUntilNewEvent` | 2 |
| 9 | 活跃或历史 uncertain 运行都排除自动关闭，并先观察运行状态再决定清理。`TestUncertainRunNeverClosesAutomatically` | 1 |
| 10 | 游标和恢复内部状态照常持久化，但不推进任务 CAS/机器任务修订；客户端可见变化仍推进。`TestScheduleRevisionIgnoresProgressCursors`，并核对既有 late cursor 测试 | 1 |
| 11 | 三端保留任务审批等待处理项和项目计数，仅排除普通进行中/已结束列表；网页待处理卡强制带项目。网页 flows、Android/iOS Timeline 回归 | 7 |
| 12 | 最后一条 final 的完整文本去掉 Markdown 标题符号、合并空白后截前 200 字。`TestRunSummaryUsesWholeFinalAnswer` | 1 |
| 13 | MCP run/resume 也校验周期下限。`TestMCPRunAndResumeRecheckMinimumIntervals` | 1 |
| 14 | 核实隐藏会话仍计入试用账户 200 个会话的限额；超限从 server 经 relay 明确回传 relay_session_limit，运行持久失败并停止自动续跑。server 实际填满隐藏会话、relay HTTP 回调和 daemon 持久重启测试分别覆盖 | 3 |
| 15 | scope 与 architecture 明确披露明文定时通知类别及普通结束推送模式的侧信道。`TestScheduledPushMetadataDisclosure`；变异删除整个披露段落 | 2 |
| 16 | `TestScheduledCreationWritesOwnership` 直接走真实创建和落盘；`TestRealScheduleLoopClosesCompletedCLI` 启动真实调度循环，不直接调用关闭方法。旧记录的覆盖说法已收窄 | 2 |

变异脚本为 `python3 scripts/check-schedule-regressions.py --clients`，共 35 个独立位置；逐次恢复源文件，全部由实际断言失败检出，不把编译错误或没有跑到测试算通过。网页、Android、iOS 的待处理和项目投影分别做了删除修复的验证。文档的两次变异删除整个隐私披露行。

最终验证：`go test ./...`，以及 `go test -race ./internal/daemon ./internal/relay ./internal/server -run 'TestSchedule|TestCalendar|TestMCP|TestHumanInterjection|TestTakeover|TestRelaySession|TestHiddenSessions|TestUncertain|TestExplicitResumeRPC|TestRealScheduleLoop|TestRunSummary'`；`cd web && pnpm typecheck && pnpm test`（84 文件、1066 项）；`cd android && ./gradlew :core:test :app:testDebugUnitTest`；`cd ios/RemoteAgentCore && swift test`（83 suite、528 项）；串行 `xcodebuild -quiet -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent -destination 'platform=iOS Simulator,name=iPhone 18 Pro' -parallel-testing-enabled NO build test`（328 项、零失败）。

真实 CLI 复验使用上方同一复现命令、独立的 RA_DEV_DIR、本地 server/daemon、临时账户、状态和 tmux socket，Claude Code 2.1.300 / Haiku 5.5。Go 加密客户端创建日历任务，经 server、daemon、真实 CLI 调用 notify_user，运行结束退出；默认列表隐藏、按 ID 回读、恢复回复接手全部通过。新增检查在允许那一次 MCP 调用之前，先从中继按活跃运行会话 ID 解密读回 TaskOwned=true 的会话，并确认其中有审批/提问/计划或弹窗等待字段；三端回归测试确认这份数据进入「需要处理」及项目计数。没有将该检查冒称为直接操作客户端界面。

临时环境已清理，模拟器测试已结束。未覆盖的仍是真手机、实际 FCM/Web Push 送达、真实 Codex 的这套新增链路，以及真实休眠和夏令时切换；日期边界、并发、重启及结果不确定场景由自动测试覆盖。没有改变账户配额，也没有声称按 ID 取回的数据属于 server 默认列表。


### 定时任务第二轮反馈

2026-10-24，仍为未发布的协议 11，产品版本未改。以下验证在任务 worktree 完成，仅本地提交，没有推送、发版或部署；当前设计见 [architecture §18](architecture.md#18-定时任务)。

| 反馈 | 修复验证与回归入口 | 本轮实际检出的变异数 |
|---|---|---|
| 1 | `TestOrdinaryHumanReplayDoesNotWriteMetadata` 重放 300 条人工 QUEUED，以 session.json 的原始字节哨兵检出重复写入；普通会话的内存上下文仍会清除。既有接手测试核对任务归属变化 | 1 |
| 2 | `TestColdListIncludesLiveTaskOwnedApprovals` 从真实 server 的默认 ListRemoteSessions 读取；网页 paging、Android/iOS DirectoryRefresh 从加密列表冷启动并再刷新，核对待处理、项目归属及普通列表过滤，未直接填 remote.sessions。SQL 及三端待处理/项目投影分别删除修复 | 7 |
| 3 | `TestRecurringResumeAndManualFailures` 覆盖 interval/calendar 恢复、max_runs 和各类手动结果；`TestManualTrialFailureBoundaries` 走派发失败、输入暂停后取消、无法确认、中断以及显式暂停/取消的生产路径。手动无法确认不会迟到接回并覆盖自动计划；显式取消保留空游标 | 5 |
| 4 | `TestSkippedManualTrialRestoresAutomaticDispatch` 真实走试跑过期跳过路径，再走自动派发和 max_runs，核对 RunNow、Manual、Dispatches 和当地日期 | 1 |
| 5 | `TestMCPRestrictionUsesCurrentTurnNotQueue` 对 create/update/run 分别核对：当前人工轮后排定时消息仍允许、当前定时轮后排人工消息仍拒绝；既有新开会话保护测试保留 | 2 |
| 6 | `TestHumanAdmissionBoundsRunningResumeRetry` 用 tmux 仍存在而 Exited=true 的状态核对 errRunning 和恰好两次尝试。5 秒 context 仅防回退后无限重试，不把短耗时作为成功标准 | 1 |
| 7 | `TestPublicationRefusalBeforeAndAfterAdmission` 覆盖报告早于身份回写、已排队、已开始三种顺序，核对持久失败、队列撤回和真实控制写入中的中断键。`TestScheduledCreationWritesOwnership` 核对创建时持久化运行 ID；`TestQuotaStopRetriesAndDoesNotInterruptHuman` 让真实调度循环处理 Enter 后迟到的确认，并核对人工轮不受中断 | 4 |
| 8 | `TestMCPDispatchReportsMinimumIntervalReason` 分别验证 interval 和重复 after_turn 的专用原因；既有权限变化原因测试仍通过 | 1 |
| 9 | `TestFollowupSurvivesLaterSkippedRun` 实际插入较新 skipped 后重载任务，验证原运行的通知、摘要、运行 ID 和幂等游标；同时覆盖任务仍调度及已终结两种状态 | 2 |

本轮新增 24 个变异位置，连同上一轮 35 个共 59 个均已实际验证。入口为 `python3 scripts/check-schedule-regressions.py --clients`，也可用 `--only r2-` 定位本轮。此次完整跑过原有及新增位置，后加的显式取消位置和收紧后的 Android 项目断言另行定向复验；未把编译失败当成检出。Android 项目测试先断言项目数再访问 single，避免把空集合异常算作断言证据；本轮 Android 变异要求输出实际 AssertionError。

最终检查全部通过：

- `go test ./...`。
- `go test -race ./internal/daemon ./internal/relay ./internal/server -run 'Test(Schedule|Calendar|MCP|Human|Takeover|RelaySession|HiddenSessions|Uncertain|ExplicitResumeRPC|RealScheduleLoop|RunSummary|OrdinaryHumanReplay|RecurringResume|SkippedManual|PublicationRefusal|QuotaStop|Followup|ColdList|TaskOwnedPaging|ManualTrial)' -count=1`。
- 网页 `pnpm typecheck && pnpm test`：84 文件、1067 项。
- Android `./gradlew :core:test :app:testDebugUnitTest`：Core 379 项、App 301 项，零失败。
- iOS Core `swift test`：83 suite、529 项。

真实 CLI 验收为本地隔离 server/daemon、临时账户与状态目录、独立 tmux socket，Claude Code 2.1.300 / Haiku 5.5。`scripts/acceptance-schedule` 经加密 Forward 创建日历任务；到点前重启一次 daemon，确认保存的任务仍可读取并派发；真实 MCP 审批已挂起时再重启一次，先通过加密 GetLiveSnapshot 确认重放后的会话 TaskOwned=true 且 PendingApprovals>0，再用没有会话缓存或订阅的新 Go 加密客户端从默认 ListRemoteSessions（未传 session_ids）读回并解密，确认该会话仍在待处理数据里。随后单次批准 notify_user，核对通知、摘要、CLI 退出、已结束默认分页排除、按 ID 历史和人工恢复回复接手。全部通过。

复现时保持同一 shell，让退出清理生效：

```sh
export RA_DEV_DIR="$(mktemp -d)"
./ios/scripts/dev-env.sh start --daemon
trap './ios/scripts/dev-env.sh stop' EXIT
go run ./scripts/acceptance-schedule
```

临时环境已清理。上述操作是 Go 合成客户端和 tmux 审批触发，未声称直接操作三端产品界面；三端真实列表解密及筛选由客户端回归测试验证。未覆盖真手机、FCM/Web Push 实际送达、真实 Codex 同链路、真实休眠和夏令时切换。


### 定时任务第三轮结构重做

2026-10-24，未发布的协议仍为 11，产品版本未改。只在任务 worktree 本地提交，没有推送、发版或部署。目标结构见 [architecture §18](architecture.md#18-定时任务)。前两轮记录保留为当时的验证；其中影子状态和满额专用控制的实现、测试预期与变异位点已被本轮替换。

| 反馈 | 结构及删除项 | 回归与实际变异 |
|---|---|---|
| A | `ManualRequest` 保存独立请求时间/ID，与自动计划共用唯一 Active；所有触发类型的额外执行均不计 max_runs。删除 RunNow、全部 Automatic 字段和 restoreManualSchedule；手动生命周期不保存或还原自动状态，也不触发自动迟到接回 | `TestManualExecutionLifecycleMatrix` 为 4 种触发 × 11 个边界，含请求重启、dispatching 重启、queued 重启、派发失败、跳过、输入暂停与各种结束结果；`TestManualControlMatrix` 为 4 种触发 × 待发/已开始 × 暂停/暂停恢复/取消。另覆盖状态准入、uncertain 原迟到游标、权限变化拒绝、双向串行和补跑窗口、暂停恢复不重复占日历日期。14 个变异位置 |
| B | 满额只关联新开会话，通过创建时持久的 ScheduledRunID 找到 Active 或恢复记录；failed/relay_session_limit 记录交给原自动关闭 worker。删除 stopUnpublishedScheduledRuns、专用撤回/中断及 interruptRunBy；沿用同一读记录、归属检查、生命周期排序和失败退避 | `TestPublicationRefusalUsesScheduledClosure` 为自动/手动 × 报告在关联前、关联前重启、已排队、已开始、已结束；检查持久失败、幂等及关闭。`TestRelayQuotaIgnoresResumeSession`、`TestQuotaClosureReusesReadAndTakeoverSafety`、`TestQuotaClosureDoesNotBlockScheduleLoop` 验证 resume 不入路径、读失败/接手不关、ctlMu 被占用不阻塞调度。8 个变异位置 |
| C7 | interval 首次时间固定为相位锚点；恢复保留未来游标，否则沿原相位向上取点，跳过已消费的自动时刻，忽略手动历史 | `TestIntervalResumePreservesPhase` 覆盖显式 At/初始延迟、未来/过期/空游标、有无手动历史及整点边界；`TestIntervalInitialDelayPhaseSurvivesEditAndRestart` 覆盖修改定义后保存、重启及再次计算。4 个变异位置 |
| C8 | 两端全部项目的进行中计数排除 taskOwned，需要处理计数继续包含 | Android/iOS `allProjectCountsExcludeQuietTasksButIncludeApprovals` 核对直接计数、全部项目菜单、待处理列表和进行中列表。2 个变异位置 |

变异脚本仍为 `python3 scripts/check-schedule-regressions.py --clients`。本轮新增/重做 28 个位置，加上仍适用且已重跑的 45 个，共 73 个全部实际检出；完整执行 71 个后，新增的迟到准入和恢复满额关联两个位置分别定向验证。每次恢复原文件，编译失败不算检出。旧机制对应的变异已删除，没有保留针对已删除字段或函数的检查。

最终验证：

- `go test ./...` 通过。并行验证时一条既有 tmux 子进程握手测试曾超时，单独全量重跑通过；没有改动该测试。
- daemon、relay、server、schedule 的相关 `-race` 通过；新增恢复满额关联另跑 daemon 的满额/关闭相关 race。
- 网页 `pnpm typecheck && pnpm test`：84 文件、1067 项通过。
- Android `./gradlew :core:test :app:testDebugUnitTest`：Core 380 项、App 301 项，零失败。
- iOS Core `swift test`：83 suite、530 项通过。

真实 CLI 使用独立 RA_DEV_DIR、临时账户、本地 server/daemon 和独立 tmux socket，Claude Code 2.1.300 / Haiku 5.5。运行 `scripts/acceptance-schedule`，经加密 Forward 创建每天的日历任务，max_runs=1：

1. 到点前重启 daemon，读回保存的任务，再请求立即运行。
2. 比较手动请求和完成前后的自动状态、原因、NextRunAt、Dispatches、LastCalendarDate，全部相同；手动运行已完成且 CLI 退出，自动计数仍为 0。
3. 手动审批挂起时再重启 daemon；加密 GetLiveSnapshot 确认 TaskOwned=true、PendingApprovals>0，新的无缓存客户端从默认 ListRemoteSessions 冷读到待处理数据，然后单次批准 notify_user。
4. 原定当天自动时刻照常派发真实 CLI，再次核对审批与通知；结束时共两条运行记录、一次自动派发、自动当地日期与原计划相同、任务按 max_runs=1 完成。
5. 核对自动 CLI 退出、已结束默认列表排除、按 ID 读回通知和带定时标注的结束事件、用户恢复回复后重新进入默认列表。

以上全部通过，临时环境已清理。调用来自 Go 合成加密客户端，审批由 tmux 按键触发，未声称直接操作三端产品界面；需要处理筛选由三端测试验证。没有额外验证真实满额账户下的 CLI 关闭、真实 Codex 同链路、真手机或实际推送送达。


### 定时任务第四轮反馈

2026-10-24，仍是未发布的协议 11，未改产品版本。只在任务 worktree 本地提交，没有推送、发版或部署。此轮修正第三轮把 interval 相位写进用户定义的做法；当前设计见 [architecture §18](architecture.md#18-定时任务)。

| 反馈 | 修法、回归入口与证据 | 本轮实际变异数 |
|---|---|---|
| 1 | 相位独立保存在 IntervalPhase，触发定义不再被派生 at 改写；只改非时间字段保持相位，更新用 nextInterval 越过已消费点，派发前另核对上一次自动非跳过 ScheduledAt。`TestIntervalDefinitionRoundTripDoesNotRedispatch` 为省略/显式 at × 客户端/MCP × 无尾记录/手动/跳过，含保存重启、时区偏移原值和只改标题；`TestAutomaticDispatchRejectsConsumedOccurrence` 独立塞入陈旧游标验证最后防线 | 3 |
| 2 | 手动派发前再查状态：lateRuns 或 uncertain 继续等待；自动任务失败或终结后把原排队请求记为带原因的 skipped。迟到确认及保存失败回滚都按运行 ID，不依赖最后一条历史。`TestPendingManualWaitsForAutomaticConfirmation`、`TestPendingManualSkipsWhenAutomaticStops`、`TestLateConfirmationFindsRunByID`、`TestLateConfirmationRollbackKeepsOriginalRunID` 覆盖等待、失效、尾部插入手动/跳过记录及落盘失败 | 5 |
| 3 | resume_session 的锁前阶段只选择目标；取得生命周期锁后再检查 Exited，复用持锁的恢复入口并在同一顺序下受理输入，旧 worker 排空期间仍按既有规则释放锁、重新检查代际。`TestScheduledResumeRechecksAfterAutomaticClose` 用真实关闭方法和 barrier 复现选择后已关闭、关闭持锁时准入等待两种顺序，并验证旧关闭请求不影响恢复后的代际 | 1 |
| 4 | 选择持久队列作为接手事实来源：公共队列保存入口在成功受理或已替换的受理不确定边界接手，启动时也检查 Queue/Held。这样关闭路径不需要重复检查队列，QUEUED 事件丢失和元数据写入未完成都可修复；只改归属，不解除当前轮定时上下文。`TestAcceptedHumanQueueOwnsSessionWithoutQueuedEvent` 覆盖 CLIENT/LOCAL、系统/未知/nil 来源和事件失败/目录同步失败/正常保存；`TestCanonicalHumanQueueRepairsOwnershipOnRestore`、`TestRejectedHumanQueueDoesNotTakeOwnership` 覆盖恢复及未受理反例 | 3 |
| 5 | failed 的 at、非重复 after_turn 在 resume 时返回 FailedPrecondition，明确提示额外立即执行或修改定义。为使提示可执行，允许在这类失败后显式请求一次手动重试，以 RetryFailed 标明意图，不保存/还原自动计划；失败前已排队的普通请求仍跳过，失败的周期任务仍须恢复或改定义。`TestFailedOneShotResumeRequiresExplicitRetry`、`TestOneShotPendingBeforeFailureIsNotExplicitRetry`、`TestFailedRecurringRunStillRequiresResume` 验证错误不改变任务、提示可执行、自动次数不变和准入边界 | 3 |

`python3 scripts/check-schedule-regressions.py --clients` 的当前 88 个位置全部实际检出，本轮新增 15 个；每组原测试先通过，再临时变异，并在 finally 恢复源文件。相同测试命令在一次运行中只做一次原测试检查；编译失败不算检出。本轮保留的三端需要处理、项目与全部项目计数回归也在脚本中通过原测试和变异验证。

最终 `go test ./...` 全部通过；daemon、relay、server、schedule 的相关 `-race` 通过，包含本轮 interval、挂起请求、迟到回滚、关闭竞争、队列接手及失败一次性任务测试。MCP 正常测试随 Go 全量通过。本轮未改网页、Android、iOS 产品代码，没有额外重跑完整客户端套件。

真实验收使用独立 RA_DEV_DIR、临时账户、本地 server/daemon、独立 tmux socket，Claude Code 2.1.300 / Haiku 5.5，入口仍为 `scripts/acceptance-schedule`。日历任务的手动额外运行、当天原定自动运行和 max_runs=1、审批中重启、默认 ListRemoteSessions 冷读待处理数据、notify_user、CLI 退出、历史回读和人工接手均通过。

新增 interval 真实链路：通过加密 Forward 创建每小时一次的任务，让真实 CLI 完成首次运行；从接口读回整份 Spec，只改标题，再连同原触发配置、原 at 和修订号回交 update。连续观察四秒、覆盖多个真实调度 tick，仍然只有一次派发和原来的运行 ID，NextRunAt 与编辑前相同且晚于已完成 ScheduledAt，触发定义没有被改写。随后确认 CLI 退出并取消未来调度。此路径与原日历链路全部通过，临时环境已清理。

以上为 Go 合成加密客户端与 tmux 审批触发，没有冒称直接操作产品界面。人工存储故障和关闭并发由可控回归测试验证，未在真实 CLI 环境人为破坏磁盘；真手机、真实 Codex 同链路与实际推送送达未覆盖。

### 定时任务第五轮反馈

2026-10-24，仍是未发布的协议 11，产品版本未改。只在任务 worktree 本地提交，没有推送、发版或部署。当前行为见 [architecture §18](architecture.md#18-定时任务)。

| 反馈 | 修法与回归证据 | 本轮新增实际变异数 |
|---|---|---|
| 1 | 同时刻防重复派发只用于 interval、calendar、重复 after_turn。失败 at 的定义原样回交或只改标题后，仍派发原 ScheduledAt 并记录新运行；resume 的错误提示继续提供立即运行和修改定义两条路。`TestFailedAtDefinitionUpdateRetriesSameOccurrence` 验证两条定义回交路径；原周期去重和相位测试保留 | 1 |
| 2 | ManualRequest 的 RetryFailed 意图传入运行记录并跨重启保留。失败一次性任务的显式重试正常结束后，仍处于 failed 的任务改为 completed，原因 explicit_retry_succeeded；失败、中断保留原计划，用户期间的暂停或取消同样保留。`TestFailedOneShotResumeRequiresExplicitRetry` 核对成功结果；`TestFailedOneShotRetryOutcome` 为 at/非重复 after_turn × 成功/失败/中断 × 无控制/暂停/取消，覆盖运行前后重启、自动计数不变、完成后拒绝再次重试。普通手动执行矩阵继续核对不改变自动计划 | 3 |
| 3 | 后续扫描与待跟踪判断共用同一个上下文条件：模型已收到定时输入、有会话、上下文尚未关闭，不依赖运行结果。未收到输入的投递仍独占确认游标，防止后续扫描吃掉迟到确认事件。`TestNonCompletedScheduledFollowups` 为 interrupted/failed × 非终态/取消终态 × CLIENT 输入/LOCAL 输入/明确恢复/退出/另一运行接管，核对通知次数与正文、final 摘要、任务和机器修订、重启持久化、重复扫描不重计及上下文结束后不再计入；原迟到确认测试验证游标边界 | 3 |

本轮新增 7 个变异位置均实际检出；另重跑第四轮 15 个位置，全部检出。每组原测试先通过，再临时去掉修复或恢复错误条件；编译失败不算检出，源文件随后恢复。入口为 `python3 scripts/check-schedule-regressions.py --only r5-`（第 3 条补充边界后重跑 `--only r5-03`）和 `--only r4-`。本轮没有重跑全部客户端变异或客户端完整套件，三端产品代码未改。

最终 `go test ./...` 通过。首次全量执行检出了第 3 条扩大扫描范围后吞掉迟到确认游标的回归；补上「模型已收到定时输入」的上下文起点条件后，原迟到确认、手动请求和按 ID 接回测试及全量均通过。没有放宽原测试预期。

相关 race 检查通过：`go test -race ./internal/daemon ./internal/relay ./internal/server ./internal/schedule -run 'Schedule|Scheduled|Followup|FailedOneShot|FailedAt|Manual|OneShot|LateConfirmation|PendingManual|Interval|Calendar|MCP|TaskOwned' -count=1`，四个包均通过，覆盖本轮三个反馈和相关迟到确认路径。

真实 Claude 补测使用独立 RA_DEV_DIR、临时账户、本地 server/daemon、独立 tmux socket，Claude Code 2.1.300 / Haiku 5.5。临时 Go 合成加密客户端创建普通会话和 at/resume_session 任务；定时消息让 Bash 在后台等待外部文件，再在前台运行另一个等待命令。通过加密 Interrupt 中断前台轮，随后在测试环境创建后台等待的文件，没有发送新的人工消息。审批由 tmux 按键触发。

两次都观察到原运行保持 interrupted、任务保持 paused，后台完成自己开的后续轮摘要记回原运行。第一次 notify_user 也成功，原运行保存通知次数 1、正文和 final 摘要；临时程序因反复解码未清空旧 Active 指针而卡在等待，结果从隔离 daemon 存储核对，不能算自动脚本全通过。修正临时程序后再跑，第二次模型把中断理解为用户拒绝继续，主动不调用 notify_user，虽然后台后续轮及其摘要仍正常记回；因此不声称真实 CLI 完整通知场景已稳定自动验收。定向回归以可控事件覆盖通知、摘要、可见修订和全部上下文终点。没有重跑整套日历/手动/自动真实 CLI 链路，没有直接操作产品界面，也未验证实际推送送达。

两套临时环境和临时验收程序均已清理。

### 定时任务第六轮反馈：前台通知

2026-10-24，未改协议和产品版本，只在任务 worktree 提交，没有推送、发版或部署。定时结果的前台显示规则见 [architecture §12](architecture.md#12-推送通知)。Android 另将当前导航目的地接入 Activity 的 STARTED 生命周期，离开会话页、进入后台或离开已登录界面时清除可见会话；不使用后台保留的导航栈作为可见依据。网页在同一个窗口上同时核对可见、聚焦和精确解码后的会话路由，多窗口不能把一个窗口的聚焦和另一个窗口的路由拼起来。

Android `ForegroundPushTest` 直接调用实际 FCM 回调，并通过 Robolectric NotificationManager 核对系统通知：前台/后台 × 首页/目标会话/其他会话 × 定时/待处理/轮次结束/账户安全四种类型，共 24 个组合，含定时通用正文及点击跳转会话。`VisiblePushSessionTest` 覆盖切换会话、非会话页面、进入后台、回到前台与移除 UI；现有 DisplayTest 和 ApprovalAttemptTest 保留通知隐私和本地偏好验证。

网页 `sw.test.ts` 执行实际 service worker push listener：四种通知 × 首页/其他会话/目标会话/未聚焦/隐藏/ID 前缀/子路由/编码路由/无效编码，并覆盖多窗口、无会话和无效 URL；已有账户安全的前台同步、后台通知点击和隐藏窗口测试继续通过。`sw.test.ts` 与 `push.test.ts` 共 48 项通过，`pnpm --dir web typecheck` 通过。

`python3 scripts/check-schedule-regressions.py --clients --only r6-` 的 8 个新位置全部实际检出：Android 恢复旧前台拦截、去掉当前会话例外、去掉后台条件、去掉生命周期清除；网页恢复旧前台拦截、去掉当前会话例外、去掉焦点条件、去掉可见性条件。每组原测试先通过，变异后必须产生断言失败，编译失败不算检出，最后恢复原文件。恢复后网页相关 48 项和类型检查再次通过；Android `./gradlew :app:testDebugUnitTest` 全部 303 项通过，零失败。

本轮为 Robolectric 和 service worker 单元测试，没有重走真实 CLI 或测试 FCM/Web Push 服务的实际送达、真机系统通知显示；iOS 和 Go 产品代码未改。

### 定时任务第七轮反馈：按不可变创建来源清理

2026-10-24，只在任务 worktree 提交，协议和产品版本未改，没有推送、发版或部署。采用会话元数据里已有的不可变创建来源，不新增存储字段或迁移；当前规则见 [architecture §18](architecture.md#18-定时任务)。

逐处检查 schedule 相关的定义读取，修正以下三处：

| 位置 | 结果 |
|---|---|
| `scheduledClosures` | 不再按任务当前目标过滤历史。结束、满额拒绝和 uncertain 三张表以任务/运行 ID 为键，表内会话 ID 再与创建元数据匹配；后来的其他运行不影响创建运行的清理 |
| `SessionPublicationFailed` | 按会话创建时保存的任务/运行 ID 关联 Active 或历史记录，不再要求当前目标是 new_session；改目标后到达的旧报告仍持久记录，重复报告保持幂等 |
| `sessionHasScheduledRunLocked` | 收到派发消息前的 MCP 预防限制同样按创建任务/运行 ID 精确判断，删除对当前目标类型的依赖 |

其余读取已核对：`launchScheduledSession`、`queueScheduledSession` 用派发前复制的独立任务快照；公开 update 在 Active 存在时拒绝替换定义，所以 `watchScheduledRun`/`endScheduledRun` 的活动执行期间不会换定义。`prepareSchedule`、`nextSchedule`、相位/日历计算、截止与 MCP 延迟准入读取当前定义是安排未来执行；`lastAutomaticRun` 按运行自己的 Manual/Status 判断。`notifyScheduled` 读当前标题只是缺省通知标题的展示规则，不用于判定历史执行类型、关联或清理。会话创建元数据只在 `createByContext` 初始化，恢复和人工接手均保留这对 ID。

`TestRejectedCreationSurvivesTargetEdit` 覆盖自动/手动 × 排队/运行中 × 直接/重启：先收到满额拒绝并选中 closer，清理完成前通过公开 update 改成 resume_session，连续三次清理扫描仍保留原拒绝标记，最后沿既有 killIf 关闭 CLI。`TestLatePublicationRefusalAfterTargetEdit` 覆盖自动/手动 × 直接/重启：运行先结束并改目标，再收到旧会话的满额报告，原运行被正确记录失败，重复报告不增加修订号，忙碌的原 CLI 仍被清理。`TestClosureUsesCreationRunIdentity` 覆盖创建运行和后续运行的 completed/uncertain/满额失败互不覆盖；`TestPreDeliveryRestrictionUsesCreationIdentity` 直接验证预防限制只依赖创建来源并核对任务/运行 ID 不匹配的反例。旧测试的合成会话补齐真实创建元数据；普通 resume 保留的是先前创建运行 ID，而非把本次 resume ID 伪装成创建来源。

变异入口：`python3 scripts/check-schedule-regressions.py --only r7-`，5 个新位置均实际检出，包括恢复两处当前目标过滤、错误选择后续运行、混用其他运行的 uncertain 和恢复 MCP 的当前目标判断。此前的 `--only r3-B-` 8 个满额路径变异，以及 `--only 09-uncertain`，也全部实际检出；因清理表已改为创建 ID 键，相关旧变异位点同步更新。每个原测试先通过，变异后必须断言失败，编译失败不算检出，源文件随后恢复。

本轮使用 Go 隔离 harness、可控事件和伪终端验证，没有重走真实 CLI、中继真实满额账户或产品界面。网页、Android、iOS 产品代码未改。

最终 `go test ./...` 全量通过。相关 race 命令 `go test -race ./internal/daemon ./internal/relay ./internal/server ./internal/schedule -run 'Schedule|Scheduled|Publication|Quota|Creation|LateConfirmation|Manual|Interval|Calendar|MCP' -count=1` 四个包均通过，包含本轮改目标、迟到报告、重启和创建来源隔离，以及既有读记录、接手、生命周期竞争与清理退避测试。

### 定时任务第八轮反馈：通知准入先追赶 transcript

2026-10-24，仍是未发布的协议 11，产品版本未改；只在任务 worktree 提交，没有推送、发版或部署。通知准入规则见 [architecture §18](architecture.md#主动通知与客户端发现)。

`notifyScheduled` 先在会话读取锁内读完并提交可用 transcript，再在同一读取顺序中判断上下文并追加通知；读取或提交失败返回 Unavailable，明确要求 retry notify_user，不使用上一次轮询的归属或次数。任务标题快照仍在取得会话锁之前读取，保留原有锁顺序。

`TestNotifyUserReadsTranscriptBeforeAdmission` 使用实际 Codex/Claude parser、临时 transcript 和事件提交路径，覆盖两种 CLI × 首次定时轮/旧定时轮切换到新运行。测试只把输入置于已投递、尚未读到 receipt 的边界，MCP 前不调用轮询或 PermissionRequest hook；Claude 记录使用 bypassPermissions。旧轮已经用满三次通知时，新轮的首次调用仍成功，通知事件和运行计数都归属新任务、新运行及新 turn，旧轮仍保留三次。

`TestNotifyUserRequiresCommittedTranscript` 覆盖 transcript 路径不可读和事件日志提交失败：缓存里仍是合法定时轮，但文件已有新的人工输入，通知必须先返回可重试错误、不增加次数、不按旧轮提交通知。恢复文件或日志后再次调用，先提交人工接手记录，再按普通轮明确拒绝，证明恢复后也不使用陈旧上下文。

失效的 `r2-05-current-turn` 已改为当前创建来源条件：任务 ID、运行 ID 与会话创建元数据匹配；变异删掉这两项关联，让普通轮后排队的 resume 执行错误套用预防限制，仍由原 `TestMCPRestrictionUsesCurrentTurnNotQueue` 检出。本轮新增变异分别去掉主动读取和忽略读取失败，要求两个新测试产生断言失败；编译失败不算检出。

`python3 scripts/check-schedule-regressions.py --clients` 不带 `--only` 完整执行到结束、退出码 0：87 个 Go 与 23 个网页/Android/iOS 变异，共 110 个全部检出。执行后逐一核对结果名与全部定义一致，所有变异目标均已恢复。

本轮回归使用隔离 Go harness 与合成的原生 CLI transcript，没有真实 CLI、产品界面或推送服务送达验收；三端产品代码未改。

最终 `go test ./...` 全量通过。daemon、relay、server、schedule 的相关 race 检查通过，筛选包含本轮 `TestNotifyUser*`；同一筛选在 schedulemcp 包未匹配测试，已补跑 `go test -race ./internal/schedulemcp -count=1`，全包通过。

### 定时任务第九轮反馈：统一请求准入

2026-10-24，只在任务 worktree 提交，协议和产品版本未改，没有推送、发版或部署。完整请求清单、每处处理及不依赖实时定时身份的路径说明集中在 [architecture：定时上下文的请求准入](architecture.md#定时上下文的请求准入)。

抽出唯一的 `session.admitScheduledContext`，读取与第八轮 notify_user 相同的 `readMu`，读完并提交全部可用记录后才执行判断回调；失败返回明确可重试的 Unavailable。绑定会话的 Schedule 统一从外层进入，之后才取得 scheduleMu，通知不再有独立读取分支。显式用户绑定调用同样追赶记录，机器级管理权限保留；没有绑定会话、只读持久任务定义的机器查询不臆造一个实时会话准入。

除四个 MCP 写操作和 notify_user 外，MCP 的 list/get/pause/cancel、Hook 的 SessionStart/PermissionRequest/有事件的 PreToolUse、Interrupt 的两次当前轮判断，以及 Stop/Resume/自动恢复的退出结算均复用该函数。权限等待不持有读取锁。退出结算从 bool 改为 error，把读取失败沿 Stop/Resume 请求原样传回，不能被转换成普通“未完成”判断或继续使用旧标注。原生事件提交归约、历史标注推送筛选、不可变创建来源和持久队列接手均按清单单列，未混同实时准入。

回归证据：

- `TestMCPAdmissionReadsTranscriptBeforeEveryMutation`：真实 Codex/Claude parser × create/update/resume/run，各用新的普通 resume_session，没有创建来源兜底；定时输入已在 transcript 但未轮询。四个 MCP 操作全部返回明确的定时上下文 PermissionDenied，任务状态不变，当前身份导入为正确任务/运行。
- `TestAllScheduleOperationsRequireCommittedAdmission`：九个 Schedule 操作 × transcript 读取失败/事件提交失败，均返回 Unavailable，不改任务或通知计数；恢复后先提交人工接手，再按新上下文执行，notify_user 按普通轮拒绝。
- `TestContextRequestPathsShareAdmission`：Interrupt、Hook 事件、退出结算各覆盖先于轮询的成功路径和读取失败；结算生成的缺失 TurnEnded 带正确任务/运行标注，失败不发控制键。
- `TestHookStartAndPermissionRequireAdmission`：SessionStart 和 PermissionRequest 的读取失败不会被忽略。
- `TestScheduledContextKeepsInspectionAndStoppingAvailable`：定时轮的 list/get/pause/cancel 仍可用且先导入当前身份。
- `TestOwnerScheduleKeepsAuthorityAfterFreshAdmission`：用户 CLI 的绑定调用也刷新状态，保持管理权；源会话读取失败返回 Unavailable，机器级无绑定查询仍可用。

第八轮的通知先于轮询、旧通知次数用满后的新运行归属、读取/提交失败与恢复回归继续通过。新增 8 个变异分别断开 Schedule 接线、跳过公共读取、忽略公共读取失败，以及断开 Interrupt、PreToolUse、退出结算、PermissionRequest、SessionStart 的公共准入接线；每组要求原测试通过、变异后出现断言失败，编译失败不算检出。

验证结果：`go test ./...` 全量通过；`go test -race ./internal/daemon ./internal/relay ./internal/server ./internal/schedule ./internal/schedulemcp` 五个包全部通过。`python3 scripts/check-schedule-regressions.py --clients` 不带 `--only` 完整执行到退出码 0，95 个 Go 与 23 个三端变异，共 118 个全部实际检出，包含本轮 8 个。执行后核对全部结果名与定义完全一致，所有变异目标均已恢复。

本轮使用隔离 harness、实际原生 parser、合成 transcript 和本地 Connect handler 测试；没有重走真实 CLI、实际推送送达或产品界面，三端产品代码未改。

### 定时任务第十轮反馈：安全控制与通知身份

2026-10-24，只在任务 worktree 提交，协议和产品版本未改，没有推送、发版或部署。入口清单已按本轮原则重写，见 [定时上下文准入](architecture.md#定时上下文的请求准入)：严格读取只覆盖 create/update/resume/run 与 notify_user，不能因为读取失败禁用中断、审批、hooks 或停止调度。

| 反馈 | 修法与回归 |
|---|---|
| 1 | Interrupt 两次刷新改为尽力读取，失败记日志，按缓存 running 发 Esc。`TestInterruptSurvivesTranscriptFault` 覆盖读取与事件提交失败；第九轮的新鲜轮次读取测试继续保留 |
| 2 | SessionStart、PermissionRequest、PreToolUse 改为尽力刷新，失败不返回 Unavailable；缓存中的远程审批照常受理。`TestRemoteApprovalSurvivesTranscriptReadFault` 在读取目录失败时收到真实审批卡并由 resolve 允许；`TestHooksRefreshOrUseCachedContext` 保留新鲜导入和失败缓存两种验证 |
| 3 | list/get/pause/cancel 不进入 transcript 准入；严格任务写操作在读取锁与调度锁共同持有时完成判断，释放读取锁后继续持调度锁准备与保存。`TestScheduleSafetyOperationsBypassTranscript` 在读取锁被占用且 transcript 不可读时验证本地/MCP 四类操作；`TestScheduleSaveReleasesTranscriptLock` 阻塞 schedules.json 保存，验证读取锁可用而其他任务控制不能超越保存；本地四类严格操作与第八、九轮的先于轮询/读取提交失败测试仍通过。退出结算保留改造前的未决输入安全规则，不再包装为 MCP 身份准入 |
| 4 | 发消息触发的恢复使用系统来源，生命周期锁覆盖恢复与队列持久受理；恢复本身不清归属。失败重启的 CLI 重新允许原关闭流程处理，成功以既有持久队列接手为准；明确点击恢复仍接手。`TestImplicitResumeWaitsForDurableInputOwnership` 覆盖 CLIENT/LOCAL × 图片过期/额度满/队列保存失败/成功/事件追加失败/目录同步不确定，并核对落盘归属与实际关闭；`TestExplicitResumeStillClaimsTaskSession` 保留明确恢复语义 |
| 5 | Web tag 增加公开事件去重键，类别仍在末尾；FCM 同时携带 event，Android 用会话/event 的 tag 区分显示，普通通知数字 ID/替换不变。`TestScheduledPushDisplayIdentity`、`TestScheduledFCMIncludesEventIdentity` 核对不同事件共存、同事件重投及实际 FCM 数据；网页实际 worker 测试核对保留 tag 和前台规则；Android `ScheduledPushIdentityTest` 通过 NotificationManager 确认两条结果共存、重投不新增、普通通知仍替换 |

第九轮中要求安全操作因读取失败返回 Unavailable 的测试预期已按本轮产品决定替换，保留新鲜读取的正向覆盖。对应变异同步改为检验新鲜读取或恢复原退出结算的读前边界；没有保留与本轮决定冲突的预期。

本轮验证：`go test ./...` 全量通过；`go test -race ./internal/daemon ./internal/relay ./internal/server ./internal/schedule ./internal/schedulemcp` 五个包全包通过。网页 `pnpm --dir web typecheck` 与 `pnpm --dir web exec vitest run src/sw.test.ts src/push.test.ts` 通过，共 49 个测试；Android `./gradlew :app:testDebugUnitTest` 全量通过，304 个测试，无失败、错误或跳过。

`python3 scripts/check-schedule-regressions.py --clients` 不带 `--only` 完整执行到结束，退出码 0：103 个 Go 与 24 个网页/Android/iOS 变异，共 127 个全部实际检出，包括本轮新增的 9 个。新增位点覆盖中断和审批恢复严格读取、调度安全操作恢复准入、任务落盘重新持有读取锁、隐式恢复提前接手与未重新交给关闭流程、Web tag 丢失事件键、FCM 缺少事件键、Android tag 丢失事件键。每组先通过原测试，变异后要求断言失败，编译失败不算检出；最终核对结果名与全部定义完全一致，源码恢复后只有本轮文档待提交。

环境为隔离 Go harness、实际原生 transcript parser、伪终端、网页实际 worker 脚本与 Robolectric NotificationManager。FCM 测试使用本地假服务核对实际请求数据；没有重走真实 CLI、真实推送服务送达或真机产品界面，iOS 产品代码未改。


### 定时任务第十一轮反馈：运行中的显式恢复接手

2026-10-24，只在任务 worktree 提交，协议和产品版本未改，没有推送、发版或部署。归属规则见 [定时任务的触发与执行](architecture.md#触发与执行)。

`resumeContextBy` 遇到 errRunning 时，若来源明确为 CLIENT/LOCAL 且会话仍 TaskOwned，在尚未释放 lifecycleMu 时复用 claimOwnershipLocked 保存人工接手，并返回现有会话。它不另起 CLI，不清除当前轮次定时上下文；没有任务归属、系统或未知来源的已运行恢复仍返回原错误。

`TestExplicitResumeClaimsRejectedImplicitLifetime` 经真实恢复与队列受理路径制造 CLIENT/LOCAL × 图片过期/额度满/队列保存失败，再冻结下一个调度 tick 前的窗口：先选出关闭候选，再通过 ResumeSession handler 显式恢复，核对成功响应、TaskOwned 落盘解除、创建 ID 保留、没有新增终端命令、新扫描不再选中，以及此前已选中的候选执行 killIf 时也放弃关闭。`TestRunningResumeTakeoverRequiresHumanOwnedTask` 核对系统/未知来源与普通会话的行为不变。新增变异 r11-explicit-running-takeover 禁用这条接手分支，要求原测试通过、变异后断言失败。

`go test ./...` 全量通过；`go test -race ./internal/daemon ./internal/relay ./internal/server ./internal/schedule ./internal/schedulemcp` 五个包全部通过。本轮定向变异已实际检出。

`python3 scripts/check-schedule-regressions.py --clients` 不带 `--only` 完整执行到结束，退出码 0：104 个 Go 与 24 个网页/Android/iOS 变异，共 128 个全部实际检出，包含本轮新增位点。原测试先通过，变异后要求断言失败，编译失败不算检出；执行后逐项核对结果名与全部定义完全一致，所有源码变异目标均已恢复。

验证环境为隔离 Go harness、本地 Connect handler、伪终端和合成 transcript；没有真实 CLI、真机界面或推送送达验收，三端产品代码未改。


### 无来源任务会话：登录 shell 派发与重启恢复

2026-10-24，只在任务 worktree 提交，协议和产品版本未改，没有推送、发版或部署。启动来源规则见 [architecture §18](architecture.md#触发与执行)，环境和 CLI 解析统一沿用 [§6](architecture.md#6-接入-codex)。

根因在派发时的来源分类：没有 SourceSession 时仍写 Shell=false，创建走直接启动并保存不含 PATH 的调用方环境。首次派发使用 daemon 已找到的 CLI 路径，非 clean-env 的 PTY 还可能继承 daemon 环境，所以首次启动可以成功；恢复按 Shell=false 的既有规则在保存的 PATH 查找 CLI，才确定报错。恢复的严格 PATH 查找本身没有改。无来源任务现经同一 createByContext 的客户端登录 shell 分支创建并保存 Shell=true；来源会话存在时的登录 shell/终端 PATH 继承规则保留。

`TestScheduledClientEnvironmentSurvivesDaemonRestart` 覆盖 Codex/Claude × 无来源/客户端来源 × 保存环境过期/缺失：断言登录 shell 的 clean-env 和命令名参数、非空起点 PATH、agent.env 叠加，且不传 daemon 缓存的 CLI 绝对路径；停止后由全新 Daemon 从磁盘恢复，再走现有显式恢复路径，验证启动方式仍正确、环境重新生成。既有终端来源成功查找和 PATH 缺失时拒绝的测试继续通过。`python3 scripts/check-schedule-regressions.py --only schedule-client-environment` 实际检出恢复旧 Shell=false 分类的变异：原测试通过，变异后断言失败，源码恢复。

真实 CLI 验收使用本机 Claude Code（`claude --version` 为 2.1.300）、Haiku `claude-haiku-5-5`、本 worktree 构建的修前与修后二进制。两侧各用短路径、独立的 RA_DEV_DIR、临时账户、本地中继、状态目录和 tmux socket；测试前保留修前二进制，未修改日常 daemon 或现有会话。通过 `go run ./scripts/acceptance-schedule --environment` 的合成客户端经加密 Forward 创建任务（SessionId/SourceSession 均为空），真实 Claude 收到排队提示并返回指定回复，原生 transcript 通过 daemon 和 server 回到合成客户端，执行完成后由原关闭流程结束 CLI；全程 daemon 只带 daemon 子命令，没有 --claude，并清除 REMOTE_AGENT_CLAUDE 覆盖。

| 阶段 | 真实结果 |
|---|---|
| 修前 | 首次派发收到真实回复并自动关闭；磁盘 Shell=false 且保存环境无 PATH；重启 daemon 后，客户端 ResumeSession 明确失败，提示 claude was not found in the session's saved PATH |
| 修后 | 首次派发由登录 shell 解析真实 Claude，Shell=true 且保存的是非空起点 PATH；自动关闭后重启 daemon，客户端恢复成功，再发送消息并收到第二次真实回复；随后停止会话，确认 tmux 中已无该 CLI |

新增验收模式通过 RA_DEV_AGENT_BIN 选择修前/修后二进制，RA_DEV_EXPECT_ENV_FAILURE=1 要求修前出现上述确切失败，不把任意启动错误算作复现。首次启动测试曾遇到临时中继进程生命周期和 macOS Unix socket 路径过长两个 harness 问题，修正为同一受控进程内保活、短路径 RA_DEV_DIR 后重新完整执行；这些失败不计入产品复现。两次最终验收均退出 0，临时中继、daemon、tmux 和状态目录已清理。

本轮真实链路由合成加密客户端触发，未重新操作网页或 Android 产品界面、未验收实际推送送达；web/android/ios 目录均未修改。既有日历审批验收未在本轮重跑，实际运行的是新增的环境验收模式。

最终 `go test ./...` 全量通过；`go test -race ./internal/daemon ./internal/relay ./internal/schedule` 三个包全包通过。


### 任务改名：保留执行与调度状态

2026-10-24，只在任务 worktree 提交，协议和产品版本未改，没有推送、发版或部署。方案与理由、仅标题差异的边界见 [architecture §18：修改与改名](architecture.md#修改与改名)。

选择在现有 update 中识别改名，客户端继续提交完整定义，不新增操作或协议字段。分支放在迟到执行确认、Active 检查和 prepareSchedule 之前，仍经过原 update 的严格 transcript 准入、任务归属与修订检查；MCP 的权限检查在副本上执行，不改写原委托。改名只更新 Spec.Title 和任务 Revision，其余任务字段与 lateRuns 关联保留。标题校验与普通定义准备共用，存储失败仍区分文件未替换与目录同步不确定。

`TestTitleOnlyUpdatePreservesExecutionState` 覆盖 CLIENT/LOCAL × 暂停、失败周期任务、失败的一次性任务、uncertain、运行中：前置状态走现有派发/暂停/排队/结束/无法确认路径，保留真实的手动请求和执行记录；逐字比较整个返回任务与期望值，除标题和修订号外不允许任何字段变化，再从磁盘重新读取比较。uncertain 场景预先写入迟到的 SUBMITTED 报告，改名自身不能接回或丢掉其关联，之后正常确认仍可执行。

`TestTitleOnlyUpdatePreservesDelegation` 覆盖用户和 MCP 改名，验证 Source/SourceSession/ScopedSession/ScopedMode 不变；MCP 当前权限变化也不重新冻结原委托。`TestTitleOnlyUpdateValidatesAndPersists` 覆盖空白/超长标题、过期修订号、原子写入失败和目录同步不确定。`TestOtherDefinitionChangesKeepUpdateSemantics` 分别改变消息、触发器、目标和补跑窗口，确认仍重排并按用户修改接管；活动执行存在时替换执行定义仍拒绝。

第五轮的一次性失败更新重试回归改为实际修改消息，保留原来完全相同定义更新的回归；不再把纯改名当重试。第四轮相位回归同时改消息和标题，继续验证完整定义替换的相位计算，避免新改名分支绕开原变异目标。

`python3 scripts/check-schedule-regressions.py --only title-update-` 完整检出 4 个新增变异：禁用改名分支、丢弃迟到运行关联、忽略其余定义字段、在原任务上重新冻结委托。另执行 `--only r4-01-update`，原相位变异也实际检出。原测试先通过，变异后要求断言失败，编译失败不算检出；源码恢复。全部 140 个变异位点的目标字符串静态核对仍存在，未将静态核对算作完整变异脚本执行。

最终 `go test ./...` 全量通过；`go test -race ./internal/daemon ./internal/schedule ./internal/schedulemcp ./internal/relay` 四个包全部通过。

本轮使用隔离 Go harness 和 Schedule 命令分派路径；没有真实 CLI、产品界面或推送送达验收。web、android、ios 目录未改。

## 定时任务：网页第二阶段（2026-10-24，本地候选）

基于协议 11、产品版本 0.45.7 的开发 checkout；仅网页与界面稿，没有发布或部署。使用本机 Google Chrome 156.0.8078.48 的独立无头配置，由 Playwright 驱动；真实 CLI 为 Claude Code 2.1.300 / Haiku 4.5。界面见 [client-v51 · 定时任务](design/client-v51.html#schedules)。

- 环境由 `RA_DEV_DIR="$(mktemp -d /tmp/ra-web.XXXXXX)" ios/scripts/dev-env.sh start --no-account` 创建；测试过程沿用该目录。网页通过 setup token 建临时账户，核对配对图案后用 `ios/scripts/dev-env.sh join CODE --daemon` 加入电脑。中继端口由脚本分配；独立数据库、daemon 状态与 tmux socket，不连接线上、不使用日常中继账户。网页使用 `pnpm --dir web build` 的本地预览，不使用演示数据。
- 390 和 1280 宽各创建一个几分钟后触发的每日新开对话任务，选择 Haiku 4.5 / 询问。两次均由时钟自动触发，未用 run 指令或改系统时间代替。通过网页批准真实 MCP `notify_user`，对话显示通知事件；任务列表与详情显示“通知了你”及正文。两次自动调度计数均为 1。
- 两个宽度均从运行记录进入对应会话；结束后通过已有的“恢复会话”流程启动真实 CLI，再发一条消息并收到真实回复，随后在会话列表看到已接手的会话。通过对话的“定时发送…”菜单创建当前对话任务，确认定时条与管理入口；最终构建的新间隔任务的首次计划时间为一个完整间隔之后（未等到该时刻执行）。另有一轮当前对话的定时消息经真实 CLI 完成、没有通知，出现在任务记录中。
- 新建任务的来源会话已在真实 daemon 的任务记录中核对；当前项目、机器与 CLI 的来源在加密请求中传递。删除验证任务先弹确认，再调用 cancel；后续计划消失，原会话保留。暂停、恢复、冲突、失败分组与稳定请求重试另有组件/状态测试。
- 停止测试 daemon、保留本地中继后重新加载网页，仍显示 5 个缓存任务及真实通知结果，提示上次状态；详情的立即运行、删除与编辑均禁用。缓存测试还核对磁盘只保存已验证的加密列表响应。
- 已保存手机/宽屏、亮/暗主题的任务列表、详情、新建页和对话定时条，共 16 张截图；另有接手、离线和大字号截图。大字号检查实际把任务行主标题由 15px 提到 30px，两种目标宽度未出现文档横向溢出；不等同于完整的系统辅助功能验收。截图随任务报告交付，不放进公开仓库。

调试触发与限制：

- 测试目录必须短。首次使用系统临时目录时，pty-host 的 Unix socket 超出 macOS 路径限制，CLI 未启动；改用短目录后从新账户重跑。首次目录与后续隔离环境均在验收结束后清理。
- 首次进入新测试目录的 Claude 文件夹信任提示通过独立 tmux socket 的按键确认；其余上述创建、审批、运行记录导航、恢复、回复、删除和定时发送均为浏览器界面操作。运行结果由真实 CLI 产生，没有向前端插入通知或会话数据。
- 此节的恢复与回复验收使用显式 `--claude` 覆盖，曾复现的无来源会话环境问题当时未由网页修复。后端现已修正登录 shell 派发，未指定 CLI 路径的真实网页复验见下方「后端修复后的网页复验」。网页在存在同项目/机器/CLI 来源时仍传入来源。
- 未做真手机、真实 Web Push 服务投递、睡眠补跑、跨夏令时或多台真实电脑联合验收；通知偏好、service worker 跳转、跨时区换算、修订与重连、静默轮折叠及多机器状态合并以自动测试为证。没有用演示页或单元测试代替上述真实 CLI 链路。

检查结果：`pnpm --dir web typecheck`、`pnpm --dir web test`、`pnpm --dir web build`、`go test ./...` 全部通过；网页 87 个测试文件、1136 项测试。任务分组、当天无通知合计、下次时间文案与静默轮折叠分别移除实现后，对应测试均失败；还覆盖运行记录按 ID 获取、短/虚拟长历史定位、离线缓存、修订冲突、创建重试、投递取消和宽度切换时的草稿保留。

末次复核追加了迟到通知、自主后续回复、跨短轮结束的工具分组、内容过大占位和跨日折叠边界：先用旧实现复现断言失败，再修复并通过。普通定时消息的排队/确认与空闲元数据仍能正常折叠。这些边界使用已记录事件的单元测试验证，未用真实 CLI 刻意制造。

## 定时任务：各端写法对齐（2026-10-24，本地候选）

按协调规则在 v49 原文件补充「各端统一的写法」，未另出版本；网页采用任务名设置行与会话改名同款的确认框，外地日历时区只在「什么时候」值后追加 IANA 名称。

- `pnpm --dir web typecheck`、`pnpm --dir web test`、`pnpm --dir web build` 通过；网页 87 个文件、1146 项测试。新增检查覆盖可选任务名与首句默认、改名的修订检查及同名不写入、草稿保留、当前对话位置、同区/异区与时区别名、时区保存、异常结果优先显示原因，以及停止任务的改名保护。
- 配对测试的异步二维码断言已完成压力复现与修复，见下节；重跑通过不作为偶发失败已解决的证据。
- 本机 Chrome 独立无头配置、390 / 1280 宽、亮 / 暗主题，使用开发示例 Remote 的合成任务检查网页真实组件。任务列表、详情、新建页与定时条的 16 张截图覆盖原文件；v49 手机/宽屏截图与改名、外地时区等补充截图一并更新。核对了任务名通过 create/update 的完整定义提交；这轮没有连接线上或日常账户，也没有重跑前一节的真实 CLI 调度验收。当前截图为文案和布局的示例数据，不能作为新的真实调度或推送送达证据。
- 此节曾在独立短 `RA_DEV_DIR` 复现旧后端的纯改名重新启用问题：创建明天执行的任务 → pause → 只改 title 后 update，状态从 paused 变为 scheduled；没有等到执行时刻，也未启动会话 CLI。测试清除了宿主的 `RA_SESSION`，环境已清理。后端纯改名分支与网页解除限制的复验见下方「后端修复后的网页复验」；当前网页不再保留按任务状态、活动执行或手动请求禁用改名的限制，同名保存仍不发更新。

## 配对界面：异步二维码断言（2026-10-24）

目标用例为 `web/src/views/security-ui.test.tsx` 的 `requires the candidate to confirm SAS before authority approval and waits for delivery`。刚 fetch 的 `origin/main` 为 `c7a831a3`；其目标测试、二维码组件、依赖清单、锁文件和 Vitest 配置与本分支修前完全一致。在独立 detached checkout 中测试，未改跟踪文件，仅链接同一套已安装依赖。

环境为 Node 22.23.3、pnpm 10.19.0、Vitest 5.0.2，10 核 CPU。每组使用 8 个 CPU 压力进程，每个进程自限 900 秒，组结束后统一终止并回收。每次新启动 Vitest，保留默认测试超时；整文件命令为 `pnpm exec vitest run src/views/security-ui.test.tsx --maxWorkers=1 --reporter=json --outputFile=<逐次报告>`，在 `web/` 下执行。

| 条件 | 执行次数 | 失败次数 |
|---|---:|---:|
| 未修改的 origin/main，只运行目标用例（加 `-t`） | 40 | 0（未复现的对照） |
| 未修改的 origin/main，整文件 | 40 | 1 |
| 本分支修复后，同命令、同压力运行整文件 | 40 | 0 |

修前第 23 次整文件运行在原第 208 行失败：图片查询为 `null`，与初次偶发失败一致，其他用例没有失败。根因是测试在点击的 `act` 返回后立即断言，而组件通过独立的 `import("qrcode-generator").then(...)` 生成二维码；React 工作队列清空不保证外部模块已加载。测试改为默认 `vi.waitFor` 等待实际二维码图片出现，每次尝试用 `act` 刷新 React 工作；不加固定 sleep，不调大超时，产品组件未改。

修后压力组共 840 次用例执行全部通过，无 React act 警告；另行执行 `pnpm --dir web typecheck`、`pnpm --dir web test`（87 文件、1146 项）、`pnpm --dir web build` 全部通过。逐次 JSON 报告、失败栈、源码指纹和重复运行脚本保存在本地验收输出中；临时 checkout 和所有压力进程已清理，未连接线上或日常账户。

## 定时任务：后端修复后的网页复验（2026-10-24）

rebase 后核对了两边的验收记录：后端原文全部保留，原有内容只更新一处 v48 → v49 链接；网页第二阶段、各端写法和配对测试三节均只保留一份。基于后端 `b8c7ef85` 的纯改名分支，网页去掉按停止状态、活动执行和手动请求禁用改名的条件，保留离线、正在保存和未确认请求保护。组件测试覆盖 scheduled、paused、completed、cancelled、failed、uncertain，以及 dispatching / queued / running 的活动运行和手动请求，核对发送完整定义且仅标题变化，继续使用原修订号。

最终通知标题由 daemon 持久记录，客户端不按任务当前定义或会话缓存重新推断；当前标题与通知内容边界见 [定时结果通知](architecture.md#12-推送通知)。

真实链路使用本 checkout 构建的中继和 daemon、产品构建的网页预览、本机 Google Chrome 独立无头配置、Claude Code 2.1.300 / Haiku 5.5。独立短路径 `RA_DEV_DIR`，临时账户、数据库、状态目录、项目和 tmux socket；清除宿主 `RA_SESSION` 与 CLI 路径覆盖。网页建管理账户并核对配对图案，电脑加入后 daemon 以裸 `daemon` 参数启动，没有 `--claude` 或其他 CLI 路径参数。

- 网页从目录选择器添加全新项目，没有先创建来源会话；任务定义的 SourceSession 为空。通过网页新建名为「网页自然触发验收」的每日新开对话任务，选 Haiku 5.5 / 询问，在本机 America/Los_Angeles 的 11:34 创建，选择当天 11:37。时钟在 11:37:00.094 自动派发，自动次数为 1；未用 run、改系统时间或注入事件触发。
- agent 请求 `notify_user`，不提供 title。网页终端的回车按钮批准真实 CLI 的原生审批，事件经 daemon、中继回到网页，正文「网页自然触发通过」，运行记录为 completed / 通知了你。通过本地 CLI 只读事件核对，daemon 填入的最终标题为「网页自然触发验收」。未验收外部推送服务送达。
- 运行完成并自动关闭后，重新从网页运行记录进入该次对话，点击「恢复会话」，发送消息；真实 Haiku 回复「网页恢复回复通过」。返回会话列表可见该对话，点开仍是相同会话；本地事件存在真实 agent 回复，元数据 Shell=true、TaskOwned=false。没有通过调试入口恢复或发送消息。
- 随后通过网页暂停该任务，再从「任务名」设置行改为「暂停任务改名验收」；刷新仍显示已暂停且有「恢复」操作。比较磁盘保存的完整任务，除 Spec.Title 和 Revision 外全部相同，包括状态、原因、调度、来源和已完成的通知记录；没有重新派发。
- 首次目录信任提示仅通过隔离 tmux socket 确认新测试目录，这是本轮唯一直接给 CLI 发送的调试按键；创建、通知审批、运行记录导航、恢复、回复、暂停和改名均为网页界面操作。临时中继起初缺少预览来源的 CORS 放行，配对用交互终端结束也曾使后台 daemon 退出；修正测试环境来源和进程保活后完成上述完整链路，这两项不计为产品验收通过。

真实流程在 Chrome 默认窗口完成；另对 390 / 1280 宽的暂停改名和接手列表重截截图，并更新 v49 的亮暗边界与通知示例。截图、任务改名前后 JSON、真实事件和验证摘要保存在本地验收输出，未写入公开仓库。未重跑真手机、跨夏令时或多台真实电脑联测。

最终 `pnpm --dir web typecheck`、`pnpm --dir web test`（87 文件、1155 项）、`pnpm --dir web build`、`go test ./...` 全部通过。本轮没有改 Go、协议或产品版本；测试环境验收结束后清理，没有推送、发版或部署。

## 定时任务：三端整合（2026-10-24）

环境：`wt/scheduled-tasks-integration`，整合起点 `76e21788`；产品版本 0.45.7、协议 11。macOS arm64，Go 1.26.10、Node 22.23.3、pnpm 10.19.0、Xcode 27.0（27A266a）与 Swift 6.4。App 测试只指定已有的 iPhone 18 Pro / iOS 27.0 模拟器，没有新建模拟器或安装真机。本轮复核代码和各端验收报告，并在整合 checkout 跑自动检查；没有再启动三端真实 CLI 界面链路。

各端先前证据在此合并，不能算成本轮重新完成端到端验收：

| 客户端 | 已有操作与证据 | 限制 |
|---|---|---|
| 网页 | 见上方「网页第二阶段」与「后端修复后的网页复验」：本地独立 server/daemon/账户、真实 Claude Code，网页创建每日任务并等待自然触发、通知审批、从记录打开任务会话、恢复回复及接手、暂停改名；390/1280 宽与离线缓存已检查 | Chrome 独立无头配置由 Playwright 操作；后续文案截图有示例数据，不作为新的真实调度证据；没有真机或外部 Web Push 送达 |
| Android | 独立本地环境与 API 36 模拟器、Claude Code 2.1.300 / Haiku：通过 adb input/UIAutomator 操作界面建账户并配对、创建每日任务并自然触发通知、恢复回复/接手、当前对话任务及两次静默轮折叠、暂停/恢复/取消和冷启动离线缓存 | 后续 v49 的 15 项模拟器页面检查使用固定任务/会话数据，另有普通/200% 字号布局单元测试；不是新的真实 CLI 验收。独立开发包未启用 Firebase，没有 FCM 投递或真机锁屏证据 |
| iOS | 独立本地环境、原有 iPhone 18 Pro / iOS 27.0、Claude Code 2.1.300 / Haiku：创建每日任务并自然触发通知、按 ID 打开记录、恢复回复/接手、创建当前对话任务、立即额外运行和冷启动密文缓存；v49 重拍用真实 CLI 手动运行生成结果 | App 动作由 DEBUG signal/启动参数调用同一产品逻辑，没有直接点按；v49 重拍未再等待自然触发。静默折叠主要由投影/边界/变异测试覆盖，未额外跑两次真实静默自动轮；没有 APNs、真机或 iPad 验收 |

三端已实现独立定时入口、任务管理和运行历史、对话定时条与静默轮折叠、加密离线快照和修订订阅。核对后端 `ef453e06` 及 Android 当前通知路径，初次 Android 报告所列冷启动标题缺口已修复：最终标题由 daemon 按派发来源写入通知事件，Android 使用签名内容，不再按缓存改写。该结论有代码和自动测试支持，不代表 FCM 已实际送达。功能设计归 [architecture §18](architecture.md#18-定时任务)，全部后续验收事项归 [plan.md 的待确认](plan.md#待确认)。

本轮完整检查：

| 命令（未注明目录时从仓库根执行） | 结果 |
|---|---|
| `go test ./...` | 通过，退出码 0 |
| `pnpm --dir web typecheck` | 通过，退出码 0 |
| `pnpm --dir web test` | 87 个文件、1155 项测试通过，退出码 0 |
| `pnpm --dir web build` | 通过，退出码 0；已有静态/动态导入同一模块的分块提示 |
| `cd android && ./gradlew :core:test :app:testDebugUnitTest :app:assembleDebug` | 通过，退出码 0；core 393 项、app 326 项（修前 324 项），失败/错误/跳过均为 0，debug APK 构建成功 |
| `cd ios/RemoteAgentCore && swift test` | 541 项、84 个 suite 通过，退出码 0 |
| `xcodebuild -quiet -disableAutomaticPackageResolution -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent -destination 'platform=iOS Simulator,name=iPhone 18 Pro' -resultBundlePath <独立结果目录>/ios-app.xcresult build test` | 实际以该已有模拟器的 ID 指定同一目标；退出码 0，339 项测试通过（动态参数展开后 377 次执行），0 失败/跳过。xcresult 的 build 状态 succeeded、errorCount=0；quiet 日志出现“command failed with exit code 0”文字，未将它视为编译失败或靠重跑消除 |
| `python3 scripts/check-schedule-regressions.py --clients` | 修复后完整复查 140 项通过（后端 116、客户端 24），退出码 0；原始测试基线通过后逐项验证断言能捕获变异，结束后源码恢复 |
| `python3 scripts/public_scan.py web/dist deploy/self-host` | 通过，退出码 0 |
| `python3 scripts/public_scan.py android/app/build/outputs/apk/debug/app-debug.apk` | 通过，退出码 0；仅检查本次 debug 产物，不代表签名发布产物已检查 |
| `git ls-files -z \| xargs -0 python3 scripts/public_scan.py` | 原始退出码 1，共 16 条命中，逐项核对后没有私有名单命中：12 条为允许的官方域名，3 条为扫描器及其测试自身的规则字面量，1 条为既有 `CLAUDE.md → AGENTS.md` 符号链接。官方域名在 v49 的命中沿自 v48，其余均在 origin/main 已存在。该脚本按发布包约束检查，不能直接把全源码的退出码当作产物检查通过 |
| `git diff --check` | 通过 |

首轮 `python3 scripts/check-schedule-regressions.py --clients` 在 139 项通过后退出 1：`r10-05-android-tag` 去掉 tag 中的事件键后，`ScheduledPushIdentityTest` 仍通过。根因是 Android 客户端把事件键加入数字通知 ID，旧用例的两个事件恰有不同哈希，无法发现 tag 丢失。新增两个有行为断言的用例后，进一步复现点击目标被覆盖：不同会话相同 `scheduled:7`，以及同一会话两个合法数字序号的哈希碰撞，均复用了同一个 PendingIntent；Intent 的 extras 不参与身份判断。修前专项 4 项中 2 项失败，分别得到错误的会话与错误的轮次。

这是整合分支 Android 定时通知路径引入的缺陷：通知 tag 已能区分事件，但点击 Intent 只用事件键的数字哈希。修复提交 `a21e9815` 将会话 ID 和完整事件键加入定时点击 Intent 的 action，普通通知行为保留；专项 4 项通过，完整 Android 检查也通过。`--clients --only r10-05-android-tag` 用新增碰撞用例核对原变异确实触发断言，不靠重跑掩盖失败。全量变异复查结果见上表。以上为 Robolectric 系统行为测试，不代表真实 FCM 送达或真机通知点击已验收。

公开检查读取本机实际 deny 名单，未使用空名单或伪造条目；扫描日志只以规则编号报告私有条目。本轮没有打发布包，因此未执行要求完整 Release 文件集合的 `--release TAG DIST` 模式，也未核对正式签名 APK、跨平台压缩包和附件清单。

既往 iOS v49 报告中的两项偶发失败均已通过后续专项复现定位：`RetainedIdentityTests.logoutClearsPendingBootstrapAndDoesNotResumeIt()` 是测试共享全局生命周期通知造成干扰；`ResumedLivePollingTests.resumedMetadataRestartsPollingWithoutResubscribing()` 是测试提前断言。复现、修复和重复运行证据见下方两项专项记录，首次整合全量通过本身不作为修复证据。未新增真实推送送达、真机界面、iPad、多台真实电脑、实际睡眠/DST 或客户端 Codex 路线的验收证据。

检查日志和 xcresult 保存在本地独立输出目录，不提交原日志、截图、测试账户或配对材料。未推送、打 tag、发版、部署或修改 `version.properties`。

### iOS 恢复后轮询：等待异步订阅操作结束（2026-10-24）

问题是 `ResumedLivePollingTests.resumedMetadataRestartsPollingWithoutResubscribing()` 第 190 行对 `liveJobs["s1"] == nil` 的即时断言。验证起点 `3d4a74e3`，目标测试和 `RemoteLive.swift` 与本地 `origin/main` 相同；macOS arm64、Swift 6.4、Go 1.26.10。使用 macOS 上的 `swift test`，不启动新的模拟器，不连接线上。

先用 `cd ios/RemoteAgentCore && swift test --filter ResumedLivePollingTests` 构建，再启动 40 个独立进程逐次执行 `swift test --skip-build --filter ResumedLivePollingTests`。保留外层 `ServerTests` 的 `.serialized` 与原有 suite 顺序，不打乱、不并发多个重复进程、不加额外 CPU 压力。每次两个测试，使用各自的临时 Go server、账户和状态；同一轮 App 单 suite 对照检查在已有 iPhone 模拟器运行，没有额外压力进程。

| 条件 | suite 运行次数 | 目标测试失败次数 |
|---|---:|---:|
| 原始代码 | 40 | 2（第 2、37 次） |
| 修复后，同命令与条件 | 40 | 0 |

两次修前失败均为同一行的 task 非空断言，没有其他断言或超时；记录问题后，原测试继续执行的恢复元数据与真实加密 live snapshot 链路仍完成。根因是 `events()` 和 `updates()` 把 touch/followers 生命周期操作异步排队；`finishEndedPollingForTest()` 只等待取得时的一个 task。稍后排队的操作可以创建另一个检查到会话已结束就退出的 task，此时瞬间看到非空是合法的中间状态，不表示恢复轮询失效。

只把这条即时断言改为现有 `eventually` 条件等待，明确等到该会话的 polling task 清空。没有修改产品轮询逻辑、增加固定 sleep 或调大现有等待工具的超时；保留原订阅、单 follower、恢复元数据和原订阅接收 live snapshot 的验证。

`cd ios/RemoteAgentCore && swift test` 全量通过：541 项、84 个 suite，退出码 0；默认需单独开启的真实 daemon 用例仍跳过。40 次修前与 40 次修后逐次日志、退出码和源文件指纹保存在本地专项输出，不提交运行日志或临时账户材料。

### iOS bootstrap：隔离测试的生命周期通知（2026-10-24）

目标为 `RetainedIdentityTests.logoutClearsPendingBootstrapAndDoesNotResumeIt()` 的 `.untrusted`。App 复现起点 `3d4a74e3`，下表原始重复运行使用同一份未修改的 App 测试产物，AppModel、bootstrap 与测试源文件指纹保持不变；交叉影响探针在复现后另行添加。RACore 测试中的条件等待改动不参与 App 构建。Xcode 27.0（27A266a）、Swift 6.4，仅使用已有 iPhone 18 Pro / iOS 27.0；不创建模拟器，不连接线上或使用日常账户。

App 先 `build test` 确认筛选和重复功能确实执行目标，再以 `test-without-building` 使用同一份未修改的产物。没有 shuffle 或失败自动重试。前五组显式指定 `-parallel-testing-enabled NO`，是不同调度配置的对照；最后去掉该覆盖，使用与首次验收一致的 scheme 默认调度，才复现原错误。

| 修前条件 | 目标运行次数 | 目标失败次数 |
|---|---:|---:|
| RetainedIdentity suite，40 次各自重启进程，无额外压力 | 40 | 0 |
| RetainedIdentity + AuthorityVault suites，同一进程，显式关闭 Xcode 并行，无额外压力 | 40 | 0 |
| 同上，8 个有限 CPU 压力进程 | 40 | 0 |
| 加 AppModel suite，10 个有限 CPU 压力进程 | 40 | 0 |
| 完整 App，显式关闭 Xcode 并行，8 个有限 CPU 压力进程 | 3 | 0 |
| RetainedIdentity + AuthorityVault suites，scheme 默认调度，无额外压力 | 40 | 10 |

压力进程不超过本机 10 核，设有 CPU 时间上限，组结束后统一终止和回收；默认调度的复现与修后对比均没有额外压力进程。前五组只说明这些条件未复现，不能据其通过排除默认调度下的竞争。

主要对比命令为：

```sh
xcodebuild -quiet -disableAutomaticPackageResolution \
  -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent \
  -destination 'platform=iOS Simulator,name=iPhone 18 Pro' \
  -only-testing:RemoteAgentTests/RetainedIdentityTests \
  -only-testing:RemoteAgentTests/AuthorityVaultTests \
  -test-iterations 40 -test-repetition-relaunch-enabled NO \
  -resultBundlePath <独立输出目录>/result.xcresult test-without-building
```

实际固定到该已有模拟器的 ID。xcresult 的 Repetition 节点核对目标确实运行 40 次，修前为 30 次通过、10 次 `.untrusted`；两个 suite 共 400 次测试运行，390 通过、10 失败，命令退出码 65。十次失败都在准备 bootstrap 的 `prepareCreation`，尚未执行 logout。

根因是 `AuthorityVaultTests` 用 `NotificationCenter.default` 广播合成的 UIApplication 失活/受保护数据不可用通知，同时 AppModel 测试 fixture 也订阅同一个全局中心。通知会关闭另一测试刚开启的 signing gate，`AuthorityBootstrap` 正确拒绝准备操作；这是跨测试干扰，不是登出后错误恢复，也不是签名验证应被放宽。为单独确认因果，在原生命周期测试中加入一个无关模型及已允许的 ticket，再广播通知并检查该 ticket：修前该确定性检查同样抛出 `.untrusted`。

修复仅增加通知中心的可注入依赖：AppModel 的生产默认仍为 `NotificationCenter.default`，fixture 各持有独立中心，生命周期测试向自己的中心发通知。保留自身失活/锁屏必须撤销签名的全部断言，并保留无关模型 ticket 仍有效的回归检查。没有改变 gate、bootstrap、logout 或恢复的安全逻辑，修复没有添加串行化约束、固定 sleep 或提高超时。

| 默认调度、同一组两个 suite、无额外压力 | 目标运行次数 | 目标失败次数 |
|---|---:|---:|
| 修前 | 40 | 10 |
| 修后，相同命令与条件 | 40 | 0 |

修后 xcresult 核对目标 40 次全部通过，两个 suite 共 400 次测试运行全部通过、0 跳过，退出码 0。修复构建后另有两个 suite 的 10 项检查通过，包含交叉影响回归；完整 App 的 `xcodebuild -quiet -disableAutomaticPackageResolution -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent -destination 'platform=iOS Simulator,name=iPhone 18 Pro' -resultBundlePath <独立输出目录>/full.xcresult build test` 也通过：339 项（动态参数展开后 377 次执行）、0 失败/跳过，退出码 0。

修前默认调度组结束测试后，Xcode 曾停在 `simctl diagnose` 的诊断收集；调度日志显示测试进程已结束，进程采样定位为 `collectSimulatorDiagnostics → simCtlDiagnose` 等待。本轮只停止该诊断子进程，让 Xcode 写完结果，保留真实的退出码 65 和全部 40 次测试结果，没有把收集停顿算成目标测试超时，也没有靠重跑消除那 10 次失败。专项日志、xcresult、源文件指纹和重复运行脚本仅保存在本地输出。

### 客户端最终评审修复与三端对照（2026-10-24）

本轮沿用整合分支、产品 0.45.7 / 协议 11。先更新 [v51「各端统一的写法」](design/client-v51.html#schedules)，再逐端修改；该节是文案与行为的维护位置。以下记录本轮检查所覆盖的实际行为，不增加真实 CLI、推送或真机验收结论。

| 缺陷 | 修复与回归证据 |
|---|---|
| 网页静默轮遇 SUBMITTED 就不折叠 | `foldScheduled` 只阻止失败、无法确认、取消、需要终端、CLI 持有和 paused 输入。事件测试使用 daemon 的 userMessage → SUBMITTED → reply → turnEnded 顺序，同时核对异常输入仍可见。该顺序依据 `inject.go`，不是新增的真实 CLI 录制。 |
| 网页自动任务名留空白、移除电脑后留缓存 | 第一句规范化后 trim；回归含句号前空白。移除电脑时清理加密快照及请求状态，晚到的 list 不得重建缓存；回归检查存储删除和晚响应。 |
| Android 删除后残留、运行跳到上一轮 | repository 对删除状态做可见性过滤，取消成功返回列表；Compose 回归走实际取消和导航。运行游标为 `(start_seq > 0 ? start_seq : after_seq) + 1`，两个分支都有断言。 |
| Android interval 编辑丢相位 | 同间隔保留原 `at` / `delay_seconds`；新间隔延迟一个完整周期。只改次数时保留原截止日期；回归检查生成的完整 trigger。 |
| Android / iOS 用保存时的最新修订号及 spec | 打开编辑器时固定完整任务快照，以该 revision / spec 提交。Android Compose 在编辑期间注入另一端修订，再检查实际请求；iOS 检查编辑草稿生成的命令。冲突提示和重读路径保留。 |
| Android 缓存未保留原签名密文 | Remote 保存原始已验证 envelope 和 request ID，离线重新核对成员、来源签名和响应位置；repository 仅持有内存明文。加密本地测试 server / daemon 回归检查原密文和签名不变、错误 request / 签名被拒绝、冷读和移除后的清理；Room 回归检查只删除对应电脑的任务快照。 |
| Android 行测试只输入预写文案 | `TaskRow` 接收真实任务及 RemoteState；测试从共享 JSON 推导频率、位置、结果和状态，再检查组件。 |
| iOS 时区更改带走当地时刻 | 时间草稿保存当地日期、时、分组件，改变时区只改变解释方式；覆盖每天、一次性时间、截止时间及 DST 缺失时刻，未实际等待 DST 切换。 |
| iOS 新建把 plan 改 ask | 保留 plan，禁用创建并解释原因；草稿回归要求不能生成新对话执行 spec。 |
| iOS 手动刷新和修订读取竞争 | 所有读取共用按电脑的读槽，刷新等待已有读取及修订追读；令牌防止旧读取清掉新任务。受控 continuation 回归同时请求两次手动刷新并推进修订，检查最大并发为 1、最终数据来自最新读取。 |
| iOS 历史加载后不重试运行定位 | 同时观察行 ID、loaded 和待定位运行；真实 UIHostingController 回归保持行 ID 不变，只推进 loaded，确认观察器再次执行。 |
| iOS 手动暂停警告、成功运行被写成失败 | 用户暂停不挂原因横幅；系统停下及暂停期间到期才显示原因。注意组第三行只推导原因，运行本身仍保留成功结果。回归输入任务状态推导实际显示策略和结果。 |
| iOS interval 相位与运行游标 | 同间隔保留完整 trigger，改一个结束值保留另一结束值；运行定位使用带 after_seq 回退的 firstSeq。RACore 回归覆盖。 |

三端共同读取 `testdata/schedules/clients.json` 核对分组、可见性和原因。界面回归另覆盖时间与时区、双结束条件、创建者、空摘要、执行中及手动请求的禁用、离线状态、新任务无来源会话和 plan 默认值；没有把预写的行标签传给组件来代替状态推导。

新增的 iOS 串行读取回归首次全量执行挂起了一次：固定次数的释放循环可能在后续请求真正进入前结束，留下 continuation。测试进程采样和测试日志核对只有该新增测试未结束，随后停止该次运行；不是原有 bootstrap 或 polling 问题，也不把停止后的退出码当作通过。改为等待“首个读取已挂起”“两个手动刷新均已进入”“修订追读已挂起”三个明确条件，只悬挂前两个读取，逐个恢复，后续读取直接完成。没有固定 sleep 或增加超时。修后 `ScheduleStoreTests` 以 scheme 默认调度重复 40 次，12 项 × 40 = 480 次执行、0 失败/跳过；修后完整 App 也通过。该证据验证本轮新增测试的控制方式，前两项既有偶发问题的专项证据仍见上节。

截图使用同一份编造的任务数据：停下、两个进行中、暂停期间到期、用户删除和结束任务；详情为「检查 PR 回复」，新建采用同名、同消息、project / Claude Code / 自动 / haiku / 每小时，对话为「修复登录超时」。网页通过本机 Chrome 的开发演示，Android 通过现有 API 36 模拟器的 instrumentation gallery，iOS 只使用已有 iPhone 18 Pro / iOS 27 模拟器的 DEBUG fixture 与 route 启动参数。它们渲染实际页面，但没有发送任务给真实 CLI；调试装载和直接界面填写分别记录在本地截图输出。四个亮色画面覆盖原输出，另生成四张三端并排图；截图和比较图仅存本地输出，不把本机路径或图像提交到公开仓库。

首次检查的其余失败均已定位：Android 两条既有断言仍期待旧离线/次日文案，随统一规则更新；新增 plan 默认值用例起初未声明 `defaultModeSource`，产品按“未知默认值”处理是正确的，补齐 fixture 的 CLI_CONFIG 来源后通过。删除过滤变异起初使测试在 `.single()` 抛异常，未被计为断言验证通过，现先显式断言数量。截图驱动还修正了时间浮层误选背景输入框的问题，并检查任务名和键盘收起条件；这些不是产品偶发失败。

最后复核还覆盖了“已有会话占位对象，但 info 尚未加载”：三端在元数据到达前统一显示「在对话里」，不会把占位标题当成对话名。回归输入真实的未加载 SessionView；iOS 另推进到已加载状态，核对恢复为真实标题。固定截图的目标已加载，所以该修正不改变截图内容。

变异工具的 iOS App 检查原先从 quiet 标准输出寻找断言正文，但 Xcode 只打印失败用例名。核对 xcresult 后，改为解析结构化 testFailures，要求指定用例确实出现 expectation failure；运行定位用例的等待工具以 `Issue.record` 报告条件失败，仅接受它的明确条件「loaded history retries jump」；没有用“测试退出非零”或“任意其他用例失败”代替。检查用临时 xcresult，原测试基线必须实际执行且通过；有意制造断言失败的变异关闭 verbose 系统诊断收集，保留测试结果和断言。正常完整 App 检查仍使用原有默认设置。

变异结束后，再次从还原后的 checkout 完成全量检查与正常构建，以下最终命令均已核对退出码：

| 命令（未注明目录时从仓库根执行） | 最终结果 |
|---|---|
| `go test ./...` | 通过，退出码 0 |
| `pnpm --dir web typecheck` | 通过，退出码 0 |
| `pnpm --dir web test` | 87 个文件、1169 项通过，退出码 0 |
| `pnpm --dir web build` | 通过，退出码 0；仍有既有的 authority-setup 静态/动态导入分块提示 |
| `cd android && ./gradlew :core:test :app:testDebugUnitTest :app:assembleDebug` | 通过，退出码 0；core 398 项、app 332 项，失败/错误/跳过均为 0，debug APK 构建成功 |
| `cd ios/RemoteAgentCore && swift test` | 退出码 0；Swift Testing 报告 543 项、84 个 suite 通过，另有 RAMarkdown 17 项和 XCTest 1 项通过；需额外开启的真实 daemon 用例仍按默认条件跳过 |
| `xcodebuild -quiet -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent -destination 'platform=iOS Simulator,name=iPhone 18 Pro' -resultBundlePath <独立输出目录>/app.xcresult build test` | 退出码 0；345 项（动态参数展开后 383 次执行）通过，0 失败/跳过。只使用已有 iPhone 18 Pro / iOS 27.0 |
| 同一 App 命令，加 `-only-testing:RemoteAgentTests/ScheduleStoreTests -test-iterations 40` | 退出码 0；12 项 × 40 = 480 次通过，0 失败/跳过 |
| `python3 scripts/check-schedule-regressions.py --clients` | 完整 175 项通过，退出码 0：后端 116、客户端 59（本轮新增 35）；原测试基线通过后逐项恢复缺陷并核对断言失败，结束后源码已还原 |
| `python3 scripts/public_scan.py web/dist deploy/self-host android/app/build/outputs/apk/debug/app-debug.apk` | 通过，退出码 0；检查本次正常构建的网页包、自部署模板和 debug APK，不代表签名发布产物已检查 |
| 全部跟踪及未忽略源码逐文件交给 `python3 scripts/public_scan.py` | 1912 个文件，原始退出码 1；仍为前次整合的 16 条既有提示（12 条允许的官方域名、3 条扫描规则字面量、1 条既有符号链接），没有私有名单命中。未修改扫描规则或放行名单 |
| Android `ScheduleComparisonGallery` instrumentation | 4 项通过；检查实际页面、任务名与键盘收起条件，再保存截图 |
| `git diff --check` | 通过 |

结果、xcresult 和截图仅保存在本地输出。三端各四张亮色原图已覆盖，并有列表、详情、新建、对话定时条四张并排比较图及输入/截图指纹。Chrome 主题与视口已恢复，临时 Android 测试包和模拟器进程已清理；USB 真机没有操作。没有新增真实推送、真机、iPad、实际睡眠/DST 切换或客户端 Codex 全链路验收。未推送、打 tag、发版、部署或修改 `version.properties`。

### 三端四图：文案、颜色与定时条收尾（2026-10-24）

产品 0.45.7 / 协议 11，整合分支本地候选。逐张复核列表、详情、新建、对话定时条的三端并排图，先在 [v51「各端统一的写法」](design/client-v51.html#schedule-shared-copy) 明确规则，再修三端。新建说明逐字统一；详情副标题只留状态；Android 注意组原因改为 muted；iOS 定时条补 Lucide clock，作为装饰对读屏隐藏。

额外发现并修正的差异：iOS 新建标签去掉「（可选）」（仍允许留空）；详情任务类型及创建者说明对齐完整句子，运行记录标题补实际条数；网页详情消息正文改为 15 号 fg，并去掉副标题额外的彩色状态点；CLI 分段选择选中项为 fg 字和浅底，未选项为 muted（网页去蓝色，iOS 局部设置原生 UISegmentedControl 的文字色，保留原生选择行为）。Android 当前对话任务的创建说明也对齐 v49。

| 本轮命令 | 结果 |
|---|---|
| `pnpm --dir web typecheck`、`pnpm --dir web test`、`pnpm --dir web build` | 最终全部退出码 0；87 个文件、1170 项通过，保留既有 authority-setup 分块提示 |
| `cd android && ./gradlew :core:test :app:testDebugUnitTest :app:assembleDebug :app:assembleDebugAndroidTest` | 通过；增加颜色回归后再跑前三项，core 398、app 333，失败/错误/跳过均为 0 |
| Android `ScheduleComparisonGallery` instrumentation | 4 项通过，从共享 JSON 渲染真实四屏并重截 |
| `xcodebuild -quiet -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent -destination 'platform=iOS Simulator,name=iPhone 18 Pro' -derivedDataPath <临时构建目录> -resultBundlePath <独立输出目录>/app.xcresult build test` | 最终退出码 0；345 项、参数展开后 383 次执行，0 失败/跳过；结构化构建结果 0 错误、0 警告，仅用已有 iPhone 18 Pro / iOS 27 |
| `python3 scripts/public_scan.py web/dist deploy/self-host android/app/build/outputs/apk/debug/app-debug.apk` | 退出码 0；只代表本地正常构建产物及自部署模板，不代表签名发布产物 |
| 将本轮修改的 14 个源码/文档文件交给 `python3 scripts/public_scan.py` | 原始退出码 1；仅 acceptance-notes 与 v49 中既有的允许官方域名，与本轮开始前核对一致，没有私有名单命中；未修改扫描规则 |
| `git diff --check` | 通过 |

网页新增回归检查实际新建页面的完整说明；Android 从共享任务推导真实注意行，再检查原因 Text 的实际布局文字色；iOS 在真实宿主窗口内检查原生分段控件的普通/选中颜色及切换后的配置。网页说明、Android 原因颜色各临时恢复旧实现后，对应断言确实失败，源码随后恢复，最终正常测试和构建通过。Android 新测试初稿读到了合并语义节点中的标题色，改为未合并节点定位原因 Text；这是确定的测试定位问题，没有靠重跑掩盖。iOS 初次计数引用用了不存在的属性，改用既有 history；新增原生控件协调器明确限定 MainActor，最终构建无新增警告。未发生需要以重跑解释的测试偶发失败。

三端各四张亮色原图和四张并排图已覆盖，网页另更新 1280 宽版本；输入仍为 `testdata/schedules/clients.json`，并刷新本地截图 SHA-256 清单。网页使用 Chrome 的真实点击与填写；普通视口截图被设备预览缩放后，改用完整页面截图并核对 390×844，未用缩放后的错误截图交付。Android 使用现有 API 36 模拟器 instrumentation；iOS 使用 DEBUG fixture / route 启动参数。截图是合成固定数据，不能代替真实 CLI 验收。未新增真机、iPad、推送送达、睡眠或 DST 实测。本轮是客户端显示收尾，没有重跑 Go、RACore 或完整 175 项变异检查，前节证据保持原范围。

只在 `wt/scheduled-tasks-integration` 提交，没有 push、tag、发版、部署或修改 `version.properties`。Chrome 主题、视口与临时测试设备在截图后恢复。

### 客户端最终复审收尾（2026-10-24）

产品 0.45.7 / 协议 11，`wt/scheduled-tasks-integration` 本地候选。先补 [v51「各端统一的写法」](design/client-v51.html#schedule-shared-copy)，再按最终复审逐项处理；以下是代码及测试证据，不新增真实 CLI、推送或真机验收结论。

| 复审项 | 修复与回归证据 |
|---|---|
| 1 非日历时间的时区 | Android 不再从时间戳偏移推导时区，打开编辑器使用本机时区。输入 `Z` 和数字偏移的时间戳，再转为每天，断言发送 IANA 名称。网页、iOS 没有同类偏移推导，另补相同输入的回归。 |
| 2 锁定电脑 | Android 编辑入口传锁定标志；网页模型/权限和目录选择均固定在任务电脑，选目录不再修改项目偏好；iOS 沿用固定电脑入口。真实组件回归检查机器不可选。截图又确认复用的项目设置仍露出全局项目操作，网页和 Android 已在任务编辑中隐藏它们、改写标题和说明，并覆盖实际组件。 |
| 3 电脑自己的默认值 | 网页固定启动配置来源；Android/iOS 在任务编辑中只向选择器提供该电脑的会话和项目设置。两个合成电脑使用不同 CLI、模型和权限，检查可见选项、实际配置推导及网页提交的目标；不是预写文案测试。 |
| 4 修订冲突 | Android 改名冲突关闭旧弹窗；iOS 用冲突信号关闭各编辑入口；网页统一提示并释放被 daemon 明确拒绝的旧请求。中继的未知 abort 仍保留原请求，不能按冲突丢弃。回归覆盖重读、关闭、请求槽和未知结果的区别；iOS 观察器先等出现再触发冲突。 |
| 5 固定默认权限 | Android 创建时解析所选 CLI 默认权限为明确模式；三端在默认值未知时均要求明确选择，网页同步禁用创建按钮，iOS 不再生成空权限的新任务。回归使用有/无来源标记的真实 AgentInfo，检查生成定义及创建状态。 |
| 6 双重结束条件 | 网页初始选项改为次数，三端均保留原截止值；iOS 不再因单独换时区而重算截止绝对时刻。回归同时给次数和截止日期，改时区/次数后检查完整 trigger；原相位回归继续覆盖 interval。 |
| 7 目标读取不占列表槽 | 网页异步加载未就绪目标，不等待它才完成列表读取/保存；iOS 发现同源等待，也移到独立、去重并随账户/电脑取消的任务。受控挂起目标读取时，验证列表刷新及修订追读仍能完成。 |
| 8 详情目标占位 | 三端在缺目标或 info 未就绪时使用统一占位；加载后恢复标题。网页检查实际详情 DOM，原生检查从真实 SessionView 推导的结果。 |
| 9 界面稿示例 | 纠正停下状态、注意组纯原因、完整日期词、离线灰点/说明、运行中禁用立即运行、模型行及记录计数；补 DOM 回归检查示意画面，恢复容量失败的旧写法时断言失败。 |

变异检查的原测试基线必须通过，恢复一个缺陷后必须出现断言失败。原有 175 项加本轮 23 项，共 198 个不同变异均取得通过证据。过程分段保留：`python3 scripts/check-schedule-regressions.py --clients` 在 143 项通过后因旧定位字符串多一个括号退出 1；修正定位并增加全量预检后，以 `--clients --only final-`、`--clients --only r2-`、`--clients --only r2-task-settings-only` 完成覆盖，后两组最终退出 0。iOS 条件等待以 `Issue.record` 报告失败，检查器只接受指定用例及明确条件，不能把编译错误或无关失败当成发现缺陷。界面稿追加核对后另跑 `--clients --only final-r2-design`，退出 0。Go 串行夹具修正后另跑 `--only r3-A-serialize`，退出 0。没有把分组结果描述为单次全量命令退出 0。

首次 `go test ./...` 还发现两项测试时钟问题，均未修改 Go 产品代码：

- `TestManualAndAutomaticSerialize` 是整合后端新增测试。它把 NextRunAt 设为任意一分钟后，触发器却仍写每天 23:59；UTC 23:56 附近，调度器会正确选择更新的 23:59 occurrence，使“应跳过”的断言不成立。原样两项各重复 40 次均未失败；把旧夹具放入 UTC 23:56 的虚拟时钟，串行测试 40/40 失败。修正为下一完整分钟及一致的日历触发器，同一虚拟场景重复 40 次，0 失败。`time.Sleep` 只推进虚拟时钟，不等待墙钟。
- `TestPermissionAllowDenyTimeout` 与本地 origin/main 基线相同。全量中允许分支越过真实 200ms 截止而失败，原样重复 40 次未再复现。代码确认测试把允许/拒绝断言绑定到墙钟预算；调度或 I/O 延迟可以合法导致过期，未进一步区分两者。按项目已有 `synctest` 做法控制时钟，用 Wait 等请求发布并进入等待，再验证允许、拒绝和原来的 200ms 超时；没有增加超时或固定 sleep。修后按原执行顺序两项各重复 40 次，均 0 失败。测试改动有明确时钟依据，未把未再次复现说成已复现。

| 最终正常检查（未注明目录时从仓库根执行） | 结果 |
|---|---|
| `go test ./...` | 修正上述测试后退出 0；Go 产品源码未改 |
| `pnpm --dir web typecheck`、`pnpm --dir web test`、`pnpm --dir web build` | 退出 0；88 文件、1180 项通过，保留既有 authority-setup 分块提示。界面稿最后追加的断言另跑目标文件通过，并再次核对类型与构建 |
| `cd android && ./gradlew :core:test :app:testDebugUnitTest :app:assembleDebug :app:assembleDebugAndroidTest` | 退出 0；core 400、app 338，0 失败/错误/跳过，正常 debug APK 与测试 APK 构建通过 |
| `cd ios/RemoteAgentCore && swift test` | 退出 0；545 项/84 suite，另有 RAMarkdown 17 项及 XCTest 1 项通过；真实 daemon 用例仍按默认门槛跳过 |
| `xcodebuild -quiet -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent -destination 'platform=iOS Simulator,name=iPhone 18 Pro' -derivedDataPath <临时构建目录> -resultBundlePath <独立输出目录>/app.xcresult build test` | 退出 0；350 项、参数展开 388 次，0 失败/跳过，仅用已有 iPhone 18 Pro / iOS 27。补 DEBUG 截图入口后再次全量通过 |
| 同一 App 命令选择 `ScheduleStoreTests` / `ScheduleAlignmentTests`，加 `-test-iterations 40` | 21 项 × 40 = 840 次，0 失败/跳过；包含读取槽、冲突观察及配置边界 |
| Android `ScheduleComparisonGallery` instrumentation | 修正截图驱动后 5 项 × 3 轮 = 15 次通过；列表固定读取共享 JSON，弹层可见后等待窗口提交绘制，无固定 sleep。初稿误读网络与旧帧的截图已覆盖，不算产品偶发失败 |
| `python3 scripts/public_scan.py web/dist deploy/self-host android/app/build/outputs/apk/debug/app-debug.apk` | 退出 0；只代表本地正常网页包、自部署模板与 debug APK，不代表签名发布产物 |
| 本轮 30 个修改文件逐个交给 `python3 scripts/public_scan.py` | 原始退出码 1；只命中 acceptance-notes 与 v49 中既有的允许官方域名，已和本轮起点核对，没有私有名单命中；未修改扫描规则 |
| `git diff --check` | 通过 |

四张原并排图、各端主画面及网页宽屏图已覆盖，另补运行位置编辑器对照；固定输入仍为 `testdata/schedules/clients.json`。网页是 Chrome 直接点击/填写；Android 是 instrumentation；iOS 主画面由 DEBUG fixture/route 展示，附加编辑器由现有 DEBUG 通知机制调用同一个入口，再用 simctl 截图。当前控制工具未接入 Simulator 原生窗口，未把该画面记为直接点击验收。图片与 SHA-256 清单仅在本地输出。

未新增真实推送送达、真机/iPad、两台真实电脑、实际睡眠/DST 或客户端 Codex 完整路线验收。只在整合分支本地提交，未 push、tag、发版、部署或修改 `version.properties`。

清理：Chrome 测试页关闭且主题/视口恢复；Android 临时包卸载、模拟器退出；已有 iPhone 模拟器恢复为关闭状态；本地网页开发服务器停止。保留本地日志、xcresult、固定数据图片和指纹供复核。

### 定时任务末轮 5 项 P2 修复（2026-10-24，整合分支）

- Android 系统取消（`cancelled/message_cancelled`）：循环任务通过提交完整定义重新安排，一次任务先打开时间编辑器；明确删除保持可用。Compose 测试验证操作、修订号和删除返回。分别移除恢复与删除修复后，测试均以断言失败检出（`check-schedule-regressions.py --clients --only r3-cancelled`，2/2）。网页与 iOS 已有同样的重新安排分支，未改动协议或 daemon。
- Android 运行位置编辑器：任务设置完成时返回当前 CLI 及它的配置，详情回调按返回的 CLI 保存。Compose 测试从 Claude 切到 Codex、选择完全放行后检查发出的定义；恢复旧回调或旧返回值各自都会断言失败（`--only r3-selected-cli`、`--only r3-return-cli`）。网页和 iOS 保存的是当前配置，没有按打开时 CLI 回取的分支。
- 三端静默折叠：Android 的区间在该轮 `turnEnded` 截止，轮间聊天行自然成为边界；iOS 补齐设置、提问回答、终端上下文等边界；网页已有设置边界，补齐提问回答、终端上下文和额外轮结束边界。测试覆盖模型、权限、压缩及其他轮间事件，原文保留；网页与 iOS 的去修复检查已检出断言失败，Android 同类检查及最终全量结果见本节末尾。
- 截止显示按 v49 统一：保留绝对时刻，换时区立即重算输入值；显式修改截止后再换时区也如此。网页区分显示换算与截止编辑；Android 不再清空已有截止并按新时区换算日期；iOS 直接保存截止 `Date`，避免夏令时回拨的重叠时刻被拆分再还原成另一次。新增三端时间模型/编辑器测试（含 iOS 回拨重叠案例）；Android 两处、网页一处去修复断言检查均检出。实际设备睡眠和真实夏令时切换未验证。
- 网页间隔：未编辑时保留原整数秒及相位，编辑后的分钟换算仅消除浮点误差，再校验正整数秒。31、62、123 秒逐项验证原值保存、加一分钟和真正非整数秒拒绝；去掉修复时断言失败。Android/iOS 的整数单位换算没有该浮点路径，补了相同秒数的整数、初始延迟与相位保留测试。

截止显示另外做了原文件验证：临时换回该修复提交之前的 iOS `ScheduleTiming.swift`，同一组 `swift test --filter SchedulesTests` 出现 2 个失败用例、7 条断言失败（含截止显示、回拨重叠时刻、手动修改后换时区）；恢复修复后 18 项全部通过。没有用编译失败代替负向证明。

最终检查的代码为上述 5 个独立修复提交，产品版本与协议版本均未修改。命令在仓库根目录执行，表内注明子目录的除外；Xcode 使用独立临时构建目录和 xcresult，只使用已有 iPhone 18 Pro。

| 检查命令 | 结果 |
|---|---|
| `go test ./...` | 退出 0，全部包通过 |
| `pnpm --dir web typecheck` | 退出 0 |
| `pnpm --dir web test` | 88 个文件、1189 项通过 |
| `pnpm --dir web build` | 退出 0，网页包构建成功 |
| Android 目录：`./gradlew :core:test :app:testDebugUnitTest :app:assembleDebug` | 退出 0；core 402 项、app 343 项，0 失败/错误/跳过；Debug APK 构建成功 |
| `ios/RemoteAgentCore` 目录：`swift test` | 退出 0；Swift Testing 548 项，0 失败；真实 daemon 用例 1 项按环境开关跳过 |
| `xcodebuild -quiet -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent -destination 'platform=iOS Simulator,name=iPhone 18 Pro' build test`（加独立临时 `-derivedDataPath`、`-resultBundlePath`） | 最终 App 测试 350 项通过，0 失败、0 跳过；xcresult 为 Passed |
| `python3 scripts/check-schedule-regressions.py --clients` | 同一次完整执行退出 0，210/210 检出预期断言失败：后端 116 项、客户端 94 项；本轮新增 12 项，覆盖全部 5 个问题及相关三端路径 |
| `python3 scripts/public_scan.py web/dist deploy/self-host android/app/build/outputs/apk/debug/app-debug.apk` | 退出 0；仅代表本地正常网页产物、自部署模板和 Debug APK |
| 本轮变更的受跟踪文件交给 `python3 scripts/public_scan.py` | 原始退出码 1；只报两份文档既有官方域名，数量与修复前一致，没有私有名单命中；未改扫描规则 |
| `git diff --check` | 通过 |

本轮是自动测试和模拟器验收，未补真实 CLI 的客户端端到端链路、真机推送送达、真机/iPad、两台真实电脑、实际睡眠或实际夏令时切换。回拨时间单元测试不能代替真实系统切换验收。只在整合分支本地提交，未 push、tag、发版、部署或改 `version.properties`。

### 定时任务撤销、重试与工具折叠复审（2026-10-24，整合分支）

- 撤销电脑：iOS 的公开状态单独提供当前签名机器成员集合，任务 Store 据此筛选，撤销时清除任务、错误、读取标记与待完成读取；归档机器元数据用于历史会话。密文缓存新增按名称删除，在线成员更新和冷启动都清理已移除电脑的任务快照；缓存读取前后及写入完成后核对当前成员，阻止旧成员的历史签名快照或迟到写入恢复任务。SQLite 按名称删除、在线撤销、冷启动、读取和写入期间撤销均有测试。
- 撤销相关自查补修：网页缓存解密返回后重新核对成员，网页和 Android 在挂起的缓存写入完成后重新清理被撤销电脑；Android 的迟到缓存/列表异常也不能重建已移除的快照状态。各端的正常离线缓存保留测试仍通过。网页、Android 既有的在线撤销与冷启动清理路径已核对，未新增降级或历史成员推断分支。
- 输入重试：在 lifecycle 锁内、决定是否隐式恢复之前先查持久化输入 ID；已退出会话的重复输入直接确认已受理，活着的会话仍唤醒已受理队列。就绪入口也在退出检查前确认已受理 ID，覆盖系统输入重试。测试从磁盘重载去重记录，覆盖本地/客户端/系统来源、已接手/未接手，以及每组 8 个并发重试，确认元数据、队列、事件序号、图片消费和 tmux 调用均无重复副作用。移除两处修复分别触发断言失败。
- 幂等自查：中继 `handleCall` 的安全受理日志在 execute 前处理重复信封；定时任务创建键在容量检查及创建前返回原结果；输入的额度预留、图片消费和所有权接手仍在输入去重之后。显式恢复属于独立操作；保留了现有的队列受理后唤醒及事件写失败测试。未发现需要在这些路径增加重复执行的分支。
- 静默折叠：网页与 Android 复用聊天工具成功判断，failed 或非零退出码的工具结果阻止整轮折叠；iOS 原有失败判断补了同样的负向覆盖。三端另外保护轮内设置变更、回答、图像/分叉、实际终端设置变化、未完成及后台工具等应保持可见的内容；正常已完成、成功工具的静默轮仍能折叠，规则写进 v49。
- 折叠自查发现跨轮结果问题：工具在上一轮开始、下一轮才失败，结果会绘回旧起点；只检查结果所在轮仍可能隐藏旧行。三端同一结构的测试在修复前各失败 1 项；修复要求工具结果序号不晚于该轮结束序号，对应测试修复后通过。修复前后均为确定性的断言验证，没有通过固定 sleep、延长超时或偶然重跑掩盖。
- 最后核对补修 Android 底层缓存读取：暂停 `blob` 后撤销电脑，旧实现会在历史解密后返回旧任务字节，新增用例修复前失败 1 项。读取完成后再次核对签名记录，读取前发现已撤销也清掉快照；写入检查同步使用当前签名记录，避免目录内存映射更新期间的窗口。基线通过，移除读取后检查时断言失败。

最终正常检查与负向回归：全部在整合 worktree 执行，产品版本和协议版本未改。Xcode 使用独立临时构建及结果目录，只选已有 iPhone 18 Pro；未创建其他测试机型。

| 命令 | 结果 |
|---|---|
| `go test ./...` | 退出 0，全部包通过 |
| `go test -race ./internal/daemon ./internal/relay ./internal/schedule` | 退出 0，三个相关包通过，无 race 报告 |
| `pnpm --dir web typecheck` | 退出 0 |
| `pnpm --dir web test` | 88 个文件、1201 项通过 |
| `pnpm --dir web build` | 退出 0 |
| Android 目录：`./gradlew :core:test :app:testDebugUnitTest :app:assembleDebug` | 最后一次补修后退出 0；core 405 项、app 346 项，0 失败/错误/跳过；Debug APK 构建成功 |
| `ios/RemoteAgentCore` 目录：`swift test` | 最终 Swift Testing 554 项、0 失败，真实 daemon/Codex 用例 1 项按环境开关跳过；另有 Markdown 17 项及 XCTest 1 项通过 |
| `xcodebuild -quiet -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent -destination 'platform=iOS Simulator,name=iPhone 18 Pro' build test`（带独立临时 `-derivedDataPath` 和 `-resultBundlePath`） | 跨轮工具修复后的最终 xcresult 为 Passed，351 项通过，0 失败、0 跳过 |
| `python3 scripts/check-schedule-regressions.py --clients` | 最终同一次完整执行退出 0，240/240 个变体被预期断言检出：后端 118、客户端 122；本轮新增 30。正常基线均通过，编译错误不算检出；补 Android 底层读取检查前中断的执行不计入这个结果 |
| `python3 scripts/public_scan.py web/dist deploy/self-host android/app/build/outputs/apk/debug/app-debug.apk` | 最后一次 Android 构建后退出 0；仅代表正常本地网页产物、自部署模板和 Debug APK |
| 本轮变更的受跟踪文件交给 `python3 scripts/public_scan.py` | 原始退出码 1，只报两份文档原有的官方域名，未新增私有名单命中；未改扫描规则 |
| `git diff --check` | 通过 |

本轮自查覆盖三端任务列表、角标、在线/冷启动缓存、挂起读写及错误回调；后端本地与中继输入、持久化受理、额度/图片/所有权顺序，以及中继安全受理日志和任务创建键；三端折叠的轮内/轮间独立行、失败/未完成/后台工具、跨轮结果绘回旧起点。自查结论限于这些代码路径与自动测试；未新增真机推送、真机/iPad、实际睡眠/DST 或真实 CLI 客户端端到端路线验收。只在整合分支本地提交，未 push、tag、发版、部署或改 `version.properties`。

### 新建定时任务切换电脑的配置复审（2026-10-24，整合分支）

Android 在切换电脑后清空编辑集，设置弹层显示新电脑默认值，但原完成操作没有配置项，创建页据此复制了旧电脑配置。新增 Compose 操作测试在修复前 2 项均断言失败：一项实际选择项目、换电脑、不改设置、完成并创建，检查发出的电脑、CLI、模型、effort 和权限；另一项在新电脑有两个 CLI 时切到另一 CLI 后直接完成，检查返回的是弹层显示的那一份配置。修复让定时任务设置始终返回当前电脑及选中 CLI 的完整配置，创建页不再用旧配置补空结果；两项修复后通过。

iOS 同一路径也有问题：配置页换电脑时用项目继承取值，可能从旧电脑的保存设置中取回模型、effort 和完全放行权限。选择动作改用切换电脑的配置重建规则，保留项目路径，按新电脑重选可用 CLI、清空模型/effort/显式权限，再在创建时解析新电脑默认权限。参数化测试覆盖新电脑只装另一个 CLI，以及两个 CLI 都装的情形，核对配置页显示来源和实际任务 target；修复前该用例失败，修复后通过。

网页的切换动作已清空模型、effort、权限并重选可用 CLI；操作回归从旧电脑的指定模型/high/完全放行切到另一电脑，不改设置直接完成，确认页面显示与实际创建请求均为新电脑的 CLI、默认模型/effort、询问权限。此路径未发现需要修改的产品代码。

三端各新增一项去修复检查：恢复 Android 空编辑集返回、恢复 iOS 项目继承、让网页重新携带旧配置，均由对应回归断言检出；编译错误不作为检出证据。

最终检查（同一修复代码，未改产品/协议版本）：

| 命令 | 结果 |
|---|---|
| Android 目录：`./gradlew :core:test :app:testDebugUnitTest :app:assembleDebug` | 退出 0；core 405 项、app 348 项，0 失败/错误/跳过；Debug APK 构建成功 |
| `pnpm --dir web typecheck` | 退出 0 |
| `pnpm --dir web test` | 88 个文件、1202 项通过 |
| `pnpm --dir web build` | 退出 0 |
| `xcodebuild -quiet -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent -destination 'platform=iOS Simulator,name=iPhone 18 Pro' build test`（使用独立临时 `-derivedDataPath`、`-resultBundlePath`） | 最终 xcresult 为 Passed，352 项通过，0 失败、0 跳过；仅使用已有 iPhone 18 Pro |
| `python3 scripts/check-schedule-regressions.py --clients` | 同一次完整执行退出 0，243/243 个去修复变体被预期断言检出；后端 118、客户端 125；包含本轮新增的三端检查，正常基线均通过 |
| `python3 scripts/public_scan.py web/dist deploy/self-host android/app/build/outputs/apk/debug/app-debug.apk` | 退出 0；仅代表正常本地网页产物、自部署模板和 Debug APK |
| 本轮变更的受跟踪文件交给 `python3 scripts/public_scan.py` | 原始退出码 1，仅报 acceptance-notes 中原有的官方域名，无新增私有名单命中；未改扫描规则 |
| `git diff --check` | 通过 |

证据范围：Android 为 Compose 实际操作创建页并捕获任务请求；网页为 DOM 操作创建页并捕获请求；iOS 为配置页选择动作绑定草稿、核对显示来源和提交 spec，并跑完整 App 测试。未补真机或真实 CLI 端到端验收。只在整合分支本地提交，未 push、tag、发版、部署或改 `version.properties`；测试结束关闭已有 iPhone 模拟器。

### 定时任务夏令时输入与重复时刻复审（2026-10-24，整合分支）

Android 一次性时间原来直接用 `atZone()`，会把 America/Los_Angeles 的 `2027-03-14 02:30` 挪到 03:30。现在先检查当地时刻的有效偏移；没有偏移时拒绝保存，提示与网页、iOS 逐字一致：「这个时区在该时刻发生夏令时跳转，请换一个时间」。一次性时间只在选中该类型时转换，不对日历规则的钟点套用一次性输入校验。Android 截止选择器只有日期，按所选日 23:59:59 做同样的校验；测试覆盖 Pacific/Apia 整天被跳过的日期，以及其前一天仍能正常截止，避免通过次日午夜转换静默移日。已有精确截止时间仍保留绝对时刻。

三端核对还发现两处重复时刻差异并一起修复：网页从 UTC 反复逼近当地时刻，在柏林时区会先命中较晚一次，改为核对跳转两侧偏移并选最早的有效绝对时刻；iOS 的一次性时间已取较早一次，新编辑或直接选用默认截止时间原来可能保留较晚一次，现在也取较早一次。原样打开的既有截止时间、以及只切换时区时，不重新选择重复时刻。v49「各端统一的写法」已写明这条边界及统一提示。

回归覆盖洛杉矶 `2027-11-07 01:30` → `08:30Z`，柏林 `2027-10-31 02:30` → `00:30Z`，均为较早一次。后端原日历实现按 UTC 顺序扫描，已经取较早一次；本轮只补这两个日期的 Go 用例，未改后端调度。网页另用实际时间弹层 DOM 操作验证一次性与截止输入：春季空缺时不提交、显示统一提示，秋季重复时提交较早一次。iOS 核对草稿选择值、默认值、提交 trigger 和未编辑既有截止时间；Android 核对实际转换后的 trigger。

修复前新增测试均先失败：Android 空缺时刻测试 1 项断言失败；网页转换测试 32 项通过、柏林重复时刻 1 项失败（得到 `01:30Z` 而非 `00:30Z`）；iOS 新编辑截止、默认截止分别在修复前各有 1 项测试失败，均在洛杉矶和柏林的显示值及提交值断言上失败。没有用编译错误代替回归证据。

最终检查（产品及协议版本未改）：

| 命令 | 结果 |
|---|---|
| Android 目录：`./gradlew :core:test :app:testDebugUnitTest :app:assembleDebug` | 退出 0；core 407 项、app 348 项，0 失败/错误/跳过；Debug APK 构建成功 |
| `pnpm --dir web typecheck` | 退出 0 |
| `pnpm --dir web test` | 88 个文件、1205 项通过 |
| `pnpm --dir web build` | 退出 0 |
| RACore 目录：`swift test` | 555 项、85 个 suite，退出 0；1 项真实 daemon/CLI 测试按条件跳过，其余通过 |
| `xcodebuild -quiet -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent -destination 'platform=iOS Simulator,name=iPhone 18 Pro' build test`（独立临时 `-derivedDataPath`、`-resultBundlePath`） | 最终 xcresult 为 Passed，352 项通过，0 失败/跳过；仅使用已有 iPhone 18 Pro |
| `go test ./internal/schedule -run TestCalendarNext -count=1` | 退出 0；包含新增的洛杉矶、柏林较早一次用例 |
| `python3 scripts/check-schedule-regressions.py --clients` | 同一次完整执行退出 0，249/249 个去修复变体被预期断言检出；后端 118、客户端 131，所有正常基线通过；本轮新增 6 项均检出（Android 空缺一次性/截止日期、Android 较早一次、网页较早一次、iOS 编辑截止/默认截止较早一次）；结束后逐文件哈希核对所有临时改写均已恢复 |
| `python3 scripts/public_scan.py web/dist deploy/self-host android/app/build/outputs/apk/debug/app-debug.apk` | 退出 0 |
| 本轮变更的受跟踪文件交给 `python3 scripts/public_scan.py` | 原始退出码 1，仅报 acceptance-notes 与 v49 原有的官方域名；两份文档的官方域名数量均未变，没有新增私有名单命中，未改扫描规则 |

`git diff --check` 通过，`version.properties` 与本轮开始时完全一致。检查结束确认已有 iPhone 模拟器处于关闭状态。

本轮是日期换算与客户端自动测试，未跨越真实系统夏令时切换，未补真机选择器或真实 CLI 端到端验收；计划中的实际睡眠/DST 验收仍未完成。仅在整合分支本地提交，未 push、tag、发版、部署或改 `version.properties`。

## 定时任务：通知未读角标与自动关闭原因（2026-10-28，基于 v0.46.0 的未发布工作区）

按 [v51 统一文案](design/client-v51.html#schedule-shared-copy) 实现三端入口角标。后台已有的加密任务列表包含运行 ID 和通知标记；未新增请求、server 行为或协议版本变更。自动关闭通过新增的 `SessionState.scheduled_closed` 明确区分，`detail` 仍为 `stopped`；daemon 持久化最近关闭原因，并覆盖保存元数据后、写入退出事件前中断的恢复路径。

| 检查 | 结果 |
|---|---|
| `go test ./...` | 24 个有测试的包通过，0 失败；另有 8 个包无测试 |
| 网页：`pnpm run typecheck`、`pnpm exec vitest run`、`pnpm run build` | 类型检查、生产构建通过；89 个文件、1210 项测试通过，0 失败 |
| Android：`./gradlew --no-daemon --no-configuration-cache :core:test :app:testDebugUnitTest -PdevBuild=true` | Core 412 项、App 348 项通过，0 失败/跳过 |
| RACore：`swift test` | 报告 556 项、86 个 suite，通过；其中独立真实 daemon/CLI 测试按条件跳过，另用下述隔离验收覆盖本次链路 |
| iOS App：`xcodebuild build test`，RemoteAgent scheme、已有 iPhone 18 Pro | xcresult 为 Passed，355 项通过，0 失败/跳过；未创建模拟器 |
| 临时移除新增行为后运行新增测试，再逐字节恢复源码 | Go 自动关闭标记 1 项、网页 3 项、Android Core 3 项和 App 文案 1 项、iOS Core 1 项、iOS 角标 2 项和文案 1 项均出现预期断言失败；不以编译错误计为检出。恢复后以上正常检查通过 |
| 隔离环境：`ios/scripts/dev-env.sh start --no-account`，`go run ./scripts/acceptance-schedule` | 本 checkout 构建 server/daemon，临时账户、独立数据库、状态目录与 tmux socket；真实 Claude Code 调用 `notify_user`，22 项断言通过。加密客户端取回自动退出标记，daemon 重启后仍为 true，恢复会话再手动结束后为 false |

客户端测试覆盖首次有效列表不提示历史通知、运行从未通知变为已通知、打开定时列表清除通知未读、列表停留期间的新结果、与异常任务取并集去重、用户取消/删除后不保留角标，以及跨启动持久化和中继/客户端身份/电脑隔离。网页组件测试另外从后台列表刷新走到实际列表挂载和离开；Android 测试覆盖 repository 的角标流和离线保留；iOS 测试覆盖 account-scoped store 与 UserDefaults。

真实 CLI 验收由合成客户端通过加密 Forward 发起，经过 server、daemon、原生 CLI 后回到客户端；不是产品界面点击。未覆盖系统推送投递、Android/iOS 真机界面或真实设备上的跨启动操作。临时服务与 tmux 环境已清理，仅使用已有的 iPhone 18 Pro，结束时已关闭。未提交、推送、打 tag、发布、部署或修改产品/协议版本。

## 文件附件：Phase A（2026-10-28）

范围为 capability 控制的文件协议、Go daemon、网页及四端生成代码；Android / iOS 没有修改手写发送界面。未发布、未部署，没有触碰日常 remote-agent daemon 或账户。

### 自动检查

- `buf generate`，以及分别在 `web` 执行 `pnpm gen`、在 `android` 和 `ios` 执行 `buf generate`：四端生成成功，协议版本不变。
- `go test ./...`：通过。新增文件测试覆盖安全名字、NFC 和 UTF-8 截断、大小/格式/哈希/归属、原样完成、混合受理与回滚、缺文件启动前拒绝、组合正文和带图片确认、两个 CLI 解析出的路径行、文件配额与清理保护、过期、重启队列和 CLI 暂存恢复。
- 网页 `pnpm typecheck`、`pnpm test`（90 个测试文件、1223 个测试）、`pnpm build`：通过。新增测试覆盖能力菜单、文件选图保留原样、拖放/粘贴分流、独立数量与字节限制、失败重试、到期和换机器重传、纯文件发送/新建、不确定新建请求保持文件 ID、恢复本机源 File、共享排队事件、精确隐藏路径行和文件条目状态。

### 真实 CLI 链路

用当前 checkout 构建，独立 `RA_DEV_DIR`，由 `ios/scripts/dev-env.sh start --no-account` 启动临时数据库和本机中继；`scripts/acceptance-files` 新建临时管理账户、签发测试机器成员，独立状态目录与 tmux socket 起测试 daemon。复用本机已认证的真实 CLI 安装与 CLI 配置，测试的是新建会话；不使用日常 remote-agent 身份或已有会话。Go 客户端通过签名加密 Forward，经 server → relay → daemon → tmux/真实 CLI，反向解密读取会话事件；没有直接调用本地 Send RPC 代替客户端链路。

可复跑命令（目录示例由测试者选择，不使用脚本默认共享目录；启动和 runner 放同一 shell 保住子进程）：

```sh
export RA_DEV_DIR=$(mktemp -d /tmp/ra-files-acceptance.XXXXXX)
ios/scripts/dev-env.sh start --no-account
RA_FILES_LARGE=1 go run ./scripts/acceptance-files
ios/scripts/dev-env.sh stop
```

| 条件 | Claude Code 2.1.300 / Haiku 5.5 | Codex 0.165.0 / gpt-6.1-sol |
|---|---|---|
| 文字＋小 TXT，作为新会话首条消息 | 原文末尾 `@` 路径；已确认；Agent 返回 TXT 标记；事件有 files | 原文末尾纯路径；已确认；Agent 工具读取 TXT 标记；事件有 files |
| 仅 CSV＋ZIP，无用户文字 | 文件顺序和两行 `@` 路径正确；已确认；事件带两文件 | 文件顺序和两行纯路径正确；已确认；事件带两文件 |
| 下一条文字要求读取上一条 CSV / ZIP | 两个标记均读出，证明提交后仍可读取；ZIP 用工具 | 两个标记均读出，证明 sandbox 内工具能读取上传目录 |
| 图片＋PDF＋文字 | 图片占位＋文字＋PDF 的 `@` 行；已确认；事件同时带 image upload ID 与 file ID；读出 PDF 标记 | 图片占位＋文字＋PDF 纯路径行；已确认；两种附件事件正确；读出 PDF 标记 |

两端六组各跑通两次，均有 SUBMITTED 和匹配的 UserMessage.request_id，没有 FAILED / NEEDS_TERMINAL。Codex 实际 TurnContext 为 workspace-write、on-request、user reviewer，没有放宽 sandbox 或额外可写目录。第二轮增加精确 100 MiB 随机二进制文件，经 768 KiB 分块加密上传，完成后本机 SHA-256 与源数据一致，未触发中继单请求或账户累计限额；文件留在 pending，由测试环境最终清理。

第一轮 Claude 的 ZIP/PDF 读取审批由隔离 tmux 终端允许，是调试操作；第二轮脚本自动从事件读取审批并通过加密 ResolveApproval 允许，两端完整重跑通过。文件和消息内容始终从 Go 客户端发出。测试会话逐个 StopSession，上传目录由会话退出逻辑删除；runner 结束停止测试 daemon 和 tmux，最后用 dev-env `stop` 清理临时中继、数据库与状态目录。

### 界面与未覆盖

在本机 Google Chrome 原生窗口里打开当前 React 附件组件的临时预览，检查 375px 与宽屏列、亮暗主题、＋菜单、长文件名中间省略（保留尾部扩展名）、大小、进度、失败重试和移除，以及已发送文件条目；临时页面、Vite 服务和标签页已清理。Chrome 扩展 host 未连接，没有使用内置浏览器。组件检查使用本地夹具；消息端到端由 Go 客户端驱动，未声称通过网页实际选择器连接真实 CLI 发送。

未覆盖：Android / iOS 手写界面及真机、网页刷新后的系统重新选择、真实移动系统拖放/粘贴、真实网络断连续传、长时间自然过期、磁盘实际写满和 1 GiB 用满、跨真实 daemon 重启的端到端排队恢复。对应逻辑以自动测试覆盖；100 MiB 验证为 Go 加密客户端，未测浏览器同时选择六个 100 MiB 文件的内存峰值。后续进度与待实测范围统一见 [plan.md](plan.md)。

### 文件附件复审回归（2026-10-28）

基于 Phase A 复审修正文件正文和持久化。当前文件行以 [session-files.md](session-files.md) 为准：Claude 的路径加双引号和末尾标记，Codex 加固定前缀；有图片而无用户文字时，用两个换行隔开图片占位与文件行。以下为实际新运行的结果，不以旧版三组验收代替边界验证。

独立 `RA_DEV_DIR`、当前 checkout 的本地 server/daemon、临时账户、独立状态与 tmux，继续使用加密 Go 客户端经 server → daemon → 真实 CLI。运行的入口：

```sh
RA_DEV_DIR=/tmp/ra-files-feedback-final ios/scripts/dev-env.sh start --no-account
RA_DEV_DIR=/tmp/ra-files-feedback-final RA_FILES_FEEDBACK_ONLY=1 go run ./scripts/acceptance-files
RA_DEV_DIR=/tmp/ra-files-feedback-final ios/scripts/dev-env.sh stop

RA_DEV_DIR=/tmp/ra-files-feedback-quoted-final ios/scripts/dev-env.sh start --no-account
RA_DEV_DIR=/tmp/ra-files-feedback-quoted-final RA_FILES_AGENT=claude go run ./scripts/acceptance-files
RA_DEV_DIR=/tmp/ra-files-feedback-quoted-final ios/scripts/dev-env.sh stop

RA_DEV_DIR=/tmp/ra-files-feedback-codex-final ios/scripts/dev-env.sh start --no-account
RA_DEV_DIR=/tmp/ra-files-feedback-codex-final RA_FILES_AGENT=codex RA_FILES_LARGE=1 go run ./scripts/acceptance-files
RA_DEV_DIR=/tmp/ra-files-feedback-codex-final ios/scripts/dev-env.sh stop
```

第一个运行覆盖两端 PNG 文件边界和长文字；第二个使用最终引用形式完整重跑 Claude 的原三组、两组 PNG、长文字和特殊文件名；第三个完整重跑 Codex 的原三组、两组 PNG、长文字，并再验 100 MiB 随机文件哈希，全部通过。Claude 2.1.300 / Haiku 5.5，Codex 0.165.0 / gpt-6.1-sol，Codex 仍为 workspace-write/on-request/user reviewer。文件和消息从加密客户端发送；必要的测试夹具工具读取审批由客户端 ResolveApproval 允许。探索旧引用补全行为时曾在隔离终端手动加末尾标记及允许读取，最终完整运行不依赖这些调试动作。

| 场景 | 实际结果 |
|---|---|
| 单 PNG 从「文件」发送，无文字 | 两端都是 images=0/files=1，原文保留文件行，UserMessage 匹配请求并 SUBMITTED |
| 一张图片＋单 PNG 文件，无文字 | 两端都是 images=1/files=1，只有图片产生占位；文件行和占位分行，已确认 |
| 2272 字符、32 行用户文字＋TXT | 两端经原生长粘贴后（未单独截图折叠占位），完整 user.text 与组合正文逐字比对成功，已确认，返回 FILE_LONG_TOKEN_BIRCH_374；用户文字 SHA-256 为 `3bdc947162a55eaafef07dff6a5289fffa38d6f81fa34d4a8270ccc57a35ecea` |
| Claude 无扩展名、非 ASCII 和符号结尾 | `笔记`、`a+`、`x-`、`末尾.中文` 四个 filename 都产生精确的原生 attachment.type=file，并返回四个 NAME_TOKEN；未加引号的失败解析及最终形式见 [Claude 实测](claude-code-notes.md#文件路径引用) |
| Claude 原生单行 `@…/lone.png` | 一次 Enter 后 8 秒无用户提交，留下文件补全；仅作观察，随后停止隔离会话，不把它当成功发送 |

实际正文的动态目录和 ID 替换为占位符，其余字符原样保留（JSON 中 `\n` 是换行，`\"` 是引号）：

```json
"File: <uploads>/<session>/files/<file1>/as-file.png"
"[Image #1] \n\nFile: <uploads>/<session>/files/<file1>/as-file.png"
"File: @\"<uploads>/<session>/files/<file1>/as-file.png\" (file)"
"[Image #2]\n\nFile: @\"<uploads>/<session>/files/<file1>/as-file.png\" (file)"
```

自动回归新增：首次领取归属与失败重用不退回已有附件、批量失败恢复全部旧引用、完成和移动的目录祖先 fsync 及故障注入、完成记录可见但同步失败时保留两份链接并在重试时重新同步、哈希锁外并发与 abort/re-begin 的文件身份复核、组合标记文件名、清理空目录、Held 运行时/重启引用一致、图片与文件行分隔、网页精确隐藏带引号的文件行、文件夹/不可读文件拒绝，以及菜单选择/外部点击/Escape 关闭。

`go test ./...`、网页 `pnpm typecheck`、`pnpm test --maxWorkers=2`、`pnpm build` 通过。网页为 90 个测试文件、1228 个测试；首次默认并发运行的无关 lazy-qr 测试超时，单独复跑及限制并发的全套通过。真实 CLI 的用户正文与传输校验没有放宽。临时环境与会话均清理；未做真机或直接网页选择器的新增端到端验收。持续会话文件不可回收而可能填满配额的已接受限制记在 plan.md。

### 文件附件第二轮复审与 QR 测试稳定性（2026-10-28）

本轮没有改文件正文组合、CLI 注入或提交确认，也没有修改 Android/iOS 手写上传实现，因此按复审要求不重复完整真实 CLI 验收。

- 逆向移动在 mkdir、rename 后同步等阶段失败时，保留会话归属与持久化回退意图；启动恢复、GC 和下一次领取先完成返回 pending，才允许重新受理。测试同时覆盖图片/文件、字节仍在会话目录/已经回到 pending，以及崩溃前尚未清掉的拒绝请求引用。
- GC 遇到完成记录可见但元数据 fsync 曾失败的文件，先重新同步完成记录，仍失败就保留 `.part`，成功才删除原始副本。未完成会话创建的文件已经消失时，release 清掉归属，使记录按未使用期限过期；普通领取与待回退两种状态均验证。
- Complete 丢回复，随后 Status 为 RECEIVING 且全部字节已持久化时，网页以同一 transfer_id 再发 Complete；回归验证只传一次字节，不开启新传输。供原生客户端遵循的规则写在 [session-files.md](session-files.md)。
- 新会话首条文件没有本机副本时，放回输入框产生明确的失败条目，提示重新选择并禁止发送。只补文档和回归，未重设计首条附件缓存；取舍仍在 plan.md 待确认。
- `files_test.go` 的 Protobuf 请求副本改用 proto.Clone；`go vet ./...` 通过。

**QR 超时根因与修正证据**：`lazy-qr.test.tsx` 是既有测试（文件最初加入于 `7e33bc83`），不是本轮文件上传新增。它在组件触发动态加载后，再次 import qrcode-generator 作为完成屏障；这个屏障依赖真实的 Vite 动态模块加载耗时，而不直接等待 UI 所依赖的异步操作。向旧测试的模块工厂注入 6 秒延迟，日志停在 `QR_TEST waiting for dynamic module barrier`，工厂尚未完成，测试在 5018 ms 触发默认 5000 ms 超时；这复现了可导致超时的加载依赖，不把当时机器忙的推测当成已采集的历史调用栈。

修正把 QR 生成提为保留动态 import 的异步操作，视图测试控制其 pending/resolve：未生成配对码前不调用、等待中不显示图片、无关更新不重新生成、完成后显示正确 URL。测试不再用第二次模块 import 等待，不加固定睡眠，不提高超时，不降低默认并发。构建仍把 qrcode-generator 放在动态 chunk。

随后在默认 vitest 配置下连续执行 10 次全套，每次 90 个测试文件、1230 个测试全部通过，合计 12300 次测试；QR 单测耗时为 31.93–147.65 ms。每次仅增加报告器参数：

```sh
pnpm --dir web test --reporter=json --outputFile=/tmp/ra-file-upload-feedback-2-web-runs/run-N.json
```

其中 N 依次为 1 到 10，没有 maxWorkers 或 testTimeout 覆盖。另跑 `pnpm --dir web typecheck`、`pnpm --dir web build`、`go test ./...` 与 `go vet ./...`，全部通过。受控失败日志和各轮 JSON 报告位于临时目录，未把测试日志原文提交到仓库。

### 附件状态转换与草稿失效复审（2026-10-28）

本轮在 `wt/file-upload` 本地临时目录运行自动测试；没有改 CLI 正文、粘贴和确认规则，没有重复真实 CLI 或浏览器界面端到端验收，也没有修改 Android/iOS 的上传实现。状态与恢复约束维护在 [session-files.md](session-files.md#上传记录与字节的状态转换)。

- 修复前，扩展既有退回测试到未启动会话 release：文件 / 图片 × mkdir、rename、意图记录 fsync、pending fsync、session fsync × 启动 / GC，新增 20 个场景全部失败；同一测试的 untake 场景原本通过。修复后两种入口共 40 个场景通过。
- `TestUploadTransitionFaultMatrix` 覆盖 Begin、Put、Complete、take、untake、release、Returning 恢复、正向 reconcile、Abort、过期、会话退出，以及图片取消和 LRU。每个步骤前注入 I/O 失败，或在真实操作完成后 panic 跳过调用方撤回；再用全新 uploads 实例分别执行启动或 GC 恢复，共 560 个场景。断言字节保留、拒绝的附件可重用、删除可重试，以及 rename 前已有持久 owner、清除 owner 前两侧目录均已同步、unlink 原始副本前完成记录已经提交。这是进程中断边界测试，不模拟磁盘断电后的文件系统回滚。
- 另测未启动会话在返回意图、两侧目录同步、清除 owner 失败时保留 Starting 元数据并重试；会话清理不能删除尚未返回的图片或文件；图片完成记录原子替换后 fsync 失败时保留目标与 `.part`，启动 / GC 重同步后再移除 `.part`。
- 网页用两个 Tray：第二个草稿阻塞全局文件上传槽位，分别触发第一个的 A → B → A、重试、过期、恢复、移除；在同一调用栈和 abort 回调里检查 ready 为 false、旧 ID 已清除，释放槽位后只接收新 generation 的完成结果。新增 5 个场景在旧实现全部失败，修复后通过；无本机副本的图片恢复也立即清除历史 ID。
- 网页 `pnpm typecheck`、默认并发的 `pnpm test`（90 文件、1235 测试）、`pnpm build` 通过；`go vet ./...` 通过。`go test ./...` 通过（daemon 包 186.103 秒）。

### 文件哈希重入锁与引用恢复快照复审（2026-10-28）

本轮只做本地 Go 回归，没有改变协议、CLI 输入或运行真实 CLI 验收；状态约束维护在 [session-files.md](session-files.md#上传记录与字节的状态转换)。

- `TestHashReloadRejectsDeletionTombstone` 用 channel 暂停锁外哈希，在 receiving 或另一 Complete 已完成时执行 Abort，分别让 unlink / 目录同步失败并留下持久 Deleting，再恢复哈希；8 个场景验证返回 NotFound、不返回文件 ID、不改写 tombstone，且启动 / GC 能继续删除。
- 审查全部上传锁释放、重新加载和延后使用记录的位置：图片完成始终持锁；引用恢复的启动索引与历史扫描发生在锁外，因此锁内必须重读记录。`TestRestoreRefsReloadsSnapshotBeforeWriting` 覆盖文件 / 图片快照读取之后开始删除、返回或记录已移除的 6 个场景，确认旧快照不能清除意图或重建记录。既有多会话索引测试同步改为检查缺失记录不重建。
- 新增 14 个场景在修复前全部失败，修复后通过；`go test ./...`、`go vet ./...` 均通过。

### 启动重附着附件保护与 Held 快照复审（2026-10-28）

本轮使用本地临时目录、tmux 列表／命令替身和网页 DOM 测试；没有新增真实 CLI 或浏览器操作验收，没有修改 Android/iOS 客户端。设计规则见 [session-files.md](session-files.md)。

- `TestStartupPreservesUploadsUntilSessionLivenessIsRestored` 依照实际启动顺序先 reconcile 再恢复会话，覆盖文件／图片 × tmux 仍存活、已消失、列表失败共 6 个场景，旧代码全部失败。修复后，重附着保留字节和 owner，列表失败不清理，确认退出后 GC 才删除；既有上传目录已消失的退出记录清理回归仍通过。
- 启动顺序审查：reconcile 只补完已持久化的 transfer 意图；未启动会话 release 先核对 tmux；引用恢复只按队列／Exposed 证据清理未暴露图片；退出／孤儿清理和图片原件 LRU 在全部会话恢复之后启动。会话读取期间的图片缓存 trim 只处理可重新生成的 display / preview，不删除上传原件。
- `TestLiveUploadProtectionDoesNotDependOnReadableHistory` 覆盖文件／图片在历史打不开或元数据修正写入失败时的 4 个边界，修复前全部失败。现在先持久化活会话的 Exited 修正再加载历史；持久化失败则启动失败，不能启动 GC。
- 网页在没有 QUEUED 历史的 HELD_BY_CLI LiveSnapshot 上验证 Codex／Claude、纯文件／文字与图片混合，共 4 个回归，旧代码全部缺少文件条目。另一个回归验证已有 QUEUED 原文和来源不被 Held 快照的截断文字覆盖，只有实时模式更新且历史投影不被修改；该回归在仅接收 Held 元数据、尚未保护已有内容的实现中失败。
- `go test ./...`、`go vet ./...`、网页 `pnpm typecheck`、默认并发 `pnpm test`（90 文件、1240 测试）及 `pnpm build` 全部通过。

### 领取与持久受理之间的崩溃恢复（2026-10-28）

本轮使用临时目录、真实文件操作和 tmux 替身验证 daemon 发送／新建会话路径，没有新增真实 CLI 端到端验收，也没有修改客户端。领取、受理及证据不可读时的规则维护在 [session-files.md](session-files.md#上传记录与字节的状态转换)。

- `TestUploadClaimAcceptanceCrashMatrix` 从领取意图、目录创建、rename、两侧目录同步、引用保存延伸到队列提交，覆盖图片／文件、Send／CreateSession、每个边界前后崩溃；CreateSession 还覆盖 tmux 创建、登记 ID、status 设置及初始事件。初始 72 个场景中旧实现有 36 个失败；新增 queue rename 前后目录 fsync 边界、Accepted 标记写入边界后，共 88 个场景在修复后通过。崩溃用 panic 跳过调用方回退，再由全新 uploads 实例与实际会话恢复流程读取持久状态，不模拟真实 CLI 执行。
- 补测队列 rename 后 fsync 失败、目录项回滚到旧队列时，不能提前保存 Accepted；原始 QUEUED 事件缺失、受理标记 fsync 持续失败、之后消息取消时，临时受理见证仍随 queue.json 保留。恢复会继续保留已受理文件，已受理且未暴露的取消图片仍删除。记录暂不可读也不能丢弃见证；该边界在修正前单独复现失败。
- 补测 Accepted 标记、历史 QUEUED / 用户消息、Held 元数据各自可以保留已受理文件；另一个附件使用过的同名 request ID 不算本次受理，队列不可读时保留未知归属。确认成功的标记不在后续阶段更新中反复写入，临时见证会在后续队列保存中移除。
- 既有重附着保护夹具补上真实队列持久化与受理确认，避免把未受理领取当作已受理消息；取消图片夹具补上受理历史，并确认记录被删除而非退回草稿。
- `go test ./...`、`go vet ./...` 全部通过。

### 哈希与传输重建的身份隔离（2026-10-28）

本轮使用临时上传目录和 channel 排定并发顺序；不依赖文件系统碰巧回收 inode，没有新增真实 CLI 验收。代次与描述符约束维护在 [session-files.md](session-files.md#上传记录与字节的状态转换)。

- `TestFileHashCannotCompleteAnotherBeginGeneration` 在原哈希已算完但尚未重新加锁时 Abort 并复用同一 transfer_id。一个场景用保留的硬链接让新 `.part` 确定性拥有相同 inode、相同名字／长度／哈希参数，却写入不同字节；另一个场景让新一轮先完成。旧实现两种情况均返回成功的文件 ID；修复后旧 Complete 均返回 Aborted，不改变新一轮状态或字节，尚未完成的新一轮仍须通过自己的哈希校验。
- `TestRepeatedBeginKeepsActiveHashAndDescriptorThroughCompletion` 确认幂等 Begin 不改变活跃传输代次，哈希描述符在完成记录提交时仍打开，方法返回后关闭；该场景在修复前因描述符提前关闭而失败。
- 新增 3 个场景修复前全部失败，修复后通过；既有锁外哈希 Abort／重建、Deleting tombstone 回归通过。`go test ./...`、`go vet ./...` 全部通过。

### 文件能力刷新后的重发拦截与空托盘提示（2026-10-28）

本轮使用网页 DOM 测试和 SyntheticRemote 的真实签名／封装路径配合传输替身，没有新增浏览器操作或真实 CLI 端到端验收。各端能力检查规则维护在 [session-files.md](session-files.md#传输与信任边界)。

- 新增的初始 7 个场景在旧实现全部失败：Send／CreateSession 能力关闭、普通失败／未知结果重试与失败消息重发、已授权新建请求重试、恢复到输入框、空新会话托盘的纯文件夹 drop。修复后全部通过。
- 转发测试检查实际传输调用次数，确认当前 file_upload 不是 true 时不发送 file_ids，也不把负载改成纯文字；已授权请求按首次负载检查，调用方不能删附件来绕过。额外覆盖封装期间刷新能力、自动网络重试前刷新能力，以及文件能力关闭时纯文字／图片请求仍可转发。未知结果保留原请求身份和附件，不能因本地拒绝改称未执行。
- 恢复拒绝发生在追加草稿、移除失败记录或重新上传之前；直接 Tray 文件恢复也同步拒绝并显示更新提示。纯文件夹 drop 在空新会话托盘显示原有 ZIP 提示，不创建附件条目；空 note 不增加托盘容器。
- 网页 `pnpm typecheck`、默认并发 `pnpm test`（90 文件、1252 测试）、`pnpm build` 及 `go test ./...` 全部通过。
## 文件附件：Android Phase B（2026-10-28）

范围为 Android 手写客户端。基于 Phase A 的 `4f9149fc`，产品版本仍为 0.46.3，协议 11；没有发布、推送、部署，没有操作日常 daemon、日常账户或真手机。原生保留文件源 URI 和加密元数据的取舍见 [android-client.md](android-client.md#文件附件)。

### 自动检查

JDK 17、Android SDK 36；从 `android/` 执行，使用独立 `.fileuploadcheck` 包，推送关闭：

```sh
./gradlew --no-daemon --no-configuration-cache --max-workers=1 \
  :core:test :terminal:testReleaseUnitTest :app:testDebugUnitTest \
  :app:assembleDebug -PdevBuild=true -PappIdSuffix=.fileuploadcheck
./gradlew --no-daemon --no-configuration-cache --max-workers=1 \
  :app:assembleDebugAndroidTest -PdevBuild=true -PappIdSuffix=.fileuploadcheck
```

- core 419、app 354、terminal 7 个单元测试全部通过。文件测试覆盖 capability、电脑声明的限制、空文件、图片与文件独立计数、保留扩展名和 Unicode 的中间省略、只隐藏事件证明的完整引用行、元数据草稿与待确认消息恢复、到期/换机器/放回重传、保存期间过期阻止发送、不确定结果保留原始文件 ID，以及分块结果未知后的重试。
- 100 MiB 的生成式 InputStream 测试通过：源只打开两次（增量哈希、顺序上传），读取缓冲有界，接收端核对完整 SHA-256；测试没有创建整份 100 MiB 字节数组。普通文件状态恢复只写入小型 `.file` 元数据，不出现图片 `.img` 副本。
- 最新 Phase A 的 `781fa9b1` 修改了 CLI 引用格式；完成前复核 `wt/file-upload` 的设计和网页 helper（含 `143ccf1b` 删除废弃形式），Android 跟随其带引号的 Claude `File: @"…" (file)` 规则。更新后单独重跑 `:core:test --tests io.github.lewin671.remoteagent.core.FilesTest`（7 个）以及完整 app 单元测试和 APK 构建，通过。没有把 Phase A 的 Go/web 改动带入 Android 分支。
- `:app:lintVitalRelease` 通过。
- `FilesLayoutTest` 在 API 36 模拟器运行 3 个测试，通过：320 dp、200% 字号、亮暗主题下的长文件名、上传/失败条目、移除按钮至少 44 dp、附件菜单，以及无文件能力时直接选图。初次检查发现移除按钮可见宽度为 40 dp，显式设为 44 dp 后复验通过。
- 资源并发较高时，两次完整运行分别出现已有 RemoteTest 的重连等待超时和本地测试 server 启动超时；暂停模拟器、串行 Gradle 后，419 个 core 测试全部通过。失败夹具遗留的本地 server 已停止。

### 模拟器 → 真实 Codex

使用 `Medium_Phone_API_36.0`，真实 Codex 0.165.0 / GPT-6.1-Sol。当前 checkout 构建 server 和 daemon，独立 `RA_DEV_DIR`、临时账户/数据库/状态目录/tmux socket；端口由 dev-env 自动分配，使用对应的 `adb reverse`。通过 Android 界面创建管理账户、展示配对码并批准测试电脑；电脑用 `dev-env.sh join` 加入。项目中的空白会话由隔离 CLI 创建，仅用于让项目出现在 App 列表；测试文件由 adb 写入模拟器的独立临时目录。这些属于测试准备，不算客户端发送操作。

下面的选择、输入与提交均通过模拟器真实界面的 adb 输入事件完成，没有用调试 API 替代上传或 Send/CreateSession：

| 操作 | 结果 |
|---|---|
| 项目的新建会话输入框，＋ → 文件 → 系统文档选择器选 `note.txt`，附带文字后点开始 | 新会话和共享等待条目显示 17 B 文件条目；Codex 读取文件并返回 `ANDROID_TXT_7J4P`；已发送消息保留文字和条目，隐藏注入的路径行 |
| 会话输入框，＋ → 文件，在系统选择器多选 `bundle.zip` / `data.csv`，不输入文字 | 两文件分别显示 135 B / 31 B；请求经 server → daemon → 原生 tmux Codex；Agent 使用工具读取 CSV 和 ZIP 内文件，返回 `ANDROID_CSV_9K2M`、`ANDROID_ZIP_5R8N`；历史只显示两条文件条目，顺序和选择器返回顺序相同 |
| 发送 CSV/ZIP 前强制结束 App，再打开原会话 | 草稿恢复 URI、文件名和大小，无需重选，重新上传后可发送；确认电脑上三个会话文件的 SHA-256 均与测试源一致 |
| 再选 TXT，删除模拟器上的源文件，强制结束并重开 App | 恢复条目显示「上传失败」「读不到源文件，请移除后重新选择」，保留重试/移除入口，发送禁用；从界面移除后草稿清空 |

进程强制结束和删除源文件是故障注入；电脑侧的目录/hash 核对和 tmux 捕获是调试观察。没有用它们注入测试消息、伪造 CLI 回复或代替 Android 发送。会话采用项目继承的完全放行模式，未覆盖询问模式的读取审批。

界面测试与端到端结束后，卸载独立测试 App/测试包，删除模拟器测试文件和 adb reverse，停止模拟器；dev-env stop 清理临时 daemon、server、tmux、数据库和账户资料。

### 未覆盖

端到端使用 Android 分支继承的 Phase A daemon，尚未整合 Phase A 后续提交的引用与持久性修复；新版带引号引用的隐藏用纯函数测试覆盖，整合后仍需联合复跑。未测 Claude Code、图片按文件发送的真实 CLI、图片与文件混发、云文档提供器、真手机、六个 100 MiB 文件的设备内存峰值、真实网络断连、自然过期、跨 daemon 重启和两台真实机器切换。对应逻辑的单元测试不能替代这些流程；待验证范围见 [plan.md](plan.md#待确认)。

### Android 文件附件复审第一轮（2026-10-28）

按评审先 rebase 到本地 `wt/file-upload`，收尾时再次 rebase，最终基线为 `72bfe67a`。需要解决的冲突只有验收/计划文档冲突，保留双方记录；没有手动合并代码冲突，没有修改 Go、网页或 proto。以下是 Android 修正后的新增验证，首条消息本机来源的已知限制继续按 [session-files.md](session-files.md#历史事件与网页) 保留。

自动检查使用前述 JDK 17、独立 `.fileuploadcheck` 包和串行 Gradle。最终 rebase 后执行（另跑 `go test ./internal/daemon` 核对新增的 Go 回退修复）：

```sh
./gradlew --no-daemon --no-configuration-cache --max-workers=1 \
  :core:test --rerun :terminal:testReleaseUnitTest :app:testDebugUnitTest \
  :app:assembleDebug :app:assembleDebugAndroidTest :app:lintVitalRelease \
  -PdevBuild=true -PappIdSuffix=.fileuploadcheck
```

通过：core 419、app 360、terminal 7 个单元测试；两个 APK 构建与 Release lint。`FilesLayoutTest` 再运行 4 个测试通过，包括原有亮/暗、200% 字号、44 dp 移除按钮和能力菜单，以及文件消息没有空正文节点。回归测试核对：

- 大小提示为 0、偏小或偏大时，采用哈希实际读取大小；哈希与上传两次读取内容不同才报来源变化。100 MiB 流式读取仍通过。
- 已收满而尚未完成时重复 Complete；保存并恢复原 transfer ID、file ID、机器、大小和到期时间；有效完成结果可直接复用。
- 换目标时旧传输收到 Abort；故意延迟且忽略取消的旧完成不能覆盖新机器结果；移除也中止传输。图片复用同一 generation / Abort 路径。
- AlreadyExists、daemon 哈希失败会先中止，再以新 ID 自动重试一次；网络 IO 与来源读取错误使用不同中文文案；文件在等待和哈希时保持准备状态，跨草稿同时上传串行化。
- URI 仍有内存或持久记录引用时不回收；无引用时允许回收；记录读不出时保留权限。取不到持久权限时的选择提示已接入，未用真实云提供器复现。

端到端仍用 `Medium_Phone_API_36.0`，独立临时账户、数据库、状态目录、自动端口和 tmux socket。Android 界面创建账户并批准配对；隔离 CLI 只建立空白项目入口。先在 `143ccf1b` 验证一轮；更新到 `82a75cd8` 后，从该 checkout 重建并重启隔离 server/daemon，沿用这套临时状态，在新的真实 Claude Code 2.1.300 / Opus 5.5 会话重跑下表。收尾纳入 `72bfe67a` 的 Go 拒绝回退修复后，重跑 Android 检查与 daemon 回归；没有在该最后提交上再次驱动界面，Android 代码与文件行规则未变：

| 模拟器界面操作 | 观察结果 |
|---|---|
| 项目新建会话里输入文字，＋ › 文件，经系统文档选择器选 `note.txt` 后点开始 | 22 B 文件条目；Claude 返回 `ANDROID_CLAUDE_TXT_41`；首次文件行采用带双引号的现行格式，聊天隐藏引用行 |
| 在会话中经同一真实选择器多选 ZIP / CSV，无文字 | 140 B / 36 B 文件条目，历史没有空气泡；Claude 返回 `ANDROID_CLAUDE_ZIP_63`、`ANDROID_CLAUDE_CSV_52` |
| 发送 CSV/ZIP 前强制结束 App，再打开原会话 | 两个条目立即复用完成结果；电脑的两个 pending file ID 前后完全相同，没有额外上传文件；之后从界面发送成功 |
| 用系统 `dumpsys activity permissions` 检查独立测试 App 的持久读权限 | 草稿中为 2 个；重启后仍为 2 个；消息确认且不再有草稿/待确认引用后为 0 个 |

最终新会话中三个落盘文件的 SHA-256 分别与测试源相同。文件选择、文字输入、开始和发送均是 adb 输入事件驱动的实际界面操作；首次 Claude 目录信任提示用 App 原生终端的方向键与回车确认。强制结束 App 是故障注入；临时文件准备、空白项目入口、电脑 hash 与 ID 核对、权限 dump 属于调试准备/观察，没有替代 Android 发上传或消息指令，也没有伪造 Agent 回复。使用项目继承的完全放行模式。

结束后卸载独立 App/测试包，删除模拟器测试文件和 adb reverse，停止模拟器，用 dev-env stop 清理临时账户、server/daemon、tmux 和数据库。未新增真机、云提供器、传输中杀进程/断网、自然到期、两台真实机器切换、大文件设备内存峰值、图片文件混发和读取审批模式验收；接入点与故障状态由自动测试覆盖，不能代替这些实际流程。

### Android 文件附件复审第二轮（2026-10-28）

基线仍为 `72bfe67a`。收尾检查 `wt/file-upload` 尚未出现更新且干净的提交；耐久性工作区仍有未提交改动，本轮没有提前合入或继续等待。没有推送、发布或更新日常 daemon。

新增回归核对：

- 100 MiB 文件条目从磁盘恢复后，目标机器尚未解析（null）和仍为原机器都不 Abort、不清除 transfer/file ID、到期时间或 generation；切换到另一台非空机器才中止旧传输。
- 一个分块连续失败三次后成功，Complete 仍可独立失败三次并成功，不共用已耗尽的重试计数；图片上传使用同一重置规则。
- URI 清理合并保存批次，在请求安静后执行一次；长保存突发不会定时反复扫描。扫描期间又有请求时只补一次，单次失败不杀死清理任务。目录读取、解密及系统权限调用不在 PendingStore 锁内；记录版本变化时不应用旧扫描结果。
- 从持久待确认记录恢复的附件在提供移除/放回入口前重新绑定原机器的 Abort；放回时中止原 transfer ID，随后换新 ID。此前未发布分支的 `.file` 格式差异及重新选择要求已写进修复提交说明，没有加入迁移分支。

JDK 17、SDK 36，沿用独立 `.fileuploadcheck` 包，执行：

```sh
./gradlew --no-daemon --no-configuration-cache --max-workers=1 \
  :core:test :terminal:testReleaseUnitTest :app:testDebugUnitTest \
  :app:assembleDebug :app:assembleDebugAndroidTest :app:lintVitalRelease \
  -PdevBuild=true -PappIdSuffix=.fileuploadcheck
```

结果：core 420、app 365、terminal 7 个单元测试全部通过；Debug APK、测试 APK 与 Release lint 通过。最后的清理调度调用调整后，完整 app 单元测试、两个 APK 与 Release lint 再次通过。`Medium_Phone_API_36.0` 上运行 `FilesLayoutTest` 的 4 个界面测试通过（亮/暗、200% 字号、44 dp 移除按钮、能力菜单、纯文件历史无空气泡）。测试后卸载独立 App/测试包并停止模拟器。本轮没有新增真实 CLI 或真机验收，相关证据仍以上一轮所列版本和边界为准。

### Android 同步失效与耐久性基线整合（2026-10-28）

先 rebase 到 `76c3c14f`，其后纳入新的干净本地基线，最终为 `5a558746`。每次只遇到验收文档冲突，保留双方记录；没有代码冲突或手工合并代码。复读该基线的 [客户端规则](session-files.md#历史事件与网页)，Android 的对应处理见 [设计](android-client.md#文件附件)。未推送、发布或操作日常 daemon。

新增 11 个 app 回归场景核对：

- 图片和文件在旧 job 的取消回调、Abort 回调执行前，generation、准备状态、旧 ID、公开机器和到期值已同步失效；旧回调不能恢复它们。全局文件槽位阻塞时的 A → B → A、重试和过期同样不能提前发送。
- 放回条目先以失效状态加入已有草稿，再运行 Abort；缺本机来源的图片/文件立即失败，只有历史引用的恢复不能退化为只发文字，失败条目重启后仍保留。
- 磁盘恢复的完成记录不直接启用发送。目标为 null 不 Abort；原机器解析后验证本机来源，再用同一 transfer ID Begin 确认。模拟已完成结果时读取一次来源做哈希、Put 次数为 0，仍可复用原完成 ID。
- 发送后清空使迟到结果无效，已发送或未知请求的首次附件快照不变、不会被 Abort。新建请求的持有标记相互独立，后续请求被明确拒绝不会解除更早未知请求的保护。
- 原图切换时缓存先过时；URI 缺失时强制重试不能上传旧模式字节，重启也不能把旧缓存当成当前模式。`.upload` 加入显式过时位，较早未发布分支的草稿/待确认存储需要清理并重新选择，提交说明已注明，没有迁移分支。

新基线还要求无 QUEUED 历史的 HELD_BY_CLI 快照可恢复附件。新增 3 个 core 测试覆盖纯文件 HELD 的条目/来源/模式、完整 QUEUED 正文与来源不被截断预览覆盖但模式可变，以及后续状态事件保留文件、图片 ID 和缺失元数据。

最终基线执行：

```sh
./gradlew --no-daemon --no-configuration-cache --max-workers=1 \
  :core:test --rerun :terminal:testReleaseUnitTest :app:testDebugUnitTest \
  :app:assembleDebug :app:assembleDebugAndroidTest :app:lintVitalRelease \
  -PdevBuild=true -PappIdSuffix=.fileuploadcheck
```

通过：core 423、app 376、terminal 7 个单元测试，共 806 个；Debug/测试 APK 和 Release lint。API 36 模拟器重跑 `FilesLayoutTest` 的 4 个测试通过，覆盖亮暗主题、200% 字号、44 dp 移除、能力菜单及纯文件历史无空气泡。结束后卸载独立测试包并停止模拟器。本轮没有重跑真实 CLI 或真机链路，既有实测保留其原基线与覆盖边界；首条消息的本机来源缓存限制没有扩大为完整恢复保证。

### Android 文件能力逐请求检查（2026-10-28）

rebase 到本地 `wt/file-upload` 的 `f23f0801`，只遇到 `acceptance-notes.md` 的文档冲突并保留双方记录，无代码冲突。复读 `session-files.md` 全文及相对前一基线的变化：新客户端要求是逐请求能力检查；领取与受理证据、锁外哈希的传输代次检查属于 daemon，本轮没有修改 Go、网页或协议。

新增 4 个 core 回归使用隔离真实中继与签名 fake daemon，覆盖 Send / Create 在能力为 false、缺字段或机器信息缺失时拒绝整条操作，图片/文字仍可发送；签名期间能力消失；未知结果在降级期间不发送、不解除 frozen，恢复能力后沿用原请求 ID、截止时间和附件；自动网络重试前重新检查能力并保留未知状态。修复前运行这 4 个测试全部失败，加入检查后通过。测试在受控的机器状态发布点注入能力变化，属于故障注入，不是实际安装旧 daemon 的端到端验收。

新增 7 个 app 回归覆盖：存盘前及存盘期间失去能力不移走草稿；失败/未知 Outbox 的重试；本机条目与纯历史引用放回前拒绝且保留文字、旧记录及传输；能力恢复后的纯历史引用保留失败条目阻止部分发送；进程重启保留外层请求身份与首次文件 ID；明确失败可以更新外层指令身份和截止时间，但未知请求不能更新。临时移除两个放回检查后，对应两个测试均以断言失败，恢复检查后通过。旧的「文件在存盘期间到期」测试显式启用文件能力，仍验证到期路径。

待确认记录新增一个加密 `intent` 对象，保存外层指令 ID、截止时间和目标机器；明确拒绝后重试只先更新此对象，再发送，不重写附件正文。升级要求：较早构建的待确认消息缓存需清理重建，附件重新选择；没有迁移或兼容读取。用户应先核对旧未知请求是否已执行，再决定重新发送。

最终代码在 JDK 17、SDK 36 上运行：

```sh
./gradlew --no-daemon --no-configuration-cache --max-workers=1 \
  :core:test --rerun :terminal:testReleaseUnitTest :app:testDebugUnitTest \
  :app:assembleDebug :app:assembleDebugAndroidTest :app:lintVitalRelease \
  -PdevBuild=true -PappIdSuffix=.fileuploadcheck
```

通过：core 427、app 383、terminal 7 个单元测试，共 817 个，无失败或跳过；Debug APK、测试 APK 及发布流水线使用的 Release lint 全部通过。`Medium_Phone_API_36.0` 模拟器的 `FilesLayoutTest` 4 个界面测试全部通过（亮/暗、200% 字号、44 dp 控件、能力菜单、纯文件历史）。结束后卸载两个独立 `.fileuploadcheck` 测试包并停止模拟器。本轮没有重跑真实 CLI 或真机链路，旧实测仍按各自记录的基线与边界理解。未推送、发布、部署或操作日常账户、daemon、真机。

## 文件附件（iOS，Phase B，2026-10-28）

环境：当前 iOS 任务 checkout，基于 Phase A `4f9149fc`，协议 11，尚未发布；Xcode 27.0（27A266a），复用已有 iPhone 18 Pro / iOS 27.0 模拟器。独立 `RA_DEV_DIR` 经 `ios/scripts/dev-env.sh start --no-account` 构建并启动本地 server；iOS 使用独立测试命名空间创建临时管理账户，核对四图案后配对测试电脑，daemon 使用独立状态目录和 tmux socket。复用已安装的 Claude Code 2.1.300 / Haiku 5.5 medium，新建专用 CLI 会话，不连接线上服务、日常 remote-agent 身份或已有会话。

自动检查：

| 命令 | 结果 |
|---|---|
| `swift test --package-path ios/RemoteAgentCore` | RACore 565 项、Markdown 17 项通过 |
| `cd ios && buf generate` | 通过，生成代码没有差异 |
| `xcodebuild -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent -destination 'platform=iOS Simulator,name=iPhone 18 Pro' -parallel-testing-enabled NO build test` | 构建及 358 项 App 测试通过 |
| `git diff --check` | 通过 |

新增测试覆盖文件 capability 和机器声明的数量/大小上限、100 MiB 边界（稀疏文件，不整份读入）、名称中间省略与扩展名、精确引用行隐藏、流式哈希与分块、响应丢失后的续传、空文件、源文件删除、书签草稿恢复、文件与图片分别计数、换机器及到期后更换传输、未知发送/新建请求保留首次文件 ID、共享队列文件投影，以及机器撤回文件能力时取消已有自动重传任务。文件草稿只写书签元数据，没有 `.img` 正文副本。

真实链路：文档 URL 由 DEBUG 的 `-fileAdd` / `files.add` 交给与系统选择结果共用的导入函数；文字和发送分别用 `session.draft` / `session.send`，新建用 `project.start` 触发。全部上传和发送经过 iOS 的签名加密命令 → server → relay → daemon → tmux / 真实 Claude Code，反向事件回到 iOS。没有用本地 Send RPC 代替客户端发送，也没有把示例事件当作链路结果。首个专用会话由本地 CLI 创建，目录信任提示通过测试 tmux 按键处理；新建首条文件消息则由 iOS 发起。

| 场景 | 结果 |
|---|---|
| 会话内文字＋TXT | CLI 收到原样 TXT，返回文件中的验证标记；iOS 已发送消息显示名称、大小条目，正文不显示注入路径 |
| 同会话纯文件 CSV＋ZIP | 无用户文字发送；CLI 读到 CSV 的两行数据和合计 18，解压 ZIP 后返回内部验证标记；iOS 显示两个文件条目及回复 |
| 新建会话文字＋TXT | 项目草稿在 App 重启后从加密书签记录恢复并重新上传；iOS 发起新建，CLI 首轮读到 TXT 并返回标记；跳转后的历史显示文件条目 |

草稿和已发送文件条目在模拟器亮色界面上查看过。没有通过计算机控制工具直接点按系统文档选择器（该工具无法连接 Simulator），因此这次不是手指操作验收；真实 iCloud / 第三方文件提供者的授权跨重启、真机、VoiceOver、暗色/大字号人工检查、六个 100 MiB 文件的内存峰值、混合图片＋文件及断网/daemon 重启恢复未实测。源丢失、重传与未知结果规则由自动测试覆盖。

结束前无需 fetch，读取 Phase A 工作树的最新 15 条提交、`session-files.md` 和网页 `withoutFileLines`，同步到 `55d1e45f` 下的精确引用行规则（包括 Claude 的带引号 `File: @"…" (file)`）；新格式由 iOS 单元测试覆盖。本轮运行的 daemon 来自上述初始基线，完整客户端链路的引用仍是该基线的格式，最新 daemon 格式待整合后联合验收。本任务没有修改 Go、网页或协议生成代码，没有发现需要新增协议字段的问题。

测试结束已退出临时 iOS 账户，清理独立环境并关闭该模拟器；没有升级日常 daemon、安装真机 App、推送或发布。

### iOS 文件附件复审回归（2026-10-28）

先 rebase 到本地 Phase A，收尾时再次检查并 rebase 到 `82a75cd8`；冲突仅涉及验收/计划文档，保留了双方记录。客户端文件引用遵循该基线的带引号 Claude 形式和 Codex 固定前缀，删除了未加引号且带 `(file)` 的旧形式识别。

上传记录现在随加密 `.file` 草稿保存每台机器的 transfer ID、完成文件 ID 和期限。Begin 预留空间之前先持久化记录；重启、部分续传和切回机器复用同一预留。移除草稿或未发送消息调用 Abort；源内容变化导致 already_exists 时先 Abort 再建立新传输。文件提供者读取通过 NSFileCoordinator 协调，过时书签刷新后持久化；全进程仅一个文件执行哈希/上传，取消会传给后台读取任务，每块读取使用 autoreleasepool。没有本机副本的远端条目只留在当前内存中，明确要求重选，不尝试上传或保存空书签。文字单独放回输入框不等待附件恢复。

自动检查：`swift test --package-path ios/RemoteAgentCore` 的 RACore 573 项与 Markdown 17 项通过；iPhone 18 Pro 上 `xcodebuild ... build test` 的 358 项 App 测试及构建通过。新增回归覆盖原预留落盘后才 Begin、重启复用已完成/部分传输、切回机器不新增预留、already_exists 中止旧预留后重传、移除时中止全部机器的未使用副本、全局串行、取消工作线程、刷新书签并恢复、空书签不上传/不写盘、文件夹及选择后大小变化的专用文案，以及 buildChat 层的精确引用行隐藏。Complete 丢回复后或直接返回 RECEIVING 且全部字节已齐时，都以同一传输再发 Complete，不重传字节；两种情况各有测试。

真实链路仍用独立 dev-env、临时 iOS 管理账户和隔离 daemon/tmux，复用已有 iPhone 18 Pro / iOS 27.0，不连接日常账户或 daemon。文档 URL 与发送由 DEBUG 入口触发，经过 iOS → server → relay → daemon → Claude Code 2.1.300 / Haiku 5.5，再把事件同步回 iOS：

- 在第一次 rebase 的 daemon 上，文字＋TXT 返回正确标记；纯 CSV＋ZIP 返回 CSV 合计 18 与 ZIP 内标记。已发送文件显示条目，精确引用行隐藏。
- 同一环境先上传两个未发送文件，终止并重开 App 后，原传输 ID 保持不变；移除一个文件后，电脑上的对应预留记录和 pending 文件实际删除，另一个文件继续使用原 ID。
- 再次 rebase 到 `82a75cd8` 后，从该 checkout 重建 server/daemon，建立新的临时账户与会话，重新验证文字＋TXT 的真实链路和带引号文件引用。

上述重启和移除由调试入口驱动，预留复用与 Abort 结果同时检查了隔离 daemon 的实际落盘记录；不是仅看客户端状态。本轮尚未直接点按系统选择器；后续已用 XCUITest 补验「＋ › 文件」和「＋ › 图片」，见[原生选择器实测](#ios-原生选择器实测2026-10-28)。不能把本轮 DEBUG 文件导入当作真实系统选择器操作。真实 iCloud/第三方提供者的下载与授权、真机、六个 100 MiB 文件的峰值内存仍未实测。书签更新、大小变化、取消和串行规则由自动测试验证。

两轮临时账户均已退出并清理缓存，独立 server/daemon、数据库、tmux 和文件夹已清理，复用的模拟器已关闭。没有推送、发布、升级日常 daemon 或操作真实手机。

### iOS 原生选择器实测（2026-10-28）

对应文件附件复审第 12 项。基于本地 Phase A `72bfe67a`，从当前 checkout 构建隔离 server、daemon 和 iOS Debug App，使用独立 dev-env、临时 iOS 管理账户、独立数据库/状态目录/tmux；复用已有 iPhone 18 Pro / iOS 27.0。真实 CLI 为 Claude Code 2.1.300 / Haiku 5.5 low。账户创建和配对由已有 DEBUG 入口准备，专用会话及预先的读取说明由隔离本地 CLI 创建；文件选择和发送由 XCUITest 真正点按 UI，没有用 `fileAdd`、`files.add` 或 `session.send` 绕过选择器和发送按钮。

XCUITest 工程和交互驱动全部在临时目录运行，没有向仓库添加 UI test target。为让合成源文件出现在 Files 中，仅在临时构建的 App Info.plist 打开文件共享和就地打开，重新签名并安装该调试构建；在其 Documents 中种入 `picker-only-20261028.txt`（113 B）。未修改仓库的 Info.plist 或日常账户；最终全量检查使用恢复正常配置的构建。

实际操作与结果：

1. 点输入框的「＋」，菜单同时显示「图片 / 文件」。点「文件」后出现真正的系统文档选择器。
2. 在 Browse → On My iPhone → RA dev 中点选合成 TXT，再点系统 Open。选择器关闭，输入框显示文件名、113 B 和移除按钮；上传完成后发送按钮启用。
3. 输入框保持空白，点可见的发送按钮。iOS 经加密 server → relay → daemon → tmux，把纯文件引用交给真实 Claude Code；CLI 原文只有带引号的 `File: @"…" (file)` 行，返回文件内正确验证标记。电脑收到文件与源文件的 SHA-256 相同，上传记录的 format 为 UNSPECIFIED、有 file ID、没有 image ID。
4. iOS 历史只显示一个文件条目（名称和 113 B）与 Agent 回复，没有暴露注入引用行；发送后输入框清空。探索驱动定位时，实际点移除后重新选择过一次，旧预留被 Abort，最终只剩一个已受理文件记录。
5. 再点「＋ → 图片」，真正的 Photos 选择器加载出 Photos / Collections、最多 6 张提示及系统示例照片网格；未选照片，点 Cancel 后回到聊天，文件历史和回复仍完整。文件导入、相册选择和同一托盘的菜单顺序使用均正常，未见展示冲突。

临时 XCUITest 驱动运行通过；关键结果另由 UI 辅助功能树/截图、真实 CLI 和电脑落盘内容复核。随后核对并 rebase 到最新本地 `wt/file-upload`，重跑 RACore 573 项、Markdown 17 项、App 358 项测试及 App 构建，均通过。

本次只验证模拟器内 On My iPhone 的本地源文件和图片选择器打开/取消；没有选择或发送相册图片，未新增照片或修改图库。最低支持的 iOS 17、真机、iCloud/第三方提供者、VoiceOver、混合附件和大文件峰值内存仍未实测。临时账户、种入文件、UI runner、独立环境及模拟器均在结束时清理；未推送或发布。


### iOS 同步失效与请求交接回归（2026-10-28）

先 rebase 到 `76c3c14f`，收尾检查发现基线再次前进，随后 rebase 到 `7a962879`。两次冲突均只在验收文档，保留双方记录，没有代码冲突。重新核对 [session-files.md](session-files.md) 的全部客户端规则，图片与文件共用同步失效和 generation 检查；本节的新规则取代前述「切回机器复用预留」的旧验收行为，同一目标重启续传仍保留。

`swift test --package-path ios/RemoteAgentCore` 全量 RACore 578 项、Markdown 17 项通过；已有 iPhone 18 Pro / iOS 27.0 上 `xcodebuild ... build test` 全量 App 361 项及构建通过。新增回归直接断言：

- 就绪附件重试时，在持久化或 Abort 之前已清除 ID、完成机器、期限和发送资格；没有当前目标的重试也退休旧预留，重连后使用新 ID。
- A → B → A 的旧 Abort 被暂停时，新 A 使用独立 ID；释放迟到 Abort 后，新完成文件仍存在。App 离线切换同样立即失效。
- 发送交接后故意保留未取消的旧 Complete，下一代阻塞在持久化时释放旧结果，旧 generation 不能回写 ready 或 ID。
- 移除后的任务取消回调直接观察草稿为空、旧 ID 已清除。恢复草稿不把持久化的历史 ID 发布为可发送状态。
- 未知发送记录重启恢复后保护首次附件引用；每个 request ID 的保护独立，拒绝另一个请求不会解除未知请求的保护。新建会话在 start 返回、下一次 UI 操作之前已保护原始请求快照；已知拒绝可以释放其保护。

本轮没有新增仓库内 XCUITest target；原生文件/照片选择器未改，未重复点选，直接 UI 验收仍见上一节。

真实链路使用从上述新基线 checkout 重建的独立 dev-env、临时 iOS 管理账户、隔离 daemon 状态目录和 tmux，复用已有 iPhone 18 Pro / iOS 27.0，CLI 为 Claude Code 2.1.300 / Haiku 5.5 low。通过 DEBUG `-fileAdd` 导入合成 100 B TXT，再以 `session.send` 发送无文字消息；实际经过 iOS 签名加密命令 → server → relay → daemon → 原生 CLI。CLI 收到带引号的文件引用并返回文件内验证标记，电脑收到文件与源文件 SHA-256 一致；iOS 历史显示单个文件条目和正确回复、隐藏注入路径，输入框清空。这是调试触发的真实链路回归，不是本轮系统选择器操作。

临时账户已退出，确认待发目录为空；独立 server/daemon、数据库、tmux、合成源文件和测试命名空间缓存均已清理，模拟器已关闭。没有推送或发布。


### iOS Held 快照补充回归（2026-10-28）

最后检查基线发现 `wt/file-upload` 又前进至 `5a558746`，再次 rebase；冲突仍仅在验收文档，保留双方记录。新增客户端规则要求 HELD_BY_CLI 无 QUEUED 历史时也恢复文件、图片、正文、来源与发送模式。

补充 5 个场景：Codex / Claude × 纯文件 / 文字加图片与文件的 Held-only 快照，以及已有 QUEUED 原文、来源遇到截断 Held 快照再收到纯阶段更新。修复前两项测试共记录 21 个断言失败；修复后从快照补齐缺失的 accepted 元数据，保留原历史正文和来源，更新实时模式与阶段，纯阶段更新不清除附件。历史投影不被修改。

在 `5a558746` 基线上最终复跑：RACore 580 项（89 suites）、Markdown 17 项、App 361 项和 iOS 构建全部通过；`git diff --check` 通过。上传实现未再变化，没有重复真实 CLI 或系统选择器验收；上节真实链路明确基于 `7a962879`。独立环境仍已清理，无推送或发布。


### iOS 文件能力刷新后的发送与恢复拦截（2026-10-28）

rebase 到 `wt/file-upload` 的 `f23f0801`；冲突仅在验收文档，保留双方记录，没有代码冲突。重新核对 [session-files.md](session-files.md) 的新增规则：本轮新增的客户端约束是每条文件请求、异步授权／签名之后和每次网络重试前检查当前能力；其余新增内容为 daemon 的领取／受理及传输代次规则，iOS 的 Held 快照、同步失效和 Complete 重试规则继续由既有回归覆盖。

先在旧实现运行新增 Core / App 回归，复现能力为 false 或缺失时仍准备 Send／CreateSession、已准备或未知结果请求仍转发、签名期间刷新能力漏过、网络超时后仍发出第二次转发、放回时提前修改草稿，以及重发时缺少更新提示。签名边界测试使用真实授权封装；网络重试测试以 URLProtocol 超时控制顺序，检查实际转发调用次数。服务端测试使用临时 Go server、合成账户和 FakeDaemon，不是原生 CLI 端到端验收。

修复后新增测试覆盖：

- Send／CreateSession 的 false／缺失能力拒绝整条操作；预备请求及未知结果重试受同一检查保护。能力恢复后转发的是相同请求 ID、截止时间和原始负载。
- 授权／签名期间刷新能力会在网络请求前拒绝；第一次转发超时后能力关闭，仅有一次实际转发调用，后续结果保持未知且提示更新。纯文字／图片请求仍可到达合成 daemon。
- 输入框就绪后能力关闭，以及待发记录正在保存时关闭，都不交出草稿、不发送任何文字或附件。
- 失败消息、持久化后恢复的未知消息重发保留原始 file IDs；本地能力拒绝不把未知结果改成未执行。
- 直接附件恢复、完整消息放回和历史远端文件恢复都在修改草稿、清除旧 ID 或删除待发记录之前拒绝并提示更新。无附件的文字放回仍可使用。新建首条文件消息在准备请求时拒绝并保留原草稿。

最终 `swift test --package-path ios/RemoteAgentCore`：RACore 585 项（91 suites）、Markdown 17 项通过；已有 iPhone 18 Pro / iOS 27.0 上 `xcodebuild ... build test` 的 App 367 项（44 suites）与构建通过；`git diff --check` 通过。本轮未重复选择器或真实 CLI 端到端验收，未新增 XCUITest target。临时 Go 测试环境由 fixture 清理，模拟器已关闭；未推送或发布。


## 文件附件：三端整合（2026-10-28）

当前整合 checkout 包含 `wt/file-upload` 的 `198bd94c`（协议、daemon、网页与 Android）以及 iOS 实现；产品版本 0.46.3、协议 11，尚未发布。网页、Android 和 iOS 的文件选择、上传、文件条目、来源恢复及逐请求能力检查已在同一 checkout 中整合。各端真实 CLI 与系统选择器的证据范围分别见本文件的 Phase A、Android Phase B 和 iOS Phase B 部分。

环境：本地 Go / pnpm；Xcode 27.0、已有 iPhone 18 Pro / iOS 27.0 模拟器；Android 使用 JDK 17、SDK 36。自动检查结果：

| 检查 | 结果 |
|---|---|
| `go test ./...` | 全部通过 |
| 网页 `pnpm typecheck` / `pnpm test` / `pnpm build` | 全部通过；90 个测试文件、1252 项测试 |
| `swift test --package-path ios/RemoteAgentCore` | RACore 585 项、Markdown 17 项通过 |
| iOS `xcodebuild ... build test` | App 367 项及构建通过 |
| Android `./gradlew --no-daemon --no-configuration-cache :core:test :terminal:testReleaseUnitTest :app:testDebugUnitTest -PdevBuild=true` | core 427、terminal 7、app 383 项通过，共 817 项，无失败或跳过；terminal 使用 `:terminal:testReleaseUnitTest --rerun` 实际执行通过 |
| `git diff --check` | 通过 |

本次是同一整合代码的自动检查，没有新增真实设备、云提供器、系统选择器操作或真实 CLI 端到端证据。剩余联合验收维护在 [plan.md](plan.md#待确认)，包括真机、云文件下载与持久授权、大文件峰值内存、混合附件及断连／进程回收／daemon 重启恢复。Go 与原生测试 fixture 使用的临时服务已结束，iOS 模拟器已关闭；未安装真机 App、推送、发布或升级日常 daemon。

## 定时任务：三端按 client-v52 改版（2026-10-30）

产品版本 0.47.0 / 协议 11 的本地整合 checkout，三端按 [client-v61 · 定时任务](design/client-v68.html#schedules) 改版：详情顺序、「已停下 / 已暂停」、标题栏新建入口、已结束收起、离线行内「未连接」、新建页顺序、每周多选与每隔弹层、长描述的六行折叠与整页编辑、对话里的排队定时消息；网页另有宽屏两栏。共用向量 `testdata/schedules/clients.json` 新增 `offlineRow`、`titleFromMessage`，三端测试都读它。

| 检查 | 结果 |
|---|---|
| `go test ./...` | 全部通过 |
| 网页 `pnpm typecheck` / `pnpm test` / `pnpm build` | 全部通过；90 个测试文件、1270 项测试 |
| Android `./gradlew --no-daemon --no-configuration-cache :core:test :terminal:testReleaseUnitTest :app:testDebugUnitTest :app:assembleDebug -PdevBuild=true` | core 428、terminal 7、app 394 项通过，无失败或跳过 |
| `ios/scripts/check.sh` | 通过（RACore 589 项、Markdown 17 项；App 构建与测试） |
| `git diff --check` | 通过 |

真实链路：各端在独立的 dev-env（临时账户、库、tmux socket）里连真实 Claude Code 2.1.300 / Haiku 4.5，走了新建多行描述任务 → 立即运行一次 → 从运行记录打开那次对话并看到预期回复 → 修改描述保存 → 在会话里用「定时发送…」建当前对话任务。网页为 Chrome 无头配置里的界面操作；Android 为模拟器上的 UI 自动化（`adb reverse` 连本地 server，项目默认值由测试预置）；iOS 为模拟器上的 DEBUG 动作触发。三端各截了亮暗两套画面逐屏对照界面稿，停下横幅、离线详情和消息卡片的写法按网页逐字对齐。

未覆盖：到点自动派发与对话忙时的真实排队（由单测和示例画面覆盖）、真实推送送达、断网与故障恢复、跨端修订冲突、DST、真机与软键盘、iPad 和 Android 宽屏。

同一轮修了 iOS 一条偶现失败的用例：`aTimedOutRealLoginIsCancelledInsteadOfWaitingForTheHTTPTimeout` 给 login 真实的 100 ms，负载高时签名耗时超过它，请求还没发出就超时（一次全量检查中 `requests.value == 1` 在 0.290 s 失败）。改为注入计时器、在请求发出后才触发超时；修改后在四个忙循环下单跑 20 次全部通过。原版在本机单跑 20 次、整套 5 轮均未复现，证据只有那一次失败记录。


## 定时任务完成通知与接管说明（2026-10-30）

基于 v0.48.1 的独立 worktree，Go 1.26.10（darwin/arm64）、Claude Code 2.1.300、Xcode 27.0 / iOS 27 模拟器，协议 12，产品版本未修改；只本地提交，不推送、发版或部署。设计与升级要求见 [architecture §18](architecture.md#18-定时任务)，界面见 [client-v58](design/client-v68.html#schedules)。

- 最终 `go test ./...` 全部通过；`go test ./internal/protocol -count=1` 的文档/协议约束检查也通过。通知标题复用原规则，包括允许尚未生成会话标题的缺失值；`TestScheduledFinish|TestScheduledNotifyTitleUsesExecutionSource` 定向复核通过。
- 后端定向测试：`go test ./internal/daemon -run 'TestScheduledFinish|TestScheduledNotificationPolicySnapshot|TestMCPTakenOver' -count=1` 通过。覆盖缺省/显式开启、手动运行、已由 agent 通知不补发、关闭时不补发但仍允许 agent 通知、200 字摘要、失败/中断正文、来源会话承载启动失败通知、事件不可写时不记已通知及恢复重试、事件提交而任务保存前重启去重、策略快照、非法值拒绝、接管任务列表只读/来源/全部六种操作报错及跨会话拒绝。后续轮次回归 `TestFollowupSurvivesLaterSkippedRun|TestNonCompletedScheduledFollowups` 通过，保留 daemon 与 agent 通知的合计计数及原始运行结果。
- `python3 scripts/check-schedule-regressions.py --only schedule-notify`：7 项通过。逐项移除完成通知、关闭开关、失败正文、持久事件去重、默认策略、接管列表可见性和专用报错，均由断言检出；恢复原文件。未用编译错误冒充检出。
- 网页：`pnpm --dir web typecheck`、`pnpm --dir web exec vitest run --maxWorkers=4` 通过（90 文件、1,271 项）。最后一次开关修订与界面稿调整后，额外运行 `src/views/schedules.test.tsx`（71 项）、`src/views/schedule-design.test.ts`（1 项）及类型检查通过。新测试操作创建/详情开关，并检查完整定义保留原字段；配对测试使用共享协议常量。
- Android：全量 core 初次 429 项中一项既有安全操作测试 `lostSecurityPublicationReplyResumesWithoutACompetingSuccessor` 失败；`./gradlew :core:test --tests '*SchedulesTest' --tests '*RemoteTest.lostSecurityPublicationReplyResumesWithoutACompetingSuccessor' :app:testDebugUnitTest --no-daemon` 复测通过（core 29 项、App 394 项）。没有修改安全模块；新 core 测试覆盖默认开启、关掉后改名保留策略和通知来源显示。
- iOS Core：`swift test --package-path ios/RemoteAgentCore --jobs 4` 的 590 项中一项附件能力测试 `aPreparedOrUnknownRequestIsBlockedUntilSupportReturns` 首次失败；`swift test --package-path ios/RemoteAgentCore --skip-build --filter 'Schedule|VersionTests|FileCapabilityForwardTests'` 复测 37 项通过，含原失败用例、通知策略编解码和四端协议一致性。没有修改附件模块。
- iOS App：`xcodebuild -quiet -collect-test-diagnostics never -parallel-testing-enabled NO -jobs 4 -project ios/RemoteAgent.xcodeproj -scheme RemoteAgent -destination 'platform=iOS Simulator,name=iPhone 18 Pro' -derivedDataPath <独立构建目录> build test` 返回 0；xcresult 汇总为 Passed，374 项全部通过（iOS 27 模拟器）。包含创建草稿的默认开启和关闭提交测试；没有把模拟器单元测试算作真机或手动界面验收。
- 真实 CLI：独立 `RA_DEV_DIR`，`ios/scripts/dev-env.sh start --no-account` 后运行 `RA_DEV_DIR=… go run ./scripts/acceptance-schedule --finish-notify`。调试客户端通过加密 Forward 创建缺省开启通知的任务；真实 Claude Code（Haiku 5.5）不调用任何工具，只返回指定最终回复；daemon 记录完成状态、摘要及唯一一条 SYSTEM 来源的定时通知，客户端从中继的加密历史核对标题和正文。使用真实 CLI 与 server/daemon 链路，操作由调试客户端触发，没有直接操作产品界面。随后 `dev-env.sh stop` 清理中继、临时账户/库/状态和独立 tmux 环境，没有使用日常 daemon 或账户。
- 未覆盖：OS Web Push/FCM 实际送达、Android/iOS 真机界面和 Codex 的本轮 E2E；Chrome 扩展 host 不可用，未切换到内置浏览器，网页没有追加人工可视验收。无会话的启动失败通知和升级前缺少接管来源的记录，边界与待确认项见 [plan](plan.md#待确认)。


### 定时任务 leader 复核修正（2026-10-30）

仍在同一隔离 worktree，仅新增本地提交，协议保持 12，未推送、发布或部署；未修改安全操作和附件能力测试。

- `go test ./...` 全部通过，新增及受影响的 daemon 测试无失败。
- MCP 接管收据使用独立的字段白名单，不返回 Spec、运行记录及内部来源。`TestMCPTakenOverTasksVisibleButReadOnly` 改写接管后的消息、目标、摘要、通知正文及会话 ID 后，检查字段集合和敏感标记均未出现在 scoped list；原有六种操作拒绝仍验证。
- 无来源（显式 `SourceSession == ""`）或来源会话已从 daemon 删除时，完成通知保存为 undeliverable、Notified=false；`TestScheduledFinishUndeliverableStopsRetrying` 覆盖多次 tick、来源重新出现及重启后不重试。后续真实 agent 通知不会被误算为 agent_and_daemon。
- `TestScheduledFinishRelayRefusalUsesOnlySource` 通过真实 `SessionPublicationFailed` 入口标记中继拒绝，验证执行日志不写补发，只向来源写失败通知；缺来源和来源指向被拒绝会话都标为不可投递。用两个日志不同的序号验证追加后未保存任务的重放去重；来源补发不推进执行日志的通知游标，后续低序号 agent 通知仍正确计数为 agent_and_daemon。
- 只有 title/notify 变化走轻量更新。`TestTitleNotifyOnlyUpdatePreservesPlanAndTakesOver` 在五种状态、仅开关/开关加标题、本机/客户端/MCP 入口组合下，对完整响应及重载结果逐字段比较，检查排期、相位、手动请求、活动快照、历史、迟到关联与委托/接管。非法值保持原状态；原只改名回归仍通过。
- `TestScheduledNotificationPolicySnapshot` 在派发后走真实 update 改为相反策略，排队并结束该运行，核对持久通知事件及运行结果；不以字段自己等于自己作完成判断。`python3 scripts/check-schedule-regressions.py --only leader-notify` 五项通过：改成读取当前 Spec、移除轻量路径、不标不可投递、错误使用中继拒绝的执行会话、把来源日志序号写入执行日志游标，均由断言检出。
- 网页：`pnpm --dir web typecheck` 和 `pnpm --dir web exec vitest run --maxWorkers=4` 通过（90 文件、1,272 项），包含运行中开关可用、离线禁用、完整定义提交以及 undeliverable 文案。
- Android：`./gradlew :core:test --tests '*SchedulesTest' :app:testDebugUnitTest --tests '*Schedule*' --no-daemon` 通过，core 28 项、App 56 项；活动执行状态下实际点击开关并检查提交值及修订号。未运行或修改本次范围以外的非定时安全测试。
- iOS：`swift test --package-path ios/RemoteAgentCore --jobs 4 --filter 'Schedule|VersionTests'` 通过，33 项。模拟器以同一独立 DerivedData 构建并运行 ScheduleStoreTests（20 项），随后 `xcodebuild … test-without-building -only-testing:RemoteAgentTests/ScheduleAlignmentTests -only-testing:RemoteAgentTests/ScheduleJumpObserverTests`（13 项）通过，xcresult 均为 Passed；原生 App 仍未验证真机和推送送达。
- 工具说明检查：`go test ./internal/schedulemcp ./cmd/remote-agent ./internal/protocol` 通过。接受的后续回合通知、uncertain 不补发、原来源承载启动失败和无来源缺口统一写在 [architecture §18](architecture.md#主动通知与客户端发现)。本轮未重跑真实 CLI E2E，不把上轮实测当作本轮新增验收。


## 定时结果：固定任务名与网页本机解密（2026-10-31）

工作区改动未提交、推送、发版或部署；产品版本仍为 0.49.0，协议仍为 12。当前边界见 [scope §4](scope.md#4-信任边界)，实现和升级要求见 [推送](architecture.md#12-推送通知)与[协议版本](architecture.md#协议版本与升级)。

`go test ./...` 全量通过；网页 `pnpm test` 为 91 个文件、1285 项通过，`pnpm typecheck` 和 `pnpm build` 通过；Android `./gradlew :app:testDebugUnitTest` 395 项通过；iOS `swift test --filter VersionTests` 两项通过；发布清单和版本工具的 23 项 Python 测试通过。实际网页构建文件与 public_scan 允许清单一致（许可证由 build-dist 后续添加）。

定向回归覆盖两种 target 的派发任务名、Agent 主动与 daemon 完成通知、自动/手动派发、编辑任务与重启、拒绝旧 title 参数、仅定时 Web Push 携带密文及完整 JSON 大小限制。SW 使用真实安全模块和 IndexedDB 模拟存储，验证成功后实际调用 push 处理器显示任务名与摘要，验证失败、未知状态、缺密钥、过期租约、超限和错路由均回退。另从实际 Go 发送端生成压缩签名信封，核对 SW 能解开。Android 直接检查 showContent=false 时的通知标题、正文、点击事件、visibility 和 public version，以及锁屏收到时的通用文案。

`python3 scripts/check-schedule-regressions.py --clients --only notify-title-` 实际检出全部 15 项定向变异；每项先通过基线，再要求变异后断言失败，编译失败不算通过，全部源码随后恢复。未重跑完整历史变异全集。

`RA_RUN_SCHEDULE_PUSH_E2E=1 go test ./internal/server -run '^TestScheduledWebPushDaemonE2E$' -count=1 -v` 通过。dev-env.sh 从当前 checkout 构建二进制，独立 RA_DEV_DIR、临时账户、数据库、daemon 状态和 tmux socket；测试另起仅替换 HTTP 发送传输的本地 relay。合成加密客户端经 relay 创建任务，真实 Claude Code 2.1.300 / Haiku 5.5 到点完成，daemon 记录通知，relay 发出 Web Push；测试传输独立解开外层后，payload 仍无明文任务名或摘要，客户端再验签解密内层 NotifyContent 并核对结果。环境已清理，无线上中继、日常账户或会话参与。

这是协议客户端触发，未直接操作产品界面；真实 CLI 场景覆盖 daemon 完成通知，Agent notify_user 与 resume_session 由回归测试覆盖。Chrome 扩展未连接，未验证真实浏览器 SW、iPhone PWA、外部 Web Push 投递或 Android 真机 FCM/锁屏；未使用内置浏览器。没有执行完整发布打包或 iOS 全量测试。

## 定时任务 IM 未读：网页（2026-11-01）

基于 `64707901`、产品版本 0.50.2、协议 12 的独立 worktree，仅修改 `web/` 和 `docs/`，不提交、推送、发版或部署。界面与共同文案见 [client-v61 · 定时任务](design/client-v68.html#schedules)，视觉样式见 [design-system](design-system.md#6-组件)。本节只记录自动检查及边界，视觉验收由负责人完成。

### 自动检查

以下命令在 `web/` 下运行；最终全量检查没有使用 retry：

| 命令 | 结果 |
|---|---|
| `pnpm install --frozen-lockfile` | 安装成功，锁文件未修改 |
| `pnpm test` | 92 个文件、1318 项通过 |
| `pnpm typecheck` | `tsc -b` 成功，退出码 0 |
| `pnpm build` | `tsc -b && vite build` 成功，2180 个模块转换完成，退出码 0 |
| `pnpm exec vitest run src/views/devices-ui.test.tsx src/views/lazy-qr.test.tsx --repeats 19 --retry 0 --reporter verbose` | 2 个文件、6 个用例均通过；每例首次执行加重复 19 次，共 20 次，无重试 |

构建保留依赖 `@hpke/common` 的 `crypto` 外部化提示，以及 `authority-setup.ts` 同时静态/动态导入的提示。`git diff --check` 与已暂存改动的同项检查通过。

新增或更新的断言覆盖：

- 以 notified 运行计数，活动运行与历史中相同 ID 去重；同一次运行通知多次只计一条，已读后再次通知不重新变未读；首次有效列表建立历史基线，沿用本地键和存储格式，按中继、客户端和机器隔离。
- 组内通知时间倒序，有通知先于无通知；无通知保持原来的下次时间或更新时间顺序，包括小数秒差异；较新的静默运行不遮住最近通知摘要。列表复用会话行的 `when()`，测试覆盖「刚刚 / 3 分钟前 / HH:mm / 昨天 / M月D日」；删除独立 `notificationDate` 及其测试。
- 打开列表保留未读；打开详情只读所选任务。详情绑定后等待首次可用的该任务快照，先捕获未读集合再标已读，覆盖先打开深链详情、后返回列表，以及 StrictMode 重放。后续新运行立即已读，不改变本次蓝点集合；离开后新通知重新计数。
- 打开实际 SessionPage 后，所有匹配 session_id 的运行已读；覆盖多个任务/运行共用会话、停留期间的新运行，以及其他会话的未读保留。
- tab 角标按每任务 max（未读数，需要处理时的 1）求和，用户删除的任务不计；手机和宽屏共用数字。宽屏打开定时 tab 时不自动选中任务，主区域是新建任务（与会话 tab 宽屏时主区域新建会话相同），否则排在最前、通知最新的任务会在用户没点开时被标为已读；用户选中的详情不随其他任务的新通知跳转。超过 99 显示 99+，读屏保留实际数字。
- 长标题、长摘要、离线状态点与第三行元信息；需要处理时原因优先；已有对话的 CLI 从会话元数据取得。界面稿覆盖网页手机、宽屏与 Android 的日常、拥挤、无通知和详情蓝点，宽屏拥挤示例展开全部任务行。
- 已读集合在完整在线快照成功返回后，与当前 notified 运行身份取交集并保存；过期运行和不再 notified 的身份被删除，其他机器不受影响。部分数据不建立或裁剪基线，加载中/失败响应不调用 observe；已验证缓存可能落后于本地已读状态，加载时不裁剪，迟到缓存不覆盖已到达的在线列表。测试验证重新读取后保留运行不会重新变成未读，完整空列表能清空历史。
- 精确通知清理：模拟 `serviceWorker.ready`、`getNotifications({ tag })` 和 `close()`；校验等待 ready、相同会话不同 seq 不误关、其他通知类型不误关、缺字段/非安全正整数时跳过、API 各阶段异常静默。组件集成测试覆盖 SessionPage/详情清读到通知 API 的连接，失败时角标照常更新且页面不显示错误；已读运行出现新 seq 时也尝试清理新 tag。

本轮另临时回退 4 处实现：提前捕获空详情集合、按前缀匹配通知、断开 Remote 的清理回调、取消已读历史裁剪。4/4 均由断言检出，随后恢复原文件，再运行最终全量检查；临时回退未留在工作区。

独立审查后的修正：

- 页面在后台时不标已读。网页按 `document.visibilityState`（页面隐藏后连接还会保留 60 秒），Android 按生命周期 STOP/START，iOS 原本就按前台状态。此前停在详情或会话页时切走，新通知会被立即标已读并关掉刚弹出的系统通知。回到前台时补标已读，期间到达的通知补上蓝点；Android 详情页切后台再回来不再丢失本次的蓝点。
- 网页通知时间补上 `scheduled_at` 的最后一级回退；iOS 失败、中断等运行的列表摘要改为中文原因，与网页、Android 一致。

已知限制（不改协议的前提下保留）：

- 运行记录只有最后一条通知的 `notification_seq`，一次运行发了多条通知时，只能关掉最后一条系统通知。
- 停在详情页时，如果列表更新先于推送到达，标已读时那条系统通知还没显示，之后弹出的通知会留在通知栏（网页本次加载内不再尝试关闭，Android 在下次列表刷新时关闭）。

### 配对测试超时排查

此前发生 5000ms 超时的用例是 `web/src/views/devices-ui.test.tsx` 的 `shows a QR code and waits for explicit candidate-first SAS confirmation`。该文件已经通过无延迟的 DemoRemote 代替网络，但「生成配对码」仍调用真实 `pairingQRCode()`，它在计时中的用例内动态导入 `qrcode-generator`，将 Vite 的冷模块加载时延与 QR/SAS 界面断言耦合。已有 `lazy-qr.test.tsx` 明确记录过同类冷导入占用 5 秒预算的问题，并使用可控的异步二维码结果隔离它。历史那次超时没有保存分段计时，不能还原当次各阶段的具体耗时；本轮确定并修复的是这个测试隔离缺陷。

本次让 `devices-ui.test.tsx` mock 异步二维码生成，明确校验请求 URL 和返回图像 src，保留候选端先确认、批准按钮禁用/启用及完成绑定断言；二维码异步加载/复用继续由 `lazy-qr.test.tsx` 覆盖。没有修改配对业务代码或放宽超时阈值。上述两个文件每个用例 20 次执行全部通过，`--retry 0`；之后完整 `pnpm test` 一次通过，不再以偶现失败后重跑作为通过证据。

### 系统通知 tag 的依据与边界

本次实现 brief 第 7 项中能够精确确定的部分。`ScheduleRun.notification_seq` 只是声明 daemon 已有 JSON 字段，不改变协议。

- [daemon · schedule_events.go](../internal/daemon/schedule_events.go) 的 `recordRunNotification` 将通知事件 `e.Seq` 写入 `run.NotificationSeq`。`watchScheduledRun` / `watchScheduledFollowup` 从 `run.SessionID` 的日志取该事件；完成通知也仅在 `sid == run.SessionID` 时调用此函数。因此可用的非零序号对应运行的执行会话。
- [relay · notifyRequest](../internal/relay/sync.go) 将同一事件的 `e.Seq` 写入 `NotifyContent.SourceEventSeq`，将日志的 `sessionID` 写入 `NotifyContent.SessionId`，并用 `scheduled:<e.Seq>` 作去重键；[server · pushNotificationTag](../internal/server/push.go) 拼接会话、去重键和通知类型。
- [网页 · sw-notify.ts](../web/src/sw-notify.ts) 验证 tag 必须恰好等于 `${c.sessionId}/scheduled:${c.sourceEventSeq}/NOTIFY_KIND_SCHEDULED`。因此有 `run.session_id` 和安全正整数 `run.notification_seq` 时，客户端可用同样的模板精确匹配并关闭通知。

关闭路径为 `navigator.serviceWorker.ready → registration.getNotifications({ tag }) → close()`，返回结果再次核对完整 tag；失败静默，不影响已读。只关闭已知的最后一条执行会话通知。同一运行更早的通知序号没有完整列表；借来源会话补发时，daemon 故意不把来源日志序号写进执行日志游标，因此缺少 seq 的情况跳过。不从 `start_seq` / `after_seq` 推断，也不按会话前缀批量关闭。

### 未覆盖与数据限制

- 按任务要求不使用电脑操作或图形界面工具。本轮没有浏览器操作、截图或目视验收；亮色/暗色、200% 字号、真实窄屏/宽屏布局、长文字省略和点击区域的实际效果由负责人验收。第 9 节清单中颜色 token、字重、元信息、图标、按钮数量和布局约束已做代码自查，不能代替视觉验收。
- 没有启动隔离 server/daemon，也未触发真实 CLI、实际 Web Push 或系统通知点击。React/模拟 DOM 与模拟 Service Worker API 验证的是客户端行为，不作为整条产品链路或真实通知送达/关闭的证据。Android/iOS 仅更新共同界面稿，未修改或运行它们的代码与测试。
- 时间来源继续为 `ended_at || started_at`。运行记录没有通知事件时刻，不能精确反映同一次运行中多条或迟到通知的实际发送时间。

## 连接检测：区分正在重连与重连失败（2026-11-02）

基于 v0.51.0 的独立 worktree，只改网页、Android 客户端和文档，协议不变。界面见 [client-v61 · 连接检测](design/client-v68.html)。

- 起因：网页从后台切回前台后打开连接检测，看到「实时推送 · 重连中」和「会话变化可能延迟」，服务器和电脑的往返却都正常。实际是切回前台后的重连还在进行，界面分不出这和卡住的区别。
- 网页：`pnpm test` 92 个文件 1322 项通过，`pnpm run build` 通过。`reconnect.test.ts` 核对每一步的进度、失败和停止时清掉进度、新尝试重新计时且保留上一次失败原因；`conn-check.test.tsx` 核对步骤和秒数每秒刷新、进行中带上一次失败原因、失败后才出现原有提示、「立即重连」只在不在线时出现并调用 `reconnectNow`。
- Android：`:core:test` 和 `:app:testDebugUnitTest` 通过，覆盖同样的状态与文案。
- 演示页（本机 Chrome，390 宽，暗色）：`conn=reconnecting` 显示「正在重连：同步设备状态，已 N 秒。」，「立即重连」和「再测一次」并排；`conn=noserver` 显示「实时推送未连接，会话变化可能延迟。最近一次失败：连接超时」，点「立即重连」后变为「正在重连：同步设备状态，已 2 秒。上一次失败：连接超时」。
- 没覆盖：演示页的步骤是固定值，没有在真实 server/daemon 上看切回前台的整个过程；Android 只跑了单元测试，没有在模拟器或真机上看；亮色、宽屏和 200% 字号没看。


## Antigravity daemon 与原生 CLI（2026-11-04）

环境：macOS、真实 agy 1.5.0、Gemini 3.8 Flash low、协议 13；`scripts/acceptance-agy.sh` 从当前 checkout 构建本地 server 和 daemon，使用临时账户、独立数据库/状态目录与 tmux socket。操作经加密 synthetic client 的 Forward 到 daemon 和真实 CLI，再经加密事件返回。不是网页、Android 或 iOS 产品 UI 验收；打开/选择原生工件面板、观察屏幕哈希和“本地先答”是明确的终端调试操作。

最终完整运行输出 `all checks passed`，覆盖：

- CLI 新建、空输入框和多行草稿、逐行清理；request-review 下的实际模式循环逐格由状态栏确认。
- 发消息并读回真实模型回复；命令与文件创建审批各自允许/拒绝，使用其原生单次菜单项，并确认消费。
- 模型提问远程作答；计划批准、拒绝之后的独立反馈、本地先答、展示后修改、多工件只交终端处理。真实脱敏画面在 `internal/antigravity/testdata/screen/plan-1.5.0-*.txt`；原生 Submit 阶段单独验证，不把暂存选择当成提交成功。
- 确认测试 shell 命令已经实际开始后中断；稳定取消画面与 transcript 复查记为 aborted。
- 重启 daemon 后经一次已认证只读往返确认连接，再接续消息；退出 CLI 后用 `--conversation` 恢复同一对话；终端 `/fork`、`/resume` 切换后核对 ID、重绑 transcript，再发消息。
- `/compact` 追加 CHECKPOINT；设备元数据中出现 agy 额度；运行前后用户 agy 和 Claude 设置哈希一致。

`TMPDIR=/tmp REMOTE_AGENT_HOME=<临时目录> remote-agent doctor agy` 真实运行全部通过，临时目录中的 `verified-agy.json` 记录 1.5.0；没有改日常 daemon 的校验记录、安装或运行版本。临时中继、daemon 与 tmux 测试进程结束后清理；原生 agy 自己保存的测试会话仍按 CLI 的正常存储行为保留，没有手工修改其配置或凭据。

检查：`go test ./...`、`go vet ./...`、`go test ./internal/antigravity -count=5` 和新增 native/额度用例的 `-race` 检查通过。没有将中间失败重试成“flaky 通过”：真实验收先后暴露了状态栏假路径、文件菜单布局及路径别名、Action-required 标题、Submit 阶段，以及测试脚本的重启就绪屏障；修正后重新完成整条链路。所有失败轮次与最终轮次的私人诊断只留在仓库外，未提交原始日志或额度画面。

未覆盖：产品客户端直接点击、真实多选问题、API-key 登录的额度行为，以及真实周期任务派发；多选/异常 hook/恢复边界和定时来源由自动测试覆盖，MCP 配置与权限准入已接入。无颜色的精确模式占位文字无法与同文草稿区分，仍保守交给终端处理；继承工件索引不完整、嵌套或无法唯一定位的计划也不远程猜测。


## Antigravity 三端整合与网页直接验收（2026-11-04）

环境：macOS、agy 1.5.0、Gemini 3.8 Flash low、协议 13。使用当前 checkout 的 server、daemon 和 Vite 网页，独立临时账户、数据库、状态目录与 tmux socket，端口自动分配；没有连接日常账户、中继或 daemon。网页通过 playwright-cli 扩展连接用户本机 Chrome，使用单独命名 session 和一个工作 tab；读取 DOM snapshot/eval，没有使用无头或内置浏览器，也没有取后台截图。

直接界面操作：新建管理账户并保存临时恢复码，生成配对码并在电脑和网页核对四图案；从目录选择器选临时工作目录，选择 Antigravity、Gemini 3.8 Flash、low 和询问模式，点开始新会话。首条消息的预期回复在聊天中可见；继续请求执行一条无副作用的 echo 命令，从网页审批卡点允许后，聊天显示「已允许」和真实命令输出。打开机器页及 Antigravity 额度详情，看到原生回报的套餐、Gemini/第三方分组、窗口用量与重置时间。会话设置的模型和推理强度为只读并说明原因，菜单没有分叉项。

补充验证：只重启隔离 daemon，网页继续向同一个真实 CLI 对话发送消息并收到回复；重新接管会话前加载模型目录，首份状态栏报告不再丢失模型。用户 agy/Claude 设置在成功回合前后的哈希一致。没有发送 /model，也没有确认会写入全局配置的目录信任提示。

验收中发现并修复：macOS 的 /tmp 别名在 CLI 内成为 /private/tmp，私有启动 settings 同时列入原路径及规范路径后，网页创建无需全局信任确认。模型目录接管、目录符号链接、原生审批与计划身份围栏、图片提交认领、退出源定时权限等有回归和 race 检查；四端的完整自动检查结果见任务报告。协议常量四处均为 13，四端生成代码重新生成后没有差异。

未覆盖：Android/iOS 真机直接操作、网页的真实图片上传、源会话退出后的真实 MCP 定时派发，以及真机通知/锁屏。此前 synthetic client 的完整真实 agy 验收见上一节；不能把它或本次自动测试当成这些界面流程已经验证。


## Antigravity 审计修复复验（2026-11-04）

v0.53.0 源码基础上的本地修复，协议仍为 13，未推送、发布或部署。环境为 macOS、真实 agy 1.5.0、Gemini 3.8 Flash / low；`scripts/acceptance-agy.sh` 从任务 checkout 构建本地 server/daemon，使用临时账户、独立状态目录和 tmux socket。模型请求前核对 statusLine 的 Gemini 五小时剩余额度至少 20%。

- 合成加密客户端经 server、daemon 到真实 CLI，再读回加密事件：文字、双图上传与正文提交、命令和文件创建的允许/拒绝、单选提问、计划自然批准/拒绝及单独反馈、本地先答后撤回旧动作、工件修订失效、多待审工件终端处理、中断、daemon 重启重接、进程退出后恢复、原生 `/fork` 与 `/resume`、压缩 CHECKPOINT、配额元数据全部通过。计划的远程批准/拒绝没有预先由脚本打开 Ctrl-R，由 daemon 自行打开并验证面板；本地先答及本地清理实验明确使用终端诊断键。
- 首轮双图实际送达并回复 RED，但图片关联与提交确认失败，暴露 1.5.0 的 `.user_uploaded` 绝对路径格式；补修后重新跑完整脚本，两个 upload ID 都绑定到对应 UserMessage，最终输出 `all checks passed`。没有把首轮失败记作通过。
- 单独的无模型请求原生实验核对附件折叠/展开和 Escape 清理；采集的屏幕与 transcript 样本脱敏后进入 testdata，并通过公开内容扫描。未知 `/mcp` 菜单和后台任务中断采用独立审计的真实脱敏画面做 parser/daemon 回放。
- Web 94 个测试文件、1407 项测试及类型检查/生产构建通过；Android core 473、terminal 7、app 453 项单元测试通过；iOS Core 的 `swift test` 638 项、96 suites 通过。`go vet ./...`、`go test ./...` 和 `go test -count=5 ./internal/antigravity` 通过。
- 以上远程操作由合成客户端驱动，未做 Chrome、Android 或 iOS 直接界面点击，也没有真机验收。Codex/Claude 的原生行为依靠自动回归，本次没有重复真实会话端到端。API key 登录及计费来源未实测，缺口见 [plan.md](plan.md)。用户 agy/Claude settings 哈希不变；没有发送 `/model` 或直接编辑原生 CLI 状态目录。测试 server、daemon、tmux 和原生探针均已停止，临时环境已清理。


## Antigravity 审查补修复验（2026-11-04）

在前述修复上补测三项边界：忽略计划、草稿或不完整审阅行不会伪造终端弹窗；聊天里的 📎 和缺少原生操作提示的附件文字不算输入附件；清附件前对当前屏幕可见忙碌状态复核，不能仅凭尚未更新的 transcript 判空闲。对应 daemon/adapter 回归测试通过，真实审阅面板的身份或修订不匹配仍不发回答键。

`./scripts/acceptance-agy.sh` 用当前 checkout 构建隔离本地 relay/daemon，真实 agy 1.5.0、Gemini 3.8 Flash / low；首请求前核对 statusLine 的 Gemini 五小时剩余额度至少 20%。双图提交与归属、命令/文件双向审批、单选问题、无需人工 Ctrl-R 的计划批准/拒绝、修订失效和多待审保护、中断、重启重接、恢复与原生分叉、压缩及额度全部通过，最终输出 `all checks passed`。这是合成加密客户端到真实 CLI 的链路验收，未重复三端直接界面点击；用户 agy/Claude settings 哈希不变，临时环境已清理。

fetch/rebase 后宿主正常目录的 `go vet ./...`、`go test ./...`、Antigravity 五遍、网页 1407 项测试/类型检查/生产构建、Android 933 项单元测试、iOS Core 638 项测试全部通过。独立审查中的 ptyhost 信号和 scratch Unix socket 路径长度失败没有在宿主复核中重现，不记作审查全量通过的证据。API 计费来源仍未实测，缺口继续见 [plan.md](plan.md)。
## 测试提速（2026-11-04）

基线为 `c58bfa6a`，测试改动至 `4416cbd2`。没有改变产品功能、协议、存储格式或加密逻辑，没有发布。以下是自动测试与夹具验收，不是产品界面或真实 CLI 的端到端验收。

Go、网页、Python、Android core 在同一 Intel macOS 12.6 主机上串行测量，编译和依赖缓存已预热；Go 1.26.10、Node 22.23.3、Python 3.13.16、JDK 17。iOS 按平台例外在 Apple Silicon Mac 上运行 Swift 6.4 的包测试。网页前后均用 UTC 环境。单次前后样本用于定位瓶颈，不代表稳定的百分比收益。

| 全套命令或范围 | 前（秒） | 后（秒） | 用例 |
|---|---:|---:|---|
| `go test -json -count=1 ./...` | 146.15 | 174.03 | 2842 个命名测试及子测试记录不变，含父测试；原有 9 个跳过不变 |
| `pnpm test`，全部 Vitest projects | 23.21 | 21.81 | 1407 → 1407 |
| `pnpm typecheck` | 1.24 | 1.22 | 增量类型检查通过 |
| Android `:core:cleanTest :core:test`，禁用测试构建缓存 | 52.83 | 46.35 | 473 → 473，无跳过 |
| `swift test --package-path ios/RemoteAgentCore` | 96.69 | 51.68 | RACore 638 + RAMarkdown 17，不变 |
| Python scripts 全部 unittest | 2.02 | 1.84 | 40 → 44 |

Go 的结果缓存命令前后约 2.60 秒；Android core 普通增量前后 8.39 / 8.25 秒。Swift 后测再重复一次完整命令为 41.87 秒；RACore 测试执行本身从 83.88 秒降到 39.98 秒，随后一次为 37.56 秒。

**Go 全套没有提速结论**：未改的 daemon 包从 143.86 秒波动到 171.78 秒，仍决定总时长；其中上传故障矩阵和接受/恢复矩阵在基线分别为 38.80 秒和 16.06 秒。另用预编译测试二进制按基线、候选、候选、基线交替单包执行：server 基线 9.75 / 8.33 秒、候选 7.07 / 6.16 秒；PTY 基线 13.30 / 13.03 秒、候选 4.80 / 4.49 秒。单包改善不能替代全套结果。

最终代码在 CPU 负载下各复跑五轮：Go 改动包 `internal/ptyhost`、`internal/server`，网页全部 projects，Python scripts 全套，以及 Android core 均为 5/5 通过（16 个并行 CPU 负载进程）；iOS 包为 5/5 通过（10 个负载进程）。没有删除原用例、参数矩阵或放宽断言。压力测试发现的历史前缀/重试请求竞态已改为等待实际请求，再保留原精确序列断言；iOS 服务测试限制为两个并行组，保留原两秒取消断言。这里没有采集行或分支覆盖率百分比。

Android 完整单元测试在有 SDK 的本机通过：core 473、terminal 7、app 453，共 933 个，无失败或跳过。测量主机缺 SDK 36，因此没有 Android 全端的正式前后时间或全端压力结果。真实 Codex/Claude acceptance 脚本没有在本轮重跑模型链路；共用的 shell 等待函数保留原行为，由新增的四个无真实等待测试验证预算、重试、参数与零预算。Go 原有 opt-in、向量生成和环境相关跳过均保持原样；其中 `TestMarkInflightFailureKeepsMessageQueued` 在前后都未能用 chmod 制造预期失败。

后续范围和完整测试结果见[第二轮记录](#测试提速第二轮2026-11-04)。


## 测试提速第二轮（2026-11-04）

包含 Antigravity 整合代码的固定基线为 `d1ee65d3`，Go/网页/iOS 候选为 `1bb415f4`；Android 最终配置另含 `b0e81135` 的测试输入跟踪修复。测试分支尚未发布。此次比较的是第一、二轮累计改动，不把第一轮不同源码的时间当成第二轮基线。

非测试代码的改动：daemon 和 uploads 显式接收状态根目录，设置、调度、额度、会话、PTY socket 和诊断从实例根派生；恢复后的元数据转换从 native 启动流程中提取，持久化接受仍是转移所有权的边界；删除从未读取的适配器索引、同义转发方法、重复模型字段，doctor 取消全局环境变量切换。文件名、存储格式、权限、fsync 顺序、协议版本和加密/授权判断不变。

上传故障矩阵保留全部原组合和真实 I/O，最多四个磁盘用例并行。claim/return 共用已完成上传的准备夹具；begin/chunk/complete 的故障前缀仍显式保留。原先靠 chmod 猜测失败的 inflight 用例现在先跨过屏幕就绪门，再用目录拒绝 queue.json 的原子替换，不再跳过。新增四个 origin×接受/拒绝的隔离真实 tmux 检查；cat 仅充当 CLI host，没有模型调用或产品 UI 操作。

正式测量仍在同一 Intel macOS 12.6 主机、共享队列锁内串行执行，依赖和编译缓存预热，测试结果缓存关闭。Android SDK 36、build-tools 35.0.0/36.0.0、command-line tools、platform-tools 和 licences 全部放在私有测试目录，未安装到原有 SDK。iOS 按平台例外在本机测完整 Swift 包。

Go 全套按 A→B→B→A 对照，各组因系统进程活动重测一次；不筛掉较慢的值。A 两组平均为 153.35 / 148.13 秒，B 为 131.15 / 141.06 秒，组均值汇总为 **150.74 → 136.11 秒**。原始样本范围 A 143.73–162.98 秒、B 128.44–149.92 秒有重叠；XProtect/syspolicyd 的短暂 CPU 活动有记录，观测约 9.7% 的差值不代表固定收益。

Android 最终配置对三个模块使用同样的 A→B→B→A 完整命令：A 80.19 / 86.89 秒，B 75.12 / 81.30 秒，平均 **83.54 → 78.21 秒**。每次先 cleanTest 并关闭测试构建缓存，933 个用例实际执行；没有把 core 或缓存命中当全端结果。

| 其他完整命令 | 基线（秒） | 候选（秒） |
|---|---:|---:|
| 网页全部 Vitest projects | 24.23 | 22.81 |
| 网页 typecheck | 2.08 | 1.94 |
| Python scripts 全套 | 2.53 | 2.13 |
| swift test，RACore + RAMarkdown | 102.68 | 49.89 |

正常缓存命令的 Go JSON 墙钟为 2.28 / 2.33 秒；Gradle 默认开发命令在 daemon/configuration cache 预热后为 1.01 / 0.68 秒。另做了增量失效检查：只改变 Go 夹具二进制，旧配置仍报告 core:test UP-TO-DATE；把二进制声明为测试输入后，Kotlin 没变也会实际重跑。不变输入仍可复用缓存，恢复到已验证输入也可合法从缓存取回。

覆盖核对：Go 命名测试及子测试记录 2962 → 2968（包含父测试），缺失 0，原有跳过 9 → 8；Android core 473 + terminal 7 + app 453 = 933，无失败/跳过；网页 1407；RACore 638 + RAMarkdown 17 = 655；Python 40 → 44。原断言和参数矩阵保留，未采集行/分支覆盖率百分比。并行父测试的 Elapsed 不包含全部等待，不能把它接近零的值当成整组耗时：例如上传转换矩阵的 run/pass 事件墙钟为 38.04 → 31.71 秒，claim 矩阵为 14.88 → 9.50 秒。

最终代码的 Go **整套**、Android **三个模块**、网页全部 projects、Python 全套，各在 16 个 CPU 负载进程下完成五轮；iOS 包在 10 个负载进程下完成五轮，全部通过。Android 输入跟踪修复后另外重跑最终配置的五轮，每轮仍 933 个。Go 五轮的命名记录及八个既有跳过集合完全一致，未新增跳过。

真实 Codex/Claude/agy acceptance 计时按本轮范围明确排除，不是模型链路验收。机制审计的其他候选仅交付评审，未借清理改动旧历史解密、授权或存储格式。临时 SDK、缓存、测试服务和测试目录在结果归档后清理。

### 排队快照与后续事件合并（2026-11-05）

基于 v0.54.0 的修复候选，Web、Android core、iOS RACore 对齐快照水位：逐条输入保留水位后的状态及暂停、阶段、发送方式，运行状态保留水位后的最近一次变更。未改协议和存储格式。

- 自动回归覆盖旧 QUEUED / HELD 快照与新 SUBMITTED、CANCELED、FAILED、NEEDS_TERMINAL，旧空快照与新 QUEUED，新快照在相同水位恢复真实 pending，以及轮次开始、结束与无关后续事件。Web 另覆盖迟到快照响应、乱序 ingest 清空 outbox、排队气泡渲染和 checkpoint 的运行水位；原有 held 附件与来源恢复测试继续通过。新增 Web 回归的前 16 项放回旧实现时 14 项失败，恢复修复后通过。
- 本地 `go test ./...`、Web 全量测试及类型检查、Android `:core:test`、iOS `swift test` 通过。Android 首轮全量有一项既有 `idleBudgetDoesNotReclaimAnActiveConsumer` 超时，单独重跑及完整复跑均通过，未改该测试或延长超时。
- 隔离链路使用当前 checkout 构建的本地 server / daemon、临时账户、独立数据库和 tmux socket，以及真实 Codex（gpt-6-luna、low）。合成加密客户端经 server 向 daemon 发送消息；通过测试 tmux 中的本地草稿阻止立即提交，采样空快照与排队快照，再清除草稿，确认已验证事件包含 SUBMITTED 和 turnEnded。将这组真实快照及事件送入 Web 的生产 reducer / currentDerived，旧排队快照未复活气泡，旧空快照未隐藏后续新入队项，完成后的新快照保持无排队项。临时脚本、会话和环境已清理。
- 上述链路由调试脚本触发，不是产品界面验收。Chrome 访问宿主不可用，未做浏览器直接操作；未覆盖 Android / iOS 界面、真机或线上业务会话，也未借用日常账户。

## iOS 上架准备与管理端账户删除（2026-11-06）

基于 `33913a1b` 后的独立任务 checkout，协议仍为 13。增加当前管理端确认删除整个中继账户的 RPC、iOS 确认页与公开隐私入口；首次使用页也提供隐私政策链接。界面稿出了新一版（v57）。这里记录候选源码的自动与截图验收，不代表线上服务已更新或 App Store 审核通过。

- Go `go test ./...` 全量通过。账户删除的九组场景覆盖正确管理端、普通客户端、登录域签名、篡改、账户绑定、过期或其他设备挑战、成员链变化与事务回滚；成功后核对会话/事件/图片/偏好/通知目标删除及其他账户保留，拒绝旧 token 重用与删除后的迟到写入。临时绕过删除域签名验证时，登录域签名拒绝用例按预期失败；恢复验证后九组全部通过。
- Swift 包 99 个 suite、637 项通过，包含调用真实临时 Go 中继的 Swift 删号签名、前台门控与失败后本机身份保留。iOS App 在 iOS 27 模拟器上以 ad hoc 签名运行，46 个 suite、420 项通过。无签名测试包曾因无法使用钥匙串（`-34018`）失败，保留签名后复跑通过；普通不含钥匙串测试的构建可关闭签名。
- 网页类型检查通过，95 个文件、1,420 项测试通过。设计稿读取测试已随文件改名更新。Android 核心 464 项测试通过、Debug Kotlin 编译通过。核心缓存测试原来假定两个临时订阅的回调固定有序，现以活跃订阅就绪信号同步，并验证空闲预算与活跃消费者保护，不再假定是哪一条空闲历史先被回收；产品缓存行为没有修改。
- 原生模拟器截取并检查两张 1206 × 2622 iPhone 图和两张 2064 × 2752 iPad 图，内容来自虚构示例账户，显示原生主页与会话；已上传商店草稿。iPad 截图使用正式显示名。终端字形测试图没有作为商店截图上传。
- 公开隐私政策通过 `public_scan.py`，联系入口使用项目公开支持页。修改过的协议代码已在 Go、Swift、TypeScript、Java/Kotlin 四端重新生成。复核发现的设计稿旧路径、公开扫描与未暂存文件问题均已修正，修正项复核通过。

删除验证使用隔离账户与临时数据库，没有删除日常账户或原始 CLI 文件。未通过原生界面点按执行实际删号，未验证真机 VoiceOver 或新增物理设备链路；原生交互工具未连接，删除界面的证据为构建与自动 RPC 检查。候选版正式分发、线上接口更新与完整审核访问方式仍需另行核对。

### Codex 图片首发与启动提示反馈（2026-11-06）

基于 v0.54.2 的独立 worktree，修改 daemon 的 Codex 就绪/输入框解析、删除启动等待的时间猜测，并修复网页启动提示，协议及产品版本不变；本任务只本地提交，不推送、发版或部署。

- 启动预览根因：现场 daemon 的贴图阶段早于对应 Codex 进程正式 TUI 初始帧，进程归属通过 tmux pane 的父子 PID 核对。该版 StartupDraft 使用关闭图片粘贴的纯文本编辑器；旧 daemon 只认普通提示符，将其误判为空闲，再等固定三秒就贴图。预览没有可匹配的状态行，图像所有权检查和清理均失败，正文与 Enter 都没有写入。用正常 JPEG 加受控启动网络延迟，在 v0.54.2 二进制上复现相同的原始路径残留和 NEEDS_TERMINAL / input_changed；相同条件下修复版等到初始化后投递，客户端收到完整文字、图片、SUBMITTED、回复和轮次结束。延迟仅施加在隔离 CLI 的网络代理，不修改日常 CLI 或配置。
- 另一个共用解析问题：Codex CLI 0.166.0、GPT-6.1-Sol medium、95×59 的隔离 tmux。新建会话首条图片加文字时，图片已显示为 `[Image #1]`，底部却短暂由配置状态行换成原生 `tab to queue message … 100% context left`；daemon 报 `NEEDS_TERMINAL / input_changed`，没有写文字和 Enter。新增 Go 回归在旧实现中同时复现已识别图片和未识别路径的错误，网页渲染回归也复现了同一首条输入同时显示失败和「已送达电脑」。
- 修复后的真实链路：通过 `ios/scripts/dev-env.sh start --no-account` 启动当前 checkout 构建的本地中继；临时 authority、独立设备账户、状态目录和 tmux socket。Go 加密客户端通过 server → daemon → 原生 Codex 新建会话并发首条图片加中文文字；返回客户端的事件包含完整文字、正确上传图片 ID、SUBMITTED、模型回复和轮次结束。另在测试会话增加延迟启动的合成 MCP 进程，原生底部提示切换期间也能投递。
- 失败和重发：调试操作仅把隔离环境中已完成上传的图片替换为不可读夹具，真实 CLI 因而留下路径；daemon 清空所拥有的路径，报告 FAILED / image_not_recognized，没有提交文字。重新上传并以新输入 ID 重发后，完整文字和图片均进入 CLI；重复同一输入 ID 的传输请求只产生一条用户消息。已有会话的纯文字发送，以及真实 shell 工具运行期间插入图片加文字，也核对了 SUBMITTED、用户消息、回复和轮次结束。
- 本轮真实操作由 Go 调试客户端触发，不是浏览器或手机界面点击。网页误报由真实 SessionPage 渲染测试验证；Android、iOS 的启动提示原本已处理失败状态，本轮未改动，也未跑其原生测试。未重跑真实 Claude Code / Antigravity 消息链路。
- 现场会话只有一个输入请求，没有第二次入队或已提交记录；网页失败首条提示的重复渲染能独立产生截图中的「已送达电脑」，不能把它当作另一条消息已进 CLI 的证据。启动预览问题由正常 JPEG 复现；不可读图片故障注入只用于验证安全失败和重发，不表示原始文件损坏。

自动检查：`go test ./...` 通过；网页全量 95 个测试文件、1,422 项测试及 `pnpm typecheck` 通过。临时中继、测试 daemon、账户状态及 tmux server 均已清理，日常 daemon 和会话只读，线上服务未改动。


### Codex 启动判断复核（2026-11-06）

源码和实测结论修正见 [codex-notes](codex-notes.md#10-屏幕和输入)。本节保留正式会话漏判的实证；对应生产判断和后续回归见[有界等待与清理](#codex-loading-有界等待与清理2026-11-06)。

- 本地 `dev-env.sh start --no-account`，独立账户、daemon、tmux 和每个 CLI 各自的 CODEX_HOME；只从已有配置复制认证供真实 CLI 使用，不复制日常权限和 TUI 配置。登录 shell 会忽略客户端传入的会话环境，测试因此用隔离 CLI 包装器显式指定 CODEX_HOME，并核对实际欢迎头、底部和原生记录。
- 默认权限且 `tui.status_line=[]`、on-request/workspace-write 且关闭状态行、on-request/read-only 且关闭状态行，以及独立 v2 profile（fixture.config.toml，on-request/workspace-write）加显式 --model 且关闭状态行，均完成首条图片加中文文字、已有会话纯文字消息。加密客户端收到原始文字、图片上传 ID、SUBMITTED、回复和轮次结束；屏幕在没有 permissions:/model: 行时仍为 ComposerReady=true。关闭状态行时的上下文计数使当前 loading 正则不匹配；新增真实 read-only 屏幕夹具和回归测试保留该场景。
- 确定反例：on-request/read-only、状态行仅配置 git-branch、工作目录没有 Git 分支。先正常完成两条消息，再用隔离终端 F2 查看两条警告，左右切换后 Esc 关闭。底部变空，当前解析器立刻给出 Loading=true、ComposerReady=false；再经加密客户端发送文字，只出现 QUEUED，没有进入 CLI。此时正式会话的既有对话仍在画面中，不能称为启动预览。
- 额外验证原生命令能力：在受控慢启动的 StartupDraft 中仅粘贴 `/status`，没有命令菜单；正式应用接管后同样的粘贴会打开原生命令菜单。两次都只用 Ctrl-U 清空并核对恢复空输入框，没有按 Enter、提交模型消息或改变 CLI 设置。源码中 StartupDraft 使用 plain_text 配置，关闭 popups_enabled 和 slash_commands_enabled；正常 composer 打开这些能力。这是可验证的能力差异；该探测不纳入产品方案，生产路径不写入菜单探测字符。
- 上述操作由 Go 加密调试客户端及独立 tmux 调试键触发，不是网页/手机直接界面验收。没有操作日常会话、重启日常 daemon 或修改线上服务。测试账户、临时 CODEX_HOME、CLI 和 tmux server 均已清理。

复核分支已无冲突 rebase 到 `33913a1b`。重跑 `go test ./...`、网页 1,422 项测试和类型检查均通过；该轮提交只补证据和回归，没有改变生产逻辑；空底部问题的处理见下一节。


### Codex Loading 有界等待与清理（2026-11-06）

本次在前述复核分支上修改 daemon 和 Codex 输入解析，没有增加接口、配置项、菜单探测或协议字段。判断规则以 [architecture §6](architecture.md#6-接入-codex) 为准，CLI 自身的生命周期例外见 [codex-notes §10](codex-notes.md#10-屏幕和输入)。

- 单元回归覆盖文字/图片、有/无快捷键底部：首次候选画面等待有上限，正式空状态行首发在上限后能提交；确认后同样画面不再等待；本地终端输入也计入确认，UNCONFIRMED/FAILED/QUEUED 与复制的 fork 历史不计；重新启动 CLI 清除确认，daemon 重启从最近的 resumed 边界恢复确认。额外覆盖已确认进程后来忽略 Enter 时仍报告 UNCONFIRMED、不会自动重发；图片拒收时无论之前是否确认过，都清空所拥有的路径并报告 NEEDS_TERMINAL。无底部时读取完整尾部，未知文字不被截掉；已有外来草稿保护、图片确认及其他 CLI 回归保留。
- 真实链路使用当前 checkout 构建的 `dev-env.sh start --no-account`，独立 RA_DEV_DIR、账户、daemon、tmux、工作目录和各 CLI 的 CODEX_HOME，真实 Codex CLI 0.166.0 / GPT-6.1-Sol medium。所有消息由加密 Go 客户端经过 server → daemon → CLI，再检查回到客户端的完整文字、图片上传 ID、SUBMITTED、回复和轮次结束。
- 正常慢启动图片首发：仅对隔离 CLI 的网络连接增加延迟，观察到 StartupDraft；正常初始化后图片、中文正文和回复完整确认。随后普通已有会话发送纯文字及图片，均不重新等待 Loading。
- read-only + 空状态行反例：先完成一条输入，再通过隔离终端查看并关闭警告，使底部为空、原始屏幕分析仍像 StartupDraft。后续文字和图片均在首次等待上限之前进入提交阶段并成功确认，没有再次卡在 Loading。
- 空状态行新会话首发正常图片：会话尚无任何确认提交，初始化后清除测试警告，候选画面持续为空。相对首次观察到候选画面约 20.908 秒后进入贴图阶段，文字、图片与回复成功确认；后续文字和图片不再等待。
- 有界等待后的拒收兜底：同样的新会话与空状态行，调试操作只把隔离环境中已完成上传的图片替换成不可读夹具，强制真实 CLI 把路径当作文字。约 21.05 秒后进入贴图阶段，图片未被识别时只清理本消息拥有的路径，客户端收到 NEEDS_TERMINAL / image_not_recognized；终端恢复空输入框，稍后未出现残留路径，没有正文、Enter、用户消息或 SUBMITTED。重新上传正常图并手动发新请求后成功。这里是文件故障注入，不表示原始 JPEG 损坏，也不声称该次拒收发生在真实 StartupDraft 内。网络延迟及缓存 I/O 阻塞的前两种测试设置均先进入了正式 composer，不能算作 StartupDraft 超过上限的拒收证明，未计入该分支通过结果。
- 操作属于 Go 调试客户端和独立 tmux 调试键，未做网页或手机直接界面点击；只在测试环境处理启动 hook 信任和查看/关闭警告，没有向日常会话发送按键、重启日常 daemon 或修改线上服务。CLI 内部命令中心新建、原生 /new /resume /fork 切换的整条真实链路没有在本轮重跑；它们仍遵守逐条记录确认，命令中心例外的无意图文本及图片拒收由单元测试验证保守结算。临时 CLI、认证副本、账户和 tmux server 均已清理。

## iOS collection 聊天列表（2026-11-07）

版本：基于 `0f84e7f0` 的未发布工作树。环境：iPhone 18 Pro 模拟器，iOS 27.0；合成数据，无中继、daemon、真实 CLI 或日常账户。没有使用真机。列表设计见 [iOS 客户端](ios-client.md#聊天列表)，回归入口和诊断字段见 [development](development.md#ios-卡顿诊断)。

**复现尝试**：替换前用原聊天界面显示 140 条长短混排消息：每四条一条长回复，含 26 段正文、80 行代码和 12 行表格；实测单行最高约 2,310 pt，列表估计高度约 103k–105k pt。测试将 viewport 固定为 609 pt，240 次跨越 36,765、39,000、88,000 pt 及相对位置的边界，含动画定位；没有复现单轮次内的高度振荡，最后 500 ms 没有新增诊断事件。随后用临时 Debug harness 挂载原 `ScrollView` / `LazyVStack`，在同一合成数据上执行十次原生快速上下滑动及回到底部；测试完成，没有复现该振荡。临时 harness 已删除。程序定位与原生手势两种尝试分别记录，不把前者算作触摸或减速验收。

**新列表的自动测试与原生 UI 操作**：

| 行为 | 证据 |
|---|---|
| 长聊天打开在末尾，短聊天从顶部开始 | `ChatCollectionTests.opensAtEndAndShortChatsStartAtTop` |
| 新行及同 ID 回复增长时跟随；回看不被拉回 | collection 测试断言 offset 和可见行 y；tracker 测试覆盖 28 pt slack、viewport 变化；原生快速滑动包含减速 |
| fresh、away 和回到底部 | collection 测试断言新增计数、前插不计新消息、跳转清零；原生 UI 等待提示出现并点击，核对提示消失 |
| 历史前插保持位置 | 插入含 1,600 pt 行的前缀后，存活可见行的屏幕 y 偏差小于 1 pt；既有 `SessionModel` 测试覆盖手势期间推迟历史 |
| 定时任务跳转 | 实际 `ChatPane` 测试以 run ID 找到目标，故意禁用 seq fallback，断言该行顶部与 viewport 顶部偏差小于 1 pt；另测挂载前排队的跳转 |
| safe-area 输入区、键盘、选择与行高度变化 | 原生 UI 展开／收起代码、输入草稿、拖动直到软件键盘消失、长按打开选择文字页并关闭；collection 测试直接改变 SwiftUI 行状态并核对 cell 自适应及回看位置；混合行测试含计划预览、表格、打开的 dock、流式回复和 viewport 变化 |
| 宽屏及外观 | 1,024 pt 宽窗口断言正文宽 760 pt 且居中；普通文字的亮／暗色和大号辅助文字的暗色布局截图已检查；稳定行更新 SwiftUI environment 的测试通过 |
| 诊断与布局稳定 | 609 pt 压力测试先遍历 cell 建立尺寸缓存，再运行同一边界序列，最终约 86.9k pt；保存环形缓冲附件，检查近期 layout scope 计数和静止阶段计数，无持续布局风暴；watchdog 实现未改 |
| 其他端与协议 | 没有改协议、Android、网页或共享产品版本；生成代码检查与 `go test ./...` 通过 |

`ios/scripts/check.sh` 最终通过（含 436 个 App／模拟器测试），`go test ./...` 通过。末次原生 UI 验收没有新增 stall 文件。

**边界与异常**：首轮新列表原生自动化期间有一次恢复的 3.53 s 主线程停顿；报告时没有活动的已测量 layout scope，近期只有 49 个 layout scope，内容高度没有交替，时刻与 XCTest 查询 collection 元素重叠。这不是已知的单轮次布局振荡复现，也不能据此证明停顿由测试工具造成；报告保留，末次完整验收没有再次出现。没有覆盖 iPhone 13／iOS 18.5、真机交互收键盘的逐帧 lag 像素对齐、表格／计划预览的逐个手工点击，以及 server → daemon → 真实 CLI 的端到端操作链。

### iOS App Store 自动发布（2026-11-08）

按北京时间记录，产品源码为 `v0.56.3`，构建号 `164`，源码提交 `d3cc18321627`。发布工具独立从 main 读取，具体操作和维护入口见 [development · iOS App Store 自动发布](development.md#ios-app-store-自动发布)。

- GitHub Xcode 27 runner 完成 Swift 包测试、分发签名归档和 IPA 上传；Apple 完成该构建的处理。本机也导出同一 tag 的签名 IPA，核对 bundle identifier、产品版本、构建号、源码提交及 codesign 签名，归档和导出的 IPA 信息一致。
- Swift 包测试串行运行，保留真实登录取消测试的两秒断言；本机完整通过。发布策略 Ruby 回归为 9 项测试、38 个断言，覆盖已送审重跑、较新版本与旧版在审时拒绝、构建号匹配、凭据错误脱敏、只配置 App Release 目标、异常时原样恢复工程和实际语言的更新说明。`go test ./...` 通过。
- 云端首次送审被缺少更新说明挡住后，使用修复后的同一发布入口复用已上传构建，为已有商店语言写入 tag 更新说明并完成送审。Apple API 核对为 `WAITING_FOR_REVIEW`、`AFTER_APPROVAL`、build `164`；不覆盖截图、商店资料或地区。
- 仓库自动触发开关已启用；[云端重跑记录](https://github.com/Lewin671/remote-agent/actions/runs/42461451644)验证已送审版本的幂等处理。发布工具变动未单独递增产品版本。

本轮验证发布链路，不包含新的手机界面或真实 CLI 端到端验收。Apple 审核结果仍待其处理；当前版本已设置审核通过后自动发布。

### Web 单独上线（2026-11-08）

按北京时间，使用 `scripts/ship.sh --web-only v0.56.3` 从正式 tag 的干净 checkout 构建并部署 Web。Cloudflare 生产/main 原先为 `v0.56.0`（`2b486de`），部署后独立查询确认最新成功提交为 `d3cc183`，与 `v0.56.3` 的 `d3cc18321627efbd6760927d6ece0193f1ccc35f` 一致。前后协议版本均为 13。

发布工具回归 47 项及 `go test ./...` 通过。新增隔离测试确认只更新 Web 时不调用 SSH、daemon 或公共页面 HTTP；协议变化时在部署前停止。实际上线仅运行 Web 阶段，没有更新或重启中继及本机 daemon。构建、上传、Cloudflare 生产提交校验均成功；临时 tag checkout 已清理。

此前公共页面直接请求返回 403，本轮按工作流停止该访问路径，以已认证的 Cloudflare 控制面完成部署及校验，没有重试页面访问或声称完成浏览器界面验收。使用方式见 [development](development.md#连接-server-和网页)。

## 空闲自动结束会话（2026-11-08，基于 v0.56.4 的未发布分支）

daemon 设置新增 `idle_close_minutes`（默认 6 小时，可设 1 小时到 7 天或关闭），退出状态新增 `SessionState.idle_closed`，`detail` 仍为 `stopped`；只是增加字段，旧客户端把它显示成手动结束，协议版本不变。设计见 [architecture §13](architecture.md#13-daemon-设置与远程新建会话)。

| 检查 | 结果 |
|---|---|
| `go test ./...` | 全部通过；新增 `internal/daemon/idle_close_test.go`（关闭与原因持久化、元数据先于事件的恢复、运行中/审批/排队/后台/定时/刚打字时不关、用量事件不算活动、设置校验与关闭），`internal/tmux` 用真实 tmux 核对 control-mode client 的 `client_activity` |
| 网页：`pnpm typecheck`、`pnpm test`、`pnpm build` | 通过；95 个文件、1510 项测试 |
| Android：`./gradlew :core:test :app:testDebugUnitTest :app:lintVitalRelease` | 通过 |
| iOS：`ios/scripts/check.sh` | 通过；RACore 648 项，App 在模拟器上构建并跑完单元和 UI 测试 |
| 隔离环境：`ios/scripts/dev-env.sh start --no-account`，`go run ./scripts/acceptance-idle-close` | 本 checkout 构建 server/daemon，临时账户、独立数据库、状态目录与 tmux socket，真实 Claude Code（Haiku）。加密客户端读到默认 360，设为关闭和 2 小时成功、30 分钟被拒；把设置文件改成 1 分钟后，会话回复后空闲 1 分 23 秒被关闭，客户端取回 EXITED + `idle_closed`，tmux 会话已不在；向已关闭的会话发消息自动恢复并得到回复，之后再次空闲关闭 |

没覆盖：三端设置页和结束卡片没有截图或真机目视；本机 attach 着终端打字推迟关闭只有单元测试；没有实测 Codex 和 Antigravity 的空闲关闭（关闭和恢复走与手动结束相同的路径）。

### 网页按 client-v58 重画（2026-11-11）

环境：隔离的 `RA_DEV_DIR`，从本分支构建的本地 server 和 daemon，网页由 Vite 开发服务器提供；在本机 Chrome 里新建账户、用配对码加入这台电脑，经 server → daemon → tmux 操作真实 Claude Code 2.1.322。全部是直接界面操作。

- 已看过（手机宽 430 和宽屏 1280）：未登录入口、新建账户、添加设备与核对图案、主页（空、一件审批、空闲）、在主页终端卡上允许、新任务（一句话、选项目、项目设置、审批模式）、会话聊天、⋯ 菜单、加号菜单、终端、宽屏并排、提问卡并作答、设置首页、电脑详情、账户安全、连接检测、定时的空列表和新建表单
- 暗色只看过：空主页、等待审批的会话、终端、新任务、设置首页
- 未验证：计划卡、终端弹窗、图片和文件的发送、相册一起选视频、有结果的定时任务及其详情、多台电脑、额度告急、恢复与交接各流程、断线状态、手机浏览器和已安装的 PWA；这些只过自动测试（`pnpm test` 1522 个用例）

### iOS 按 client-v58 重写界面层（2026-11-11）

环境：隔离的 `RA_DEV_DIR`，`dev-env.sh start --no-account` 从本分支构建本地 server 和 daemon；自建的 iOS 27 模拟器，App 作管理端，电脑用配对码加入；真实 CLI 是 Claude Code。操作由临时 XCUITest 直接点按和键入，只有建账户用了 DEBUG 入口、收起键盘用了一次调试信号。

- 已走通：添加设备并核对图案；新任务（选 CLI、改模式和模型、发送、在新目录里开始）；主页终端卡上允许；停靠区拒绝并填理由；提问卡作答；聊天和终端互切；⋯ 菜单重命名；结束再恢复；新建定时并手动运行一次，结果出现在列表和详情；设置里的额度读数和连接检测
- 各画面另用三组示例数据在亮色、暗色和特大字号下截图对照过界面稿；iPad 只看过 13 寸竖屏
- 未验证：真机（玻璃、触感、键盘弹出时的布局）；iOS 26 以前的系统（半透明替代只在 DEBUG 下强制看过）；iPad 横屏和分屏、iPhone 横屏；App 用配对码加入别人的账户、恢复码、交接与接管的完整流程；图片、文件和相册视频的真实发送；Codex 和 Antigravity 会话；定时任务按时间自动触发
- 和规范的出入：宽屏没有做窗口灰底上的白纸、侧栏选中行的小卡和桌面密度；宽屏的 ⋯ 菜单仍是底部弹层；电脑卡不写 daemon 版本（电脑没有上报）

### Android 按 client-v58 重画（2026-11-11）

环境：隔离的 `RA_DEV_DIR`，`dev-env.sh start --no-account` 从本分支构建本地 server 和 daemon；自建模拟器装独立包名的 debug 构建，经 `adb reverse` 用 `127.0.0.1` 连中继，App 作管理端，电脑用配对码加入；真实 CLI 是 Claude Code。操作全部由 `adb shell input` 和 uiautomator 直接点按界面完成。

- 已走通：新建账户和恢复码；添加设备并核对图案；新任务（选目录建项目、换 CLI、改审批和模型、发送）；主页终端卡上允许；停靠区拒绝并填理由；提问卡作答；聊天和终端互切；⋯ 菜单重命名；结束再恢复；新建定时并手动运行一次，结果出现在列表和详情；设置里的电脑卡、额度读数、连接检测、账户安全和电脑详情；横屏宽屏的会话和主区域里的新任务
- 各画面另用示例数据在亮色和暗色下截图对照过界面稿；规范第 8 节要求逐字一致的文案用脚本核对过
- 验收后改的四处只过了自动检查，没有在设备上再点一遍：额度行统一写「剩 N%」（iOS 额度页的进度条同步改为画剩下的部分）；新任务发出后会话接替该页，返回直接回到来处（网页同改）；定时详情进入时没有结果，第一个结果直接显示（三端同改）；设置子页统一成纸底灰卡
- 未验证：真机和平板（键盘、动画、手势；新任务从底部弹起的动画没有录屏）；交接管理权和恢复申请的完整流程；网页或 iOS 加入同一账户；推送通知（独立开发包没有启用 Firebase）；App 更新流程；图片、文件和相册视频的真实发送；Codex 和 Antigravity 会话；定时任务按时间自动触发

### 新界面的第二轮验收（2026-11-11）

另一个 CLI（Antigravity，gemini-3.8-flash）按任务书独立验收网页和 Android，只验收不改代码；它报的每一条由人看截图确认后才改。

- 网页：演示数据（`?demo`、`?entry`）下手机和宽屏、亮色和暗色逐屏截图。确认并修掉四处：会话行第三行套上了电脑卡的样式、等待圆点被拉成竖条、新建账户和恢复页的主按钮撑满整屏、从顶栏打开的弹层被底栏盖住；另修切换项目范围后不回到顶部。前三处同因：样式表里的短类名被两个组件各用一次。`web/src/styles.test.ts` 现在拦这一类。修复后在本机 Chrome 里重截确认
- Android：自建模拟器上重新生成全部示例数据截图，再装包直接点按（真实 CLI 用 Codex，没走审批和提问）。确认并修掉：选目录页的旧画法（电脑选择、多余的取消、确认按钮在列表末尾、路径丢开头的斜杠）；新目录的摘要里完全放行不是红字；设置页的版本分组、通知权限提示和两处缺的省略号；⋯ 菜单的模型显示内部 ID、单台电脑仍写电脑名；滚动页顶部硬切；说明文字左边距不一。其中路径、电脑名、模型名称和选目录页的画法三端同改
- 没采信的：设置页滑到底被导航条挡住（模拟器上实测没有）；时区改成选择器（既有设计）；200% 字号下终端卡挤（截图里没有截断或重叠）
- 未验证：iOS 这一轮的改动只看了选目录页的模拟器截图，其余只过了测试和构建；iOS 17 上没有滚动页顶部渐隐；网页选目录页的新画法只过了测试；Android 分段控件在电脑名很长时的横向滑动

### Android 和 iOS 的动效（2026-11-11）

按 design-system 第 4 节「动效」实现：两端各一组共用的时长和曲线，发送键、输入框增高、新气泡、状态小字、停靠卡、分段滑块、主页行的状态图形，触感只留发送和允许 / 拒绝。

- Android：自建模拟器加隔离的本地环境和真实 Claude Code，`screenrecord` 录屏后逐帧看；模拟器按原速会掉帧，另用系统动画缩放 3 倍和 5 倍慢放区分掉帧和设计问题；动画缩放为 0 时 Compose 把全部动画（含淡入）直接切到终态，比规范的「只留淡入淡出」更严，以系统为准
- iOS：自建模拟器录屏，逐帧看过发送、气泡进入、停靠卡出现、已答复收成一行。列表追加时直接跳到底再播放进入动效，不做滚动动画
- 未验证：触感（模拟器上观察不到）；iOS 的状态小字只做了交叉淡入，没做高度收拢；iOS 的减少动态效果、停靠卡折叠、「回到最新消息」没有逐帧看；Android 停靠卡折叠在最后一次修改后没有重录；Android 底部弹层用的是 Material 自带时长，没有实测；真机
- 同一轮：项目设置弹层只显示当前 CLI 的一套设置（定时任务详情的「在哪运行」是唯一能改任务 CLI 的地方，保留分段）；输入框占位文字不再随工具启停切换


### Android 的 CLI 标（2026-11-11，基于 v0.63.0）

按 design-system 第 5 节「CLI 的标」把三个标移植到 Android：会话行第三行行首（列表里不止一种 CLI 时，代替 CLI 名字）、新任务的 CLI 胶囊和选 CLI 的弹层、会话 ⋯ 菜单第一行、设置里电脑卡的额度行和电脑详情页的账户额度行。

- 自动检查：`./gradlew testDebugUnitTest` 通过（`metaLine` 不再写 CLI 名字，`SessionRowText.agent` 另给标；测试同步）；`assembleDebug`、`assembleDebugAndroidTest` 通过
- 示例数据截图：本机 API 36 模拟器（只读副本）上跑现有的 `V58HomeGallery`、`V58SessionGallery`、`V58WideGallery`、`V8Gallery`，看过主页行（亮色、暗色、200% 字号）、新任务（亮色、暗色、选 CLI 的弹层）、会话 ⋯ 菜单、设置的电脑卡和电脑详情页的额度行；三个标的大小、与文字的间距和对齐都看过。没有人工点按，也没连真实 CLI 和本地 server
- 没验证：Codex 和 Antigravity 的真实会话；读屏（行的朗读文字里 CLI 名字在状态和预览之后、位置之前，没有用 TalkBack 听）；真机；项目设置弹层里的 CLI 分段控件和定时任务里写 CLI 名字的地方没加标（分段控件放不下图形，网页也没有）

### 网页性能审计（2026-11-11）

一台 Intel 台式机上的无头 Chrome（CDP，手机档位 390×844、CPU 降速 4 倍，宽屏档位 1440×900）做计时，演示页生产包，基线是 v0.60.8 的包，同一次测量里两个包交替各跑 5 次（`pages`、刷新偏移各 3 次）；本机 Chrome 和隔离环境（本地 server、daemon、tmux，Claude Code Haiku 真实会话）只做功能验证，不报计时。基线之后 main 又有改动（`useWidth` 改回调 ref、宽屏弹层不画拖动条），修改后的包在其上重定基线，所以修改后的数字里含这些。

**进会话与占位**：`History.loaded` 原来既是「最新一段到了」也是「全部到了」；现在 `ready` 表示前者（缓存整段读完、server 没有更多时也算），聊天在 `ready` 后就画，更早的记录在后台补齐后并入列表上方，屏幕上的行不动。占位在行已画出、每行都与列表记下的高度一致、停在底部并且高度一帧不变后才换成真实内容。`fetchEvents` 在重连时被切断的第一轮不再丢（加了测试：约十分之一的刷新里这一轮被放弃、`loaded` 一直不为真，列表靠 1 秒静止的兜底露出）。数字（中位数，范围）：进入 40 轮会话的占位时长，手机 317 ms → 267 ms，宽屏 183 → 150 ms；直接刷新，手机 433 → 400 ms，宽屏 250 → 233 ms；先显示最新一段、1.5 秒后并入更早记录的场景，手机 1722 → 713 ms 显示、宽屏 1333 → 364 ms，且宽屏的一次位置跳变没有了（1 → 0）。**没达到**协调者的目标（手机 ≤ 150 ms、宽屏 ≤ 60 ms）：剩下的时间是 Virtuoso 初始化链（约 6 帧测不到高度再逐帧测量），主线程是空闲的，不是计算；要再降得换掉虚拟列表的初始化方式，这一轮没做。

**非首屏页按需取**：设置、账户安全、定时任务三个页面各成一个文件，页面稳定后按空闲逐个提前取好；service worker 一并保存（HTML 里一个 `on-demand-files` meta 列出文件），`vite:preloadError` 在 `chunks.ts` 统一处理（取不到就丢掉保存的页面、整页重载一次）。入口体积（raw / gzip / brotli）：1,065,579 / 320,359 / 268,840 → 990,429 / 299,023 / 253,310 字节，约小 7%（全部文件合计反而大 0.7%，因为多了几个文件的头）。「手机 + Fast 4G」首次打开主页出现：670 → 654 ms（Lighthouse slow 4G：1977 → 1894 ms），第二次打开 220 ms 不变；脚本执行时间不变（237 ms），所以这一项对首屏的帮助比预期小，主要是少下 15 KB。打开这些页面：占位帧数 0（`pages` 场景，手机 4 倍降速），从点击到页面出现 29–88 ms，基线 22–28 ms，多出来的是第一次取文件和执行。中途出现过的一次回归：文件已取回后路由不走过渡，React 对第一次渲染的懒加载部分先画占位并至少保持 300 ms（18 帧「读取中」），现在所有这类路由都走过渡。

**流式输出的成本**：对方每 50 ms 一条、持续 30 秒，手机档：每条事件的脚本时间 13.5 → 9.8 ms（−27%），宽屏 6.8 → 5.5 ms（−19%）；强制重排每条 1.7 → 1.3（手机）、2.5 → 1.9（宽屏）；布局次数每条没变（2.6 → 3.0、3.5 → 3.5），虚拟列表每追加一行至少两次布局。**没达到**「降到三分之一」的目标。改了什么：虚拟列表的保存位置并进一帧一次、跟随时不做；贴底改成用 ResizeObserver 交来的尺寸而不是再读一遍；`isSkeleton`、`quietSpans` 不再每条事件把历史扫一遍。还没做：每一行在每条事件上都重渲染（`d` 每条都变，行没有 memo），`timeline`、`derive` 仍是 O(N)。

**小项**：输入时每个键的布局次数 3 → 1，强制重排 2 → 0，样式重算 4.4 → 2.4（手机），`cloneNode` 1 → 0（`Swap`、`useMarkSwap` 只在换键的那一次渲染里复制和量；`useAutoGrow` 一次变化量一次）；分段控件滑块先读后写，宽屏强制重排每次 1.5 → 1.0；隐藏文件输入框用 `memo`，React 19 每次渲染重写 `type`、`name` 不再发生（演示页里基线也没抓到这类写入，所以数字是 0 → 0，靠代码和测试保证）。50 次来回切换后强制 GC 数 DOM：游离节点增长在基线和修改后都是 1 到 44 之间浮动、稳态都是 250 到 300 个，没有随次数增长，没发现泄漏。

**贴底（往上翻了就不被拉回）**：用户反馈在 10 条以上的会话里往上翻 400px，新消息一到页面又滚回最底。在 main（v0.61.1）上用隔离环境和真实会话复现：用脚本改 `scrollTop` 往上翻（没有滚轮、触摸、按键事件），对方再发一条，页面立刻滚回底部（3233 → 3730 → 3799）；离底 70px 也会被拉回；用滚轮真实往上翻 250px 则不会。路径有两条：`stick` 只靠滚轮、触摸、按键、指针事件才变成「不跟随」，别的方式（页面内查找、焦点在输入框外按 PageUp、脚本）翻上去的它不知道；虚拟列表的 `followOutput` 又用自己对「到底了」的判断，比聊天自己的底多出几十像素，所以离底 60 到 100px 也被拉回。改成：没有任何尺寸变化可以解释的向上滚动也算用户翻的；`followOutput` 只看 `stick`；离底 60px 以内仍算贴底（一两行，没改）。修后同样的脚本翻 400px、70px，新消息、工具行、审批停靠卡到达都不再拉回，「N 条新消息」出现；普通列表（≤ 100 行）和虚拟列表都验证了，加了测试。用户自己发消息时：当前代码也不把页面拉到底，只出现「回到最新消息」，和协调者说的「自己发消息回到底部是对的」不一致，没改，留给决定。另：agy 那份报告的脚本里 `scrollTop` 是脚本直接赋值的，正是上面第一条路径。

**刷新后画面稳定**：见下一小节。

**刷新后画面稳定**（2026-11-11，用户反馈整页刷新「好像还是有一点抖动」）：量法是页面里的 `PerformanceObserver`（`layout-shift`，带来源节点和前后位置）加每帧记录关键元素的包围盒（侧栏顶行、大标题和副标题、搜索框、侧栏会话行、顶栏标题和状态词、分段控件、聊天区、停靠卡、输入框、底部连接行）和它们的文字，刷新后记 4 秒。两处各量一遍：本机 Chrome 加隔离环境真实会话（暗色，1440×900 和 1180×760，会话页短会话、长会话、有审批卡、并排，主页，设置，定时列表和详情，有 service worker 缓存和清掉后各一次，每个场景 1 次，缓存是稳态：前一次打开已经写好）只做功能验证；演示页生产包在台式机上的无头 Chrome 里（每个场景 3 次，不限速和 Fast 4G，暗色，另有一组 Windows 的 User-Agent 看网页字体）：演示数据没有「缓存」这一层，所以下面第一类来源在那里量不出，只有并排（0.040 → 0，1180 宽 0.074 → 0）和设置（0.0003 → 0）有差别，其余场景修复前就是 0。本机真实环境中的累计偏移分值（CLS）修复前 → 修复后：1440×900 会话页 0.0037 → 0，并排 0.025 → 0，主页 0.0068 → 0，设置 0.0367 → 0，定时列表 0.0199 → 0，定时详情 0.0537 → 0.0002；1180×760 会话页 0.0053 → 0，并排 0.043 → 0，主页 0.0108 → 0，设置 0.0506 → 0，定时列表 0.0294 → 0，定时详情 0.0891 → 0.0003。缓存里不是稳态时（刷新前刚新建了会话）修复前更大：会话页 0.008 到 0.012，并排最高 0.084。每个场景刷新后头 150 ms 里，上述关键元素的文字和位置修复后都不再变，除了连接状态行从空白变成「已连接」。

按来源：
- **离线的缓存**（最大的一类，每个场景都有）：浏览器里存的机器都标成离线，所以刷新后第一帧全部会话写「未连接」、大标题写「没有等你的事」且没有副标题；约 50 ms 后变「电脑离线」，再过 40 ms 才是真实状态：副标题那一行（高 32）晚出现，把搜索框和整个会话列表推下去 32 px；「等你处理」的会话被移到列表最上面，其下的分组又被推下 72 px；顶栏状态词「· 询问」变成「等待审批 · 询问」；主页新任务框上方一条「xx 不在线 换机器」的提示（约 60 px）出现一下又消失；设置页的电脑卡在离线时没有额度行，上线后长出 116 px，把下面所有分组推下去。改法：列表到达之前不把任何一台电脑当作离线（`Remote.presence`、`Remote.awaiting`、`Remote.onlineOf`），行、大标题、副标题、顶栏状态词、新任务框、定时列表里的离线提示都按缓存里上次听到的状态画，不写「未连接」「电脑离线」；机器卡按缓存里它上次是在线还是离线画；列表到了才以真实状态为准，真的变了才变。
- **懒加载的定时页**：这一轮之前加的按路由拆包：侧栏的定时列表在文件到达前什么都不画，底部的「已连接」行和「会话 / 定时」切换从顶部跳到底部，772 px（0.0178）；占位改成同高的标题行和空列表。定时详情页的离线提示（54 px）出现一下又消失，同上一条。
- **并排的终端**：第一屏先按电脑上的窗口尺寸画，再适配本窗口、字体缩放，行高 14 → 13 → 7 → 14 px，分值 0.04 到 0.06（台式机 0.0402）。改为适配好的那一屏到了才显示（最多等 900 ms），淡入。
- **字体（排除）**：Apple 设备（Mac、iPhone）全用系统字体，不加载网页字体，不会因字体晚到重排；其他设备的 Inter 是 `font-display: swap`，首屏先用回退字体再换。在台式机上用 Windows 的 User-Agent、Fast 4G、首次打开和第二次打开量：会话页、主页、定时列表分值 0，设置页 0.0003（换字体时一个文字节点变宽），整块的位置没有变化，所以没改（试过预加载加 `optional`，量不出收益，已撤回）。
- **停靠卡晚到**：审批卡在第一帧之后约 65 ms（演示页上同样）才出来（要等事件），从下面滑入、把聊天区压矮 216 px；这时聊天区还在占位（`mo-hold`）下面，所以没有可见位移（分值 0）。没改。
- **晚到的小条**：「新版本已下载」「时钟不准」「恢复请求」「读取会话列表失败」这些横幅都放在列表上方，晚到时把下面推下去约 52 px。这次只在 service worker 刚下载完新版本的那次刷新里见到「新版本已下载」，常态刷新没有；没改，要改得先定横幅放哪里（不占位的位置）。
- **排除**：搜索框（会话数过 8 才出现）、分段控件宽度、「并排」晚到、⋯ 上的上下文提示、输入框草稿恢复、底部「已连接」条：这次的记录里这些元素首次出现后位置和宽度都没变。
- **没覆盖**：触屏手机的刷新（这一轮只量了宽屏）；更多会话（过 8 个时搜索框出现）的侧栏；带图片的会话；新版本横幅晚到的真实分值。

### 网页宽屏视觉重做（2026-11-11，基于 v0.61.3）

**范围**：网页 ≥900 宽的界面：四级表面、侧栏和主区域的版式、会话、新任务、设置及子页、弹层和对话框、定时、空状态，以及悬停、按下、键盘焦点、滚动条、选中色；手机版式不动。规范见 [design-system.md](design-system.md) 第 2、3、4 节的宽屏部分和第 6 节「宽屏」。

**怎么验的**（本机 Chrome 用扩展模式，开发服务器的演示数据 `?demo`，没有连真实服务器和 CLI）：
- 改前改后同一 URL、同一步骤各截一遍：1440×900 和 1180×760，暗色和亮色（`emulateMedia`），23 个画面：主页（全部项目、选了 foo、新任务里的 CLI 菜单、项目设置对话框、范围菜单、大标题下没有副标题）、会话（聊天、含代码块和表格的长回复、并排、终端、有审批卡、有提问卡）、⋯ 菜单、重命名对话框、移除项目的确认框、设置主页、电脑详情、定时列表、定时详情（有结果、已停下）、新定时、没有电脑的空账户。另用 `long`、`many`、`longcmd`、`queue-all` 几种演示数据在 1440 各看一遍（长标题、几十个会话、40 行命令、排队气泡）。对比图在 `tmp` 下的 `compare/`，不进仓库。
- 手机（390×844，暗亮各 17 屏：主页、多会话主页、聊天、长回复、终端、审批、提问、⋯ 弹层、新任务、范围弹层、设置、电脑、项目管理、定时列表、定时详情、新定时、空账户）改前改后逐像素比较：差异只剩画面里随时钟走的文字（会话开始时刻、「已运行 m:ss」），没有版式变化。过程中查出一处真问题：弹层打开时把焦点移进弹层，手机上会画出浏览器默认的蓝色外框，已改成只在宽屏移焦点。
- 交互状态用 Playwright 的真实鼠标和键盘截：侧栏行悬停和按下、「新任务」悬停和按下、审批卡「允许」「拒绝」悬停、⋯ 悬停、分段控件悬停、输入框和新任务框聚焦、设置里电脑卡和行悬停、Tab 键焦点环；并读了计算样式：选中色是蓝 28%、行和输入区的光标、`text-autospace: normal`、滚动条 `thin`、滚动超过 0 时主区域带 `data-scrolled`。
- 第二轮按反馈改了三处后重截：暗色下能写字的框（会话、新任务、新定时）加 1px 细边、稍亮的底和 `ink2` 的占位字；会话里的停靠卡（审批、提问、计划）与对话列同宽，按钮靠右、各至少 120，次要链接在同一行左侧；离线的电脑卡改成实心卡。用同一批画面（加上 `s-plan` 的计划卡）重截。
- `pnpm test`、`pnpm run build` 通过；新增 `views/wide-redo.test.tsx`（四级表面在暗亮两种主题下的取值、手机的页面底不变、路径中间截、代码块语言、弹层焦点循环和归还）。已有的 `schedules.test.tsx` 里宽屏提示条和卡片的圆角改为 10 和 14，`schedule-navigation.test.tsx` 里宽屏空状态多了一个按钮。

**没验**：
- 没连真实服务器、daemon 和 CLI，会话和审批都是演示数据；没在 Safari、Firefox 和 Windows 的 Chrome 上看过。`text-autospace` 只在支持它的 Chrome 上生效，别的浏览器没验。
- 滚动条是否「不占布局宽度」取决于系统设置：这台 Mac 的 Chrome 里 `offsetWidth − clientWidth` 是 0，系统设为「总是显示滚动条」或在 Windows 上，细滚动条（`scrollbar-width: thin`）仍占约 8–11px，没验。
- 没做性能和刷新抖动（CLS）的计时测量，这需要专门的机器。改动里没有晚到才出现、会把内容推开的元素：代码块的语言行、弹层的关闭钮、新任务的上下留白都是第一帧就在的，顶栏的细线画在内容上、不占高度；没有重新量过。
- 键盘：只试了侧栏的 Tab 顺序和弹层里的循环，没有用读屏软件听过。
- `docs/design/client-v64.html` 的宽屏画面没改，宽屏以规范和实现为准。

### 网页交互排查和宽屏新任务区（2026-11-11）

另一个 CLI（Codex，gpt-6.1-sol）按任务书独立排查，只排查不改代码：隔离的本地中继、daemon 和 tmux，真实的 Claude Code（Haiku）、Codex、Antigravity 会话，1440×900 暗色为主，记录每个可点控件的悬停、按下、键盘焦点和禁用四种状态。它报了 9 条，逐条对着代码和截图确认后处理：

- 改了：运行结束时侧栏列表下移约 23px（大标题现在总是留出副标题那一行的位置）；裁切容器里的行（设置的卡、弹层里的列表）键盘焦点环被裁（改成画在行内）；定时的时间输入框和下拉框没有焦点样式；会话 ⋯ 菜单和图片查看器里 Tab 会跑到背后的页面（接入和弹层同一套焦点处理）；弹层叠弹层时按一次 Esc 两层一起关（只有最上面一层收到）；侧栏定时任务的右键菜单弹在窗口中央（改为贴着那一行）；开关和审批卡标题没有悬停和按下反馈
- 没有项目时点侧栏「新任务」没反应：只在开发模式下出现（渲染两次时第二次读不到那次点击），线上包不受影响；改成两次渲染都读得到
- 没改：电脑离线后手机主页把等你处理的事写成「没有等你的事」。离线时这些事确实处理不了，电脑回来后会再出现；要不要在离线期间保留入口，是三端共用的状态规则，另行决定
- 新任务区在宽屏试过三种新画法（没有底色的句子、一排胶囊按钮、写信式表单卡），用户都不认可，已恢复成 v0.64.1 的句子加胶囊；只保留行为上的统一：项目、CLI、设置点开的都是贴着控件的菜单。暗色、亮色、悬停、有字和没字的状态在本机 Chrome 里用演示数据截图看过；Esc 分层有单元测试（`escape.test.tsx`），菜单里 Tab 8 次都在菜单内、右键菜单贴着任务行是在浏览器里量的
- 没验：叠层 Esc 没有在浏览器里点出来（演示数据里「定时发送」不可用）；1180×760 只看了新任务区；Safari、Firefox；新任务区在真实账户下的长项目名和三个弹出按钮挤在一起时的截断

### Android 交互排查的修复（2026-11-11，基于 v0.65.1）

另一个模型对 Android 客户端做了一轮交互排查，报了 8 条；逐条对着代码确认后处理，第 7 条（定时的时区输入框）是既有设计，没改。

- 改了：
  - 恢复和安全相关页面（新建账户、重建安全凭据、更换恢复码）底部多出的靠左「返回」文字按钮，与顶栏返回圆钮重复，删掉；每页仍有顶栏返回和系统返回键。
  - 往上翻历史时自己发消息，列表不回到底部：发送时让「跟随」重新打开并贴到底部（别人来的新消息仍不拉回，「N 条新消息」胶囊照旧）。带图片或文件的消息在存好、进入对话时同样触发。
  - 项目字母头像被读屏单独读出：头像对辅助功能隐藏。
  - 项目设置弹层底部「设为常用」「移除项目…」与卡内文字不在同一条线：与卡内文字对齐。
  - 弹出菜单的按下高亮是直角：长按发送的菜单和「＋」附件菜单（同样的写法，报告没提）的菜单项按外层圆角减内边距（18）裁切。
  - 「开源许可」进出没有转场：它和「附件存储」都是设置页里的状态分支，改成和别的子页一样的路由页，横向滑动进出。设置页里另有一个永远不会触发的「更换恢复码」分支，一并删掉。
  - `V7Gallery` 整个文件删除：它的画面都已在 `V8Gallery` 里，旧的「详情」按钮用例早已失效。
- 怎么验的（Android 36 模拟器，隔离的本地中继和 daemon，真实 Claude Code，模型 Haiku，从手机界面操作）：
  - `:core:test`、`testDebugUnitTest`、`assembleDebug`、`assembleDebugAndroidTest` 通过；新增 `FollowTest` 一项和三个页面「没有第二个返回文字按钮」的断言。
  - 发送回到底部：对话里有几轮历史，往上滑到离底很远处，输入一句话点发送，列表回到底部并看到新气泡和 Claude 的回复；再往上滑，从电脑端 `send` 一句话，列表没有被拉回，出现「3 条新消息」胶囊；再往上滑，选一张图加文字发送，同样回到底部，Claude 回答了图片内容。
  - 其余各条用截图或界面树确认：新建账户页和更换恢复码页没有底部返回文字；首页界面树里项目头像字母不再是独立节点；项目设置里两个动作的左边缘从 42px 移到 74px，与说明文字同线；长按发送菜单和附件菜单的按下高亮跟随圆角；开源许可进出用录屏逐帧看到横向滑动。
  - 截图和录屏在本任务的临时目录，不进仓库。
- 没验：重建安全凭据页只有单元测试，没有在模拟器里走到（要一个协议 9 的旧账户）；文件（非图片）附件的发送没在模拟器里走一遍，只有图片；暗色主题、大字号没重看；转场只看了录屏的帧，没量时长。「账户安全」里的子页（恢复码、交接管理权等）仍是页内状态切换，没有转场，没在这次范围内。
- 环境上的一个坑：这台电脑上模拟器时钟比电脑慢约 1 分钟时，手机发出的命令（发消息、传图）都被 daemon 拒绝（「命令被拒绝或结果未知」，且电脑没有收到），表现是气泡一直「正在发送」。在模拟器里 `adb shell cmd network_time_update_service force_refresh` 对时后恢复。

### iOS：往上翻时自己发消息回到底部（2026-11-11）

对应 Android 和网页上发现的两处问题，iOS 先查是否存在：

- **发消息不回到底部**：存在。iOS 只有「回到最新消息」胶囊和调试信号会请求回到底部（`tracker.jump()` 加 `toEnd()`），输入框发送时没有。现在 `SessionComposer` 在确认要发（文字、图片、文件都走 `send`，含先落盘再发的路径）之后、消息行出现之前调用 `onSent`，`ChatPane` 把它接到和胶囊相同的 `followEnd()`。别人发来的消息和回复不触发，往上翻的人仍留在原处。
- **底部多一个重复的「返回」**：iOS 不存在。新建账户、用恢复码找回管理权的页面在未登录根视图里，没有导航栏，页底的「返回」是回到「加入账户」的唯一入口，不是重复，保留。设置里的「更换恢复码」「账户安全」「接任」用系统导航栏，页底没有返回按钮。「重建安全域」只在 Android 提供（见 self-hosting 的升级一节），iOS 没有这个页面。

**怎么验的**：
- `ios/scripts/check.sh`（包测试、生成代码核对、xcodebuild 构建加测试）通过。新增 `ChatCollectionTests.sendingFromFarUpReturnsToTheEndAndFollowsTheAnswer`：读者在上面时别人的行不拉动列表；请求回到底部后，新行（自己的消息）在视野里，之后的回复继续被跟随。
- 模拟器（iPhone 18 Pro）里走真实链路：隔离的本地中继、daemon 和 tmux（`dev-env.sh start --no-account`），App 用调试入口建账户并在「添加设备」生成配对码，电脑加入；真实 Claude Code（Haiku 5.5）答「回复 1 到 70」「PING」「PONG」「DONE」。用 `session.top` 回看到最上面后：本地 CLI 发一条消息，列表不动，出现「3 条新消息」胶囊；再用 `session.draft` 和 `session.send`（走输入框同一个 `send`）发一条，列表回到底部，自己的消息、回复和「本轮用时」都在视野里。截图在本机的 `tmp/ra-redesign/ios-send-bottom/`，不进仓库。

**没验**：
- 往上翻是 `session.top`（和手指拖动走同一个 `leave` 状态），不是手指滑动；发送由调试信号触发，没有点发送按钮。模拟器里无法注入滚动和点按。
- 没有用改动前的构建对照过「不改会停在上面」；对照只有同一画面下别人的消息不拉动列表。
- 带图片或文件的发送用同一个 `onSent` 入口，没有在模拟器里单独跑。
- 手指正在拖动或惯性滚动时按发送，回到底部会被 `moving` 保护跳过，没有专门验。

### 网页：新任务去掉审批模式（2026-11-11）

新任务不再有审批模式，项目设置只留模型，机器在句子里选（多台电脑时句子是「在 [机器] 的 [项目] 用 [CLI]」，摘要只写模型；规则见 [architecture §13](architecture.md#13-daemon-设置与远程新建会话)、[design-system 新任务](design-system.md)）。这一条只验网页（宽屏和手机是同一套代码）；Android、iOS 另验。

**怎么验的**：
- `pnpm test`、`pnpm run build`、仓库根 `go test ./...` 通过。测试覆盖：启动请求里的审批模式是未指定（项目最近的会话在完全放行、项目设置里存着完全放行时也一样）；以前存的审批模式不被读取，也不会被写回（写入的各套设置里模式都是未指定）；从最近会话继承时不带模式；摘要不含模式也没有红字，也不含机器名；一台或多台电脑时弹层都直接是模型页且没有返回；多台电脑时句子里有机器胶囊，点开选机器后关闭；Claude Code 的上下文窗口在模型页里；默认是自动而模型没有自动模式时，提示条给「换模型」，整个账户不支持时给「去改默认」并进入电脑设置页；定时任务里同一个弹层的「权限」仍在。
- 演示数据（`?demo`，新增只留一台电脑的 `one-machine=1`）里在 Chrome 里看了宽屏 1440×900 和手机 390×844，各亮色、暗色：新任务页（多台电脑和单台电脑）、机器胶囊的弹层、模型胶囊（摘要）的弹层、定时任务编辑里的弹层（项目、机器、模型、权限都在）。截图在本任务的临时目录，不进仓库。
- daemon 解析「未指定」：`internal/daemon/machine.go` 的 `sessionArgsContext`（模式为空时取 daemon 设置里该 CLI 的默认，再没有就不传，由 CLI 自己的配置决定），和客户端的 `defaultModeOf` 同一套读法。

**没验**：
- 没有连真实 daemon 和 CLI 走一遍新建会话，启动请求只在单元测试里看过。
- 已发出、结果未知而待重试的请求保持原来的模式，这条靠代码保证（重试时直接用那次请求的配置），没有单独的用例。
- 提示条的两种说法只在单元测试里看过，没有在演示数据里截图。
- 演示页的标签页在后台时，页面被当作不可见，定时任务显示为连不上；截图时在页面里把可见性固定为可见，只用于看界面。
- 没有重新核对界面稿 `design/client-v64.html`：其中新任务的摘要和项目设置画面仍是旧的，等三端都改完后出新一版。

### 网页长历史缓存与表格布局（2026-11-11）

基于 v0.66.0 的独立工作树；仅网页改动，协议、Android 和 iOS 未改。

- 长密文缓存先验证已知末尾的一页，再补齐前缀。一个 130 条签名事件用例在前缀读取暂停时已能显示最新回复，随后完整合并；服务器只接到全量游标之后的查询。旧缓存和历史校验仍走原有路径。
- 补页不改变已显示末段时复用事件数组和投影。合成浏览器检查使用 4,000 条事件，六页前缀补齐期间，末段与投影引用的变化次数均由 6 降至 0；最后合并为 4,000 条，没有重复或缺失。另保留既有“前缀中的计划正文替换终端预览”回归。
- 表格直接用 ResizeObserver 给出的尺寸判断横向溢出，不在每次挂载和横向滚动时强制读取布局。手机宽度 390 和桌面宽度 1440 下检查四张示例表格：只有横向溢出时显示渐隐，滑到最右后消失；一个自动用例检查内容变宽及滑到最右的提示。
- iMac、独占测量锁、Chrome 150 无头、390×844、CPU 4 倍降速；生产构建副本启用演示数据，400 轮合成历史，每轮含 20 张小表格的回复。两个包交替各跑五次，以程序设置 scrollTop 上下各 40 步。主线程 TaskDuration 中位数 883 → 794 ms，LayoutDuration 136 → 109 ms；单轮最长长任务中位数 83 → 58 ms。此为表格压力场景，不代表普通长会话同幅度加速，也不是手指滚动测量。
- 独立临时账户、本地 server / daemon / tmux、真实 Claude Code Haiku：调试入口建账户、配对和创建首条请求；回复经过 server 返回网页，整页刷新后仍可读。第二条消息由页面输入和发送按钮提交，模型回复可见。手机宽度下真实回复表格的溢出提示及滑到右端均正常。临时环境已清理。
- 检查通过：`pnpm test`（107 文件、1,596 项）、`pnpm run build`、`go test ./...`。

边界：长缓存、补页和压力滚动使用合成数据；真实 CLI 往返只有短会话。没有验证手机真机触摸、PWA 后台恢复、长时间内存增长、全历史搜索、Android / iOS 性能。本轮没有重做输入框高度动画或滚动跟随逻辑。

**手机新任务页（方案 B）和新任务不带审批模式**（2026-11-11）：网页手机布局在本机 Chrome 390×844 暗色、亮色用演示数据看过空页和输入后的样子；Android 在模拟器、iOS 在 iPhone 模拟器用演示数据截图（空页、输入后、模型页、机器列表），iOS 的模型页和机器列表由调试参数直接打开，不是点出来的。三端各自的全套单元测试通过。没有验的：真机；经过真实 server、daemon 和 CLI 的新建会话；Android 模型页在真实电脑数据下的样子；自动模式提示条的实际画面；iOS 上切 CLI、选项目、发送的点按。

### 网页回到最新与并排终端布局（2026-11-11，第二轮）

- 网页回看离开底部 60px 且停止跟随时显示现有胶囊「回到最新消息」，有新消息仍显示数量。一个用例覆盖无新消息、少量上翻不出现、点击回底、新消息数量和手动回底；既有滚动用例中的错误消息类型同步更正为 `agentMessage`。界面稿升为 v59，Android / iOS 未改。
- iMac 独立无头 Chrome，演示数据 200 条历史；390 / 1440 宽度、亮 / 暗色，直接滚轮向上、点击胶囊，确认有无新消息两种文案、回底与按钮消失。截图只存任务临时目录。
- 并排终端复用 ResizeObserver 提供的窗口、滚动区域和屏幕尺寸，减少字号改变后的同步布局读取；保持原来的字体缩放、适配触发和底部对齐。一个用例检查面板变矮时提示符仍在底部、只改高度不发送 tmux resize，原有隐藏和恢复连接用例继续通过。
- iMac 持共享测量锁、静置一分钟、Chrome 150、1680×913、CPU 4 倍降速，4,000 条演示聊天和真实 xterm 渲染；两个包交替各五轮，每轮四次宽度变化、两次高度变化。该阶段主线程工作中位数 787 → 771 ms，布局耗时 348 → 325 ms，范围有重叠；打开阶段布局次数固定 157 → 154。收益有限，xterm 内部布局仍存在，不能据此宣称消除长会话卡顿。监控未记录其他进程干扰。
- 本地独立账户、server、daemon 和 tmux、真实 Claude Code Haiku：调试入口建立配对和首条请求，网页显示真实回复并可刷新恢复；第二条通过页面发送按钮提交并收到回复。网页切到并排后改变窗口宽高，终端收到调整后保持正确底部位置。不是线上会话或手机真机验收；临时环境已清理。
- 最终通过：`pnpm test`（107 个文件、1,598 项）、`pnpm run build`、`go test ./...`。首轮网页检查仅因界面稿改名后两个测试仍引用旧文件失败，修正引用后全量重跑通过。

边界：未取得活动会话的新事件批次来判定全量投影的耗时，未更改投影算法。未验证 Safari、手机真机交互收键盘及长期后台切换；生产环境尚未部署本轮改动。

### 长历史首次落点与阅读位置恢复（2026-11-11，第三轮）

- 虚拟列表只在可显示的历史到齐后初始化，末尾目标用动态 LAST；空列表和未就绪缓存前缀不再决定初始落点。演示入口新增 `?demo&backfill=800&history-delay=500`，附加 `history-prefix` 可模拟前缀先恢复；延迟从首次读取历史起算，与实际 Remote 一致。新增一个空列表 → 缓存前缀 → 完整历史的行为用例；浏览器对比是原错误的确定性复现，布局模拟用例只覆盖显示契约。
- 补页改变虚拟索引起点后，重新进入会话按消息键和屏幕内偏移恢复。一个回归用例在旧实现停在错误消息，修复后回到原消息；浏览器验证同一可见行的偏移差约 1px。
- iMac 持共享计时锁，Chrome 150 无头、393×760、DPR 3、CPU 6 倍降速、Fast 4G（60 ms 延迟，9 Mbps 下载 / 1.5 Mbps 上传）。两种加载路径、两包交替各三次，4,000 条合成事件。末页延迟到达：骨架屏中位数约 6.20 → 0.55 秒；未就绪前缀先到：约 6.20 → 2.05 秒。旧包六次都落错，修复包六次都在最新。后一路包含 2 秒的模拟数据恢复等待，不是实际解密时间。录像另做，不混入计时。
- 混合长短消息、思考和工具的触摸滚动模拟里，可见行覆盖不足半屏的帧从 21 / 713 降为 0 / 711；两轮均未测到整屏无可见行。不能据此宣称所有滚动空白或跳动均已消除，未扩大预渲染范围或用新占位掩盖未复现的问题。
- 本地独立账户、server、daemon、tmux、真实 Claude Code Haiku：调试入口创建首条请求，回复经真实 CLI 返回网页，刷新可恢复；第二条由页面发送按钮提交并收到回复。此为短会话链路验收，长历史与滚动回归为合成数据。临时环境已清理。
- 最终通过：`pnpm test`（108 个文件、1,601 项）、`pnpm run build`、`go test ./...`。没有改协议、daemon、Android 或 iOS。

边界：没有完成手机真机浏览器验收；未验证 Android 原生应用、Safari、真实手指惯性滚动及持续流式追加。合成截图、录屏和详细数据只保存在任务临时目录；本轮未发布、未部署。

## Agent 发文件：电脑端（2026-11-10，未发布分支）

环境：本机 `ios/scripts/dev-env.sh start --no-account` 起的隔离中继，`scripts/acceptance-send-file` 建账户、加入一台电脑并在独立状态目录和 tmux socket 上起 daemon，项目目录在状态目录之外；客户端是加密的 Go 测试客户端，没有界面。操作经客户端 → 中继 → daemon → 真实 CLI，再回到客户端。

- **Claude Code 2.1.322 / Haiku 5.5，询问模式**：新建会话的首条消息要求调用 `send_file` 发项目里 1.5 块（1,179,648 字节）随机数据。工具审批经 hook 到达客户端并由客户端允许；对话里的工具调用事件带 `shared_files`，名字、大小、SHA-256 与原文件一致；按 768 KiB 偏移取 2 块，每块正好一整块，截断后哈希一致；停止会话后取块失败（副本随会话清理）。工作区信任框在隔离终端上手动选了「信任」。
- **Codex 0.166.0**：账户用量已到上限，模型没有回复，未验证。
- **Antigravity 1.5.5**：模型没有调用 `send_file`（见 [antigravity-notes §14](antigravity-notes.md#14-send_file-mcp-工具1572026-11-12)），未验证。
- 自动测试：路径校验各类拒绝、软链接、大小和每轮上限、配额与占用统计、取块边界与补零、共享向量、崩溃后暂存清理和重启后计数、会话结束清理、事件注解、发送方只能是 Client、结果不压缩且密文等长，`go test ./...` 通过。

没有覆盖：任何客户端界面（还没做）；旧 Android / iOS 实际收到带 `shared_files` 的事件（只靠协议层面的推断：新字段被忽略）；100 MiB 文件经中继下载的耗时；电脑离线时的表现。

## Agent 发文件：电脑端整合（2026-11-12，未发布分支）

基于 main 的 v0.71.21，协议仍为 13。每个 CLI 使用独立 `RA_DEV_DIR`：从当前 checkout 构建本地中继和 daemon，临时账户、状态目录、自动端口及独立 tmux socket；`scripts/acceptance-send-file` 的加密 Go 客户端经过 server → daemon → 原生 CLI，再读回事件和文件。没有客户端界面操作，没有连接日常 daemon、账户或手机。

- Claude Code 2.1.322 / Haiku 5.5、Codex 0.166.0 / GPT-6.1-Sol medium：询问模式下的真实 `send_file` 审批经客户端签名允许，工具调用事件带 `shared_files`。Claude 的启动信任框由隔离终端调试操作接受。
- Antigravity 1.5.7 / Gemini 3.8 Flash Medium：首条自然指令没有触发原生 MCP 调用。中断后在隔离终端补充指定 `call_mcp_tool` 的指令，并在仅出现在终端的 MCP 审批中单次允许，才完成真实调用。标题为 `remote_agent/send_file`，结果的 `file_id` 正常识别。此结果证明解析和下载，不能作为自然工具发现或远程审批验收通过，见[实测 §14](antigravity-notes.md#14-send_file-mcp-工具1572026-11-12)。
- 三者均取回 1,179,648 字节随机文件：两块各 786,432 字节，`total_bytes` 存在且一致，截掉末块补零后 SHA-256 与源文件及事件一致。随后由加密客户端发送普通完成摘要请求，三者均完成回复，没有 `send_file` 调用或审批。验收脚本先等提供文件的工具调用所属轮次结束，再用摘要请求的 `request_id` 定位用户消息，要求同一轮的回复和结束事件，避免把调试中断或上一轮的迟到回复当成反向样例通过。停止会话后取块均返回 `not_found`。三个临时环境已清理。
- Go、网页、Android、iOS 四套 buf 模板重新生成均无差异；Android / iOS 生成物保留 `optional fixed64 total_bytes` 的 presence，空文件的 0 也会写出。
- Go build、vet 和全部测试通过：27 个测试包，1,215 个顶层测试通过（含子测试 3,216 项），8 项按既有条件跳过；i18n 生成检查、lint 通过，Python 72 项通过；网页构建、120 个文件 / 1,741 项测试通过；Android 82 个 core 测试套件 / 495 项通过、debug APK 构建通过；Swift build 和 109 个套件 / 685 项测试通过。

没有覆盖：三端下载界面和旧客户端收事件；Codex 自动/完全放行、Claude 自动/完全放行；Antigravity 的自然发现及全程远程审批；100 MiB 下载性能、电脑离线、真实网络断连恢复和真机。反向样例只证明本次普通汇报任务没有发送文件，不能代替对所有模型行为的保证。

## Antigravity 发文件改动：Claude Code / Codex 回归（2026-11-13，未发布）

基线为 v0.72.1（`81fa2685`），候选包含 Antigravity MCP plugin 注册、`send_file` 的 `antigravity/alwaysLoad` 元数据及原生 MCP 审批识别。从各自源码构建 daemon；本 checkout 构建本地 server；自动端口、临时 Remote Agent 账户、独立数据库、状态目录与 tmux socket。Claude Code、Codex 分别使用临时 `CLAUDE_CONFIG_DIR`、`CODEX_HOME`，只复制模型登录所需的凭据和最小设置，不复制日常会话或 MCP 配置。测试二进制每次启动前核对并打印隔离路径；会话保存的环境也逐项核对。入口为 `scripts/acceptance-send-file-regression`。

- **Claude Code 2.1.322 / Haiku 5.5** 与 **Codex 0.166.0 / GPT-6.1-Sol medium**：询问模式下，新建后的第一个用户请求只用自然语言要求把当前目录文件发送到手机，在 Remote Agent 客户端下载原文件，没有指定 MCP 或工具名。两者同一轮均调用 `send_file`，MCP 审批由加密 Go 客户端签名允许，收到 `shared_files` 并分两块取回。每个文件 1,179,648 字节，两个 786,432 字节块、`total_bytes` 一致，去除补零后与源文件及事件 SHA-256 一致。
- 两者都完成了无发送请求的摘要反例，没有 `send_file` 或共享文件；随后分别通过现有命令审批允许、拒绝各一次。允许后目标文件内容正确，拒绝后目标文件不存在，未改用其他工具绕过拒绝。Codex 的命令用例明确要求通过普通工具审批请求沙箱外执行，避免把工作区内本来就允许的写入误算成审批通过。
- 停止 CLI 后经客户端 `ResumeSession` 恢复，各自再发送另一个文件，分块与哈希验证再次通过；原生会话 ID 保持一致。两者的最终文件审批、命令审批与恢复指令都走客户端 → server → daemon → 原生 CLI，再回到加密客户端。
- 新建、恢复时另起只读 MCP stdio 探针，核对 initialize 与 `tools/list`。候选和 v0.72.1 都是 10 个工具，去掉 `_meta` 后全列表一致，新增字段仅在 `send_file` 上为 `antigravity/alwaysLoad: true`；没有 readOnlyHint。Claude/Codex 的注册代码未变化，没有生成或使用 Antigravity addon。两者原生调用成功，也证明实际 CLI 握手及调用成立；探针计时不是原生 CLI 内部握手分段耗时。
- 无首次引导等待的一组启动样本：Claude 基线 1,937 ms，候选新建 1,346 ms、恢复 1,666 ms；Codex 基线 1,657 ms，候选新建 1,701 ms、恢复 1,678 ms。MCP 探针 initialize / 完成 tools/list 分别为：Claude 基线 18 / 20 ms、候选 19 / 22 ms；Codex 基线 18 / 21 ms、候选 27 / 30 ms。样本有限，未见明显启动阻塞，不作为性能基准。

边界：普通英文 “Please send me … from the current directory” 曾只返回本地路径；v0.72.1 的独立新会话对照也出现相同行为，因此未将此例归为本次回归。通过的是明确手机客户端下载意图的自然请求，不保证所有模型对所有自然表述都调用工具。第一次使用临时 profile 的原生信任/引导由隔离终端处理，未通过终端回答文件或命令审批。Antigravity 仍因额度延后复验；没有操作手机、客户端界面或生产中继。

## 电脑状态核心复核（2026-11-13）

基于 v0.72.1 的本地开发版本，未合入、未发布。设计约束见 [architecture §21](architecture.md#21-电脑状态与磁盘保护)。本轮没有状态视图或真手机操作，不据此声称界面验收完成。

- **真实 CLI / 调试触发**：从当前 checkout 构建独立 server 与 daemon、临时账户、数据库、状态目录和 tmux socket。Go 客户端通过加密 Forward 创建原生 Codex 0.166.0 会话；有时限的 CPU 子进程由测试启动器注入，再 exec 真正 CLI，未用 SDK 或假 CLI。连续 122 秒取得 62 次响应、60 个真实点，工作进程归属该会话。会话 CPU 峰值约 105.7%，子进程 ps 约 99.5%；全机最后一次 CPU 约 38.8%，随后 top 区间约 36.7%。内存与 vm_stat 同量级，卷总量与 df 一致。系统工具在快照后执行，读数并非同一瞬间。
- **自动测试**：Go build/vet/全量 test 通过（3299 个 pass 事件，含子测试，8 个原有 opt-in 跳过）；网页 typecheck 和 1804 个测试通过；Android 只统计 core/test 与 app/testDebugUnitTest 两处 XML：520 + 728，失败/错误/跳过均为 0；RACore 699 个测试通过。文案 generate --check、lint 通过，未重建基线。另验证 linux/amd64、linux/arm64、darwin/amd64 构建；本机为 darwin/arm64。Go 使用发布相同的 CGO_ENABLED=0，Swift 显式选择可用 SDK。
- **行为与并发**：注入阻塞 Reserve、tmux 根查询和目录遍历，验证状态缓存读取不被状态锁阻塞；验证应急释放取消重建、暂停时真实缓存清理、配额/其他目标不误报本卷满、失败重建退避、稳定机器元数据、通知成功才确认与重试顺序。采样租约和 iOS 节拍用注入时钟，四端覆盖离线、15 秒请求超时和多行排行变化。三端通知验证签名/解密、机器身份与本机语言文案，iOS 仅为 RACore 接收边界，系统推送适配仍未实现。
- **兼容**：从 origin/main 构建实际 v0.72.1 server，独立账户验证直接订阅新类型会被拒，而新客户端的显式能力协商保留原有类型并成功注册/撤销；没有将未知类型写入旧订阅。
- **开销**：按真实 2 秒节拍测 20 次完整采样，CPU 约 27.6 ms/次，含本进程和 pmset/tmux 客户端子进程，约一个核的 1.38%；计时剔除了两次之间的等待。原生计数读取约 4.0 ms CPU/次。结果为本机小状态目录，不是所有目录规模和硬件的最坏保证。

未覆盖 Linux 真机、慢盘/大状态目录硬件测量、手机系统通知和状态视图直接操作。临时环境及构建产物清理，不更新线上或日常 daemon。

## 传输 0a 前三步本地实现（2026-11-13）

**环境与证据**：基于 v0.72.1、协议 14 的任务分支本地实现，未发布。Go 自动化使用临时账户、独立数据库/状态和动态本地 HTTP/WS；业务信封端到端加密。终端与 CLI 使用 fixture/fakeTerm，没有操作日常账户、真机或真实 AI CLI。目标与剩余阶段由 [transport](transport.md) 和 [计划](plan.md#直连实施与验收) 维护。

已覆盖：主 WS 断开后真实 daemon handler 继续并由原 ID 取回同一结果；CancelHeld 写键后未确认的失败保持未知且同 ID 不重放；Create/Fork/Resume/Send 自动恢复的纯前检；Claude 权限回退及 Codex 模型选择按读回的终态分类；失败登录合并与 ctx 等待；注入时钟验证初始化/发布退避、抖动上限及成功后重置；真实本地 server 的认证丢失、磁盘账户重载、暂停准入、撤销流、恢复后新建流；安装被撤销成员的已签名状态后，无输入的旧输出流主动关闭，其他成员仍能收输出。状态注入经过真实 HTTP，服务端原 token/终端路由保持可用，用于排除依赖 server 踢流的假通过。

四端消费共享证据和 Command 目录；当前生产消费主要是「是否未知」这一位，五类 Link 结果并未接入。GetSharedFileChunk 在网页、Android 和 RACore 的只读补齐改变其已签名取消/超时/aborted 的判定；Go 在 v0.72.0 已识别它。下载管理器原有的一次恢复、暂停和失败态规则保留。

未覆盖或未完成：完整 0a 的持久保留/载荷身份冲突/等待协调/最终 wire；真实 CLI 对读回解析和菜单恢复的验证；direct、21 秒撤销预算、路径热备及终端重组。自动化模拟器界面检查不替代真实 CLI 与真机验收。


## 传输 0a 新路径接入与真实 CLI 回归（2026-11-13）

基于 v0.73.0 整合分支的本地修改，传输前三步尚未发布，协议 14 / 接受表 v3 不变。构建当前 checkout 的真实 server、daemon，临时账户、数据库、状态目录、自动端口、独立 tmux socket；Claude Code 2.1.322 / Haiku 5.5 和 Codex 0.166.0 / GPT-6.1-Sol medium 使用独立原生配置与 HOME，只复制必要登录凭据和模型缓存，不复制日常会话或 MCP 配置。每次测试启动 remote-agent 前显式确认隔离环境，原生保存环境也逐项核对。没有连接日常 daemon、账户、手机或产品线上中继；模型调用使用真实 CLI 的正常模型服务。Antigravity 未启动。

两种 CLI 均由加密 Go 客户端走过新建、发送与回复读回；执行中再次发送、暂存及取消（Claude 为 HELD_BY_CLI，Codex 为 daemon QUEUE）、中断并观察原生 aborted；切换模型及切回、无此模型和无效 effort 的确定失败；Plan/询问/完全放行/自动模式往返；真实命令审批批准和拒绝、回答提问；两者均触发计划的拒绝和接受，核对目标文件不出现/内容正确；压缩并等原生 compacted 事件、重命名、停止、恢复、分叉；真实 send_file 审批、共享事件和两块下载，分别 1,179,648 字节，截掉补零后内容和 SHA-256 一致。已就绪的正常操作均成功，没有因新完成证据机制变成未知；负例是已签名的确定失败，协议错误码 unknown 不等于 unknown_outcome。

两种 CLI 各对 Send、SetModel、ResolveApproval 做一次主 WS 中断：验收构建的本地 overlay 在 Accept 已记 started、真实 handler 入口处设置短屏障与计数，不改变默认发布构建、产品 API 或 wire。代理只断自己的主 WS，确认替代连接 Ready；原 ID 在执行中重试不二次进入，释放原回调后真实 CLI 完成，原信封重试两次取得相同最终结果，handler 计数为 1。发送只产生一条已关联用户消息，模型设置只记录一次，批准命令只写一行标记。该证据是入口屏障的调试触发，不声称精确断在某个原生按键之间；初始原生信任/引导也由隔离终端处理，业务审批/提问/计划都经加密协议。入口为 scripts/acceptance-transport。

新增四端共享向量覆盖 GetMachineStatus 和两个存储业务码；真实本地 server 的确定性失败表覆盖队列未提交回滚、未核实卷与实际状态卷满；已替换队列文件的失败保持未知且同 ID 不重做。磁盘通知跨主 WS 更换仍保留失败退避，server 确认后才 Ack。AGY 的 1/4 原生 MCP 审批只有脚本化屏幕与完成证据回归，不把它写成真实 agy 验收。

未覆盖：真手机、实际客户端界面操作、真实满盘或配额硬件故障、Antigravity 额度恢复后的真实原生回归、direct、第 4–6 步的持久保留/身份冲突/运行协调/显式 wire。存储故障采用注入，不实际填满本机磁盘；跨 WS 测试不是路径切换或直连性能验收。

## 传输 0a 最终结果 wire（2026-11-13，未发布本地分支）

本地实现基于 v0.73.3，四端协议为 15，电脑端安全库和更新器 state-generation 为 4；产品版本尚未发布。五类结果与保留规则由 [transport](transport.md#结果类别与证据矩阵第-0a-期最终契约) 维护，手动升级见[开发说明](development.md#安全状态-v3-到-v4-的一次性手动升级)。

共享分类向量有 3,432 行，覆盖诊断码、此前尝试、只读标志、两类冲突及无效证据；另有 15 个 Go 生成的签名密文向量，实际验证签名、请求/载荷 hash、外层类别/原因和正文可用性。Go、网页、Android core、iOS RACore 使用同一组向量。自动检查还覆盖瞬时拒绝后的迟到副本、同 ID 不同载荷、正文驱逐、未转发边界、并发尝试及恢复的未知请求。交付检查包含 Go full、四包 race、网页 full、Android full、SwiftPM 和不启动模拟器的通用 iOS Simulator 构建。

真实链路使用隔离本地 server、daemon、账户、状态目录与 tmux。操作从网页生产 `Remote` 层的真实签名/RPC/验签路径发出，由调试驱动调用；没有直接点击网页或手机界面。原生 CLI 为 Claude Code 2.1.322、Codex CLI 0.166.0。两者各完成新建、发送并读回回复、切模型与切回、审批批准与拒绝；共 50 条带标签操作，0 条正常操作变成未知。6 次发送、切模型、批准审批的主 WS 断开均取回原结果，后端回调各一次；输入事件、设置变化和批准后的文件写入也各一次。初始 hooks trust 使用隔离终端的调试按键，工具审批走签名命令。

同一真实网页 RPC 链路另外验证：电脑离线返回绑定本次 attempt 的 `not_sent` 和原有未发送文案；定时任务 revision 冲突为 `conflict/business`，重读原 revision 后取消未来任务；原生发送的请求过期后仍取回原结果。保留期边界由验收构建的 admission-clock 调试注入，未改变系统或 CLI 时钟：截止加 10 分钟前 1 ms 可查，边界处通过新变更剪枝后，原 ID 连续查询为签名 unknown，原回调仍只有一次。另以新网页客户端提交同 ID 的不同载荷，收到 `conflict/identity` 和既定文案，未得到原正文；再用原载荷查询，原 executed 结果不变，真实 CLI 回复也只出现一次。

迁移使用 v0.73.3 原始实现初始化的 v3 库，完成 dry-run 与实际迁移后，账户文件未改、标记为 4，原身份继续用于上述真实链路，无需重新配对。本次没有先运行旧 daemon 的 CLI 再现场切换，也没有重跑旧版本完整 CLI 对照；旧存储与身份材料使用原始实现，未用修改 v4 版本数字代替。旧接受记录、失败恢复、锁与到期检查由迁移和存储测试覆盖。

第 0a 后续复核已补齐模拟器检查：App 484 项（含参数化共 531 次执行）、UI 9 项通过，均无失败或跳过；不再列为待补。发布前真实链路重新使用 v0.74.2 的原版 v3 库验证手动升级，保留配对身份，再走上述 50 条操作和追加故障场景；最初基于 v0.73.3 的迁移观察不作为最终升级依据。未使用手机、日常 Remote Agent 账户或线上中继，未覆盖 direct、双路网络、真机换网或资源预算。临时原生进程、tmux、认证副本、数据库和构建目录在验收后清理。

## 传输 0b Link/Router/RelayPath（2026-11-14）

固定基线为 `dff1cb11`（v0.75.0、协议 15），本地产品代码为 `650f29b3`。四端只有 RelayPath；迁移调用证据、可达性/能力投影和逻辑流所有权，不变更 wire、存储格式、界面布局或文案。实现边界由 [transport](transport.md#当前实现与目标边界) 维护，未决验收只在 [plan](plan.md#传输模块与直连) 维护。

最终涉及代码的完整检查：Go 30 个有测试包通过；race 覆盖 deviceauth、relay、remoteclient、server、daemon、transport。网页 5,370 项通过、1 项既有 opt-in 跳过；Android core 555、App 789、terminal 7 项及 lintVitalRelease 通过；SwiftPM RACore 780 项、Markdown 17 项通过；iOS full 的 App 485 项通过，并完成文案、协议生成核对和构建。i18n generate --check、lint 通过。重检查串行执行，使用隔离状态与 tmux socket。

新增回归及有效撤销对照共 20 组：Go/网页 10、Android 4、iOS core 5、iOS App 1。覆盖已准入执行、终端和发布不随主连接取消，关闭时的槽等待、旧代次清理、帧类型，三端可达性/能力与授权分离、逻辑流只结束一次，以及当前 actor 状态和连接检查的对端探测。每组删除保护后得到运行时断言失败，随后恢复；编译错误和未选中测试不算反证。完整检查发现过 iOS live polling 读取尚未发布的旧投影，修正为从当前 actor 状态更新 RelayPath，再问 Link，原测试断言保留。

iOS UI 9 项中 8 项通过；`ComposerHitTests.testShortDraftImageTouchesMenusAndSendHitArea` 失败。候选代码重复运行及固定基线的独立 checkout 在同一自建模拟器上，均在打开附件菜单时出现系统预测栏消失、输入区域顶部从 501 到 528 点的相同断言失败。没有修改布局、测试或断言，也没有将这项计为通过。该自建模拟器已 shutdown/delete 并查询确认无残留，DerivedData 和结果包已清理。

真实链路使用新建本地 server、daemon、账户、数据库、CLI HOME 与独立 tmux，原生版本为 Claude Code 2.1.322、Codex CLI 0.166.0。由临时 Node 驱动调用生产 Web Remote 的签名、HTTP、epoch 与结果核验；不是点击网页或手机界面。两种 CLI 各 25 条核心操作，共 50 条认证结果，0 条传输 unknown；预期的模型/effort 错误保留签名业务结论。6 次发送、切模型和批准审批的主 WS 断开均以原 ID 恢复，后端及原生副作用各一次。

追加场景通过：relay 在途重启后旧 epoch 无未转发证明、新 attempt 取回原结果；daemon 完成结果跨重启恢复；执行中退出后返回签名 unknown，不重执行；离线返回绑定 attempt 的 not_sent；定时任务 business conflict 保留原 revision；identity conflict 不泄露或覆盖原结果。丢失回包后超过原 deadline 仍可查；保留期边界使用仅影响验收构建 admission-clock 的调试注入，边界前可查、剪枝后连续查询为签名 unknown，未改变系统或 CLI 时钟。

两种 CLI 还各完成分叉/停止分叉、真实 MCP send_file 和 1,179,648 字节原文件下载；两块响应均按既有 768 KiB 补齐，裁剪后逐字节和 SHA-256 一致。客户端图片/文件上传、相同分块重投、带附件原生发送也各完成一次，核对原生回复、唯一输入事件、图片 upload ID 和文件原字节。历史回复经 server 读取。OS 通知实际送达、三端直接界面的图片/文件流程和真机不在本次实测范围；这些既有逻辑随完整自动检查回归，不以调试触发代替界面验收。

纯 relay 性能使用[可复跑脚本](../scripts/measure-relay/README.md)：同一驱动比较固定基线与候选提交，ABBA 顺序，每批丢弃 20 条预热、保留全部 200 条测量，每提交共 400 条；报告最近秩 p50/p95 和样本数。每条为已认证临时身份的新 Web Remote 首次 GetSettings，包含签名、本地转发、真实 daemon 处理和签名结果校验，排除登录、启动、UI 渲染和模型响应。本机数字仅作参考，不能替代负责人安排的 iMac 正式测量。

结束后已按记录的 PID 和启动时间停止全部原生验收进程，无强制按名称结束；tmux 与 Web 调试入口消失，临时认证副本、原始日志、数据库和二进制已删除。没有 push、发版、部署、操作手机或连接线上服务。


### 第 1 轮复核：注册与关闭（2026-11-14）

在 0b 首次交付上扫描网页、Android、iOS、Go remoteclient 与 daemon 的对象发布、回调和清理顺序。确认 Android 终端先入 Link registry、再赋给局部 lateinit 的关闭竞争；同时修复 Android/iOS owner 关闭后的晚到注册，以及 Android/网页因单个 socket、存储或监听器异常而跳过后续清理的路径。Go 路径未发现同类问题，未改 Go。只改客户端生命周期与测试，不变更协议、文案或界面布局。

Android 新回归用两个线程和 registry 原 monitor，将关闭固定在“已注册但调用未返回”的窗口；撤掉修复后重现 UninitializedPropertyAccessException。其余注入检查所有流、打开等待者、安全/cache、scope、主连接队列、恢复调度、状态通知和 App 引用都完成收尾。iOS 检查关闭 owner 后晚到的完整流立即释放。15 组有效撤销对照覆盖 16 项新增回归，均以运行时断言失败检出，源码恢复后检查通过；编译失败不计。

本轮 Android full：core 562、App 791、terminal 7，全通过，lintVitalRelease 通过；恢复撤销对照后另复验 core 17、App 2 项。网页 full：5,376 通过、1 项既有 opt-in 跳过，类型检查通过。SwiftPM：RACore 781、Markdown 17 项通过。iOS full 在本轮新建的模拟器上通过 App 485 项，零失败/跳过，并完成协议生成核对和文案编译。模拟器已 shutdown/delete 并查询确认无残留，DerivedData、xcresult 和 Swift scratch 已删除。

原附件菜单的 UI 失败保持在 0b 范围外，负责人已在独立任务调整为菜单关闭后的布局断言；本轮不修改该代码，也未运行 UI 自动化。没有重跑真实 CLI 或首条性能，首次交付的记录只代表当时提交；负责人在复核干净后安排 iMac 测量，进度见 [plan](plan.md#传输模块与直连)。本轮只有本地提交，没有推送、发版或部署。


### 重定基与 iMac 正式测量（2026-11-14）

两轮复核后，0b 无冲突重定基到 `2bb7b0ff`（v0.75.1 主线，含 CommonMark 链接、机器状态布局/时序和 Composer 菜单恢复测试修正）。11 个任务提交的 range-diff 均等价。验证及计时的候选为 `7eccbe1b`；该提交只给测量工具增加编译后静置选项，产品协议仍为 15。

重定基后重新执行：Go full 30 个有测试包通过；race 的 deviceauth、relay、remoteclient、server、daemon、transport 六包通过；网页 5,472 项通过、1 项既有 opt-in 跳过，类型检查通过；Android core 564、App 795、terminal 7 项及 lintVitalRelease 通过；RACore 783、Markdown 17 项通过；iOS full 的 App 485 项通过，UI 在同一本轮新建模拟器上一次运行 9 项通过，均零失败/跳过。文案和协议生成核对通过，模拟器及本地构建产物已清理。

正式对照在 Intel Core i7-10700（8 核 16 线程）、32 GiB、macOS 12.6 的共享测量机上进行。私有工具链为 Go 1.26.11 darwin/amd64、Node 22.23.3、pnpm 10.19.0；全程持有主机队列锁，独立 HOME/GOPATH/GOCACHE、账户与数据库。两边编译后静置 60 秒，随后按 ABBA 顺序各两批，每批 20 条预热、200 条计时，保留全部 400 条样本，以最近秩计算分位数。

| 版本 | 样本数 | p50（ms） | p95（ms） |
|---|---:|---:|---:|
| 基线 `2bb7b0ff` | 400 | 4.849 | 5.913 |
| 候选 `7eccbe1b` | 400 | 4.855 | 5.910 |

p95 增量为 **−0.003 ms**，满足 <5 ms 门槛。计时覆盖已认证的新 Web Remote 首次 GetSettings 的签名、实际 relay/daemon 处理与结果校验；登录、启动、UI 和模型响应不在区间内，测量环境禁止启动原生 CLI 会话。静置期 30 次采样未发现忙进程；计时期 9 次采样未发现并行开发任务或达到既定 200% CPU 的 DISTURBED 门槛，纳入监测的主要后台进程（单进程至少 5% CPU）合计峰值为 56.2%，没有删去任何延迟样本。方法与参数见[测量说明](../scripts/measure-relay/README.md)。

完成后在同一主机队列锁下删除全部私有源码、工具链、缓存和临时状态，已记录进程均退出；共享机器的原有 Node 16 保持原样。没有推送、发版或部署。计时之后只补充验收文档和计划状态。


<a id="transport-1c-2026-11-15"></a>
## 1c：协议 16 与网页只读、文件直连（2026-11-15）

本地工作树验收，未推送、发版或部署。四端协议常量为 16；daemon 使用 Pion v4.2.26，网页使用 Chrome 原生 WebRTC。Android/iOS 只接入认证编解码和 Unsupported，未引入移动 SDK 或直连 UI。有副作用的普通指令与终端仍走 relay。协议升级需要 server、daemon、网页、Android、iOS 一起更新；安全状态仍为 v4，无存储迁移。

- 产品代码直接运行冻结的 27 个 crypto、45 个 SDP、150 个信令轨迹（2103 个断言），另有四端 Control 14 快照与过期、错误绑定、旧实例负例。认证后处理未知类型；原包用于签名、哈希、重试和延迟 SDK 交付。修复合法 repeated 能力列表的读取、旧主连接定向发送、最大 delivery 外层开销，以及实际 SDK 的缺口重启与回执保留。
- 本机八对会话、32 个真实 Pion PC，每对丢两个关键帧，在约 1.66 秒完成协商；daemon 的第九个 peer 和未关闭的同用途替换受预算拒绝。这个并发测试使用内存信令载体；server 的 FIFO、跨类调度、回执、洪泛和超时另有本地 WS/产品回归，不替代代表性网络测试。
- Chrome 经本地 server、真实 daemon 下载同一 64 MiB 共享文件三轮，全部哈希一致，接受日志从 39 条到 39 条。注入 relay Forward 150 ms、直连整帧写入 10–40 ms 延迟；整文件有效吞吐分别约 3.81 MiB/s（relay）、5.27 MiB/s（自动选路）。约 3.70 秒升级；中途断开后回 relay，未换原请求身份。过期取块调用被拒后，以新 ID 在原 offset 取块，偏移和 SHA-256 匹配。最后一块按协议补零，块级字节统计与有效文件长度分开。
- 两轮 32 MiB 上传，持久 offset 单调推进，最终本地保存文件的哈希均匹配；一轮中途断路后先读持久状态再继续。选路比较使用实际完成吞吐，未使用探测 RTT 代替。
- 生产 Web Remote 的完整快照→审批流程 100/100 成功，p99 约 57.2 ms。普通池四槽占满、超期输入仍占槽、同 peer 四个快照洪泛 worker，同时两条 bulk 请求循环传输约 95 MiB，其中 110 块经真实直连，实际 bulk 并发峰值为二。负载后端可控，鉴权、队列、执行槽、签名和浏览器传输为产品实现；原生 CLI 验收另列。
- Claude Code 2.1.322 / Haiku 5.5 与 Codex 0.166.0 / gpt-6.1-sol 使用独立账户、状态、项目和 tmux socket。两种 CLI 均完成消息回复、允许/拒绝审批、两次真实运行中断和两轮上传→原生读取→send_file→下载。操作由受保护的本地入口调用生产 Web Remote；启动引导与故障注入属于调试触发，不冒充界面触摸。旧断线夹具把审批占槽延长至上限之后的 unknown 尝试不计作成功，也未放宽五秒预算。
- 页面控件自动化确认：本电脑的关闭设置生效并跨刷新保持，自动模式重新协商，状态页显示交互为中继及实际文件路径。认证 DirectPolicy 关闭后仍可中继读取，daemon 重启后保持关闭，重新启用后恢复直连。STUN 不可达及隔离 daemon 的 UDP 写入全部丢弃时，持续观察十二秒均未直连，中继读取成功；后一观察窗实际丢弃 96 个 UDP 包。未采用未生效的 Chrome 开关作为阻断证据。
- Go full、八包 CGO=0 race、web full、Android core 和 RACore 回归通过；新增修复的撤销对照因明确断言失败，不是编译失败。快照读法、旧主连接、外层大小、SDK 重启、上传快照期限和 peer 认证队列分别有对照。完整命令、计数与私有本地夹具保留在任务报告，不把含设备信息的日志或页面截图写入公开仓库。

本轮不覆盖手机、iOS 模拟器、运营商 NAT 或线上部署；独立 STUN 仅提交受限服务与自部署样例，由负责人部署。临时服务、原生 CLI 会话、凭据和构建产物在交付前清理。

<a id="transport-1d-approval-2026-11-16"></a>
## 1d：Android 审批延迟的测量口径（2026-11-16）

被测为 `73dd7799`（含 `edcb9ac5` 的命令分段计时），协议 16；产品代码没有改，只新增测试 `ApprovalLatencyE2ETest`（`android/app/src/androidTest/`），它在一次运行里依次报告 harness 的 relay 往返、纯中继审批、直连空闲审批和直连 bulk 饱和审批。目的是给 [transport 第 2 节](transport.md#2-路径与资源隔离)的审批指标写明测量条件；此前的 243–410 ms 取自负载很高的笔记本，不作依据。

**环境**：iMac（Intel i7-10700，16 逻辑核，macOS 12.6）独占测量队列锁，等到 60 秒内没有其他进程占 CPU 超过 15% 后开始；各次运行期间一分钟负载 1.1–3.5。模拟器 Android 15（API 35，x86_64）、4 核 4 GiB、无窗口，本机隔离 server、daemon（假 claude；审批由真实 `remote-agent hook claude` 触发）和 STUN，模拟器经 adb reverse 与一个转发代理访问 server。审批各项测量时不注入延迟（relay 150 ms 只用于建立直连和 bulk 升级，与全套 E2E 相同）。「直连 bulk 饱和」是一个 worker 循环下载 24 MiB 文件的 768 KiB 块，约 2.6–3.1 MiB/s，块成功率 ≥99%。

**计时**：从发出 `ResolveApproval` 到结果返回，窗口外先等审批出现、订阅事件并等 30 ms。这条命令按产品行为依次做三个串行命令：刷新实时快照、授权内再读一次最新状态、发送审批；读取没有省略。每种情形每次 100 个样本，调试构建和非调试构建各独立运行 3 次，下表为合并的 300 个样本；p99 取第 99 个值。

**harness 的 relay 往返**（模拟器 → adb reverse → 转发代理 → server，同机）：

| 项 | p50 / p95 / p99（ms） |
|---|---|
| 纯 HTTP 往返 | 3.3 / 47.8 / 49.3 |
| 最小 relay 命令（GetMachineStatus，直连关闭）整条往返，非调试 | 16.9 / 63.9 / 66.8 |
| 同上，调试构建 | 26.2 / 31.9 / 77.2 |
| 命令里「等回复」一段（relay 加 daemon 处理）p50 | GetLiveSnapshot 4–5，ResolveApproval 7–8 |

约 5% 的 relay 等待有 45–60 ms 的尾巴，纯 HTTP 也有，说明在 adb reverse 一侧，来源没有查。

**审批完整流程**（ms；括号为三次运行各自的 p99）：

| 构建与情形 | p50 | p95 | p99 |
|---|---|---|---|
| 非调试，纯中继（直连关闭） | 54.4 | 173.2 | 219.1（219 / 213 / 211） |
| 非调试，直连已建立、无 bulk | 54.6 | 184.0 | 228.8（211 / 234 / 200） |
| 非调试，直连 bulk 饱和 | 97.8 | 205.9 | 246.6（223 / 249 / 247） |
| 调试，纯中继 | 98.3 | 219.5 | 268.6（273 / 222 / 222） |
| 调试，直连已建立、无 bulk | 77.9 | 197.3 | 239.5（212 / 238 / 245） |
| 调试，直连 bulk 饱和 | 147.5 | 287.1 | 381.0（399 / 379 / 315） |

非调试指不可调试、不开 R8、ART 按 speed 编译（R8 版本与测试运行器冲突，没有测），更接近安装后的发布构建；纯中继与空闲的最小耗时（下限）为 45–49 ms，调试构建 70–72 ms。非调试构建另有四次运行：空闲 p99 为 247 / 221 / 241 / 238，饱和 p99 为 224 / 275 / 228 / 299。直连已建立的情形里，读取走直连还是 relay 随运行不同，两者在 harness 里相差不到 10 ms，没有分开统计；饱和时一半以上的读取走 relay。

**这些时间花在哪**（p50，三个命令里等回复的合计 / 其余；其余为客户端自己的处理，含签名、封装、绑定核对、解包和线程切换）：

| 构建与情形 | 总计 | 等回复（relay 或直连加 daemon） | 客户端 |
|---|---|---|---|
| 非调试，空闲 | 54.6 | 15.5 | 38.2 |
| 非调试，bulk 饱和 | 97.8 | 20.7 | 72.2 |
| 调试，空闲 | 77.9 | 18.1 | 59.6 |
| 调试，bulk 饱和 | 147.5 | 26.9 | 112.4 |

中位数上等回复只占约 20–30%，其余是客户端；每个命令的客户端部分（授权、绑定、解包）非调试空闲约 10–12 ms，调试约 17–19 ms。bulk 饱和让客户端部分变大，等回复变化不大，因为直连 bulk 的加解密与审批争用同一台设备的 CPU。最慢的 5% 样本（非调试，约 210–230 ms）里，客户端约 140–180 ms，等回复约 50–65 ms；客户端的停顿落在租约检查、封装和嵌套读取里，平时 2–5 ms 的步骤偶尔变成 50–100 ms。对照：协程睡眠加切线程做哈希（1000 次）p99 5.0、最大 6 ms；空闲 200 ms 后再切（300 次）p99 4.8 ms；4 KiB 写加 fsync（300 次）p99 3.8 ms；所以不是模拟器的通用调度抖动、空闲唤醒或存储刷盘。停顿原因没有查明。

**复现旧的全套 E2E**（`DirectTransportE2ETest`，调试构建，20 个样本，p99 即最大值）：两次运行里一次停在「bulk 下载升级到直连」之前，另一次走到审批：基线 89.7，p50 151.5，p95 328.2，p99 392.3 ms。与笔记本上的 55–59 基线、243–316 p99 同量级，调试构建在安静机器上并没有明显更好。

**不覆盖**：真机、iOS（iMac 没有 Xcode）和网页；R8 发布构建；多个 bulk worker；WAN 延迟（harness 的中继在本机回环）；停顿原因。夹具修正：iMac 上用户的 zsh 配置在 pty-host 里不上报 CLI 启动，daemon 一分钟后结束会话，测试夹具在宿主侧补写那份报告（假 CLI 与审批无关）。host 脚本、延迟代理、运行脚本和原始 JSON、logcat 保留在任务报告，不入库。临时模拟器、AVD、server、daemon、工具链和 /tmp 私有目录在结束后已删除。

## 设置页与电脑页重设计（2026-11-19）

按 [client-v64](design/client-v68.html)（自 `client-v63.html` 迁移更新）、[design-system](design-system.md) 与已定稿交互稿，在不改动线上 wire v17 协议的前提下完成 `clientcore` 视图模型（`settings_view.proto` / `clientcore/screens` / `clientcore/app`）、`i18n` 双语文案及 Web（窄屏与 `>=900px` `s0–s3` 双栏）、Android（手机与 `>=840dp` 平板）、iOS（iPhone 与 iPad，含新增 `UsageScreen` 与 `MachineStorageScreen`）三端同构落地：设置页 4 组与独立危险卡、纯「客户端」二级页、「通知」二级页、电脑页 4 模块 +「电脑状态」概览卡、CLI 设置与统一直连单层弹层、「附件存储」组成条与单选上限页，以及磁盘/直连/CLI 停用跨页直达。

- **协议与文案 / 构建检查**：`proto/remoteagent/v1` 零改动；`scripts/i18n.py generate --check`、`scripts/i18n.py lint`、`scripts/public_scan.py` 通过；`scripts/core/build.sh all` 与 `android-host` 全量产物生成通过。
- **Go 与 Core**：`cd clientcore && go test ./...`、`go test ./...` 与 `python3 scripts/dev/check.py go full`（覆盖 `cmd/...`、`internal/...`、`clientcore/...`）全部通过。
- **Web**：`python3 scripts/dev/check.py web full` 通过（`tsc -b` + `vitest run`：130 个测试文件 1759 条用例通过，2 条既有跳过）。
- **Android**：`python3 scripts/dev/check.py android full`（`:core:test`、`:terminal:testReleaseUnitTest`、`:app:testDebugUnitTest`、`:app:lintVitalRelease`）`BUILD SUCCESSFUL`。
- **iOS**：`ConnectHardwareKeyboard = false` 下在 `iPhone 18 Pro` 模拟器串行执行 `ios/scripts/check.sh`（Swift package 测试、`buf generate` 一致性、`RemoteAgentTests`）与 `ios/scripts/check.sh ui`（全套 UI 自动化）均以退出码 `0` 通过。
- **隔离 E2E 与无头 Playwright 验证**：通过 `scripts/dev/e2e-up.sh` / `dev-env.sh` 启动隔离 relay 与新配对守护进程，在无头浏览器完成账户初始化、四图确认配对、实时电脑页 4 模块查看、WebRTC 直连协商、Codex 停用切换与重载持久化校验，以及 `#/settings` 与电脑页在 `390x844` / `1440x900` 暗色模式与 `200%` 根字号（`32px`）下 `scrollWidth <= clientWidth` 无水平溢出与无原生 `<select>` 验证。
- **未覆盖**：真机端到端安装、iOS 真机推送与真机屏幕交互仍沿用既有限制（见 [plan](plan.md)）。

## S4 共享核心直连与终端恢复接线验收（2026-11-21）

在独立工作分支 `wt/s4-wiring`（基于 `v0.94.2` / `f38f590cb`，尚未合入 `main` 与发布）完成直连选路、诊断视图、系统随机数字节池（去除 `shared/linkcore` 自写 DRBG）及终端重连恢复进入共享 Go 核心 `clientcore` 后的三端收口验收与隔离真实 CLI 端到端验证。三项隔离真实 CLI 端到端运行于终版传输/终端恢复提交 `579607187`，之后仅追加提交 `6266020b6`（修复 `clientcore/sync` 在 `FetchLists`/`FetchDevices` 并发期间丢失在途 `DeviceUpdated` 推送的列表对账竞态）与本轮文档/最终 HEAD 全套检查。全部端到端测试均从当前检出构建本地隔离 `remote-agent-server`、本地独立 STUN（UDP 3478）与隔离 `daemon`（独立状态目录与 tmux socket，不连日常账户或真机），真实 CLI 使用 Claude Code `v2.1.322`（daemon 同步探测到 Codex `0.166.0`、Antigravity `1.5.14`）。

### 隔离真实 CLI 端到端

- **网页端（终版重编 `core.wasm`，Chromium 无头 Playwright，全部为直接浏览器界面操作）**：
  - 通过 UI 完成建号（setup token）、协议 10 配对码接入隔离 Mac daemon 与四图确认；电脑页确认 `直连 / 用于文件 / 正在使用` 与弹层 `正在用直连 · 8 ms`（`daemon.log` `probes_echoed=84`）。
  - 在弹层关闭 `允许直连` 后经中继浏览目录选中隔离项目目录，重新开启后自动恢复 `正在用直连`（`probes_echoed=96`）。
  - 新建 Claude Code 会话并随首条消息发送 `920,000 B`（`898.4 KB`）文件附件，在 daemon 上传目录核对 SHA-256（`d1450b2924da76262bce8d887892ef33d3506541778e188cf9240175cae5f144`）一致；在`终端`页通过键盘确认目录信任弹窗，收到 Claude Code `E2E_OK` 回复（`本轮用时 3 秒 · 30k tokens`）。
  - 停留在实时分屏 `终端` 视图不刷新浏览器、杀掉并重启中继：`server.log` 于 `+2 秒` 记录 `machine connected`、`+4 秒` 自动 `terminal stream joined`，页面恢复 `● 已连接`、实时终端画面与会话顶栏 `⚡ 直连`（气泡显示 `7 ms`，`daemon.log` `probes_echoed=95`）。
- **Android 端（`arm64` 模拟器，Debug APK 经 `adb reverse` 访问隔离中继，全部为模拟器直接触摸界面操作）**：
  - 通过 UI 完成建号、协议 10 配对与直连建立（无测试 hook；DTLS 与 ICE 连通，电脑页显示 `直连 / 用于文件 / 正在使用`）。
  - 关闭 `允许直连` 走中继完成 `新任务` 目录浏览，重新开启后自动恢复 `正在用直连`。
  - 发起 Claude Code 会话并从模拟器发送 `920,000 B` 文件（daemon 端 SHA-256 精确匹配），通过终端按键工具栏确认目录信任，收到 `E2E_OK`（`本轮用时 4 秒`）与实时终端画面；切后台（Home）后直连按规则关闭（`dc0_closed`/`paths_closed`），切回前台自动重建。
  - 在三类场景复测中继重启自动恢复：停留在`终端`标签经历约 70 秒长断网重启中继（+20 秒自动 `terminal stream joined`，切`聊天`页显示 `⚡ 直连`）、停留在`终端`标签 2 秒快重启（+3 秒自动 `terminal stream joined` 且实时画面恢复）、停留在`聊天`标签重启中继后再切回`终端`（+1 秒自动接通）。
- **iOS 端（`iPhone 18 Pro` 模拟器，Debug 构建，部分流程由 `Launch.swift` 启动参数与 Darwin 调试信号驱动）**：
  - 使用 `-joinServer` / `-joinCode` 启动加入与 `debug.join.confirm` 完成协议 10 配对，随后关闭临时网页管理端仅保留 iOS 模拟器、daemon 与中继。
  - 通过 `debug.route` + `debug.app.open` 验证电脑页建立直连（`daemon.log` `probes_echoed=59`、`ice=connected`）。
  - 隔离 CLI 启动 Claude Code 会话后切至 `terminal/<id>`，`server.log` 记录 `terminal stream joined`；通过 `debug.term.down` / `debug.term.enter` 确认目录信任，`debug.term.dump` 确认实时终端且回复 `E2E_OK`。
  - 停留在 `terminal/<id>` 杀掉并重启中继：`server.log` 于 `+1 秒` 记录 `machine connected`、`+6 秒` 自动 `terminal stream joined`，无需点「重新连接」即恢复 `state: live` 终端画面；切至 `machine-direct/<id>` 截图显示 `正在用直连 21 ms`。
- **未覆盖**：Android/iOS 真机（Pixel 3、iPhone）与真实移动网络（Wi-Fi↔蜂窝切换、真实 NAT 穿透）、iOS 后台/前台与无调试信号纯手势交互、Android Release R8 包端到端、多电脑切换及第 2–4 期热备压测。

### 最终产物体积与代码行数变化

- **产物体积（Go `1.26.11`，`-s -w`）**：
  - **网页**：`core.wasm` 原始 `10,427,368 B`、brotli（q11）`1,840,351 B`；首屏下载合计 brotli `2,170,267 B`（`fpJs=303,127 B` + `fpCss=26,789 B` + `fpWasm=1,840,351 B`，门限 `2,400,000 B`）。
  - **Android release APK**：`unzip -lv` 确认仅含 `arm64-v8a`（无 `x86_64`），`lib/arm64-v8a/libgojni.so` 为 Stored（不压缩）`7,275,936 B`（超出 6 MB 上限，待定见 [plan](plan.md#待确认)）。
  - **iOS `Corebind.xcframework`**：`ios-arm64` 切片文件 `8,769,696 B`（`__TEXT` `5,174,851 B` 约 `4.94 MiB`，非零填充 `__TEXT+__DATA_CONST+__DATA` `6,326,650 B` 约 `6.03 MiB`）。
- **相对基线 `f38f590cb` 的代码行数变化**：
  - **新口径**（`scripts/dev/code_size.py`，含 `.js` 与 `.java`）：`web` `43,752 → 42,212`（`-1,540`），`android` `61,707 → 58,806`（`-2,901`），`ios` `61,712 → 60,788`（`-924`），`clientcore` `40,358 → 44,500`（`+4,142`），客户端合计 `207,529 → 206,306`（`-1,223`）；测试合计 `101,906 → 101,008`（`-898`）；`root-go` 参考 `70,623 → 70,787`（`+164`）。
  - **旧口径**（按 `f38f590cb` 版脚本统计，不含 `.js` 与 `.java`）：`web` `43,194 → 41,993`（`-1,201`），`android` `52,412 → 50,740`（`-1,672`），`ios` `61,712 → 60,788`（`-924`），`clientcore` `40,358 → 44,500`（`+4,142`），客户端合计 `197,676 → 198,021`（`+345`，因未计入本次在网页 `.js` 与 Android `.java` 删去的 `-339` / `-1,229` 行）；测试合计 `101,807 → 100,909`（`-898`）。

## S5+S6 安全原语、安全门与安全流程进核心验收（2026-11-22）

在独立工作分支 `wt/s5-security`（基于 v0.97.0 / `aa509660e`，协议保持 `17`；2026-11-22 已 rebase 到 v0.98.1 并整合中继/端到端版本拆分，Relay、Peer 均为 `17`，安全流程的中继入口改用注入的 `RelayVersion`）连续完成 S5（`4771b58ca..c73b7cf2f`：安全门、信封/成员链/租约/HPKE 进 `clientcore/security` 与 `shared/devicesec`，`CryptoBatch`/`Key*` 走 Effect）与 S6（`9573115e6..56803fffb`：持久化安全操作、建号/配对/移除/X 轮换/恢复码轮换/交接/紧急恢复与统一 v4 安全记录进核心并移除 `SecCall` 过渡桥），并在隔离端到端复现并追加提交 `0e01b2916`（修复移除后点击「重新加入账户」跳到 `#/pair?` 仍把空查询串当成 `rawLink` 传给核心导致报错的回归）。本地安全记录不写迁移代码，遇到升级前旧格式时清掉本地安全记录、提示并按正常流程重新配对（daemon 不变）。

### 自动检查与体积对照（相对基线 `aa509660e`）

- **全量检查**：
  - `56803fffb` 上通过：`SecCall`/`SyncSecurityEffect`/`SecurityRecordEvent`/`secCall` 跨端检索 `0` 命中、`i18n.py generate --check && lint`、`RA_CORE_FORCE=1 ./scripts/core/build.sh all`、`check.py go full`（root 与 `clientcore` 均 `-count=1`）、`check.py android full`（`:core:test` `172` 项：`171` 通过 / `1` 跳过，`7/7` terminal，`610/610` App 单元测试）及 `:app:assembleRelease :app:compileDebugAndroidTestKotlin`、`ios/scripts/check.sh`（`RemoteAgentCore` `67` 套件 `361` 项，`RemoteAgentTests` `331` 通过 / `1` 跳过 / `0` 失败），以及在同代码 `S6d` 提交前通过的 `ios/scripts/check.sh ui`（`RemoteAgentUITests` `11/11`）。
  - `0e01b2916`（仅改 `web/src/views/Pairing.tsx` 与 `pairing-wait.test.tsx`，Go / Android / iOS / i18n 源码未变）上通过：`python3 scripts/dev/check.py web full`（`tsc -b` 洁净，`101` 文件通过 / `2` 跳过，`1,467` 用例通过 / `2` 跳过）与 `python3 scripts/i18n.py lint`。
  - `pnpm --dir web run build`（`0e01b2916`）：Vite 成功生成 `web/dist`，但 `web/scripts/check-first-paint-budget.mjs` 退出码 `1`——网页首屏 brotli 为 `fpJs=267,452 B, fpCss=26,789 B, fpWasm=2,340,004 B, fpTotal=2,634,245 B`（相对未放宽的 `2,400,000 B` 门限超出 `234,245 B`；在 `56803fffb` 为 `fpTotal=2,634,146 B`）。
- **产物与核心包体积（Go `1.26.11`，`aa509660e → HEAD`/`56803fffb`）**：
  - **网页**：`core.wasm` 原始 `10,453,692 B → 14,062,643 B`（`+3,608,951 B`）、brotli（q11）`1,844,331 B → 2,340,004 B`（`+495,673 B`）；首屏合计 brotli `2,174,507 B → 2,634,245 B`。`GOOS=js GOARCH=wasm go list -export -deps ./cmd/corewasm` 统计 `127` 个列出包（`126` 导出，`_pkg_.a` 合计 `62,800,956 B`）升至 `134` 个列出包（`133` 导出，`_pkg_.a` 合计 `73,717,650 B`，`+10,916,694 B`），新增包为 `bufio`、`compress/flate`、`crypto/hkdf`、`crypto/internal/fips140/hkdf`、`clientcore/domain/entropy`、`clientcore/security` 与 `shared/devicesec`；`56803fffb` 上最大的 `.a` 包括 `clientcore/gen/remoteagent/core/v1`（`13,613,072`）、`runtime`（`9,393,100`）、`clientcore/gen/remoteagent/v1`（`5,488,734`）、`clientcore/security`（`4,912,426`）、`clientcore/sync`（`3,090,150`）、`clientcore/screens`（`3,056,580`）、`clientcore/app`（`2,733,992`）、`reflect`（`2,594,652`）、`clientcore/transport`（`1,973,284`）。
  - **Android**：`corebind.aar` `5,274,708 B → 6,543,011 B`；`app-release.apk` `27,808,021 B → 28,373,986 B`；`app-debug.apk` `91,627,587 B → 91,836,831 B`；release APK 中唯一 ABI `lib/arm64-v8a/libgojni.so`（Stored 0%）`7,289,920 B → 9,204,672 B`（`+1,914,752 B`），而随迁出原生逻辑的 DEX 体积从 `classes.dex` `7,360,184 B` + `classes2.dex` `2,779,772 B` 变为 `6,525,200 B` + `3,673,012 B`。
  - **iOS `Corebind.xcframework`**：`ios-arm64-simulator` `8,802,464 B → 11,084,928 B`；`ios-arm64` `8,788,696 B → 11,071,160 B`（`+2,282,464 B`）；`macos-arm64` `8,762,584 B → 11,045,032 B`；`otool -l` 非零填充段 `ios-arm64` 为 `__TEXT` `5,185,561 → 6,611,160 B`、`__DATA_CONST` `987,768 → 1,240,460 B`、`__DATA` `165,455 → 171,055 B`（三者合计 `6,338,784 → 8,022,675 B`）。
- **代码行数变化（`python3 scripts/dev/code_size.py --ref HEAD --base aa509660e`）**：
  - `web` 产品 `42,224 → 39,010`（`-3,214`）、测试 `27,489 → 24,098`（`-3,391`）；`android` 产品 `58,888 → 54,665`（`-4,223`）、测试 `32,994 → 30,321`（`-2,673`）；`ios` 产品 `60,811 → 58,074`（`-2,737`）、测试 `23,497 → 20,526`（`-2,971`）；`clientcore` 产品 `44,572 → 57,257`（`+12,685`）、测试 `17,149 → 22,715`（`+5,566`）；客户端四端合计产品 `206,495 → 209,006`（`+2,511`，三端壳合计 `-10,174`）、测试 `101,129 → 97,660`（`-3,469`）；`root-go` 参考 `70,812 → 71,300`（`+488`）。

### iMac 网页 1,000 条历史打开性能对照

在 Intel Core i7-10700（2.90 GHz，macOS 12.6）iMac 上独占测量锁、60 秒静默核查无干扰后，使用无头 Google Chrome `150.0.7871.125`（CDP）对同一本地隔离 relay 注入 1,000 条真实 AES-256-GCM + Ed25519 封装历史事件（序号 `1..1000`，无 `CurrentCheckpoint`，每次清空事件缓存，按 2 组预热 + 7 组 `AB/BA` 交替采样对比 `aa509660e` 与 `56803fffb`；之后仅在懒加载 chunk 改动的 `0e01b2916` 未改动 `core.wasm` 与历史解密路径）：

- **`cold_render`**（ms，n=7）：基线中位 `38.7`（最小 `37.8`，最大/p95 `43.3`）→ S5+S6 中位 `40.3`（最小 `38.7`，最大/p95 `40.9`）。
- **`cold_all1000`**（ms，n=7，完整 1,000 条解密与验签完成）：基线中位 `717.8`（最小 `612.9`，最大/p95 `726.5`）→ S5+S6 中位 `441.7`（最小 `424.2`，最大/p95 `476.3`，明显快于基线）。
- **`warm_render`**（ms，n=7）：基线中位 `179.2`（最小 `171.9`，最大/p95 `180.6`）→ S5+S6 中位 `174.5`（最小 `172.3`，最大/p95 `177.5`）；两组样本均为 `verified_earliest=[true]`。

### 隔离真实 CLI 端到端与三端有向交接

使用独立临时状态目录、隔离 relay、本地搭建 daemon 与真实 Claude Code `2.1.322` 会话，按 Playwright 无头 Chromium（`HeadlessChrome/157.0.0.0`）直接页面操作、Android `arm64` 模拟器直接触摸界面、以及 iOS 27.0 模拟器（启动参数 + Darwin 调试信号导航，`HandoffScreen` 按钮/开关与弹窗通过临时外部 XCUITest 直接点击原生控件）验证：

- **三端 `v0.97.0 → S6` 原地升级（daemon 不变）**：网页（同一 Chromium profile 切换静态包、`remote-agent-security-v3` 清除并建 `remote-agent-security-v4`）、Android（`adb install -r`）与 iOS（`simctl install` 覆盖）均检测到旧格式记录并清除，弹出「需要重新配对」说明且跨刷新/冷重启保留；确认已知后三端重新走协议 10 配对，重开同一真实 Claude Code 会话可见既有加密历史 `E2E_HISTORY_OK`。
- **三端功能主链路**：三端均完成协议 10 配对（承诺-揭示与四图 SAS 确认）、真实历史打开验签、`APPROVAL_MODE_ASK` 下发消息与审批（含工具运行写盘）、上传同一 `32,790 B` 附件（daemon 端 SHA-256 核对一致）、WebRTC 直连建立 + 关闭「允许直连」退回中继再恢复直连，以及强杀并重启中继后三端免重登自动恢复与后续消息送达。
- **管理流程与三条有向交接**：
  - 在权威网页端完成恢复码轮换；在 `X 轮换`（`#/settings/rejoin`，`existingRepair=true`）中核实 Ed25519 公钥前缀保持不变而 X25519 公钥前缀轮换且会话历史继续可读。
  - 在网页端移除设备并在被移除浏览器点击「重新加入账户」复现并修复 `0e01b2916` 缺陷，重构打包后确认经 `#/pair?` 完成手动输入配对码重连与身份轮替、历史恢复。
  - 连续完成三条有向交接：网页 → Android（Android UI 生成恢复码并通知，网页批准后退成已移除状态，Android 显示「当前管理端：本机」）→ Android → iOS（XCUITest 点击 iOS `生成新的恢复码`、切换离线保存开关并通知，Android 点击交接并退成已移除状态，iOS 显示「当前管理端：本机」）→ iOS → 网页（网页生成恢复码并通知，XCUITest 在 iOS 点选刷新与「交接给 Chrome · macOS」→「确认交接」并显示「已交接管理权」，网页成为唯一管理端并向真实 Claude Code 发送消息收到回复）。
- **未覆盖范围**：另三条反向/交叉交接（Android → 网页、网页 → iOS、iOS → Android）、48 小时恢复等待期与 72 小时租约过期真机实等（长时规则已在 Go 以注入时钟覆盖，含 `48 h` 恢复等待/否决与 `72 h` 租约边界）、真机（Android 手机 / iPhone / iPad）及真实移动网络（Wi-Fi↔蜂窝切换、APNs/FCM 系统推送到达），以及 iOS 全程无调试信号的纯界面手势配对与对话操作。

### S5+S6 反馈第 1 轮：审查修复、状态机瘦身与最终复验（2026-11-22，`86f20dc98`）

围绕 6 项独立审查发现、iOS `swift test` 挂起与核心/wasm 瘦身，在 `wt/s5-security` 上依次完成 iOS 取消传播修复（`238eb79fc`）、6 项审查修复与跨端回归测试（`87fa4e633`）、`sort`/`internal/reflectlite`/`slices.Sort` 清理与依赖守卫（`c66789b0c`）、`clientcore/security` 全流程显式状态机重写与 `protoc-gen-go-lite` 方向/编解码精简（`bb856f846`）、三端安全壳去重（`2cd094b6b`）、i18n 例外登记与 Web stub 清理（`fbb19f4f3`、`eb7a999f7`），以及实测端到端暴露出的两项真 BUG 修复（`86f20dc98`：`prepareEmergencyRecovery` 立即签名与网页恢复页 flex 不重叠/空 `Phase.UNSPECIFIED` 横幅过滤，以及 Android `AccountSecurity` 改用 `hasPendingOp()` 避免 protobuf-javalite 默认实例误报「未完成的安全操作」）。期间坚持「核心里不自写加密原语」边界，既有安全向量与 `KeySign` 精确字节测试全部不改期望直接通过。

- **在最终代码 `86f20dc98` 上通过的全量检查**：
  - Go：`CC=/usr/bin/clang go test -count=1 ./...` 与 `cd clientcore && CC=/usr/bin/clang go test -count=1 ./...` 全包通过（无跳过）；`python3 scripts/i18n.py generate --check && python3 scripts/i18n.py lint` 退出码 `0`。
  - 网页：`python3 scripts/dev/check.py web full` 通过（`tsc -b` 洁净，`101` 测试文件通过 / `2` 环境门控文件跳过：`web/src/test/transport-acceptance.test.ts` 与 `web/src/transport-admission.test.ts`；`1,470` 用例通过 / `2` 跳过）；`pnpm --dir web run build` 通过且 **`web/scripts/check-first-paint-budget.mjs` 一次过关**。
  - Android：`python3 scripts/dev/check.py android full` 通过（`:core:test` `173` 项：`172` 通过 / `1` 跳过 `io.github.lewin671.remoteagent.core.AdmissionFlowMeasurementTest > fullSnapshotApprovalUnderDaemonSaturation`；`:terminal:testReleaseUnitTest` `7/7`；`:app:testDebugUnitTest` `612/612`；`:app:lintVitalRelease` 通过）及 `:app:assembleRelease :app:assembleDebug` 成功。
  - iOS：`./ios/scripts/check.sh` 退出码 `0`，实测复核 `swift test` `363 tests in 67 suites` 全部通过、`xcodebuild -parallel-testing-enabled NO ... -only-testing:RemoteAgentTests test-without-building` `334 tests in 50 suites` 全部通过（`ui` 自动化未在无视图改动后重跑）。
- **瘦身前后体积与代码行数对照（`56803fffb`/`0e01b2916` → `86f20dc98`，基线 v0.97.0 `aa509660e`）**：
  - **网页**：`core.wasm` 原始 `14,062,643 B → 11,674,344 B`（`-2,388,299 B`），brotli（q11）`2,340,004 B → 2,095,457 B`（`-244,547 B`）；首屏合计 brotli `2,634,245 B → 2,389,575 B`（`fpJs=267,301 B` + `fpCss=26,817 B` + `fpWasm=2,095,457 B`，`budget=2,400,000 B`）。`GOOS=js GOARCH=wasm` 未剥离 wasm 函数体合计从 `9,624,068 B` 降至 `7,511,375 B`（`-2,112,693 B`），主力来自 `clientcore/security`（`1,569,561 → 883,839`）、`clientcore/gen/remoteagent/core/v1`（`990,608 → 382,327`）、`clientcore/gen/remoteagent/v1`（`651,400 → 319,515`）、`slices`（`236,778 → 2,160`）、`type_`（`248,002 → 80,358`）、`shared/devicesec`（`209,297 → 153,399`）、`internal/reflectlite`（`36,718 → 2,570`）与 `sort`（`27,039 → 10,954`，仅余 `compress/flate` 带入）；`_pkg_.a` 导出合计 `73,717,650 B → 70,147,090 B`。
  - **Android & iOS**：`corebind.aar` `6,543,011 B → 5,945,810 B`、`app-release.apk` `28,373,986 B → 27,620,322 B`、`lib/arm64-v8a/libgojni.so`（Stored）`9,204,672 B → 8,442,016 B`（`classes.dex` `6,529,612 B` + `classes2.dex` `3,671,632 B`）；iOS `Corebind.xcframework` `ios-arm64` `11,071,160 B → 10,178,240 B`（`ios-arm64-simulator` `10,192,008 B`、`macos-arm64` `10,135,728 B`），`size -m` 非零填充 `__TEXT+__DATA_CONST+__DATA` `8,022,675 B → 7,261,725 B`（`5,764,518 + 1,196,360 + 300,847`）。
  - **代码行（`python3 scripts/dev/code_size.py --ref HEAD --base aa509660e`）**：`web` `42,224 → 38,418`（`-3,806`）、`android` `58,888 → 54,250`（`-4,638`）、`ios` `60,811 → 57,890`（`-2,921`）、`clientcore` `44,572 → 56,448`（`+11,876`）、客户端四端合计产品 `206,495 → 207,006`（`+511`，三端壳合计 `-11,365`）、测试 `101,129 → 98,775`（`-2,354`）；`root-go` 参考 `70,812 → 71,837`（`+1,025`）。
- **瘦身后隔离真实 CLI 端到端实测（真实 Claude Code `2.1.322`、隔离 relay & daemon）**：
  - **三端主链路**：网页、Android arm64 模拟器（未触及 USB 连接的日常手机）与 iOS 27.0 模拟器（通过启动参数与调试信号配对/审批/上传，直连开关通过独立临时 XCUITest 点击原生控件）均完成协议 10 配对与 SAS 核对、历史 `E2E_HISTORY_OK` 读取、发消息与 Bash 审批写盘、附件上传（daemon 侧 SHA-256 核对一致）、WebRTC 直连与关闭直连退回中继再恢复，以及强杀重启中继后自动恢复与继续对话。
  - **升级、交接、换码与紧急恢复（问题 1 实测）**：复验网页 `v0.97.0 → HEAD` 原地升级重配对；完成网页 → Android 交接与 Android 恢复码轮换；修复 Android `AccountSecurity` 误报后在模拟器实测界面确认「未完成的安全操作」消失；修复网页紧急恢复（`86f20dc98`）后使用轮换恢复码完成「用恢复码找回管理权」正常点击复选框提交（实测 `relay.db` 写入精确 `48.0 h` `ready_ms`）、调低 `ready_ms` 完成恢复，随后网页成为「本机」管理端并成功执行「现在续期」与紧接的恢复码轮换（无 `stale` 回归），经同一保留 daemon 收到实时回复 `POST_RECOVERY_OK`，旧 Android 管理端重连后确认被移除（「服务器拒绝了这台设备的登录」）。结束时已停止全部临时进程与模拟器/模拟器应用并清理 `/tmp` 临时目录。

## 抗量子能力版：v3 账户原地升级到 v4 的隔离端到端验收（2026-12-20）

被测为工作分支 `wt/pq-migration` 的 `d55bd0676`（尚未合入 `main`、未发布；`PeerVersion` 保持 `18`），基线为 v0.117.0（`0b3b44e8d`）。环境为一台 macOS（Apple Silicon）本机：`ios/scripts/dev-env.sh start --no-account` 起的隔离中继（独立 `RA_DEV_DIR`、数据库、状态目录与 tmux socket）、带 `-tags dev` 构建的 daemon、Vite 开发服务器上的网页客户端（ego lite，Chromium 158），真实 CLI 为 Codex 0.166.0（模型 GPT-6-Luna · low）。网页上的建号、配对、升级、移除、换码、恢复申请都是直接界面操作；电脑加入用 `dev-env.sh join CODE --daemon`，在终端里核对四个图案后确认。状态版本以中继库 `security_states` 与 daemon `security-v4.db` 的 `states` 表中状态头的版本字段核对。

### 旧版建 v3 账户

- 用 v0.117.0 构建的中继、daemon 和网页：网页以 setup token 建账户，「添加设备」配对一台电脑，四图一致后加入。
- 网页新建 Codex 会话，聊天视图收发一轮；终端视图看到原生 Codex 画面，从终端键入消息并收到回复。
- 中继库 epoch 1、2 都是 v3 状态；daemon 的 `state-generation` 为 4。

### 原地换成新版

- 停止旧中继、daemon 与 Vite（按记下的 PID），把同一 `RA_DEV_DIR` 下的二进制换成本分支构建的，用原参数、原端口、原数据库、原状态目录重启；网页在同一来源（同一端口）换成本分支的 Vite，浏览器存储不动。
- 不需要清库或重新配对：中继原地多出 `device_pq_keys`、`pairing_admission_pq`、`security_recovery_pq` 表，daemon 库多出 `security_pq` 表（64 B 种子、`pq_bind_seq=1`）；daemon 启动时重新挂上原有两个 tmux 会话。
- 两端在启动后几秒内自动上报密钥：电脑一行（ML-KEM 1184 B），网页管理端一行（ML-KEM 1184 B + ML-DSA 1952 B），`bind_seq` 都是 1。
- 「设置 › 账户安全」出现「抗量子加密 2/2」，提示全部设备与中继就绪；原会话历史可读，新版下仍能收发消息。

### 电脑离线时升级，离线电脑追上链头

- 先停掉 daemon，再在网页确认升级：显示新恢复码，勾选离线保存后发布。中继 epoch 3 为 v4，页面显示「已启用抗量子加密（ML-KEM-768 与 ML-DSA-65）」。
- 电脑离线期间又做了三次状态变更，都是 v4：用 PQ 配对加入第二台电脑（epoch 4），再从设置里移除它（epoch 5，中继记录 `device removed by a security state`），然后在「恢复码」里换码（epoch 6）。离线电脑因此落后 4 个 v4 状态，链头之前停在 v3 的 epoch 2。
- 用新版二进制重启这台 daemon：本地 `states` 追到 epoch 6（3–6 为 v4），内容密钥覆盖到当前代，租约换成 PQ 证书；中继只记录一次 `machine connected`，此后没有断开；日志没有安全相关的警告或错误。
- 原会话里升级前的历史仍可读，新发的消息收到回复；终端视图可输入并收到回复；会话顶栏显示「直连」，气泡为「直连 · 2 ms」（peerwire 叠加 PSK 后的直连路径可用）。

### v4 下继续使用

- 网页与电脑继续收发消息，CLI 的 `session send` 也正常。
- 通知：网页开启安全通知与「一轮结束时」后，中继 `push_subs` 记下这台设备的订阅；轮次结束后中继没有记录推送失败。但测试浏览器的 GCM 未连接（`chrome://gcm-internals` 显示 Connection Client 未创建），浏览器收不到推送，Service Worker 解密并显示通知这一段**未覆盖**。

### v4 下配对新电脑

- 网页「添加设备」生成配对码，第三台电脑 `join CODE --daemon`，四图一致后加入（epoch 7，v4）；新电脑本地 `states` 同步到 epoch 7，`security_pq` 的 `pq_bind_seq=1`。
- 在新电脑上新建 Codex 会话，聊天与终端视图都能收发，直连生效（3 ms）。

### 恢复码

- 在全新浏览器来源（另一个主机名，没有本地密钥）上走「用恢复码找回管理权」：v3 时代的旧码和升级后被换掉的 v4 码都提示「恢复码无效」；当前码通过，生成新恢复码并提交申请，显示 48 小时后可生效。
- 原管理端首页出现申请横幅，通过「否决」进入恢复码页换码（epoch 8）后，申请页查询显示「这次恢复已被否决」，中继申请行记下 `rejected_ms`；两台在线电脑都追到 epoch 8。
- 原管理端页面在换码成功后仍显示申请横幅，刷新后才消失（未与基线对照）。
- 48 小时后完成恢复（v4 → v4 恢复转换）**未覆盖**：本机无法缩短等待期。

### 未覆盖

验收之后的提交（交接 offer 只采信 PQ 状态信封、按真实 404 判定旧中继、升级确认时再查交接 offer 等）只有自动测试覆盖，没有重走本流程。


Android、iOS 客户端（包括它们的升级卡与密钥托管）；网页推送真正送达与 Service Worker 解密；恢复的完成；管理权交接；以外部中继尚未升级时的「中继未升级」提示；Claude Code 与 Antigravity 会话；线上中继与真实 NAT。验收环境已停止并删除，测试来源的浏览器数据已清除；没有访问日常 remote-agent 状态，也没有部署。

## 抗量子能力版：网页、Android、iOS 与电脑四端原地升级与 v4 功能验收（2026-12-20）

被测为工作分支 `wt/pq-migration` 的 `4e48168b7`（尚未合入 `main`、未发布；`PeerVersion` 保持 `18`），基线为 v0.117.0（`0b3b44e8d`）。环境为一台 macOS（Apple Silicon）本机：`ios/scripts/dev-env.sh start --no-account` 起的隔离中继（独立 `RA_DEV_DIR`、数据库、状态目录与 tmux socket）、带 `-tags dev` 构建的 daemon、Vite 开发服务器上的网页客户端（ego lite），USB 连接的 Android 11 真机上以 `-PappIdSuffix=.v2dev` 构建的调试版（`adb reverse` 连本机中继，与正式版共存），以及一台临时 iOS 27 模拟器上的 Debug 版。真实 CLI 为 Codex 0.166.0（模型 GPT-6-Luna · low）。

操作方式：网页全部为直接界面操作；Android 用 `adb shell input` 点按和输入；iOS 用一个只存在于基线构建目录、不提交的 XCUITest 驱动按标签点按和输入，其中「终端里输入」和「添加附件」两处改用 App 自带的调试信号（`term.type`／`term.enter`、`files.add`／`images.add`），它们与点按走同一代码路径，但不是系统键盘或系统选择器。电脑加入用 `dev-env.sh join CODE --daemon`，在终端里核对四个图案后确认。状态版本以中继库 `security_states` 与各 daemon `security-v4.db` 的 `states` 表中状态头的版本字段核对。

### 旧版 v3 账户（四端）

- 用 v0.117.0 的中继、daemon、网页、Android 与 iOS：网页以 setup token 建账户，依次配对电脑、Android、iOS，四端核对图案后加入。中继 epoch 1–4 都是 v3，daemon 本地同样。
- 冒烟：三个客户端都能看会话列表、打开会话、聊天收发、在终端视图输入并在聊天里看到回复；网页、Android、iOS 各完成一次「询问」模式下的审批（允许），命令在电脑上执行。
- 旧版下会话内切换审批模式失败（见「问题」第 3 条），与本分支无关。

### 原地升级到新版

- 停掉旧中继、daemon 与 Vite（按记下的 PID），换本分支二进制，用原参数、原端口、原数据库与原状态目录重启；网页在同一来源换成本分支的 Vite；Android 用 `adb install -r` 覆盖安装（不清数据）；iOS 在同一模拟器上覆盖安装（不删 App）。
- 各端都不要求清库或重新配对，原会话历史可读；daemon 重新挂上原有会话。
- 启动后中继 `device_pq_keys` 为 4 行，等于设备数：电脑、Android、iOS 各一行 ML-KEM（1184 B），网页管理端另带 ML-DSA（1952 B），`bind_seq` 都是 1。
- 网页「设置 › 账户安全」显示「抗量子加密 4/4」并给出升级入口。Android、iOS 当时是普通成员，「账户安全」不显示升级卡，也没有任何抗量子状态（实现上升级卡只给管理端，见「问题」第 1 条）。

### 电脑离线时升级，离线电脑追链

- 先停 daemon，再在网页确认升级（新恢复码、勾选离线保存）：中继 epoch 5 为 v4，网页显示「已启用抗量子加密（ML-KEM-768 与 ML-DSA-65）」。Android、iOS 在线自动跟上：两端「远程控制有效期」都更新为升级时签发的新租约，会话列表照常可用。
- 电脑离线期间又做了三次 v4 状态变更：PQ 配对第二台电脑（epoch 6，它在线时显示直连）、从设置里移除它（epoch 7）、在「恢复码」换码（epoch 8）。
- 用新版重启离线 daemon：本地 `states` 追到 epoch 8（5–8 为 v4），日志无安全相关告警；网页在原会话发消息收到回复，终端视图输入并收到回复，会话顶栏为「直连」。

### v4 下三个客户端逐项

| 功能 | 网页 | Android | iOS |
|---|---|---|---|
| 新建会话、聊天收发 | 通过 | 通过 | 通过 |
| 终端视图输入输出 | 通过 | 通过 | 通过（调试信号输入） |
| 审批允许 / 拒绝（含拒绝理由） | 通过 | 通过（拒绝走首页卡片，允许走会话） | 通过 |
| 中断本轮 | 通过 | 通过 | 通过 |
| 会话内切换模型 | 通过（首次一次提示「电脑的回复未通过验证」，实际已切换，重试正常） | 通过 | 通过 |
| 发送文件与图片 | 通过（电脑读到文件内容、识别图片颜色） | 未覆盖（系统文件选择器不响应注入点按） | 通过（调试信号添加） |
| 定时任务查看、新建、立即运行 | 通过 | 通过 | 通过 |
| 设备列表、连接检测（直连） | 通过 | 通过 | 通过 |
| 「账户安全」v4 状态 | 管理端显示已启用 | 作为管理端时显示已启用；普通成员不显示 | 同 Android |
| 关闭后重新打开，不要求重新配对 | 通过 | 通过 | 通过 |
| 本地通知 | 未覆盖 | 未覆盖：调试包不启用推送（设置页提示「本版本未启用后台推送」） | 不适用：iOS 版尚无提醒（设置页说明） |

冷启动到会话列表可用的时间（三次）：网页重新载入 v3 为 1.09 / 0.66 / 0.76 s，v4 为 1.13 / 0.67 / 0.65 s，关闭标签页后新开 0.67 s；Android 强制停止后启动（含约 1 s 的界面取样间隔）v3 为 1.8–1.9 s，v4 为 1.8–1.9 s（另有一次 5.4 s 的离群值）；iOS 从 XCUITest 启动到列表出现 v3 为 10.9 / 6.7 / 6.7 s，v4 为 11.0 / 6.8 / 6.7 s（含测试框架开销，只作前后对比）。未见明显变慢。

### 管理权交接矩阵

- 网页 → Android（epoch 9）→ iOS（epoch 11）→ 新网页来源（epoch 14）。每次由接任端生成并确认保存新恢复码、上报 ML-DSA 公钥（中继该设备 `bind_seq` 变为 2），原管理端「交接给…」确认后自己被移出，页面显示「本机已被移出账户」。
- 每任新管理端都做了签名操作：Android 配对一台新电脑（epoch 10）；iOS 配对一台新电脑（epoch 12）并配对一个新网页客户端（epoch 13）；新网页移除一台电脑（epoch 15）。各次之后在线电脑与客户端都追到对应 epoch，被移除的电脑停在移除前。
- 新管理端的「账户安全」都显示「已启用抗量子加密」。

### v4 配对

- Android 管理端、iOS 管理端各配对一台新电脑，四图一致后加入；在新电脑上建 Codex 会话并收发（直连）。
- 另一个主机名的网页来源（没有本地密钥）用 iOS 管理端的配对码加入，能读取升级前 v3 时期的会话历史。

### 新账户直接以 v4 创世

- 在同一中继上由 Android 清除调试包数据后建第二个账户：中继该账户 epoch 1 即为 v4，Android 设备行带 ML-KEM 与 ML-DSA；配对一台电脑（epoch 2，v4），建会话收发正常、直连生效，「账户安全」显示已启用抗量子加密。

### 恢复码

- 在第三个全新网页来源走「用恢复码找回管理权」：v3 创世码、升级时生成的码、之后换过的码以及两次交接中被替换的码都提示「恢复码无效」；当前码通过，生成新恢复码并提交申请，显示 48 小时后可生效。
- 当前管理端首页出现申请横幅，经「否决」进入恢复码页换码（epoch 16）后，中继申请行记下 `rejected_ms`，申请端查询显示「这次恢复已被否决」，在线电脑追到 epoch 16。换码后管理端页面仍显示横幅，刷新后消失。
- 48 小时后完成恢复**未覆盖**。

### 问题

1. 普通成员看不到抗量子状态：Android、iOS 不是管理端时「账户安全」既没有升级卡，升级完成后也没有「已启用」的说明（`buildPQUpgradeCard` 对非管理端返回空）。验收后已改为升级完成后成员也显示「已启用」状态（`8ff0577ce`），只有自动测试覆盖，未在真机上复看。
2. 网页会话内切换模型时，一次提示「没能切换：电脑的回复未通过验证，不确定指令是否执行」，但终端里 Codex 已切换；重试同一操作正常，Android、iOS 未出现。未与基线对照，是否本分支引入未定。
3. Codex 0.166.0 的 `/permissions` 打开的是预设列表，daemon 切换审批模式失败并提示「电脑的回复未通过验证」，输入框残留字符。基线 v0.117.0 同样复现，属外部 CLI 适配，与本分支无关。
4. 新电脑默认模型为 GPT-6.1-Sol 时，Codex 报「该模型不支持 ChatGPT 账户」，聊天视图只显示「本轮用时 8 秒」，没有错误文字，需到终端才看得到。与本分支无关。
5. 同名电脑在新会话的电脑选择里只显示主机名，无法区分（设置页带设备编号）。与本分支无关。
6. 连接检测里仍列出已移除的电脑（显示离线）；客户端刷新页面时中继记录 `internal error err="context canceled"`。均为轻微问题，未与基线对照。

### 未覆盖

Android 发送文件与图片（系统文件选择器在注入点按下不响应）；Android 与 iOS 的本地通知和推送（调试包无推送、本地中继无推送凭据，iOS 版本身没有提醒）；网页推送；切换审批模式（外部 CLI 原因）；恢复的完成；以外部中继尚未升级时的「中继未升级」提示；Claude Code 与 Antigravity 会话；线上中继与真实 NAT。验收环境、临时模拟器、调试包、`adb reverse` 与测试来源的浏览器数据均已清除；没有访问日常 remote-agent 状态，也没有部署。

## 加减设备不重发会话的隔离端到端验收（2026-12-21）

隔离的本地中继和 daemon、两个网页客户端（同一浏览器的两个来源，直接界面操作），6 个真实 Claude Code 会话（1 个运行中、5 个已结束）。以中继数据库里每个会话的 `meta_revision` 判断是否重发。规则见 [architecture §9](architecture.md#9-账户设备和密钥)。

| 操作 | 重发的会话 | 其他结果 |
|---|---|---|
| 第二个客户端配对加入 | 0 | 新客户端列出全部 6 个会话的标题，能打开加入前结束的会话；`security-published` 前移 |
| 加入后改一个会话的名字 | 1（被改的那个） | 新客户端收到新名字 |
| 移除第二个客户端 | 0 | `security-published` 前移；之后的改名照常到管理端 |

未覆盖：交接管理权和更换恢复码（不重发），以及紧急恢复、首次加入和电脑换身份（全量重发），只有自动测试；移动端没有单独验；没有让 CLI 产生新的对话内容，新事件不被长时间挡住只有自动测试。

## 新配色、审批卡与宽屏表面的界面验收（2026-12-22）

规则见 [design-system §2、§6](design-system.md)，画面见 [client-v68](design/client-v68.html)。隔离的本地中继和 daemon、临时账户，真实 Claude Code 2.1.354 / Haiku 5.5 会话，各端亮暗两套。

| 客户端 | 走过的操作 |
|---|---|
| 网页（手机与宽屏宽度） | 审批、提问、终端、设置各页共 79 张截图逐张对照；终端首次打开时上方提示条不再盖住前 4 行，手机与宽屏各开 8 次行列数不变 |
| iOS 模拟器 | 信任目录弹窗 → 终端按键确认 → 发消息 → 在聊天里允许 → 文件确实写出；键盘弹起时审批卡完整可见 |
| Android（Pixel 3，Android 11） | 在手机上建账户并批准电脑加入；信任目录弹窗、首页和会话里各允许一次、首页拒绝一次（文件没有写出）；断网时的首页与会话；设置、电脑、客户端、新定时；200% 字号下的首页、设置、电脑、新定时；用 `wm size` 模拟 1280×800 dp 的平板窗口看侧栏（含长列表）、会话、并排 |

真机上发现并修好：等你处理的列表原来只有一行、下面又来一行时，原来那行变成空白（Android 12 及更早；v0.121.0 有同样的代码），直到重启 App；原因是 Compose 在圆角从四角一致变成只有上面两角时丢掉已画的内容，且不再重画。改之前的构建上出现三次，改后同样步骤不再出现；自动测试没有覆盖（Robolectric 不能还原该系统版本的图层）。

### 问题

Claude Code 2.1.354 改了菜单文字，daemon 认不出提问和计划：客户端回答提问提示「没送到」，计划只显示「终端里有弹窗」，要到终端处理。属外部 CLI 适配，与本次改动无关。

### 未覆盖

真实平板；Android 平板的定时页仍是手机版式居中，没有侧栏；iOS 26 以前侧栏顶部的渐隐；网页暗色分段控件滑块最后一次调亮（与 iOS、Android 同一个值）没有再在浏览器里截图；模拟平板窗口下没有试键盘。
