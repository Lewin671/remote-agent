// Sample data for looking at screens without a server (`-demo`), debug
// builds only. Three sets, because a screen that looks right with the
// mockup's tidy examples has only been checked against one of the cases it
// will meet:
//
//   everyday  the mockup's own examples, the data of Android's V8Gallery
//             (androidTest): three computers, a handful of
//             sessions in every state, one of each thing that waits;
//   crowded   long titles and names, many projects, sessions, computers
//             and clients, states that overlap, a computer offline with
//             sessions on it, quotas nearly used up;
//   empty     an account that has just been made: this client and nothing else.
//
// The sample world feeds Core directly (`CoreHost.seedDemo`):
// nothing is fetched, and commands fail as they would offline.
#if DEBUG
import Foundation
import RACore
import RAProto
import SwiftProtobuf

enum DemoSet: String, CaseIterable, Sendable {
    case everyday, empty
}

enum Demo {
    static let me = "2222222222222222"
    /// An account that opens nothing: the server is a closed port on this device.
    static let account = Account(server: "http://127.0.0.1:1", deviceId: me, accountId: me)

    static let home = "/Users/me"
    static let foo = home + "/Code/foo"
    static let billing = home + "/Code/billing"

    @MainActor static func remote() -> Remote {
        // The zero keys are valid keys; nothing else can fail here.
        try! Remote(account: account, http: AppModel.http)
    }

    static func world(_ set: DemoSet, now: Int64 = nowMs()) -> DemoWorld {
        switch set {
        case .everyday: everyday(now)
        case .empty: empty(now)
        }
    }

    static func events(_ set: DemoSet, now: Int64 = nowMs()) -> [String: [PBEvent]] {
        switch set {
        case .everyday: everydayEvents(now)
        case .empty: [:]
        }
    }

    static func model(_ slug: String, _ name: String, efforts: [String] = [], defaultEffort: String? = nil, window: Int64 = 0, autoUnavailable: Bool = false) -> PBModelInfo {
        .with {
            $0.slug = slug
            $0.displayName = name
            $0.efforts = efforts
            $0.defaultEffort = defaultEffort ?? (efforts.isEmpty ? "" : "medium")
            $0.contextWindow = window
            $0.autoUnavailable = autoUnavailable
        }
    }

    /// What each computer lists for each CLI, including long names and unavailable auto selection.
    static let models: [(machineId: String, agent: PBAgent, models: PBListModelsResponse)] = {
        let efforts = ["low", "medium", "high", "xhigh", "max", "ultra"]
        let modelEfforts = ["low", "medium", "high", "xhigh", "max"]
        let codex = PBListModelsResponse.with {
            $0.defaultModel = "gpt-6.1-sol"
            $0.models = [
                model("gpt-6.1-sol", "GPT-6.1-Sol", efforts: efforts), model("gpt-6-astra", "GPT-6-Astra", efforts: efforts),
                model("gpt-6-sol", "GPT-6-Sol", efforts: efforts), model("gpt-6-luna", "GPT-6-Luna", efforts: efforts),
                model("gpt-5.6-sol", "GPT-5.6-Sol", efforts: efforts), model("gpt-5.6-terra", "GPT-5.6-Terra", efforts: efforts),
                model("gpt-5.6-luna", "GPT-5.6-Luna", efforts: efforts), model("gpt-5.5", "GPT-5.5", efforts: efforts),
                model("a-model-with-a-very-long-slug-and-no-display-name-2026-10-09-preview", ""),
            ]
        }
        let claude = PBListModelsResponse.with {
            $0.defaultModel = "claude-opus-5-5"
            $0.models = [
                model("claude-opus-5-5", "Opus 5.5", efforts: modelEfforts, window: 1_000_000),
                model("claude-fable-5-1", "Fable 5.1", efforts: modelEfforts, window: 1_000_000),
                model("claude-sonnet-5-5", "Sonnet 5.5", efforts: modelEfforts, window: 1_000_000),
                model("claude-haiku-5-5", "Haiku 5.5", efforts: modelEfforts, window: 1_000_000),
                model("claude-haiku-4-5-20251001", "Haiku 4.5", window: 200_000, autoUnavailable: true),
            ]
        }
        let agy = PBListModelsResponse.with {
            $0.defaultModel = "gemini-3.1-pro"
            $0.models = [
                model("gemini-3.1-pro", "Gemini 3.1 Pro", efforts: ["low", "medium", "high"], defaultEffort: "high", window: 1_048_000),
                model("gemini-3-flash", "Gemini 3 Flash", efforts: ["low", "medium", "high"], defaultEffort: "high", window: 1_048_000),
                model("claude-sonnet-4-6", "Claude Sonnet 4.6", efforts: ["low", "medium", "high"], defaultEffort: "high", window: 1_048_000),
                model("claude-opus-4-6-thinking", "Claude Opus 4.6 (Thinking)", efforts: ["low", "medium", "high"], defaultEffort: "high", window: 1_048_000),
                model("gpt-oss-120b", "GPT-OSS 120B", efforts: ["medium"], defaultEffort: "medium", window: 1_048_000),
            ]
        }
        let machines = ["mac", "vps", "imac", "studio", "ci", "nas"]
        return machines.map { (machineId: $0, agent: PBAgent.codex, models: codex) }
            + machines.map { (machineId: $0, agent: PBAgent.claude, models: claude) }
            + machines.map { (machineId: $0, agent: PBAgent.antigravity, models: agy) }
    }()

