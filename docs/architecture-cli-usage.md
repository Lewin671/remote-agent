# 接入 CLI（Codex / Antigravity）与模型用量

本文承接 [architecture.md](architecture.md) 中 Codex 接入与升级适配（第 6、14 节）、多 CLI 通用做法与 Antigravity 接入（第 19 节），以及模型用量与输出速度（第 22 节）的详细设计，保留原章节编号以便代码注释与跨文档引用。总体架构、协议分层与 Claude Code 接入见 [architecture.md](architecture.md)，各 CLI 实测行为见 [codex-notes.md](codex-notes.md)、[claude-code-notes.md](claude-code-notes.md) 和 [antigravity-notes.md](antigravity-notes.md)，当前实现状态见 [plan.md](plan.md)。

## 6. 接入 Codex

下面每条做法都基于 [codex-notes.md](codex-notes.md) 里的实测，括号里的「notes §n」指它的第 n 节。升级 Codex 后要跟着复核。

- **启动**：tmux pane 里运行 `remote-agent pty-host -- …`。会话分两种来源，按新建请求里有没有带环境变量区分（客户端经过 relay 来的命令不带，relay 会把客户端的去掉）：
  - **从终端开的会话**：`pty-host -- <CLI 路径> …`，直接执行 CLI；环境变量取自发起的 `remote-agent codex` 进程，也就是那个终端，里面临时 `export` 的变量照旧有效。执行哪个 CLI 也和在那个终端里敲命令一样：用户配置了路径（同下）就用它，否则 daemon 按命令名在会话环境的 PATH（终端的 PATH，`agent.env` 设了 PATH 时以它为准）里找，和 shell 查 PATH 的规则一致：按顺序，跳过空项和相对路径，取第一个可执行的普通文件。所以终端 PATH 里排在前面的包装脚本（比如加代理的 shim）照样生效，不会被 daemon 启动时 PATH 里的那个绕过。PATH 里找不到（包括没有 PATH）时不启动，也不退回 daemon 自己的那个，而是在建 tmux 会话前报错，说明命令、找的是终端的 PATH 还是会话保存的 PATH，以及可以用 `REMOTE_AGENT_CODEX`/`REMOTE_AGENT_CLAUDE` 给 daemon 指定路径；恢复、分叉和从这类会话派生的定时任务都按 `env.json` 里保存的 PATH 重新找，找不到同样不启动。找到的路径和登录 shell 的报告一样记成这个 CLI 的位置（见下面「CLI 怎么找」）。`doctor` 的会话不带调用方的环境，仍用 daemon 自己的 CLI。
  - **客户端开的会话**：`pty-host --clean-env -- <登录 shell> -l -i -c <脚本> …`。账号的登录 shell（macOS 从目录服务、Linux 从 `/etc/passwd` 取；取不到时退回 `$SHELL`，再退回 `/bin/sh`）以交互式登录 shell 加载用户的 shell 配置后 `exec` CLI，和电脑上新开一个终端标签页一样；CLI 按用户配置的路径（`REMOTE_AGENT_CODEX`/`REMOTE_AGENT_CLAUDE`，或 `--codex`/`--claude`）或按命令名在新 shell 的 PATH 里解析。环境每次现算，所以改了 shell 配置、升级 nvm、装新命令、CLI 换了位置，都在下一个会话生效，不用重新 `install` 或重启 daemon。
    - **起点环境**：shell 拿到的是新终端的环境，不是 daemon 的：身份和系统变量（HOME、USER、LOGNAME、SHELL、TMPDIR、locale、`SSH_AUTH_SOCK`）加系统默认 PATH，再叠加 `~/.remote-agent/agent.env` 和 remote-agent 自己的变量（`RA_SESSION`、`RA_EXE`、`REMOTE_AGENT_HOME`、`CLAUDE_CODE_DISABLE_CRON`、`CLAUDE_CODE_DISABLE_1M_CONTEXT`）。daemon 的 PATH 是它启动时的快照，传下去的话 nvm 之类的工具会沿用旧路径，所以不传；`--clean-env` 让 PTY 代理只把这份环境交给 shell，不继承 tmux（即 daemon）的环境。
    - **CLI 怎么找**：命令和参数作为位置参数传给脚本，脚本本身是固定代码，不拼 shell 字符串。脚本解析到 CLI 后把路径写进会话目录的 `shell-bin` 再 `exec`；找不到就写 `shell-error` 并退出。daemon 读到路径（或从终端开的会话在 PATH 里找到的路径）就把它记成这个 CLI 的位置，之后的版本检查、机器元数据里的已装列表和 `doctor` 都用它——它们跟着会话实际跑的 CLI 走，而不是 daemon 启动时 PATH 里的那个；每次启动前清掉上一份报告。
    - **失败要看得见**：shell 一直没启动 CLI（例如配置里有等待输入的命令）时，超过 `ShellStartTimeout`（默认 1 分钟）daemon 结束这个会话并在状态详情里写明；shell 找不到 CLI（配置的 PATH 里没有）或没跑到脚本就退出（配置报错）时，会话直接以对应原因结束。两种都不会一直停在「启动中」。
  - **环境变量**：`~/.remote-agent/agent.env`（放代理等变量，所有 CLI 共用一份；daemon 由 launchd 启动时读不到 shell 里的配置）叠加在两种来源之上，并设置 `RA_SESSION=<会话 ID>`、`RA_EXE=<remote-agent 的路径>`。
  - **不上命令行**：这些变量不经过 tmux 的命令行（命令行对本机所有用户可见，而环境变量里常有 API key），而是存进会话目录下只有自己可读的 `env.json`：从终端开的会话在恢复时沿用它，客户端开的会话只有起点环境（shell 现算的结果不落盘），每次启动另写一份副本交给 PTY 代理，读取后删除。
  - **hook**：用 `-c` 注入 `PermissionRequest`、`SessionStart` 两个 hook，只对这个会话生效。hook 的定义（命令和 `timeout`）必须固定：Codex 每个 hook 位置只记一份信任，定义一变就要重新信任，而且会顶掉之前的信任。所以命令写成 `"$RA_EXE" hook codex`，不含二进制的路径，换了路径或同时跑测试用的另一份二进制也不用重新信任（notes §3、§5）
