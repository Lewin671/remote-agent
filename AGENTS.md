# remote-agent

在任何设备上远程操作跑在自己电脑 tmux 里的 AI 编程 CLI（Codex、Claude Code 和 Antigravity）。组成部分：Go 写的本地 daemon、Go 写的中继 server，以及 PWA 客户端、Android 原生客户端和开发中的 iOS 原生客户端。项目范围见 [docs/scope.md](docs/scope.md)，总体架构见 [docs/architecture.md](docs/architecture.md)，当前进度和下一步见 [docs/plan.md](docs/plan.md)，全部文档目录见 [docs/README.md](docs/README.md)。开发或给子 agent 写任务说明时，以 [docs/README.md](docs/README.md) 为索引按需只读与当前任务直接相关的文档或章节，不整篇加载无关设计文档或 `docs/archive/` 下的历史归档。

有两件事是这个项目存在的理由，改动时请保住它们：

- **隐私**：server 只转发和存储密文，内容和密钥不应该出现在 server 上，也不要写进日志
- **原生 CLI**：agent 以原生交互形态跑在 tmux 里，电脑和手机操作的是同一个会话，而不是通过 SDK 驱动

其余的按常识和 Go 的惯例来就好，遇到拿不准的取舍，提出来讨论。

## 不写兼容逻辑

项目还在早期。代码只支持当前协议版本：

- 两端能不能互通只看协议版本，不看产品版本。只改某一端自己的逻辑（界面、交互、本地状态）、不改变两端之间约定的改动，不提升协议版本，没升级的旧客户端继续可用
- 不为旧版本的 daemon、server 或客户端写降级、推断分支，不保留废弃字段。字段或行为变了就直接改，旧的一并删掉
- 改动会被旧版本的另一端误解时，按所属层提升协议版本号（`RelayVersion` 或 `PeerVersion`，各自严格一致，中继暂不做 N-1 兼容；五处常量位置、中继可见面清单、客户端共享对象、`PairingPayload` 与发布门槛完整规则见 [docs/architecture.md](docs/architecture.md) 第 4 节的「版本」）
- 凡是触及中继可见面的改动（包括触发这些边界的 Peer 功能），必须判断是否升 `RelayVersion`；wire 变化同步更新指纹金样（`go test ./internal/relayproto -update [-additive "<理由>"]`）
- 改动 `internal/server/**`（不含 `*_test.go`）、`proto/remoteagent/v1/{relay,envelope,transport}.proto` 或中继可见面金样的提交（含 `git revert`），提交说明末尾必须带 `Relay-Impact: none|additive|bump` 尾注；已进 `main` 的漏写提交在 `scripts/relay-impact-overrides.txt` 补记
- **升级不丢安全身份与持久状态**：可从远端或原始记录重建的纯本地缓存（如客户端密文事件快照缓存、缩略图缓存）在格式变化时可直接清空重拉，不写迁移代码；但**不可自动恢复的安全身份与持久状态**（客户端 `v4` 本地安全记录与设备私钥、daemon 的 `security-v4.db` 配对身份、会话日志与定时任务定义、server 的账户与成员状态库）禁止以「升级清库重建或要求重新配对」的方式变更格式（唯一管理端也在客户端本地，清库会丢失管理权）。这类存储只做原地向前兼容扩展（可选字段、可选尾段或新表）；确需破坏性变更时，必须先经用户确认并提供保留身份与配对的原地迁移
- **官方网页保留上一版 `PeerVersion`**：端到端业务代码仍只支持当前 `PeerVersion`，不写跨版本降级分支；当 `PeerVersion` 递增而 `RelayVersion` 未变时，`scripts/ship.sh` 自动将上一 `PeerVersion` 的最新正式版网页构建到同源子路径 `/p<N-1>/`（共享同一浏览器源下的本地密钥与安全记录），供尚未升级电脑的账户过渡操作（见 [docs/architecture.md](docs/architecture.md) 第 4 节）
- 这些不算兼容逻辑，照常保留：适配外部工具的不同版本（Codex、Claude Code、Antigravity、浏览器、Android 和 iOS 系统），以及当前版本自己也会出现的缺失值
- 同一个 `PeerVersion` 内的增量扩展也不算兼容逻辑：已认证的业务载荷加可选字段，新功能由 daemon 在 `MachineCapabilities` 里声明后客户端才启用，daemon 对不认识的指令返回 `unsupported_command`。破坏性改动，或必须两端同时具备、无法靠能力声明避开的新语义，仍升 `PeerVersion`（规则见 [docs/architecture.md](docs/architecture.md) 第 4 节的「版本」）