    /// A made-up home folder for 新项目 · 选目录: what each folder holds, by path.
    static let folders: [String: [String]] = [
        home: ["Code", "Documents", "Downloads", "work"],
        home + "/Code": [
            "ai-bot", "a-very-long-project-name-that-keeps-going-and-going", "bar", "billing", "blog", "demo", "design-system", "foo",
            "infra", "mobile", "remote-agent", "shop", "数据平台",
        ],
        home + "/Code/ai-bot": ["remote-agent", "happy", "notes-sync"],
        home + "/work": ["blog"],
    ]

    /// A folder of the made-up home as a computer would list it; an empty path is the home folder.
    static func directory(_ path: String) -> PBListDirectoriesResponse {
        let at = path.isEmpty ? home : path
        let above = at.split(separator: "/").dropLast().map { "/" + $0 }.joined()
        return .with {
            $0.path = at
            $0.home = home
            $0.parent = at == "/" ? "" : above.isEmpty ? "/" : above
            $0.dirs = folders[at] ?? []
        }
    }

    /// The made-up home, listed after a moment as a computer would; `-dirError` makes the listing fail.
    @MainActor static let directories = DirectorySource { _, path in
        try await Task.sleep(for: .milliseconds(120))
        if HomeLaunch.flag("-dirError") { throw UserError("目录不存在") }
        return directory(path)
    }

    // MARK: Builders

    private static func ts(_ ms: Int64) -> Google_Protobuf_Timestamp { .with { $0.seconds = ms / 1000 } }

    /// Today at a wall-clock time.
    private static func at(_ h: Int, _ m: Int, now: Int64) -> Int64 {
        let day = Calendar.current.startOfDay(for: Date(timeIntervalSince1970: Double(now) / 1000))
        return Int64(day.timeIntervalSince1970 * 1000) + Int64(h * 3600 + m * 60) * 1000
    }

    private static func machine(
        _ id: String, _ name: String, now: Int64, online: Bool = true, agents: [PBAgent] = [.codex], quotas: [PBAgentQuota] = []
    ) -> DemoMachine {
        DemoMachine.with {
            $0.machineID = id
            $0.online = online
            $0.lastSeenMs = online ? now : now - 2 * 3_600_000
            $0.meta = .with { meta in
                meta.hostname = name
                meta.home = home
                meta.os = "darwin"
                meta.protocolVersion = peerProtocolVersion
                meta.capabilities = .with {
                    $0.imageUpload = true
                    $0.maxImagesPerMessage = 5
                    $0.maxUploadBytes = 20_000_000
                    $0.approvalAlways = true
                    $0.scheduledTasks = true
                    $0.fileUpload = true
                    $0.maxFileUploadBytes = 50_000_000
                    $0.maxFilesPerMessage = 5
                    $0.sharedFiles = true
                    $0.maxSharedFileBytes = 50_000_000
                    $0.machineStatus = true
                    $0.usageStats = true
                    $0.agySwarm = true
                }
                meta.diskStatus = .with { $0.totalBytes = 460_000_000_000; $0.availableBytes = 42_000_000_000; $0.pressure = .normal }
                // The project a cleanup session starts in: the one used last.
                meta.projects = [.with { $0.path = foo; $0.latestCreatedMs = now - 3_600_000 }]
                meta.agents = agents.map { agent in
                    .with {
                        $0.agent = agent
                        $0.defaultMode = .ask
                        $0.defaultModeSource = .cliConfig
                    }
                }
                meta.quotas = quotas
            }
            $0.metaRev = 1
        }
    }