- **退出清理**：会话结束后清理该次 PTY 启动创建的进程组。停止信号先交给 CLI，给它时间保存历史；无论主进程何时退出，都向同组剩余进程发 TERM，并在有界宽限后对仍存在的组发 KILL，避免主进程及时退出却留下忽略挂断的 helper。PTY 代理在终端消失后继续排空输出，避免 CLI 因输出阻塞无法退出。
- **locale**：daemon 没有 UTF-8 的 locale 时（launchd、systemd 启动就是这样）自己补上 `LC_CTYPE`，tmux 和 Codex 都继承它。否则 tmux 会把输出里的 tab 和非 ASCII 字符换成 `_`：会话列表读不出来，所有会话都会被当成已经消失，屏幕里的 `›` 也认不出来。标成已结束、但 tmux 会话其实还在的会话，daemon 启动时会重新接上
- **退出结算**：两个 CLI 确认退出后，先补读并持久化最后的 transcript，再把仍未结束的轮次记为中断。新启动的 CLI 不继承旧进程的运行状态；daemon 排队消息和 Claude 持有的消息一起结算：未写入的取消，transcript 已证明模型收到的记为提交，其余写入过的记为无法确认；先记结果，再移出队列，恢复时不自动重发。退出标记只记录进程已结束，不表示 transcript 已导入；重启时已退出会话也按事件 checkpoint 补读。最终读取或事件落盘失败时不结算输入，恢复前重试，避免漏回复或重复投递。
- **恢复会话**：`codex resume <Codex 会话 ID>`，沿用原来的参数，去掉位置参数（如第一句话），再用最近一轮的模型、effort 和审批模式覆盖；审批模式只在最近一轮的沙箱、审批策略和审批方与某个标准模式完全一致时才覆盖，免得把只读沙箱之类的更严设置放宽。Codex 不接受重复的 `-m`，命令行的审批选项又比 `-c` 优先，所以被覆盖的选项先从原参数里去掉。启动方式和最初的会话一致：从终端开的沿用 `env.json` 里的环境变量，并按其中的 PATH 重新找 CLI，客户端开的再经过登录 shell 现算一次（会话记着自己是哪种）。分叉同理（第 13 节）
- **启动弹窗**：用 `-c` 关掉检查更新、限额换模型提示等能关的弹窗；关不掉的 `Trust this folder?`、`Hooks need review` 每个目录或每套 hook 只问一次，客户端提示去终端处理。能不弹就不弹；信任目录是安全决定，留给用户在终端里做（notes §5）
- **启动时不注入**：Codex 在新目录启动时会先闪一下输入框再弹出信任对话框（notes §10），所以会话处于「启动中」时不注入，等状态检测连续两次看到同样的画面、进入空闲再说
- **防弹窗挡输入**：每次注入前先抓屏，确认没有弹窗挡着。判断画面时只看屏幕底部；以列表里选中的行判断有没有弹窗，标题只用来给弹窗命名，对话里出现同样的字不算（notes §5、§6、§10）
- **等画面**：轮询屏幕，等到预期画面出现再操作，并设超时；不用固定的 sleep（notes §6）
- **输入**：远程消息按到达顺序排队，一次注入一条；队列在受理前写入 `queue.json`，重启后接着发。每个会话的待处理输入（daemon 队列和 CLI 暂存合计）最多 256 条、文本合计最多 32 MiB，整个 daemon 的待处理文本最多 128 MiB。所有消息来源和新会话首条消息均在接管图片和插入队列前检查配额；超出返回 ResourceExhausted，不保留输入或图片所有权，等待处理或取消消息后释放容量。待处理请求 ID 始终参与去重，另记最近 1000 个已受理 ID；缓存滚动不会使仍排队或暂存的请求重复发送。写入前记下 `history.jsonl` 的位置和当前事件序号。事件记录和 `queue.json` 是先后两次写入：消息离开队列时先把结果记成事件，再从 `queue.json` 里去掉，结果记不下来就留在队列里稍后再试。daemon 重启时拿事件记录核对队列：结果已经记下的消息直接去掉，不再结算一次；最后一轮被中断而等待的消息还没存成暂停的，先补上暂停再恢复发送。已经写入、但 CLI 还没记下用户消息的那些（Codex 运行中发的消息要到下一次工具调用后才记；Claude Code 暂存着的）也从事件记录和暂存列表里重新认出来，之后出现的用户消息照样带上请求 ID 和来源；带图的消息除外，事件里没有它的文件和占位编号。`queue.json` 在但读不出来时，里面可能有已受理的消息和防重发的请求 ID，这个会话不再受理新消息、也不改写这个文件（其余照常：能看、能审批），等文件修好或删掉、重启 daemon 后恢复。
  - **写入**：注入时 daemon 先让 PTY 代理暂存本地按键，等 80ms 让已经敲下的键显示出来，再抓屏：输入框就绪且没有未发送的草稿，才一次写入 bracketed paste 包起来的正文和回车，然后放开暂存。暂存期间本地敲的键不丢，放开后按顺序进入新的输入框；PTY 是按顺序的字节流，它们一定排在这条消息的回车之后。
  - **PTY 背压**：PTY 写入不占用租约状态锁，本地和远程字节由同一个写入通道串行送入。远程写入最多等 2 秒，超时明确报告可能已经写入一部分，未写入的部分不再补发；租约照常过期，本地暂存按键在 CLI 恢复读取后继续送入。当前持有者续租不等待写入；新的暂存或远程写入在状态锁外等待前一批输入完成，等待和远程写入共用 2 秒期限，超时才报告失败，避免抓屏检查或新输入越过在途按键。
  - **有草稿或弹窗时**：本地有草稿或有弹窗时，消息继续排队，绝不覆盖或拼接草稿。
  - **启动预览的有界等待**：Codex 欢迎头没有权限/模型设置行、底部为空或仅有快捷键提示时，只能说它像 StartupDraft，不能据此否定 ComposerReady。当前 CLI 进程还没有被确认的输入时，从首次观察到该候选画面起，文字和图片最多额外等待 20 秒；画面变成正常状态行可提前放行。文字在 StartupDraft 中仍可被编辑、取消提交意图，命令中心内新建也不保存 Enter 意图，因此不假设文字可以可靠地提前提交。超过上限仍照常检查空草稿和弹窗后投递，由每条消息自己的 CLI 记录决定成功与否。任一已提交输入（包括本地终端输入）使本进程不再采用 Loading 提示；UNCONFIRMED 和复制的 fork 历史不算。daemon 重启从事件重建该确认，重新启动 CLI 时清除；普通进程内会话切换不清除。命令中心内再建 StartupDraft 不重新开启首次等待，后续消息仍逐条确认、拒收图片按 [图片失败清理](session-images.md#从客户端发图片) 处理；不靠菜单探测或新增 CLI 接口识别这些内部阶段。源码边界见 [codex-notes §10](codex-notes.md#10-屏幕和输入)。
  - **确认提交**：写入后以 `~/.codex/history.jsonl` 新增一行（已知 Codex 会话 ID 时只认这个会话的行）或 rollout 里出现这条用户消息，确认提交成功（notes §1、§10）。每条消息的状态以事件记录：排队、已提交、无法确认。
  - **确认不了不重发**：10 秒内确认不了的记为「无法确认」，**不重发**，因为按键已经送到，重发可能提交两次；写入时恰好 daemon 停了的，重启后同样只等确认、不重发。
  - **迟到的记录仍然算数**：Codex 在一轮开始后才记录用户消息，可能晚于这 10 秒（notes §10）。「无法确认」之后 rollout 里出现了这条消息，daemon 补记「已提交」，和这条用户消息一次写入事件记录、排在它前面，顺序与按时确认的一样（客户端靠这个顺序判断消息是谁发的）。客户端以每条消息最后一个状态为准，被推翻的「无法确认」不再提示；这种补记的「已提交」确认的一定是紧跟其后的那条用户消息，客户端不拿它去认领前面的消息。daemon 只在内存里记着哪些消息无法确认：重启后才到的记录不再改口。
  - **互斥**：注入、回答提问和中断共用一把锁，同一时刻只有一个操作使用 PTY 代理；代理也只允许持有暂存的连接写入和放开。正文里的控制字符会被去掉，避免提前结束粘贴
- **运行中的消息分两种**：
  - steer 是插入这一轮，daemon 照上一条的规则在输入框就绪时写入：Codex 运行中按回车就是插入当前这一轮；Claude Code 运行中回车会先进它自己的队列，等当前工具调用结束再并入这一轮（claude-code-notes §10）；Antigravity 默认配置下运行中回车排到下一轮并显示 `(alt+m to send immediately)`，daemon 在同一租约内确认空输入框上方出现该提示时补发 `Alt+M` 立即提升为当前轮插入，等当前工具步骤结束后并入（antigravity-notes §17）。
  - queue 是等这一轮结束再发，由 daemon 留在自己的队列里，看到这一轮结束（Codex 的 `task_complete`，Claude Code 的 `turn_duration`，Antigravity 的 `Stop`）后才按上一条的规则写入，不借用 CLI 自己的下轮队列：三个 CLI 行为一致，daemon 重启后还在，也能照常删除和点「立即插入」（若某 CLI 如 Antigravity 运行中不支持带图插入，则运行中带图消息在入队、恢复与注入边界自动归为 queue，不阻塞后续纯文字 steer，且客户端关闭其「立即插入」）。空闲时两者没有区别。
  - **还没送到 Agent 的消息都能删除**，不分 steer 和 queue：还在 daemon 队列里的直接移除（`CancelInput`）；Codex 的 steer 一写进终端就插进这一轮，算已送达，不能删除；Claude Code 与 Antigravity 的 steer 写进后先留在 CLI 自己的待送队列里，直到当前工具结束才并入，这期间 daemon 按 ↑ 把它拉回输入框、清空（Claude Code 以 transcript 出现不是 `absorbed_mid_turn` 的 `queue-operation remove` 为删除成功，Antigravity 核对拉回与清空结果）；先被并入了就报「已送达，不能删除」。↑ 会把 CLI 队列里的消息全部拉回，所以同时排着的其他消息在清空输入框之前先存回 daemon 的队列并暂停，确认输入框清空后才放开，照常重新写入；daemon 中途停了或输入框清不掉时它们保持暂停，等用户发送或删除，不会丢，也不会写进还留着原文的输入框。客户端待发流式气泡里的「立即插入」「编辑」（按原样合并或替换当前草稿）都由客户端用取消加重发或回填草稿组合实现，不新增协议命令；删除后立即生效，不保留撤销条。终端阻滞原因（`InputWait`）仅在队首存在未被 CLI 暂存的待注入消息且确实卡在终端草稿/弹窗/不可识别输入框时上报，并在状态恢复后即时清除。
  - **默认**：客户端默认发 steer，可在「设置 › 本机 › 运行中发送」按设备改为默认 queue，并支持右键/长按/`⌥/Alt+Enter` 单次切换；发送请求里带一个字段区分两种，没填时按 steer。不支持运行中插入的未知 CLI 仍强制走 queue 且关闭「立即插入」。
  - **一轮被中断后**，还没写入的消息（queue 的，以及 steer 但还没写入的）都暂停，不自动发出，等用户逐条选择发送或取消：中断往往说明方向变了，排好的后续消息可能已经不适用。暂停状态和原因同步给所有客户端
- **判断输入框**：抓屏时保留颜色属性（`capture-pane -e`），按**样式属性**判断，不按转义序列的字面写法：逐个解析行首的 SGR 序列得到加粗、变淡、反色，再看第一个可见字符。Codex 升级常换写法（0.159.0 把 `\e[1m` 换成了 `\e[0;1m`），样式本身不变。输入框的提示符是加粗的 `›`，占位提示是淡色字（前面可能先有背景色设置，判断时跳过开头的样式和空格，看第一个可见字符是不是淡色），列表里选中的行是加粗反色的 `›`。只有看到占位提示才认定输入框是空的：多行草稿的第一行可能是空的，其余行和底部状态栏分不开（notes §10）
- **找到 rollout**：`SessionStart` hook（发出第一条消息时触发）把 `RA_SESSION` 和 `transcript_path` 一起报给 daemon（notes §3）。CLI 是先启动、会话后登记的，启动得快的 CLI（Claude Code 在已信任的目录里）可能在登记完成前就发来这个 hook；daemon 让它等到登记完成再处理，不回「没有这个会话」，否则之后再没有 hook 的会话（如 bypass）就一直绑不上 transcript
- **轮次和空闲**：一轮以 `task_started` 开始，以 `task_complete` 或 `turn_aborted`（被中断）结束；屏幕底部的输入提示符作为辅助（notes §1、§8）
- **模型提问**：问题从 rollout 的 `function_call` 读出，它在等待回答时就已经写入，不需要 hook。回答时暂存本地按键、抓屏确认选择框还在，再注入选项编号；以 rollout 的 `function_call_output` 为准，先在终端里答了的就收回卡片。异步提问（`request_user_input_async`）不单独处理，一轮结束后当普通消息回复（notes §9）
- **中断**：只在一轮运行时发 Esc，绝不发 Ctrl-C。空闲时发 Ctrl-C 会清空输入框，再按一次会退出 Codex（notes §8）
- **切换模型和 effort**：空闲时操作 `/model` 菜单：按显示名在屏幕上找模型的编号并按下，在档位列表里用方向键移到目标档位后按 `s`，只改当前会话（回车会改全局默认值）。Max、Ultra 在 `More reasoning…` 子菜单里。以底部状态栏出现新的模型和档位为成功，认不出菜单就按 Esc 退出并报错。rollout 要到下一轮才记录新模型（notes §2），所以 daemon 先记一条 `SettingsChanged`，会话信息立即按它更新，下一轮的 `turn_context` 再校对。可选的模型和档位读自 `~/.codex/models_cache.json`；打开模型选择页时重新读取，避免客户端一直使用旧列表。配置中的默认模型也列为一个可明确选择的选项：缓存有它时保留其完整档位，即使它标为隐藏；缓存暂时没有它时仍列出模型，但不猜测支持的档位
- **切换审批模式**：询问、自动、完全放行分别是 `/permissions` 菜单的 1、2、3，按数字直接选中；完全放行还要在 `Enable full access?` 里按 1 确认，以屏幕出现 `Permission selection requested` 为成功。权限档位运行中也能切，下一轮起生效。计划模式在空闲时用 `/plan` 进入、Shift+Tab 退出，以状态栏右侧的 `Plan mode` 判断当前状态；回合运行中拒绝进入或退出 Plan，不写终端（[实测见 notes §4](codex-notes.md#4-审批模式)）。成功后记 `SettingsChanged`；有未发送草稿时拒绝操作，检查在持有终端控制期间进行
- **压缩上下文**：空闲时输入 `/compact`。压缩在 rollout 里是一条 `ContextCompaction`，无论是客户端发起的还是终端里敲的，都解析成「上下文已压缩」事件
- **计划**：Plan 模式下模型给出计划后，rollout 里的 `Plan` 条目解析成 `PlanProposed` 事件，屏幕上的 `Implement this plan?` 让会话处于「计划待批准」，客户端显示计划卡片，回答时注入 1、2 或 3（notes §4）。计划是否待批准、回答绑定的事件序号和画面哈希都以电脑当次的实时快照为准；卡片正文用快照点名的那条 `PlanProposed` 事件里的 Markdown（已验证、按序号绑定的历史事件），本机还没有这条事件或它是骨架时才退回快照里的终端文字（Claude Code 也一样）
- **工具开始**：rollout 在调用工具时先写一条 `custom_tool_call`（或 `function_call`），结束时写同一个 `call_id` 的 `*_call_output`，中间可能有描述它做了什么的 `item_completed`（如 `CommandExecution`）。开始解析成带 `call_id` 的 `ToolStarted`；期间完成的第一个条目用这个 `call_id` 报成 `ToolCall`，同一次调用的后续条目用 `<call_id>#2` 这样的 ID；没有任何条目的调用（很多 `exec` 就是这样）在输出到来时补一条 `ToolCall`，保证每个开始都有结束。命令结果从 `CommandExecution` 的 `status`/`exit_code`、`exec` 输出里带 `chunk_id` 与 `wall_time_seconds` 的结构化 JSON（`exit_code` 或仍在运行的 `session_id`），以及直接 `exec_command`/`write_stdin` 头行的 `Process exited with code` / `Process running with session ID` 读取（[实测见 notes §1](codex-notes.md#1-数据从哪读)）；非零退出码或 `Script failed`/`declined` 记为 `failed`，让出 PTY 会话记为超时转后台，命令类调用确实拿不到退出码时记为 `unknown`（客户端按待确认/未知展示，不默认显示成功）。`wait` 是在等之前让出的 exec 单元（输出以 `Script running with cell ID N` 开头），不算新的调用，它的输出结束的是那个 exec。让出这条输出不产生事件，所以 daemon 重启后解析器除了重放事件日志，还要把 rollout 从头到已读位置再过一遍，只取回「哪个单元属于哪次调用、哪个 `wait` 在等它、现在跑的是哪次调用」；只有重放后还有没结束的 `exec` 时才读
- **菜单操作的共同做法**：和注入一样拿控制锁、暂存本地按键，并在操作期间续期暂存；每一步都先确认画面再按键，等不到预期画面就按 Esc 退出。拿到控制锁后和每次按键前都检查请求是否已取消或过期；菜单等待和 tmux 子进程沿用请求期限，单次 tmux 调用另有 5 秒上限。取消后不再按键，包括退出菜单的 Esc；已写出的键不能撤回，已确认成功的操作仍记录结果。操作期间暂停状态检测，免得把自己打开的菜单当成弹窗
- **命令参数**：Go 代码调用 tmux 和 codex 时一律传参数数组，不拼 shell 字符串

## 14. 适配 Codex 升级

remote-agent 依赖 Codex 的屏幕和 rollout，Codex 升级可能改变它们。做法是让变化尽量不破坏功能，破坏了要能看出来、能查出哪一项：

- **容忍写法变化**：画面按样式属性和文字判断（第 6 节）；菜单按标题和选项文字定位；rollout 里认不出的条目保留为通用工具调用，不报错
- **看得出来**：排队的消息发不出去时，daemon 在会话信息里给出原因（终端有草稿、有弹窗、认不出输入框）；认不出输入框超过 20 秒会记一条带 Codex 版本的警告，网页上提示可能是 Codex 升级改了界面
- **查得出来**：`remote-agent doctor` 用独立的 daemon、状态目录和 tmux，在 `~/.remote-agent/doctor-work` 里以 GPT-6-Luna 低档位真的跑一个会话，逐项检查：认出输入框、区分本地草稿、注入并读回回复、切模型、切审批模式和计划模式、回答提问、批准计划、中断、终端快照。失败时附上画面分析的结果（不含内容）。模型没按要求提问或给计划时，那一步记为「not checked」，不算失败；CLI 停在要用户自己回答的弹窗、或用额度、登录之类的提示代替了回复时，整次检查记为没做成，也不算失败。退出码：0 通过，3 有检查没通过，1 没做成
- **记录版本**：daemon 读 `codex --version` 放进机器元数据，可执行文件变了（CLI 升级）就重新读，不用重启 daemon；代码测试过的版本（`codex.TestedVersions`）和本机 doctor 通过的版本算「已验证」，否则网页的机器详情里标「未验证」
- **自动检查**：daemon 启动 2 分钟后、此后每 10 分钟看一遍装着的 CLI，遇到没验证过的版本就自己起一个 `remote-agent doctor <CLI>` 子进程（`internal/daemon/version_check.go`）。停用的 CLI 不查；同一个 CLI 版本和 remote-agent 构建每次间隔至少 1 小时，没通过满两次就停，没做成的也算次数，总共不超过四次，结果记在 `version-checks.json`，重启不重来。通过就记为已验证；第二次没通过时`AgentInfo.check_failed` 置位，三端首页出现警告横幅，手动 doctor 通过、CLI 或 remote-agent 换了版本后消失。没做成的检查只写日志，不出横幅。一次检查约五轮低档位对话，会用掉一点额度

## 19. 接入 Antigravity

Antigravity CLI（`agy`）走和 Codex、Claude Code 同一条路：原生 TUI 跑在 tmux 的 PTY 代理下，输出读 transcript，审批和轮次边界靠 hook 和屏幕状态，屏幕只用来判断状态和按键作答。实测依据见 [antigravity-notes.md](antigravity-notes.md)（下文「notes §n」），界面见 [client-v68 · 多 CLI](design/client-v68.html#cli)。

### 多个 CLI 的通用做法

第 16 节的分层不变，加第三个 CLI 时把原来散在各处的「是不是 Claude Code」收拢到两处：

- **CLI 的短 ID**：等于它的可执行文件名，`codex`、`claude`、`agy`。本地命令（`remote-agent <id>`）、hook 和状态栏转发的参数（`remote-agent hook <id>`、`remote-agent statusline <id>`）、定时任务的目标 CLI、daemon 的 `--<id>` 参数和 `REMOTE_AGENT_<ID>` 变量、校验记录 `verified-<id>.json` 都用它；显示名（Codex、Claude Code、Antigravity）只出现在界面里
- **daemon**：按固定顺序持有各 CLI 的 adapter，按 kind 或 ID 查找。`AGENT_UNSPECIFIED` 只在一处当作 Codex（Claude Code 接入前的会话），其余认不出的值一律报错，不回退到任何 CLI。CLI 之间的行为差异（文件引用写法、审批摘要、轮次结束时撤回审批、提前取消后恢复输入、会话环境变量、标准上下文窗口等）都写在各自的 adapter 里，daemon 的通用代码不判断是哪个 CLI。daemon 设置里各 CLI 的默认值（Codex 在顶层、Claude Code 在 `claude`、Antigravity 在 `antigravity`）只经一组读写函数访问
- **客户端**：每端一个 CLI 描述表（网页 `web/src/agents.ts`、Android `core/Agents.kt`、iOS `RACore/Agents.swift`），写名称、ID、额度窗口和它们的叫法、模型名写法、工具标签写法、各项能力和默认值的读写，其余代码只问描述表。认不出的值显示为「未知 CLI」，不提供任何 CLI 专属操作，也不当作 Codex
- **能力差异的画法**（[design-system](design-system.md)）：CLI 根本没有的功能不显示；某个会话或模型暂时用不了的保留、置灰，并用一行说明原因
- **加一种 CLI 要做的事**：增加 adapter 包、daemon 注册项、各客户端描述表项、协议 `Agent` 枚举、该 CLI 的 `DaemonSettings` 字段及默认值读写入口，更新命令与服务脚本里的 CLI 列表并补齐校验、升级和验收。涉及协议字段时提升协议版本；「注册一行」只描述注册表本身，不代表全部接入工作

### Antigravity 这一侧

- **启动**：`agy --add-dir <会话目录>/agy --settings <会话目录>/agy-settings.json [--conversation <id>] [--model <模型> --effort <档位>] [--mode <模式>]`，由 PTY 代理启动，来源判定和起点环境同第 6 节。`--add-dir` 指向的目录只放 remote-agent 自己的 `.agents/hooks.json` 和 `.agents/plugins/remote-agent/`（其中包含原生 `plugin.json` 和 `mcp_config.json`），和用户自己的 hook、MCP 一起生效，不改用户项目和 `~/.gemini` 下的任何文件（notes §1、§3）。settings 文件只对这次启动生效、agy 不保存，里面写：`trustedWorkspaces`（会话目录和附加目录，免得信任框挡住启动，也不往用户的信任列表里加）、`statusLine`（见下文「额度」）、`toolPermission`（见「审批模式」）
- **会话 ID**：agy 不能事先指定 ID。第一条消息提交后 `SessionStart` hook 带来 `conversationId` 和 transcript 路径，记作会话的 CLI 会话 ID；在此之前没有可读 transcript。重启 CLI 时使用 `--conversation <id>`，必须先从 SessionStart 或状态栏核对实际 ID，才能派发等待的消息；空闲状态栏被 CLI 缓存时，用可恢复的视口重绘请求新观察，不发 CLI 输入；不匹配就显示失败并暂停输入，不能把 CLI 回退的新会话当作恢复成功。daemon 重新连接仍在运行的 CLI 与重启 CLI 分开处理：前者先重新观察实际 ID，发现用户在终端 `/fork` 或 `/resume` 切换了对话时，撤回旧审批和提问、暂停未发送消息、记录切换，再改读新对话。每个对话分别保存已读位置，切回时不重复导入历史
- **解析 transcript**：读 `brain/<id>/.system_generated/logs/transcript.jsonl`，逐步追加、已写的行不改；某一行带 `truncated_fields` 时由 adapter 用自己的 full-log 文件位置和行号读 `transcript_full.jsonl` 的对应全文；全文还没追加完就保留该行重试，不跳过或提前结算。`USER_INPUT` 是用户消息（去掉 `<USER_REQUEST>`、`<ADDITIONAL_METADATA>` 外壳），`PLANNER_RESPONSE` 的 `thinking` 记为推理、正文记为回复（无工具调用且非错误时记为 `final_answer`，带工具调用时记为 `commentary`）、`tool_calls` 记为工具开始，随后的结果步骤配成工具调用；`CHECKPOINT` 记为「上下文已压缩」；图片按 `media` 里的本地路径读取。用量取每步的 token 字段，上下文窗口取状态栏输入的 `context_window`
- **轮次边界**：`Stop` hook 的 `terminationReason` 和 transcript 共同确定一轮结束，无工具回复本身只是候选，不能提前越过 PostInvocation。接管时记录已存在的完整行边界；仅对接管前已经写出的完成回复，才允许用稳定空闲画面、近期状态栏和 transcript 复查恢复漏掉的 Stop，不按 created_at 猜测写入先后。中断按屏幕回到空闲输入框补记（具体判据按 notes 实测写在 adapter 里，和 Claude Code 的提前中断一样要求稳定画面和 transcript 复查）
- **输入**：排队、暂存本地按键、bracketed paste 同其他 CLI。单行清理用 Ctrl-E 再 Ctrl-U，多行逐行清理并复核为空（notes §12）。媒体附件是输入框上方的独立区域，由 adapter 按原生附件数识别；失败时仅清理本次持有终端期间加入的内容，空闲时用 Escape 清附件并重新截屏确认。正文为空但仍有附件时不能视为可输入的空框。输入框后出现未知交互区域时报告其标题、转终端处理。运行中支持两种发送模式：`SEND_MODE_QUEUE` 留在 daemon 队列等本轮结束再注入（含带图消息，`ImagesNeedIdle` 保证运行中带图不卡住后续文字 steer）；`SEND_MODE_STEER` 正常写入 bracketed paste + Enter 后，adapter 在同一租约内等待忙碌状态下的短暂渲染窗口（至多 350ms）并识别窄屏折行/截断的 `▸ ... (alt+m to send immediately)` 提示后补发裸 `Alt+M` 提升为 `Sending to agent...`，等当前工具步骤结束后并入当前轮（notes §17），既不改写用户本地 `queuedMessages` 配置，也兼容重启 daemon 后重接的已有会话；此时 transcript 在工具 `GENERIC` 结果后直接追加的普通 `USER_INPUT` 归入当前轮次，不触发误中断。首条消息不能凭全局 history 的同文匹配确认：先由本会话 SessionStart 绑定 ID，再以该对话 transcript 的 USER_INPUT 为准；后续 history 记录也必须带正确的 conversationId。输入写入前保存其对话归属和不确定状态，daemon 重启后不能凭另一对话的同文记录确认，更不能自动重发
- **审批**：`PreToolUse` hook 只上报、立即返回不表态（notes §3：在 `request-review` 下 hook 的 `allow` 也跳不过原生框，`deny` 才生效；阻塞 hook 会让终端看不到审批框，违背「电脑和手机操作同一个会话」）。原生审批框出现时，daemon 按会话保存 conversationId、step index、工具名和完整参数组成的待处理调用；只有当前完整菜单与其中一个调用唯一对应时才生成可操作审批卡。重复命令、同路径编辑、用户 hook 改参或恢复证据不足时不猜：新弹窗提示去终端处理，已有卡片撤回远程操作并说明原因。每次回答（含超时拒绝）都先持有终端控制权、刷新 transcript 和画面，再核对全部候选和菜单；按键后确认弹窗已被消费才报告交付，结果不明就撤回操作，不能补发按键。客户端「允许」= 按 `1`（只允许这一次），「拒绝」= 按当前原生菜单明确标出的拒绝项（命令为 `4. No, cancel`，文件创建或访问为 `2. No, deny`，MCP 为 `4. No, deny tool call`，模型会收到拒绝），附带的说明作为下一条消息发出。超时同样按当前菜单的拒绝项。终端里先答了（框消失、这次调用有了结果或这一轮结束）就把卡片记为「已在终端处理」。MCP 菜单核对限定工具名和全部六项选择；原生菜单不展示参数，参数与摘要绑定唯一的完整 hook 和 transcript 调用，重复同名工具、参数改写或证据不足均退回终端。框里所有持久允许或拒绝选项都只能在终端里选，和第 7 节的规定一致
- **审批模式**：
  - 模式由持久化的 `toolPermission` 和最新 `cycle_mode` 共同决定：`request-review + Default/Auto/Plan` 分别为询问、自动、计划；`always-proceed + Default` 为完全放行。仅观察过期时显示最后确认的模式，模式切换和调度仍严格核验新鲜度。其余组合（包括 `always-proceed + Plan`）、自定义值和从未确认的模式显示 UNSPECIFIED，提示未知审批模式，不显示内部字段。定时任务同样比较完整组合，未知不能授权更宽的目标。
  - 托管启动显式传入并保存权限：询问、自动、计划选 `request-review`，完全放行选 `always-proceed`；终端启动没有 remote-agent 默认设置时先读取 CLI 的有效配置并固定到这次会话。配置缺失的新托管会话采用明确的 request-review，恢复时不能重新套用后来变化的全局默认值。
  - remote-agent 不在运行中改写 `toolPermission`：普通会话不能远程切到完全放行（`full_access_unavailable`），以 always-proceed 启动的会话锁住远程模式切换（`mode_locked`）。这是 remote-agent 的策略，不是声称 agy 不能改变该值；`/settings`、`/permissions` 是否会改写全局设置仍按 notes 的证据等级，不自动尝试，也不用 `--dangerously-skip-permissions`。
  - Shift+Tab 每一格都由新鲜的状态栏 `cycle_mode` 确认；缺失、过期或后台工作状态不明时拒绝。按第 16 节的安全规则，经过更宽模式的路径只能在当前轮、后台任务和子 agent 都不能继续执行时操作；当前实现对全部路径采取这一空闲限制。request-review 的实际循环顺序见 notes §12。
  - 启动时 Auto 警告不能证明运行中 Auto 不可用，不据此标记模型 `auto_unavailable`。启动请求 Auto 而 CLI 实际落在 Default 时，按实际回报显示询问。
  - 定时任务授权在调度锁之外刷新运行中源会话的过期观察；暂时没有新观察时保留待执行任务，不把时间经过当成权限改变。源 CLI 已退出时，恢复会沿用持久化的启动权限和最终上下文，按这些完整事实与任务冻结的权限比较，不等待已经退出的进程报告状态；身份未确认、权限未知或已改变仍不授权，也不套用后来变化的全局默认值。
- **模型和推理强度**：模型列表来自 `agy models`（ID 带 `-low`/`-medium`/`-high` 后缀，按基础 ID 合并成一行、档位列为可选推理强度），新建时传 `--model <基础 ID> --effort <档位>`。**会话中不换模型和推理强度**：agy 的 `/model` 会改写用户的全局设置（notes §6），daemon 对 Antigravity 会话的切换请求返回不支持，客户端在会话设置里置灰并说明「运行中不能换模型，新建会话时可选」
- **模型提问**：`ask_question` 由 `PreToolUse` hook 上报为提问卡片；回答按屏幕上的编号：单选按数字即提交，多选按数字切换勾选再回车。自由输入（Other）不远程代答，提示去终端
- **计划**：成功写出带 RequestFeedback 的工件后，PlanProposed 绑定该工件的具体路径、调用身份和内容修订摘要；轮次空闲且原生 footer 提示待审工件时，daemon 即报告 plan_open，客户端沿用「修改计划… / 批准」。回答时由 daemon 打开 Ctrl-R，再核对当前文件修订、选中的工件和原生 approve/reject 菜单，任何不匹配均不发回答键并退回终端。未显示待审控件或存在本地草稿时，仅撤回远程计划入口，不据此把普通输入框标成弹窗。空列表、多份无法唯一定位的待审计划、同名但不同路径的工件、展示后修改或本地已答都不能复用旧审批。当前远程审批限定为本对话工件根目录中的直接文件；分叉 transcript 缺少继承工件的完整索引时也退回终端处理。批准按 `y`，修改计划按 `n`；列表需要 Submit 时，先核对全部可见工件的状态都与已知记录一致、只有目标的选择发生了预期改变，再完成原生 Submit。以会话绑定的原生反馈记录确认实际提交后才持久记录 PlanAnswered；拒绝的反馈是其后单独提交的普通 Send，不能先发或与拒绝键混为一次操作。CLI 自动生成的 `[Approved]`、`[Rejected]` USER_INPUT 保持 system 来源，不算解除定时上下文的人类输入；明确排队的同文人类消息仍按自己的来源处理。没有「清空上下文后执行」
- **压缩**：空闲时 `/compact`，以 transcript 出现 `CHECKPOINT` 为完成
- **分叉**：agy 的分叉是会话里的 `/fork`，它把当前进程切到新对话，而同一个对话只能有一个进程打开，做不到「原会话不动、另开一个」，所以 Antigravity 会话暂不提供分叉（返回不支持，客户端不显示）
- **Swarm 模式**（`agy >= 1.5.5`，能力位 `MachineCapabilities.agy_swarm`）：Swarm 由同一条消息输入 `/swarm <任务>` 发起，不引入额外启动参数或独立面板。当目标电脑声明 `agy_swarm` 且所选 CLI 为 Antigravity 时，新任务与会话输入框提供单次生效的 `Swarm` 开关（不持久化到项目或电脑默认设置，发送后自动复位），开启后由 `clientcore` 自动为本次发送补齐 `/swarm ` 前缀（已有 `/swarm` 前缀不重复拼接）；直接手打 `/swarm <任务>`（及 `/plan <任务>` 等带提示词的斜杠技能）也不触发普通斜杠警告，`/swarm board` 等纯终端命令仍保留警告。本地 CLI 通过 `remote-agent session create --agent agy --swarm --prompt ...` 和 `remote-agent session send --swarm ...` 提供同等入口。transcript 解析保留 `/swarm <任务>` 用户消息并将自动会话标题去掉前导 `/swarm `；协调者的 `swarm`（`title`/`add`/`kill`/`model`/`status`/`models`/`join`/`channel`）、`post_message`、`read_board`、`swarm_wait` 折叠为可读工具标题，进度沿用现有对话流，完整看板与成员状态在终端页签用 `/swarm board`（或 `Alt+S`）查看，全屏看板由屏幕分析识别为 `swarm board` 弹窗而非未知屏幕。`swarm`（`add`/`join`）与 `swarm_wait` 标记为后台活动；`Stop` hook 遇到 `TERMINAL_STEP_TYPE`（`swarm_wait` 挂起）或检测到本地 `members.json` 仍有运行中的 worker 时强制 `fullyIdle = false`，防止空闲自动结束中途杀掉活跃 Swarm；worker 仍由既有 `presence/<id>.lock` 判定为子会话、不劫持协调者对话绑定，其 token 用量与输出速度由 `conversations/*.db` 被动统计自然汇总
- **MCP**：托管会话专用的 MCP 通过附加目录的 `.agents/plugins/remote-agent/plugin.json` 注册，服务器配置写在同目录的 `mcp_config.json`，环境变量里带会话标识，定时任务的限制和第 18 节其他 CLI 一致。`remote_agent` 的全部工具（`send_file`、`notify_user` 与 `schedule_*`）均声明 Antigravity 的 `antigravity/alwaysLoad` 元数据，要求直接暴露工具而不走延迟发现；工具说明与权限策略不变，原生 MCP 审批精确匹配这套受管工具名与对应菜单标题，重复或证据不足仍退回终端。由于 `agy` 在空闲启动阶段（含 `--conversation` 恢复启动）不会自动初始化插件 MCP，daemon 在新启动或恢复启动的 CLI 生命周期首条消息注入前，由 adapter 在空闲输入框触发 `/mcp` 预热并等待 `remote-agent mcp` 在完成 `tools/list` 后回报的会话绑定 `mcp_ready` 信号，随后按 Escape 关闭 `/mcp` 面板再发出首轮输入；该等待带 15 秒上限，超时记录诊断日志后照常投递，不阻塞会话。`send_file` 与 MCP 远程审批的真实首轮验收情况见 [notes §14](antigravity-notes.md#14-send_file-mcp-工具1572026-11-12)
- **额度**：除托管会话的状态栏输入外，daemon 还会在检测到 `~/.gemini/antigravity-cli/log/` 有新活动（日志静止 20 秒后，或持续活跃满 3 分钟；上次成功查询后至少隔 10 分钟，期间的活动留到间隔满再查。客户端打开着这台电脑的页面时不等静止，间隔缩到 1 分钟；daemon 以收到 `GetMachineStatus` 判断，客户端只在该页打开时读它）以及启动时无已保存 agy 记录时，运行一次 `agy -p /usage --output-format json`（0 token、不向模型发请求；带 60 秒超时、1 MiB 输出上限、独立进程组收尾，并通过临时 `open`/`xdg-open` 垫片防止弹出 OAuth 浏览器，探测后重新建立日志目录基线以避免自激循环）。解析复用状态栏的桶映射；`status == "SUCCESS"` 时缺失 `remaining_fraction` 按 0 处理，其余错误走 `quotaErrors` 保留上次成功记录。daemon 只把状态栏或探测输入交给报告会话自己的 adapter，由它规范化额度、上下文和模式；缓存按 CLI 加账户指纹分开，一个 CLI 换账户不能删除另一个 CLI 的记录。Claude 按第 16 节的会话上报变化判断新鲜度；agy 同一窗口可能回补额度，采用最近实际收到的窗口值，缺失字段保留上次记录，旧重置周期不能盖过新周期。状态栏和 Claude Code 一样包一层：settings 里的 `statusLine` 设成 `"$RA_EXE" statusline agy`，把输入转给 daemon，再用同样的输入运行用户原来的状态栏命令，输出原样交回，终端里看到的不变；用户没有状态栏就只输出 agy 默认的内容。输入里的 `quota` 按桶给出 5 小时和 7 天窗口（`gemini-5h`、`gemini-weekly`、`gemini-argon-wtu-weekly`、`3p-5h`、`3p-weekly`，以实际收到的为准），原名放进 `QuotaWindow.name`，客户端描述表负责叫法（Gemini、Gemini 4 Argon、第三方模型）。daemon 在合并缓存之后统一排列为 Gemini 五小时、Gemini 七天、Gemini 4 Argon 七天、第三方五小时、第三方七天，未知桶在末尾按名称排列。探测的账户取自这次 `/usage` 运行自己写下的 CLI 日志（只读 `applyAuthResult: email=...` 一行算短指纹，邮箱本身不离开电脑也不进日志），所以是实际回答的登录，用户在别处切换账号后也不会记错；和状态栏观察到的账户不同时改用它并丢掉旧的 `planTier`。读不到时沿用 adapter 已知的账户，仍无则以空账户在内存中展示。没有 `quota` 时显示「暂未获取额度」（1.5.0 可能在首条 prompt 前就报来，见 notes §12）；不从缺 quota 推断 API 计费，登录来源信号仍待确认，见 [plan.md](plan.md)
- **环境**：代理等变量和其他 CLI 一样来自 `~/.remote-agent/agent.env`；客户端开的会话经过用户的登录 shell，能用到用户自己包装过的 `agy`

### 协议

原生 hook payload、状态栏格式、transcript 与全文读取游标、原生菜单和按键确认都留在 adapter；本地 hook RPC 传入原始 payload，daemon 负责仲裁、持久化、交付和加密，不按某个 CLI 的字段先行解码。

Antigravity 接入将协议从 12 提升为 13：`Agent` 枚举加 `AGENT_ANTIGRAVITY`；`DaemonSettings` 加 `antigravity` 一组默认值；会话信息加 `mode_locked`（这个会话的审批模式不能再切换，客户端把四种都置灰）。其余沿用已有字段：`full_access_unavailable`、`ModelInfo.auto_unavailable`、`MachineMeta.agents` 和 `quotas`。

## 22. 模型用量与输出速度

> **状态（协议 17）：** daemon 本地采集存储（`internal/usagestats`）、`GetUsageStats` 加密只读查询、共享核心 `clientcore` 及 Web / Android / iOS 三端界面均已接入，并可在电脑页「额度与用量 › 用量与速度」一级直达。界面见 [client-v68 · 用量与速度](design/client-v68.html#usage)，组件规则见 [design-components](design-components.md#用量与速度)。

统计单位严格是 **`(agent, model)` 这一对**：不同 CLI 使用同名或同族模型（如 Claude Code 的 `Opus 5.5` 与其他 CLI 的同名模型）记作独立序列，不跨 CLI 合并，也不对各 CLI 原生报出的模型名做跨端归一。daemon **只做被动采集**：只从 CLI 自己落盘的本地记录提取每次模型请求的 token 消耗量、缓存命中率、输出速度（`tok/s`）与首字延迟（TTFT），绝不主动发请求，也不为统计启动或唤醒 CLI。**不折算金额**：订阅制、团队配额与按量接口混用，按公开 API 单价换算的金额会误导用户，全端只展示 token 数量与比率。

**统计范围是整台电脑**：daemon 读取这台电脑上各 CLI 默认记录目录里的全部会话，包括用户在电脑终端里直接启动、没有经过 remote-agent 的会话，和「账户额度」扫描 Codex rollout 的口径一致，这样看到的是真实的总消耗。按单次请求去重，同一个会话不会因为既被 remote-agent 托管、又出现在目录里而重复计数。

### 指标定义与样本门槛

- **Token 消耗量（四类互斥拆分，64 位整数）**：单次模型请求或任意时间区间内，各部分满足互斥加和：
  $$\text{总量} = \text{未缓存输入} + \text{缓存读取} + \text{缓存写入} + \text{输出}$$
  推理 / 思考 token（`reasoning` / `thinking`）计入**输出**内，不另作第五项重复相加；CLI 单独给出非零推理 token 时另存 `reasoning_output_tokens`，供界面在输出旁选择性附注（如「含推理 19万」）。30 天多会话缓存读取累计可达数十亿 token，超 32 位有符号整数上限（`2.14B`），本机存储与协议字段一律使用 **`uint64` / `int64`**。
- **缓存命中率（按输入 token 加权，不按请求平均）**：在单个时间桶或所选时间段内，对该 `(agent, model)` 的全部请求先累加各输入分项再相除：
  $$\text{缓存命中率} = \frac{\sum \text{缓存读取}}{\sum \left(\text{未缓存输入} + \text{缓存读取} + \text{缓存写入}\right)}$$
  不计算每次请求命中率的算术平均，避免极短冷启动轮次拉低长上下文会话的真实缓存复用率。分母总输入为 `0` 时该桶视为空（无命中率值，不记 `0%`）。若某 CLI 或模型未单独提供缓存写入字段，记录 `cache_write_supported = false`（与明确上报 `0` 区分）：协议将该项标为未提供（界面显示 `—` 并加脚注）；由于未单独拆出的写入输入原本已计入未缓存输入，分母仍等于总输入 token，命中率公式无需改变且结果精确。
- **两类样本门槛分离（用量全量计入，速度过滤极短回复）**：
  - **消耗量与缓存命中率**：凡具备合法 token 统计字段的模型请求（按单次 API 调用去重）**全部计入**，不设最少输出门槛，确保仅输出十几个 token 去调工具、却读取十万级缓存上下文的轮次不会漏算。
  - **输出速度（`tok/s`）与首字延迟（TTFT）**：单次请求必须同时满足 **`output_tokens >= 16` 且首字后生成阶段耗时 `>= 200 ms`**，并具备单调递增的请求起点、首字到达与末块完成时间戳，才作为有效测速样本计入（`output_tokens == 0` 或首字前中断的请求丢弃；中途被用户中断但已落盘明确 `output_tokens >= 16` 与末块准确时刻的按已生成部分计入）。因此同一 `(agent, model)` 的有效测速请求数（`speed_request_count`）可小于或等于总用量请求数（`usage_request_count`），协议分开返回；输出速度与首字延迟内部共用同一有效测速样本集。

### 各 CLI 的数据来源与已验证字段口径

- **Claude Code**：读取 transcript JSONL 中每次 API 回复的 `message.usage`（同一 `requestId` 或 `message.id` 的流式中间行按请求 ID 去重取字段最大值，见 `internal/usagestats/claude_parser.go`）：
  - `input_tokens` 不含缓存（与 `cache_read_input_tokens`、`cache_creation_input_tokens` 互斥），`cache_creation_input_tokens` 记为缓存写入（`cache_write_supported = true`）；
  - 已在真实 transcript 上核实：`output_tokens` **已包含** `output_tokens_details.thinking_tokens`，解析器在 `[0, output_tokens]` 钳制后单独保存 `reasoning_output_tokens`，不重复加到总输出里；
  - transcript 每个 content block 一行、在该块**生成完成时**落盘，首行时间戳是首块的完成时刻而非首字时刻（以它为起点会漏掉首块的生成时间，2026-11 实测把 Opus 5.5 速度高估约 3 倍）。因此只有首块是带 `thinkingDurationMs` 的 thinking 块时才测速：首字时刻 = 首块时间戳 − `thinkingDurationMs`，首字延迟 = 首字时刻 − `api-request`（或父消息）时间戳，速度 = `output_tokens` ÷（末块时间戳 − 首字时刻）；首块不是 thinking 的请求只计用量；thinking 块一次性突发到达时 `thinkingDurationMs` 接近 0（thinking token 数大于其毫秒数，即超过 1 tok/ms），首字时刻不可信，同样只计用量。
- **Codex**：读取 rollout JSONL 的 `event_msg` `token_count` 与 `token_usage_record`（见 `internal/usagestats/codex_parser.go`）：
  - **已核实恒等式**：`input_tokens == uncached + cached_input_tokens + cache_write_input_tokens`、`output_tokens` **已包含** `reasoning_output_tokens`，因此解析器按 `cache_read = min(inTotal, cached_input_tokens)`、`cache_write = min(inTotal - cache_read, cache_write_input_tokens)`、`uncached = inTotal - cache_read - cache_write` 拆解，避免重复计算；当 `cache_write_input_tokens > 0` 时标记 `cache_write_supported = true`，缺省或 `0` 时按未单独拆出处理（`cache_write_supported = false`）；
  - **空值跳过与重复事件去重**：`token_count` 里 `info == null` / `info.last_token_usage == null` 或 `{in: 0, out: 0}` 的状态快照直接跳过；同一模型请求的重复快照按 `response_id`（`token_usage_record`）或单调递进的 `info.total_token_usage.total_tokens`（`token_count`）去重。
- **Antigravity（`agy`）**：优先读取本地 SQLite 会话库 `conversations/<conversation-id>.db`（含 `-wal` 增量合并；解析 `steps` 表 `step_type = 15` 与 `gen_metadata` 表的 protobuf 元数据，见 `internal/usagestats/agy_db.go`），仅当尚无对应 `.db` 时回退读取 `brain/<conversation-id>/.system_generated/logs/transcript.jsonl`（见 `internal/usagestats/agy_parser.go` 与 [antigravity-notes §16](antigravity-notes.md#16-conversationsdb-与-transcriptjsonl-用量字段实测2026-11-18--19)）；统一按 `"agy:<conversation_id>:<step_index>"` 去重，从而对先经 `transcript.jsonl` 采集的近期记录可在读取 `.db` 时就地补齐字段而不重复计数：
  - `usage.2`（`input_tokens`）为未缓存输入，与 `usage.5`（`cache_read_tokens`）互斥；`usage.3`（`output_tokens`）已包含 `usage.9`（`thinking_tokens`，单独记入 `reasoning_output_tokens`）；全量历史均未单独拆出 `cache_write` 字段，记 `cache_write_supported = false`；
  - 从 `gen_metadata.1.19` 取完整模型名（覆盖早期旧日志漏写 `model` 的历史对话），去除末尾思考强度后缀（`-low`/`-medium`/`-high`/`-xhigh`/`-max`），与会话模型 slug 一致聚合；
  - 测速与首字延迟取 `gen_metadata` 的 `ttft`（字段 `1.11`，纳秒转毫秒）与生成耗时 `gen_duration`（字段 `1.12`，缺省回退步骤时间戳差值 `t_end - t_first`），沿用同一测速门槛（`output >= 16` 且生成耗时 `>= 200 ms`）；仅回退读 `transcript.jsonl` 且无 `.db` 时跳过测速（`speed_valid = false`）。

### 本机保存、时区分桶与历史补算

数据只存在每台电脑 daemon 自己的本地状态库里，不上报给 server 持久存储：

- **最近 7 天**：保留每次模型请求的原始记录（UTC 毫秒时刻、`agent`、`model`、四项 token 与推理 token、`cache_write_supported`，以及满足测速门槛时的生成耗时、`tok/s`、首字延迟），供短跨度区间按客户端时区实时分桶累加 token、计算加权缓存命中率与重算速度 `p10 / p50 / p90`，并供会话设置读取近 10 次有效测速中位数。
- **第 8 天至 90 天**：按 UTC 自然小时桶汇总保存（每对 `(agent, model)` 每小时的 `usage_request_count`、四项 token 累加值、推理 token 累加值、`cache_write_supported`，以及 `speed_request_count` 和输出速度 / 首字延迟各自的 `p10 / p50 / p90`），满 90 天自动淘汰。由于消耗量与加权缓存命中率只依赖分子分母 token 累加和，从 UTC 小时桶聚合成任意客户端时区的自然日桶或多日汇总完全精确无损。
- **时区、跨天与夏令时**：自然日边界（「今天」`00:00` 起、「7 天」含今天共 7 个本地自然日、「30 天」含今天共 30 个本地自然日、自定义起止日期）一律按**发起查询的客户端本地时区**切分；由壳在 `LocalCalendar` 提供本地日历算出的夏令时精确午夜时间戳（跨度由核心 `AppRootViewModel.shell_requirements` 声明，覆盖 90 天保留窗及最长 90 天上期对比），`clientcore` 统一计算 90 天裁剪、默认 7 天、自定义区间夹紧、分桶起止边界与切电脑重置 7 天，壳打开用量页只传用户意图。跨夏令时的 23 小时或 25 小时自然日按真实挂钟自然日聚合。分桶粒度固定为：单日（今天或起止同日）按 **1 小时桶**（常日 24 桶、夏令时 23/25 桶），2–7 天（含「7 天」）按 **1/4 日桶**（常日 6 小时、7 天共 28 桶），8–90 天（含「30 天」）按 **1 自然日桶**。没有请求的时间桶原样返回 `usage_request_count = 0`，不插值填零。
- **自定义区间与上期对比**：自定义最早可选客户端本地今天往前第 90 天，最晚为今天，结束日期不得早于开始日期，单次跨度 1–90 天。「较上期」取紧邻在起点之前的等长时间段（`[start - span, start)`）；只有本段与上期各自的对应请求数（消耗量与缓存命中率看 `usage_request_count`，速度与首字延迟看 `speed_request_count`）均 `>= 3` 时才计算变化量，任一侧 `< 3` 返回缺失（界面显示 `—`）。
- **增量读取**：daemon 每 15 秒扫一次，对 Claude Code transcript 与 Codex rollout，只要文件仅是追加变长（同一文件、未变短、已读部分末尾字节未变），就只读并解析新增的完整行，沿用内存里的解析状态（请求起点时间戳与按请求聚合的各项）；首次见到、变短、被替换或改写时整文件重读。内存状态只保留最近 10 分钟内有变化的少数文件，落库失败时丢弃，下一轮重读，样本不丢；大小和修改时间与上一轮相同的文件不再查库。
- **上线补算**：首次升级到支持该功能的版本时，daemon 在后台低优先级扫描本机已有的 Claude Code transcript、Codex rollout 与 Antigravity 会话库/日志（限于 90 天内修改过的文件，按单请求唯一定位去重），边补算边开放已算出的部分；客户端查询返回 `backfilling` 进度（已扫描天数 / 总天数），跨越尚未扫完区段的「较上期」返回 `backfilling`，不阻塞正常使用。

### 查询与入口

客户端通过端到端加密的机器级只读指令查询（电脑声明支持用量与速度统计能力时启用；旧版 daemon 不声明该能力，客户端隐藏入口或在深链页说明需升级电脑端）：

1. **会话 `⋯` › 模型与上下文（会话设置）**：读取当前会话 `(agent, model)` 近 7 天（近 7 天无记录时回退近 30 天）的总 token 消耗量与加权缓存命中率，以及最近最多 10 次有效测速请求的输出速度中位数（1–2 次仍返回实测中位数并标记 `few_samples`），点入打开该机器的「用量与速度」页并默认将该对置为聚焦序列。
2. **电脑状态页**：列出这台电脑最近 7 天（无则取 30 天）有记录、且当前未停用的各 `(agent, model)` 对（按总 token 消耗量倒序，状态页最多预览前 4 对，展示总消耗、缓存命中率、中位输出速度与请求次数；已启用但 `source_unavailable` 的 CLI 在卡片底部附注），点任意行或「查看趋势 ›」进入同一「用量与速度」页。
3. **用量与速度页**：唯一分段控件「今天 / 7 天 / 30 天 / 自定义起止」，同一次区间查询返回每对已启用 CLI 序列的时间桶（四项 token 拆分与推理 token、有效请求计数、速度与首字延迟中位与分位）及区间汇总。`clientcore` 将四项指标（消耗量单色柱图 + 缓存命中 / 输出速度 / 首字延迟三条 Sparkline 细线）、五项构成、可排序模型表、时间桶游标读数与单模型聚焦全部投影给客户端，交互（排序、按住/悬停游标读数、单模型聚焦）均在本地响应、不重复发起 RPC。客户端将最近一次成功读取的结果按机器加密缓存在本机，电脑离线时展示缓存快照并标明缓存时刻。