改动或新建 `docs/` 下的文档前，先读 [docs/README.md](docs/README.md)，里面规定了每类内容写在哪；查阅文档时按任务只读对应专题文档与章节，不把无关文档或 `docs/archive/` 整篇带入上下文；改动后运行 `python3 scripts/check_docs.py` 核对索引、相对链接与体积预算。

## 界面文案走文案源

产品在做多语言（第一批简体中文和英文，方案和进度见 [docs/architecture.md](docs/architecture.md) 的语言契约）。用户看得见的文字只有一个来源：`i18n/messages/<domain>.json`。

- 新增或修改用户可见的文案（界面、无障碍标签、通知、错误提示、CLI 和安装器给人读的输出）：在文案源里加或改 key，写中文原句、英文译文和给译者的说明，运行 `python3 scripts/i18n.py generate`，各端用生成的包装器取文字，源和产物一起提交。产物不手改
- `python3 scripts/i18n.py lint` 会拦下新写死的中英文文案，发版脚本和 Release 工作流都跑它。历史文案记在 `i18n/lint-baseline.json`，按端分批抽取，抽一条少一条；不要为了通过检查去重建基线，确实不是产品文案的写进精确的例外清单并注明理由
- 不拿显示出来的文字当状态判断，用枚举或代码；数量句用复数规则，不拼句子；同一个意思三端用同一个 key

## 开发流程

所有改动，不论大小，默认直接进 `main`，不提 PR，也不走长期分支；任务完成后按下文自动发布：

- 每次提交只做一件事，出问题时用 `git revert` 撤回（revert 中继相关提交时同样需带 `Relay-Impact:` 尾注）
- 推送前 `go test ./...`、`cd clientcore && go test ./...` 与 `python3 scripts/release.py check-relay-impact` 必须通过；先 `git fetch`，远端有新提交就 rebase 到最新的 `main` 上，禁止 force push
- 里程碑（如 P0、P1 完成）可以继续打里程碑 tag；产品发布用 `vMAJOR.MINOR.PATCH`

### 迭代与全量检查