    private static func session(
        _ id: String, _ machine: String, _ cwd: String, _ title: String, now: Int64, status: PBSessionStatus = .idle,
        agent: PBAgent = .codex, approvals: Int32 = 0, questions: Int32 = 0, plan: Bool = false, preview: String = "",
        previewKind: PBSessionPreviewKind = .unspecified,
        updated: Int64? = nil, created: Int64? = nil, mode: PBApprovalMode = .ask, detail: String = "", context: Int64 = 0,
        queued: Int32 = 0, model: String? = nil, effort: String? = nil, contextWindow: Int64? = nil,
        modeLocked: Bool = false, fullAccessUnavailable: Bool = false
    ) -> DemoSession {
        let updated = updated ?? now
        let defaultModel = agent == .claude ? "claude-sonnet-5-5" : (agent == .antigravity ? "gemini-3.1-pro" : "gpt-6-astra")
        let defaultEffort = (agent == .claude || agent == .antigravity) ? "high" : "medium"
        let defaultWindow: Int64 = context > 0 ? (agent == .antigravity ? 1_048_000 : 760_000) : 0
        let info = PBSession.with {
            $0.id = id
            $0.cwd = cwd
            $0.title = title
            $0.status = status
            $0.agent = agent
            $0.pendingApprovals = approvals
            $0.pendingQuestions = questions
            $0.planOpen = plan
            $0.preview = preview
            $0.previewKind = previewKind
            $0.createdAt = ts(created ?? now - 3_600_000)
            $0.mode = mode
            $0.modeLocked = modeLocked
            $0.fullAccessUnavailable = fullAccessUnavailable
            $0.statusDetail = detail
            $0.model = model ?? defaultModel
            $0.effort = effort ?? defaultEffort
            $0.contextTokens = context
            $0.contextWindow = contextWindow ?? defaultWindow
            $0.queuedInputs = queued
            if approvals > 0 || questions > 0 || plan || status == .blocked { $0.attentionSince = ts(updated) }
            if status == .exited { $0.endedAt = ts(updated) }
        }
        return DemoSession.with {
            $0.sessionID = id
            $0.machineID = machine
            $0.meta = info
            $0.metaRev = 1
            $0.updatedMs = updated
            $0.listedEndedMs = status == .exited ? updated : 0
        }
    }

    private static func prefs(pinned: [String], hidden: [String] = []) -> DemoAccountPrefs {
        .with {
            $0.revision = 1
            $0.prefs = .with { p in
                p.schema = 1
                p.pinned = pinned.map { path in .with { $0.path = path } }
                p.hidden = hidden.map { path in .with { $0.path = path } }
            }
        }
    }

    private static func client(_ id: String, now: Int64, name: String = "", platform: String = "", description: String = "", ageMs: Int64, seenMs: Int64 = 0) -> DemoDevice {
        .with {
            $0.deviceID = id
            $0.kind = .client
            $0.createdMs = now - ageMs
            $0.meta = .with {
                $0.name = name
                $0.platform = platform
                $0.description_p = description
            }
            $0.metaRev = 1
            $0.lastSeenMs = seenMs == 0 ? 0 : now - seenMs
        }
    }

    private static func keyed<V>(_ list: [V], by id: (V) -> String) -> [String: V] {
        Dictionary(list.map { (id($0), $0) }, uniquingKeysWith: { a, _ in a })
    }

    // Events, numbered in the order given, ending now.
    private static func events(_ now: Int64, _ kinds: [PBEvent.OneOf_Kind]) -> [PBEvent] {
        events(now, kinds.map { ($0, nil) })
    }

    static func events(_ now: Int64, _ kinds: [(PBEvent.OneOf_Kind, PBOrigin?)], step: Int64 = 1000) -> [PBEvent] {
        kinds.enumerated().map { i, kind in
            .with {
                $0.seq = UInt64(i + 1)
                $0.time = ts(now - Int64(kinds.count - i) * step)
                $0.kind = kind.0
                if let origin = kind.1 { $0.origin = origin }
            }
        }
    }

    private static let turn = PBEvent.OneOf_Kind.turnStarted(PBTurnStarted())
    private static func user(_ text: String) -> PBEvent.OneOf_Kind { .userMessage(.with { $0.text = text }) }
    private static func agent(_ text: String) -> PBEvent.OneOf_Kind { .agentMessage(.with { $0.text = text }) }
    private static func thought(_ text: String) -> PBEvent.OneOf_Kind { .reasoning(.with { $0.text = text }) }
    private static func turnEnd(_ ms: Int64) -> PBEvent.OneOf_Kind { .turnEnded(.with { $0.durationMs = ms }) }

    private static func call(
        _ title: String, kind: PBToolKind = .command, output: String = "", exit: Int32? = nil, item: String = "Bash"
    ) -> PBEvent.OneOf_Kind {
        .toolCall(.with {
            $0.title = title
            $0.callID = title
            $0.kind = kind
            $0.status = "completed"
            $0.itemType = item
            $0.output = output
            if let exit { $0.exitCode = exit }
        })
    }

    private static func started(_ title: String) -> PBEvent.OneOf_Kind {
        .toolStarted(.with {
            $0.title = title
            $0.callID = title
            $0.kind = .command
            $0.itemType = "Bash"
            $0.input = title
        })
    }

    private static func approval(_ id: String, _ command: String, _ description: String, now: Int64) -> PBEvent.OneOf_Kind {
        .approvalRequested(.with {
            $0.approvalID = id
            $0.command = command
            $0.description_p = description
            $0.toolName = "Bash"
            $0.deadline = ts(now + 8 * 60_000 + 30_000)
        })
    }

    private static func resolved(_ id: String) -> PBEvent.OneOf_Kind {
        .approvalResolved(.with {
            $0.approvalID = id
            $0.decision = .allow
        })
    }

    private static func question(_ id: String, _ questions: [PBQuestion]) -> PBEvent.OneOf_Kind {
        .questionAsked(.with {
            $0.questionID = id
            $0.questions = questions
        })
    }

    private static func ask(_ text: String, multi: Bool = false, _ options: [(String, String)]) -> PBQuestion {
        .with { q in
            q.text = text
            q.multiSelect = multi
            q.options = options.map { label, description in
                .with {
                    $0.label = label
                    $0.description_p = description
                }
            }
        }
    }

    // MARK: Everyday