- 四端入口：`python3 scripts/dev/check.py <go|web|android|ios> quick|full`，覆盖范围见 [开发文档](docs/development.md#迭代与交付检查)。quick 在已预热的构建缓存上提供 60 秒迭代预算；超时不算通过，交付仍跑 full。入口使用隔离状态和 tmux socket，不读取日常会话；全量强制重跑测试，发布检查不缩减。
- iOS：`ios/scripts/check.sh` 不带参数跑除界面自动化以外的全部步骤（文案、SwiftPM 测试、协议生成核对、App 构建与单元测试），这是交付检查。界面自动化（`check.sh ui`，在模拟器里真实触摸）只在改了 `ios/RemoteAgent/UI` 下的视图或 `ios/RemoteAgentUITests` 时跑，以及提交 App Store 之前跑一次；同一台机器同一时间只让一个任务用模拟器跑它，机器忙时它会慢到超时。`core`、`app` 用于迭代，`full` 是全部。都不替代真实 CLI 端到端验收。

### 测试原则

测试拖慢开发和发布时，先按这几条删减或修正，不靠加更多测试：

- 每条规则只在一层测一次：业务规则在 `clientcore`（Go）测；壳只测执行器与平台 API 的对接、拿核心的金样视图模型渲染，外加极少数真核心冒烟，不在壳里重测核心规则
- 只为会回归的行为写测试，写之前说得出它防的是哪个回归；不为一次性迁移、私有辅助函数、日志或生成代码写测试；删代码时连同只服务它的测试一起删。优先往已有的表驱动用例或金样里加一行，不新建测试框架和大型夹具
- 测试必须确定：不靠真实时间睡眠或墙钟超时，注入时钟或调度器、等明确的条件；单测不连真实网络；每个测试释放自己启动的核心、定时器和子进程
- 偶发失败当 bug 修，不加重试、不放宽超时来掩盖；性能、模拟器仪器测试和界面自动化不进发布门槛，改到相关代码时手动跑或定时跑

### 本地端到端测试

- 端到端测试默认从当前 checkout 构建并启动本地 server 和 daemon，使用临时账户、独立数据库、状态目录和 tmux socket；只有用户要求验证线上环境时才连接线上，不使用日常账户或现有会话做测试
- 现有入口是 [ios/scripts/dev-env.sh](ios/scripts/dev-env.sh)：`start --daemon` 启动隔离环境（脚本自建账户，没有管理端，不能配对）并输出本地地址；要走协议 10 的配对流程用 `start --no-account`：任一管理客户端用 `token` 打印的 setup token 建账户，在「设置 › 添加设备」拿配对码，电脑用 `join CODE --daemon` 加入并起 daemon，iOS App 用同一个配对码加入（`launch` 会提示启动参数）；`cli <命令>` 操作测试 daemon；`status` 查看状态；`stop` 停止并清理。模拟器可访问它的 `127.0.0.1` 地址
- 常用工具封装：开工前可用 `scripts/dev/preflight.sh` 预检环境与短路径；`scripts/dev/e2e-up.sh` / `e2e-down.sh` 一键管理带网页与 daemon 的隔离环境，详见 [development.md](docs/development.md#任务开发工具)。建 worktree 见 `scripts/dev/worktree.sh`
- 每个测试任务设置独立的 `RA_DEV_DIR`，后续命令沿用同一目录，避免和其他任务共用默认环境；端口使用脚本自动分配的值，不写死
- 验收要确认客户端发出的操作经过 server、daemon 和真实 CLI，再回到客户端；示例数据和单元测试不能代替这条链路。结果注明测试环境、直接界面操作与调试触发的区别，以及未覆盖的流程
- 测试结束清理临时环境；用户需要继续查看时保留，并说明地址和停止方法

### 自动版本与发布

用户已授权 agent 在合适的开发节点自动更新版本并发布，不需要逐次确认，不使用定时任务。

- 一个用户任务的完整功能或一批相关修复完成、本地验收通过后，自动发布一次；不要给任务中间的小提交逐一发版。只有文档、界面稿或测试变化时不发产品版本（`web/src` 下的测试除外：网页构建会对它们做类型检查，写错一样会让发布失败）；只改发布和把关工具（`release.py`、`public_scan.py`、`publish-public.sh`、`publish_public.py`、流水线文件）、安装脚本 `install.sh` 或 README 和自部署说明时也不发，它们不进产物。产物由什么组成以 `scripts/release.py` 的 `PRODUCT_PATHS` 和 `PRODUCT_FILES` 为准，新增会被打进包里或决定构建方式的文件时把它加进去
- 新功能升 minor，修复升 patch；1.0 以前的不兼容变化升 minor，1.0 起不兼容变化升 major。只有需要实际发布时才改 `version.properties`；各端共用产品版本，协议版本独立
- 在独立 worktree 中提交任务代码并完成验收后，自动执行 `scripts/release-task.sh patch|minor|major "变化与升级要求"`。它会 fetch/rebase、检查是否有产品变化、递增共享版本与 Android code、提交版本文件、跑检查、创建 tag 并原子推送。没有产品变化会跳过；需要单步处理时用 `python3 scripts/release.py prepare patch|minor|major`
- **内置的模型目录**：`release-task.sh` 在改版本前跑 `python3 scripts/model_catalog.py check`，核对编进 daemon 的 `internal/claude/builtin-catalog.json` 和 Claude Code 公开发布的目录（设计见 [architecture.md](docs/architecture.md) 第 16 节「可选的模型」）。脚本只经本机的 HTTP 代理取（`--proxy` 或 `HTTPS_PROXY`，只认 127.0.0.1、::1、localhost），没有代理就停下，不直连。过期时先 `python3 scripts/model_catalog.py update`，把变化单独提交，再重新发布；取不到时查代理，确实要跳过才用 `RA_SKIP_CATALOG_CHECK=1`，并告诉用户
- 版本提交 rebase 到最新 main 后重新跑 `go test ./...` 和改动涉及的检查。若别人已发布使版本不再适用，重新计算版本；冲突仍按下文规则停下报告
- 验证通过后，在版本提交上创建 annotated tag，并以 `git push --atomic origin HEAD:main refs/tags/vX.Y.Z` 一次推送提交和 tag，禁止 force push、移动或复用已推送的版本 tag
- GitHub 的 Release 工作流在版本提交推到 `main`（`version.properties` 变化）时触发，从 tag 所在的提交构建所有端，Go/网页/Android 检查全部通过才发布：正式签名 APK、各平台的 daemon 和 server、网页包，以及 `SHA256SUMS`。每一版发布成本仓库 `Lewin671/remote-agent`（公开）的 Release，App 和 daemon 从标为最新的那个更新，别人从那里部署自己的一套（[docs/architecture.md](docs/architecture.md) 的「产品版本与发布」）；旧的 `remote-agent-releases` 仓库已归档，不再发布。失败不算发布完成：查看 Actions 错误并修复（排队 15 分钟没分到机器而取消的 job 由 `release-retry.yml` 自动重跑，最多到第 10 次，不用改代码；`iOS App Store` 同样）；代码修复发下一版，修复只改了测试、脚本因此判为没有产品变化时，用 `RA_REPUBLISH=1 scripts/release-task.sh …` 发下一版；同一 tag 的暂时失败可手动运行工作流并填入该 tag 重跑。不填 tag 手动运行是演练：跑全部检查和打包，但不发布
- **公开的东西不带我们自己的部署**：源码仓库本身是公开的，代码、文档、测试数据、提交信息和 tag 说明都会被别人看到：我们的部署只用官方域名 `remote-agent.top`（网页）和 `relay.remote-agent.top`（中继）称呼，别的主机名、内网地址、设备号、本机路径和密钥不写进仓库，测试数据里的机器名也用编造的。产物由 `scripts/build-dist.sh` 构建，`install.sh` 和自部署说明（`docs/self-hosting*.md`、`deploy/self-host/`）给别人用，那里连官方域名也不出现，一律用 `example.com`；README 也一样，只有「在公共中继上试用」一节写官方网页和公共中继。`scripts/public_scan.py` 在打包和发布时各查一遍，查到就不发布：按名单查内容，按文件名拒绝部署的配置和状态（`.env`、数据库、密钥等），打包时还要求一版的文件和每个压缩包的成员正好是预期的那些，所以往包里加文件要同时改它的 `release()`；名单里指向我们自己的条目不在仓库里，而在 Secret `RA_PUBLIC_DENY` 和本机 `~/.config/remote-agent/public-deny`（一行一条），读不到就不发布；新增一种不能公开的标识时两处都加。发布用工作流自己的令牌，先草稿、校验全部附件后才公开；已公开的 Release 不覆盖，重试只能核对一致的文件。公开的示例一律用 `example.com`
- **改安装脚本**：`install.sh` 从 `main` 直接被别人下载运行，改了先在 Release 工作流的演练里跑通（不填 tag 手动运行，`scripts/dist-smoke.sh` 会用它从本版产物安装一遍）再推送
- **在公开仓库说话也是公开的**：回 issue、写评论或 Release 说明时，不贴 daemon 或 server 的日志原文、截图、域名、机器 ID、账户密钥、setup token 和配对链接；需要举例就用 `example.com` 和编造的 ID
- **发布说明是公开的**：`release-task.sh` 的第二个参数成为 tag 的说明，原样进清单和公开的 Release，显示在 App 的更新弹层里。只写用户看得懂的变化和升级要求，不写服务器地址、部署细节、密钥或内部讨论
- iOS 发布有两条路径：`iOS App Store` 在 `Release` 成功后（含带 tag 的手动重跑，不含演练）单独执行测试、归档、上传、显式加入 TestFlight 内部组并送审，审核通过后自动上架（开关 `IOS_APP_STORE_ENABLED`）；`iOS TestFlight Beta` 在 `main` 推送涉及 iOS 构建路径时上传并显式加入内部组（下一个补丁号、构建号 `<androidVersionCode>.<run_number>`、不送审，开关 `IOS_TESTFLIGHT_BETA_ENABLED`，内部组默认 `Internal` 可由 `IOS_TESTFLIGHT_INTERNAL_GROUP` 覆盖）。首次配置、版本号规则、重试和凭据维护见 [development.md](docs/development.md#ios-app-store-自动发布)。只改发布工具不升产品版本。
- 发布产物不代表部署线上服务，不自动升级本机 daemon，也不自动安装 APK。已有部署授权按原任务执行
- **上线只用 `scripts/ship.sh [--web-only] [vX.Y.Z]`**：要升级的中继列表从 `RA_RELAYS` 或本机部署配置 `~/.config/remote-agent/relays` 读（每行「ssh 主机 地址」），没有时升级 `relay.remote-agent.top`；我们自己的 server、网页和本机 daemon 只通过它部署，不单独跑 `deploy/deploy.sh`、`pnpm run deploy` 或 `scripts/install.sh` 去更新线上或日常用的 daemon。只更新网页用 `--web-only`：不接触中继和 daemon，两个协议版本（`PeerVersion` 或 `RelayVersion`）任一变化时拒绝，并用 Cloudflare 生产部署 API 校验提交。默认模式等 Release 工作流成功后，从 tag 的干净 checkout 按 server（代码有变才部署）→ 网页 → daemon 的顺序上线，每一步核对线上跑的是这个 tag 再进行下一步；已是这一版的部分跳过，失败后修好原因重跑即可。协议版本一变各端必须按所属层协调升级，分开部署会让某一端拒绝另一端
- 手动 APK 工作流只生成独立 `.dev` 应用，推送关闭，短期保留，不更新正式版本、不创建 Release

### 多 agent 并行

可能有多个 agent 同时开发，每个 agent 在自己的 `git worktree` 里干活，不在主工作区里改代码。这样暂存区、`go test` 和 rebase 都互不干扰。

```sh
# 开工：从最新的 main 建 worktree，放在所在工作区的 worktrees/remote-agent/ 下（主工作区在 projects/remote-agent/）
git fetch
git worktree add -b wt/<任务名> ../../worktrees/remote-agent/<任务名> origin/main

# 做完：在 worktree 里提交后，rebase 到最新的 main，测试和尾注检查通过再推
git fetch && git rebase origin/main
go test ./...
python3 scripts/release.py check-relay-impact
git push origin HEAD:main

# 收尾：确认已推送后清理，并把主工作区快进到最新
git worktree remove ../../worktrees/remote-agent/<任务名>
git branch -D wt/<任务名>
git -C <主工作区> merge --ff-only origin/main
```

- 本地验收和测试都通过，就可以直接提交并推送，不用等用户确认
- `wt/<任务名>` 只是临时分支，不推到远端，推送目标始终是 `main`
- rebase 出现冲突时先停下来告诉用户，不要自行合并；rebase 后测试不过（别人的改动和你的不兼容）也一样
- 主工作区留给用户，agent 不在里面改动或提交；唯一例外是收尾时的快进，它只会前移到远端已有的提交，不动未提交的改动。快进失败就跳过，告诉用户原因
- 新 agent 通常从主工作区启动、读那里的 AGENTS.md，所以每次推送后都要快进，免得后来的 agent 读到旧规则