    private static func quotaMac(_ now: Int64) -> DemoMachine {
        machine("mac", "MacBook", now: now, agents: [.codex, .claude, .antigravity], quotas: [
            .with {
                $0.agent = .codex
                $0.state = .ok
                $0.plan = "Pro Lite"
                $0.observedMs = now - 60_000
                $0.windows = [
                    .with {
                        $0.name = "primary"
                        $0.windowMinutes = 300
                        $0.usedPercent = 62
                        $0.resetsAtMs = now + 3 * 3_600_000
                    },
                    .with {
                        $0.name = "secondary"
                        $0.windowMinutes = 10080
                        $0.usedPercent = 34
                        $0.resetsAtMs = now + 3 * 86_400_000
                    },
                ]
            },
            .with {
                $0.agent = .claude
                $0.state = .ok
                $0.observedMs = now - 120_000
                $0.windows = [
                    .with {
                        $0.name = "five_hour"
                        $0.usedPercent = 92
                        $0.resetsAtMs = now + 2 * 3_600_000
                    },
                    .with { $0.name = "seven_day" },
                ]
            },
            .with {
                $0.agent = .antigravity
                $0.state = .ok
                $0.plan = "Google AI Pro"
                $0.observedMs = now - 60_000
                $0.windows = [
                    .with {
                        $0.name = "gemini-5h"
                        $0.windowMinutes = 300
                        $0.usedPercent = 18
                        $0.resetsAtMs = now + 222 * 60_000
                    },
                    .with {
                        $0.name = "gemini-weekly"
                        $0.windowMinutes = 10080
                        $0.usedPercent = 12
                        $0.resetsAtMs = now + 5 * 86_400_000
                    },
                    .with {
                        $0.name = "gemini-argon-wtu-weekly"
                        $0.windowMinutes = 10080
                        $0.usedPercent = 35
                        $0.resetsAtMs = now + 4 * 86_400_000
                    },
                    .with {
                        $0.name = "3p-5h"
                        $0.windowMinutes = 300
                        $0.usedPercent = 40
                        $0.resetsAtMs = now + 135 * 60_000
                    },
                    .with {
                        $0.name = "3p-weekly"
                        $0.windowMinutes = 10080
                        $0.usedPercent = 26
                        $0.resetsAtMs = now + 6 * 86_400_000
                    },
                ]
            },
        ])
    }

    private static func everyday(_ now: Int64) -> DemoWorld {
        var s = DemoWorld()
        s.machines = keyed([quotaMac(now), machine("vps", "VPS-dev", now: now), machine("imac", "iMac", now: now, online: false)], by: \.machineID)
        s.sessions = keyed([
            session("run", "mac", foo, "修复登录超时", now: now, status: .running, preview: "go test ./auth/...", previewKind: .toolRunning, updated: now - 20_000, created: now - 60_000, context: 87_000),
            session("doc", "mac", foo, "补充接口文档", now: now, agent: .claude, preview: "已补充 12 个接口的说明，要生成 OpenAPI 吗？", updated: at(8, 12, now: now), created: at(8, 12, now: now)),
            session("s-agy", "mac", home + "/Code/web", "梳理状态栏组件", now: now, agent: .antigravity, preview: "状态栏和抽屉入口已合并。", updated: now - 18 * 60_000, created: now - 30 * 60_000, context: 294_000, model: "gemini-3.1-pro", effort: "high", contextWindow: 1_048_000, fullAccessUnavailable: true),
            session("s-agy-full", "mac", home + "/Code/web", "批量格式化配置", now: now, agent: .antigravity, preview: "已完成所有配置文件的格式化。", updated: now - 19 * 60_000, created: now - 40 * 60_000, mode: .fullAccess, context: 120_000, model: "gemini-3-flash", effort: "medium", contextWindow: 1_048_000, modeLocked: true),
            session("bill", "imac", home + "/Code/billing", "", now: now, updated: at(11, 25, now: now), created: at(11, 25, now: now)),
            session("blog1", "mac", home + "/Code/blog", "发布秋季文章", now: now, status: .exited, updated: now - 2 * 3_600_000),
            session("blog2", "vps", home + "/work/blog", "修复 RSS", now: now, status: .exited, updated: now - 26 * 3_600_000),
            session("ended", "mac", home + "/Code/remote-agent", "介绍下这个项目", now: now, status: .exited, preview: "没有按时间失效。模型列表缓存在前端页面的内存里，同一台机器每次页面加载只请求一次。", updated: now - 3 * 86_400_000),
            session("api", "vps", foo, "重构 API 层", now: now, approvals: 1, preview: "请求执行 go test ./... -count=1", updated: at(9, 31, now: now)),
            session("dep", "imac", home + "/Code/bar", "升级依赖", now: now, questions: 1, updated: at(9, 20, now: now)),
            session("plan", "mac", home + "/Code/shop", "拆分订单服务", now: now, plan: true, updated: at(9, 10, now: now), mode: .plan),
            session("trust", "vps", home + "/Code/billing", "对账脚本", now: now, status: .blocked, updated: at(9, 0, now: now), detail: "Trust this folder?"),
        ], by: \.sessionID)
        s.devices = keyed([
            client(me, now: now, platform: "ios", description: "iOS 26.0 · iPhone", ageMs: 86_400_000),
            client("b71c00000000b71c", now: now, name: "我的手机", platform: "android", description: "Android 16 · Pixel 9", ageMs: 3_600_000, seenMs: 40 * 60_000),
            client("a8f200000000a8f2", now: now, platform: "web", description: "Chrome · macOS", ageMs: 9 * 86_400_000, seenMs: 2 * 86_400_000),
        ], by: \.deviceID)
        var p = prefs(pinned: [foo])
        p.prefs.settings = [
            .with {
                $0.path = home + "/Code/web"
                $0.machineID = "mac"
                $0.agent = .antigravity
            },
        ]
        s.prefs = p
        return s
    }

    private static func everydayEvents(_ now: Int64) -> [String: [PBEvent]] {
        [
            "run": events(now, [
                turn, user("登录接口偶尔超时，帮我查一下原因并修掉"), thought("先看登录的连接处理。"),
                call("rg -n Login auth"), call("sed -n 40,80p auth/login.go"), call("git log -3 auth"),
                agent("问题在 `auth/login.go:58`：\n\n- 每次登录都新建 Redis 连接\n- 连接没设超时，池子耗尽后请求挂住\n\n我改成复用连接池并加上 `2s` 超时。"),
                call("auth/login.go", kind: .fileChange), started("go test ./auth/..."),
            ]),
            "s-agy": events(now, [
                turn, user("梳理状态栏组件"),
                agent("状态栏和抽屉入口已合并。"),
            ]),
            "s-agy-full": events(now, [
                turn, user("批量格式化配置文件"),
                agent("已完成所有配置文件的格式化。"),
            ]),
            "api": events(now, [
                turn, user("把 handler 拆到单独的包里"), call("internal/handler", kind: .fileChange),
                approval("A0", "mkdir -p internal/handler", "新建目录", now: now), resolved("A0"), call("mkdir -p internal/handler"),
                agent("拆分完成，跑一下测试确认没有破坏现有行为。"),
                approval("A1", "go test ./... -count=1", "跑一遍全部测试，确认拆包没有破坏行为", now: now),
            ]),
            "dep": events(now, [
                turn, user("把依赖都升级到最新的版本"), call("go list -m -u all"),
                agent("有 12 个依赖可以升级，其中 `pgx` 是 v4 → v5 的大版本。"),
                question("Q1", [
                    ask("大版本也一起升吗？", [("只升小版本 (Recommended)", "改动小，go build 大概率直接通过"), ("包括 pgx v5", "要改连接池和事务相关的调用")]),
                    ask("要顺便更新 go.mod 的 Go 版本吗？", [("更新到 1.27", ""), ("保持不变", "")]),
                ]),
            ]),
            "plan": events(now, [
                turn, user("先出个方案，把订单服务里的库存逻辑拆出去"), call("读取 14 个文件", kind: .other, item: "Read"),
                agent("方案如下，批准后开始改。"),
                .planProposed(.with {
                    $0.text = "1. 新建 `inventory` 包，迁移库存扣减和回滚\n2. 订单服务改为调用接口，保留旧实现做开关\n3. 补充集成测试，覆盖并发扣减\n4. 灰度开关上线"
                }),
            ]),
            "ended": events(now, [
                turn, user("缓存是多久失效"),
                agent("没有按时间失效。模型列表缓存在前端页面的内存里，**同一台机器每次页面加载只请求一次**；刷新或重新打开页面会重新获取。"),
                turnEnd(12_000),
            ]),
            "bill": events(now, [
                turn, user("把 3 月的对账结果导出成 CSV"), call("python scripts/export.py --month 2026-03"),
                agent("已导出到 `out/2026-03.csv`，共 1,284 行。"),
            ]),
        ]
    }

    // MARK: Empty

    private static func empty(_ now: Int64) -> DemoWorld {
        var s = DemoWorld()
        s.devices = keyed([client(me, now: now, platform: "ios", description: "iOS 26.0 · iPhone", ageMs: 60_000)], by: \.deviceID)
        return s
    }
}
#endif
