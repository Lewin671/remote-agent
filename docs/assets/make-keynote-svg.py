#!/usr/bin/env python3
"""Generate pure-vector 60fps CSS-animated Keynote README SVGs (docs/assets/keynote*.svg).

Pure SVG + CSS @keyframes (transform & opacity only, zero raster compression), so GitHub
renders every glyph, CLI mark, border and terminal line at native Retina/4K vector DPI
inside <img> with smooth 60/120fps motion and prefers-reduced-motion support.

Usage:
    python3 docs/assets/make-keynote-svg.py
    python3 docs/assets/make-keynote-svg.py --at 1.5 5.6 10.5 15.0 20.0 23.5
"""

import argparse
import pathlib
import sys
from xml.sax.saxutils import escape as esc

HERE = pathlib.Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parents[1] / "scripts"))
import palette  # noqa: E402

W, H = 1280, 740
T = 25.0

# The phone shows the app in its default palette, dark. Its screens are drawn in
# the app's own points (390 wide) and scaled into the bezel, so the measures here
# are the ones of docs/design-components.md.
C = palette.resolved_data()["blue"]["dark"]
SCREEN_W, SCREEN_H = 390, 754

# Official monochrome vector paths from docs/design/client-v69.html
MARK_CLAUDE = (
    "m4.7144 15.9555 4.7174-2.6471.079-.2307-.079-.1275h-.2307l-.7893-.0486-2.6956-.0729-2.3375-.0971"
    "-2.2646-.1214-.5707-.1215-.5343-.7042.0546-.3522.4797-.3218.686.0608 1.5179.1032 2.2767.1578"
    " 1.6514.0972 2.4468.255h.3886l.0546-.1579-.1336-.0971-.1032-.0972L6.973 9.8356l-2.55-1.6879"
    "-1.3356-.9714-.7225-.4918-.3643-.4614-.1578-1.0078.6557-.7225.8803.0607.2246.0607.8925.686"
    " 1.9064 1.4754 2.4893 1.8336.3643.3035.1457-.1032.0182-.0728-.164-.2733-1.3539-2.4467-1.445-2.4893"
    "-.6435-1.032-.17-.6194c-.0607-.255-.1032-.4674-.1032-.7285L6.287.1335 6.6997 0l.9957.1336.419.3642"
    ".6192 1.4147 1.0018 2.2282 1.5543 3.0296.4553.8985.2429.8318.091.255h.1579v-.1457l.1275-1.706"
    ".2368-2.0947.2307-2.6957.0789-.7589.3764-.9107.7468-.4918.5828.2793.4797.686-.0668.4433-.2853 1.8517"
    "-.5586 2.9021-.3643 1.9429h.2125l.2429-.2429.9835-1.3053 1.6514-2.0643.7286-.8196.85-.9046.5464-.4311"
    "h1.0321l.759 1.1293-.34 1.1657-1.0625 1.3478-.8804 1.1414-1.2628 1.7-.7893 1.36.0729.1093.1882-.0183"
    " 2.8535-.607 1.5421-.2794 1.8396-.3157.8318.3886.091.3946-.3278.8075-1.967.4857-2.3072.4614-3.4364.8136"
    "-.0425.0304.0486.0607 1.5482.1457.6618.0364h1.621l3.0175.2247.7892.522.4736.6376-.079.4857-1.2142.6193"
    "-1.6393-.3886-3.825-.9107-1.3113-.3279h-.1822v.1093l1.0929 1.0686 2.0035 1.8092 2.5075 2.3314.1275.5768"
    "-.3218.4554-.34-.0486-2.2039-1.6575-.85-.7468-1.9246-1.621h-.1275v.17l.4432.6496 2.3436 3.5214"
    ".1214 1.0807-.17.3521-.6071.2125-.6679-.1214-1.3721-1.9246L14.38 17.959l-1.1414-1.9428-.1397.079"
    "-.674 7.2552-.3156.3703-.7286.2793-.6071-.4614-.3218-.7468.3218-1.4753.3886-1.9246.3157-1.53"
    ".2853-1.9004.17-.6314-.0121-.0425-.1397.0182-1.4328 1.9672-2.1796 2.9446-1.7243 1.8456-.4128.164"
    "-.7164-.3704.0667-.6618.4008-.5889 2.386-3.0357 1.4389-1.882.929-1.0868-.0062-.1579h-.0546"
    "l-6.3385 4.1164-1.1293.1457-.4857-.4554.0608-.7467.2307-.2429 1.9064-1.3114Z"
)
MARK_CODEX = (
    "M22.2819 9.8211a5.9847 5.9847 0 0 0-.5157-4.9108 6.0462 6.0462 0 0 0-6.5098-2.9A6.0651 6.0651 0 0 0"
    " 4.9807 4.1818a5.9847 5.9847 0 0 0-3.9977 2.9 6.0462 6.0462 0 0 0 .7427 7.0966 5.98 5.98 0 0 0"
    " .511 4.9107 6.051 6.051 0 0 0 6.5146 2.9001A5.9847 5.9847 0 0 0 13.2599 24a6.0557 6.0557 0 0 0"
    " 5.7718-4.2058 5.9894 5.9894 0 0 0 3.9977-2.9001 6.0557 6.0557 0 0 0-.7475-7.0729zm-9.022 12.6081"
    "a4.4755 4.4755 0 0 1-2.8764-1.0408l.1419-.0804 4.7783-2.7582a.7948.7948 0 0 0 .3927-.6813v-6.7369"
    "l2.02 1.1686a.071.071 0 0 1 .038.052v5.5826a4.504 4.504 0 0 1-4.4945 4.4944zm-9.6607-4.1254"
    "a4.4708 4.4708 0 0 1-.5346-3.0137l.142.0852 4.783 2.7582a.7712.7712 0 0 0 .7806 0l5.8428-3.3685"
    "v2.3324a.0804.0804 0 0 1-.0332.0615L9.74 19.9502a4.4992 4.4992 0 0 1-6.1408-1.6464zM2.3408 7.8956"
    "a4.485 4.485 0 0 1 2.3655-1.9728V11.6a.7664.7664 0 0 0 .3879.6765l5.8144 3.3543-2.0201 1.1685"
    "a.0757.0757 0 0 1-.071 0l-4.8303-2.7865A4.504 4.504 0 0 1 2.3408 7.872zm16.5963 3.8558L13.1038 8.364"
    " 15.1192 7.2a.0757.0757 0 0 1 .071 0l4.8303 2.7913a4.4944 4.4944 0 0 1-.6765 8.1042v-5.6772"
    "a.79.79 0 0 0-.407-.667zm2.0107-3.0231l-.142-.0852-4.7735-2.7818a.7759.7759 0 0 0-.7854 0"
    "L9.409 9.2297V6.8974a.0662.0662 0 0 1 .0284-.0615l4.8303-2.7866a4.4992 4.4992 0 0 1 6.6802 4.66z"
    "M8.3065 12.863l-2.02-1.1638a.0804.0804 0 0 1-.038-.0567V6.0742a4.4992 4.4992 0 0 1 7.3757-3.4537"
    "l-.142.0805L8.704 5.459a.7948.7948 0 0 0-.3927.6813zm1.0976-2.3654l2.602-1.4998 2.6069 1.4998"
    "v2.9994l-2.5974 1.4997-2.6067-1.4997Z"
)
MARK_AGY = (
    "M89.6992 93.695C94.3659 97.195 101.366 94.8617 94.9492 88.445C75.6992 69.7783 79.7825 18.445"
    " 55.8659 18.445C31.9492 18.445 36.0325 69.7783 16.7825 88.445C9.78251 95.445 17.3658 97.195"
    " 22.0325 93.695C40.1159 81.445 38.9492 59.8617 55.8659 59.8617C72.7825 59.8617 71.6159 81.445"
    " 89.6992 93.695Z"
)

# Lucide v1.52.0 (ISC), the icons the app uses
ICONS = {
    "back": '<path d="m15 18-6-6 6-6"/>',
    "more": '<path d="M5 12h.01M12 12h.01M19 12h.01" stroke-width="3.4"/>',
    "down": '<path d="m6 9 6 6 6-6"/>',
    "check": '<path d="M20 6 9 17l-5-5"/>',
    "plus": '<path d="M5 12h14M12 5v14"/>',
    "send": '<path d="m5 12 7-7 7 7M12 19V5"/>',
    "save": '<path d="M12 5v14M19 12l-7 7-7-7"/>',
    "gear": '<path d="M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831'
            ' 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915'
            ' 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915"/><circle cx="12" cy="12" r="3"/>',
    "chat": '<path d="M2.992 16.342a2 2 0 0 1 .094 1.167l-1.065 3.29a1 1 0 0 0 1.236 1.168l3.413-.998a2 2 0 0 1 1.099.092 10 10 0 1 0-4.777-4.719"/>',
    "clock": '<circle cx="12" cy="12" r="10"/><path d="M12 6v6l4 2"/>',
    "pen": '<path d="M12 3H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7"/>'
           '<path d="M18.375 2.625a1 1 0 0 1 3 3l-9.013 9.014a2 2 0 0 1-.853.505l-2.873.84a.5.5 0 0 1-.62-.62l.84-2.873a2 2 0 0 1 .506-.852z"/>',
    "repeat": '<path d="m17 2 4 4-4 4"/><path d="M3 11v-1a4 4 0 0 1 4-4h14"/><path d="m7 22-4-4 4-4"/><path d="M21 13v1a4 4 0 0 1-4 4H3"/>',
    "file": '<path d="M6 22a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h8a2.4 2.4 0 0 1 1.704.706l3.588 3.588A2.4 2.4 0 0 1 20 8v12a2 2 0 0 1-2 2z"/>'
            '<path d="M14 2v5a1 1 0 0 0 1 1h5"/><path d="M10 9H8M16 13H8M16 17H8"/>',
    "video": '<path d="m16 13 5.223 3.482a.5.5 0 0 0 .777-.416V7.87a.5.5 0 0 0-.752-.432L16 10.5"/><rect x="2" y="6" width="14" height="12" rx="2"/>',
    "keyboard": '<path d="M10 8h.01M12 12h.01M14 8h.01M16 12h.01M18 8h.01M6 8h.01M7 16h10M8 12h.01"/><rect width="20" height="16" x="2" y="4" rx="2"/>',
}

# The stage around the devices
STAGE, CARD, MUTED, FAINT = "#060c1c", "#0c1832", "#93a4c4", "#6f80a2"

COPY = {
    "en": dict(
        s1_eye="01 · SAME SESSION, ANYWHERE",
        s1_h1="Start at your desk.",
        s1_h2=" Approve from the train.",
        s2_eye="02 · NATIVE CHAT + LIVE TERMINAL",
        s2_h1="Not an API wrapper.",
        s2_h2=" The exact tmux screen on your phone.",
        s3_eye="03 · COMPLETE MOBILE WORKFLOW",
        s3_h1="Notifications, large files,",
        s3_h2=" and scheduled runs.",
        mac_prompt="Split the HTTP handlers into internal/handler",
        mac_plan="I'll move the handlers into internal/handler and update imports.",
        mac_split="Split done. Running the test suite to verify nothing broke.",
        mac_desc="Run all tests after package split",
        mac_done="All 42 tests pass. Handlers now live cleanly in internal/handler.",
        relay_t="Zero-Knowledge Relay",
        relay_s="Ciphertext only · No open ports",
        ip_title="Refactor API layer",
        st_wait="Awaiting approval · Ask",
        st_run="Running · Ask",
        st_idle="Idle · Ask",
        seg_chat="Chat",
        seg_term="Terminal",
        me_l1="Split the HTTP handlers into",
        me_l2="internal/handler",
        me_src="MacBook terminal",
        edited="Edited 5 files   +84 −61",
        ai=("Split done. Running the test suite to verify", "nothing broke."),
        allowed="Allowed",
        done=("All 42 tests pass. Handlers now live cleanly", "in internal/handler."),
        dock_k="Approval",
        dock_left="8 min left",
        dock_col="Collapse",
        dock_desc="Run all tests after package split",
        deny="Deny",
        allow="Allow",
        msg="Message",
        msg_wait="Seen after you answer",
        fit="Fitted to this screen · 40×26",
        restore="Restore",
        home="All projects",
        home_run="3 running",
        home_wait="1 waiting, 2 running",
        ask="Request to run",
        idle="Idle",
        tiles=(("Refactor API", "layer"), ("Fix login", "timeout"), ("Draft release", "notes"),
               ("Upgrade", "dependencies"), ("Reconcile", "the ledger"), ("Compare push", "options")),
        today="Today",
        ended=(("Rate-limit the login API", "13:40"), ("Clean up old logs", "11:02")),
        tab_s="Sessions",
        tab_t="Schedules",
        new="New task",
        tty_done="• All 42 tests pass in internal/handler.",
        tty_cmd="Commit and open a PR",
        c3_pill="Live tmux Sync",
        c3_h1="One tap from structured chat",
        c3_h2="to the real terminal.",
        c3_p1="Auto-fits your phone's width, renders full ANSI diffs,",
        c3_p2="and includes a tactile bar for Esc, Tab, Ctrl+C, and arrows.",
        c3_b1="Survives closing the app or losing signal",
        c3_b2="Type on your phone or Mac keyboard interchangeably",
        b1_tag="PUSH & QUICK ACTIONS",
        b1_h="Approve from notifications",
        b1_p1="Web Push and Android push alert you when a",
        b1_p2="turn ends or waits. Tap Allow right in the alert.",
        b1_n1_t="Auth benchmark · Turn finished",
        b1_n1_s="p99 latency dropped from 180ms to 34ms.",
        b1_n2_t="Refactor API layer · Needs approval",
        b1_date="Thursday, December 24",
        b1_ago="2m ago",
        b1_now="now",
        b1_open="Open",
        b2_tag="IMAGES & 100 MIB FILES",
        b2_h="Send photos. Receive builds.",
        b2_p1="Attach screenshots or files from your phone, and",
        b2_p2="receive agent reports or videos as file cards.",
        b2_me="Fix overflow & export report",
        b2_ai="Fixed. The report and a recording:",
        b2_f1_s="PDF · 1.8 MB",
        b2_f2_s="Video · 24.3 MB",
        b3_tag="SCHEDULED RUNS & MCP",
        b3_h="Recurring tasks on autopilot",
        b3_p1="Run prompts on a calendar or interval — or ask",
        b3_p2="the agent in chat to schedule a job for you.",
        b3_new="New result",
        b3_t="Daily build & dependency check",
        b3_b1="Build and unit tests passed. 2 patch",
        b3_b2="updates ready; 1 major update to review.",
        b3_r2_l="Watch PR #482 comments",
        b3_r2_r="Started 09:30",
        b3_next=(("Fri 18:00", "Turn the week", "into release notes"), ("Tomorrow 09:00", "Check certificate", "expiry dates")),
        a5_n1_t="Your Mac or Linux",
        a5_n1_s="Single Go binary · Native tmux",
        a5_n2_t="End-to-End Encrypted",
        a5_n2_s="Ciphertext relay · Optional WebRTC",
        a5_n3_t="Web · Android · iOS",
        a5_n3_s="Phone holds authority & keys",
        a5_h="Your code never leaves in plaintext.",
        a5_sub="Try on the public relay in 60 seconds — or self-host the entire stack with Docker.",
        a5_foot="Open Source (AGPL-3.0)  ·  No VPN or Port Forwarding  ·  Uses Your Existing CLI Plan",
        a0_h="Your coding agents, in your pocket.",
        a0_sub="Drive the real CLI running in tmux on your Mac or Linux — from Web, Android, or iOS.",
    ),
    "zh": dict(
        s1_eye="01 · 同一会话，无缝接力",
        s1_h1="在工位开任务，",
        s1_h2="在路上点允许。",
        s2_eye="02 · 原生对话 + 实时终端",
        s2_h1="不是套壳网页，",
        s2_h2="就是电脑上那块 tmux 终端。",
        s3_eye="03 · 完整的移动工作流",
        s3_h1="通知秒批、收发大文件、",
        s3_h2="定时自动巡检。",
        mac_prompt="把 HTTP handler 拆到单独的 internal/handler 包里",
        mac_plan="我把 handler 迁到 internal/handler，并更新所有引用。",
        mac_split="拆分完成，跑一遍测试确认没有破坏现有行为。",
        mac_desc="运行全部测试，确认拆包没有回归",
        mac_done="42 项测试全部通过，handler 已迁移至 internal/handler。",
        relay_t="端到端加密中继",
        relay_s="只转发密文 · 无需公网端口",
        ip_title="重构 API 层",
        st_wait="等待审批 · 询问",
        st_run="运行中 · 询问",
        st_idle="空闲 · 询问",
        seg_chat="聊天",
        seg_term="终端",
        me_l1="把 HTTP handler 拆到单独的",
        me_l2="internal/handler 包里",
        me_src="MacBook 终端",
        edited="编辑了 5 个文件   +84 −61",
        ai=("拆分完成，跑一遍测试确认没有破坏现有行为。",),
        allowed="已允许",
        done=("42 项测试全部通过，handler 已迁移至", "internal/handler。"),
        dock_k="审批",
        dock_left="剩 8 分钟",
        dock_col="收起",
        dock_desc="运行全部测试，确认拆包没有回归",
        deny="拒绝",
        allow="允许",
        msg="消息",
        msg_wait="回答后它才会看到",
        fit="已适配这块屏幕 · 40×26",
        restore="还原",
        home="全部项目",
        home_run="3 个在跑",
        home_wait="1 件等你，2 个在跑",
        ask="请求执行",
        idle="空闲",
        tiles=(("重构 API 层",), ("修复登录超时",), ("整理发布说明",), ("升级依赖",), ("对账脚本",), ("调研推送方案",)),
        today="今天",
        ended=(("给登录接口加限流并补测试", "13:40"), ("清理旧日志", "11:02")),
        tab_s="会话",
        tab_t="定时",
        new="新任务",
        tty_done="• 42 项测试全部通过，已迁至 internal/handler。",
        tty_cmd="提交改动并创建 PR",
        c3_pill="实时同步电脑 tmux",
        c3_h1="点一下，从清爽对话",
        c3_h2="切回真实终端。",
        c3_p1="自动适配手机屏幕列宽，完整保留彩色 diff 与交互弹窗，",
        c3_p2="底部自带 Esc、方向键、Tab 与 Ctrl+C 快捷栏。",
        c3_b1="关掉 App 或断网重连，任务在后台照常运行",
        c3_b2="手机与电脑键盘随时交替输入，零冲突",
        b1_tag="实时推送与通知审批",
        b1_h="锁屏提醒，通知栏直接批",
        b1_p1="对话完成或等待权限时即刻推送；Android 上",
        b1_p2="无需打开 App，在通知栏点一下直接放行短命令。",
        b1_n1_t="登录压测 · 本轮已完成",
        b1_n1_s="连接池复用已生效，p99 从 180ms 降至 34ms。",
        b1_n2_t="重构 API 层 · 等待审批",
        b1_date="12月24日 星期四",
        b1_ago="2 分钟前",
        b1_now="刚刚",
        b1_open="查看",
        b2_tag="图片与 100 MIB 文件互传",
        b2_h="发截图排障，收成品文件",
        b2_p1="手机拍张截图就能发给 CLI；Agent 也能调用",
        b2_p2="send_file 把报告、视频或压缩包发回手机下载。",
        b2_me="修掉溢出并导出压测报告",
        b2_ai="修好了，报告和录屏在这里：",
        b2_f1_s="PDF · 1.8 MB",
        b2_f2_s="视频 · 24.3 MB",
        b3_tag="定时运行与结果收件箱",
        b3_h="定时巡检，跑完收摘要",
        b3_p1="按日历或固定间隔自动唤醒 CLI 执行任务，也可",
        b3_p2="在聊天里一句话让 Agent 替你建好定时计划。",
        b3_new="有新结果",
        b3_t="每日构建与依赖巡检",
        b3_b1="构建和单元测试都通过；有 2 项补丁更新，",
        b3_b2="1 项大版本升级要你确认。",
        b3_r2_l="盯 PR #482 的评审回复",
        b3_r2_r="09:30 开始",
        b3_next=(("周五 18:00", "汇总本周变更", "写成发版说明"), ("明天 09:00", "核对线上证书", "到期时间")),
        a5_n1_t="你的 Mac / Linux 电脑",
        a5_n1_s="Go 单二进制 · 原生 tmux 会话",
        a5_n2_t="全程端到端加密",
        a5_n2_s="零知识密文中继 · 支持直连加速",
        a5_n3_t="网页 · Android · iOS",
        a5_n3_s="密钥留在本机 · 手机掌管授权",
        a5_h="你的代码与提示词，中继一行也看不见。",
        a5_sub="60 秒在公共中继上快速体验，或用 Docker 一键自建整套私有服务。",
        a5_foot="AGPL-3.0 开源免费  ·  无需公网 IP 与端口映射  ·  直接复用现有 CLI 订阅额度",
        a0_h="电脑上的编程 Agent，随身掌控。",
        a0_sub="在手机或网页上，直接操作跑在电脑 tmux 里的原生 CLI。端到端加密，随时接力。",
    ),
}


def pct(t: float) -> str:
    return f"{max(0.0, min(100.0, t / T * 100.0)):.3f}%"


class Keyframes:
    def __init__(self):
        self.rules = []

    def add(self, stops) -> str:
        name = f"kf{len(self.rules) + 1}"
        body = "".join(f"{k}{{{v}}}" for k, v in stops)
        self.rules.append(f"@keyframes {name}{{{body}}}")
        return name

    def span(self, *windows, fade=0.32, dy=0.0) -> str:
        """Visible during (on, off) windows; supports seamless wrap across 0/T."""
        vis0 = windows[0][0] <= 0.0
        visT = windows[-1][1] >= T
        off_css = f"opacity:0;transform:translateY({dy:g}px)" if dy else "opacity:0"
        on_css = "opacity:1;transform:translateY(0)" if dy else "opacity:1"
        stops = [("0%", on_css if vis0 else off_css)]
        for on, off in windows:
            if on > 0:
                stops.append((pct(on), off_css))
                stops.append((pct(on + fade), on_css))
            if off < T:
                stops.append((pct(off), on_css))
                stops.append((pct(off + fade), off_css))
        stops.append(("100%", on_css if visT else off_css))
        return self.add(stops)

    def css(self) -> str:
        return "\n".join(self.rules)


def paint(color: str, attr: str = "fill") -> str:
    """A palette color as SVG attributes: #rrggbbaa becomes a color and an opacity."""
    if len(color) == 9:
        return f'{attr}="{color[:7]}" {attr}-opacity="{int(color[7:], 16) / 255:.3g}"'
    return f'{attr}="{color}"'


def wall_defs(name: str, wall: dict) -> str:
    """One of the app's walls: the vertical gradient, and the light falling in from the top."""
    stops = "".join(f'<stop offset="{pos:g}%" stop-color="{col}"/>' for pos, col in wall["stops"])
    light = wall["light"]
    (rx, ry), (cx, cy) = light["size"], light["at"]
    glow = "".join(f'<stop offset="{p:g}" stop-color="{light["color"]}" stop-opacity="{a:g}"/>'
                   for p, a in zip(light["pos"], light["alpha"]))
    return (f'<linearGradient id="{name}" x1="0" y1="0" x2="0" y2="1">{stops}</linearGradient>'
            f'<radialGradient id="{name}-l" cx="0" cy="0" r="1" '
            f'gradientTransform="translate({cx / 100:g} {cy / 100:g}) scale({rx / 100:g} {ry / 100:g})">{glow}</radialGradient>')


def wall(name: str, x: float, y: float, w: float, h: float, rx: float = 0) -> str:
    box = f'x="{x:g}" y="{y:g}" width="{w:g}" height="{h:g}" rx="{rx:g}"'
    return f'<rect {box} fill="url(#{name})"/><rect {box} fill="url(#{name}-l)"/>'


def icon(name: str, cx: float, cy: float, size: float, color: str, width: float = 1.9) -> str:
    return (f'<use href="#i-{name}" x="{cx - size / 2:g}" y="{cy - size / 2:g}" width="{size:g}" height="{size:g}" '
            f'fill="none" {paint(color, "stroke")} stroke-width="{width:g}" stroke-linecap="round" stroke-linejoin="round"/>')


def round_button(cx: float, cy: float, name: str, size: float = 21) -> str:
    return (f'<circle cx="{cx:g}" cy="{cy:g}" r="22" {paint(C["glass"])} stroke="#ffffff" stroke-opacity="0.12" stroke-width="0.8"/>'
            + icon(name, cx, cy, size, C["ink"]))


def tile(kind: str, x: float, y: float, w: float, h: float, mark: str, status: str, title, meta: str = "",
         body=(), dot: bool = False, repeat: bool = False) -> str:
    """A tile of the app. on: running, white; wait: waiting for the user, orange mark; quiet: the rest."""
    on = kind == "on"
    ink, ink2 = (C["on_ink"], C["on_ink2"]) if on else (C["ink"], C["ink2"])
    disc = {"on": 'fill="url(#g-go)"', "wait": 'fill="url(#g-wait)"', "quiet": paint(C["soft"])}[kind]
    p = [f'<rect x="{x:g}" y="{y:g}" width="{w:g}" height="{h:g}" rx="26" {paint(C["tile_on"] if on else C["tile"])}'
         + (' filter="url(#sh-tile)"/>' if on else ' stroke="#ffffff" stroke-opacity="0.1" stroke-width="0.8"/>'),
         f'<circle cx="{x + 29:g}" cy="{y + 28:g}" r="15" {disc}/>',
         f'<use href="#m-{mark}" x="{x + 20.5:g}" y="{y + 19.5:g}" width="17" height="17" fill="#ffffff"/>']
    sx = x + 52
    if dot:
        p.append(f'<circle cx="{sx + 3.5:g}" cy="{y + 28:g}" r="3.5" {paint(C["link"])}/>')
        sx += 14
    p.append(f'<text x="{sx:g}" y="{y + 33:g}" font-size="14" {paint(ink2)}>{esc(status)}</text>')
    if meta:
        p.append(f'<text x="{x + w - 16:g}" y="{y + 32.5:g}" text-anchor="end" font-size="13" {paint(ink2)}>{esc(meta)}</text>')
    ty = y + (64 if body else h - 20 - 21 * (len(title) - 1))
    for line in title:
        p.append(f'<text x="{x + 14:g}" y="{ty:g}" font-size="16" font-weight="600" {paint(ink)}>{esc(line)}</text>')
        ty += 21
    if repeat:
        p.append(icon("repeat", x + w - 23, y + (59 if body else h - 25.5), 14, ink2, 2))
    for i, line in enumerate(body):
        p.append(f'<text x="{x + 14:g}" y="{y + 87 + i * 19:g}" font-size="13.5" {paint(ink2)}>{esc(line)}</text>')
    return "".join(p)


def build_svg(lang: str, frozen_at: float | None = None) -> str:
    s = COPY[lang]
    kf = Keyframes()
    out = []
    w = out.append

    def anim_style(kname: str, post: bool = True) -> str:
        cls = "an post" if post else "an"
        return f'class="{cls}" style="animation-name:{kname}"'

    # ---------------- TIMELINE (25.0 s, seamless) ----------------
    # Scene 1 (0.0 -> 7.3, wraps 24.6 -> 25.0): desk -> encrypted relay -> phone
    #   0.35        the permission prompt appears on the desk
    #   0.5 .. 1.4  it travels to the phone, whose white tile turns to one that waits
    #   2.3         the tile is tapped, the chat with its approval slides in
    #   3.6         Allow is tapped; 3.9 .. 4.6 the answer travels back
    #   4.7         the desk runs the tests; 5.4 the final reply, on both
    # Scene 2 (7.3 -> 12.8): the desk glides away, the phone glides left
    #   8.0         Terminal is tapped, the live tmux screen comes up; 9.3 a command is typed
    # Scene 3 (12.8 -> 17.8): notifications, files, schedules
    # Scene 4 (17.8 -> 21.8): how it is encrypted, and the one-line install
    # Scene 5 (21.8 -> 24.6): the lockup, which loops to 0.0

    delay_css = f"animation-delay:-{frozen_at:.3f}s;animation-play-state:paused;" if frozen_at is not None else ""

    w(f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" width="{W}" height="{H}" role="img">')
    w("<defs>")
    # The stage is the night side of the app's own blue
    w(f'<radialGradient id="g-top" cx="50%" cy="-8%" r="72%">'
      f'<stop offset="0%" stop-color="{C["top_home"]}" stop-opacity="0.26"/>'
      f'<stop offset="50%" stop-color="{C["top_home"]}" stop-opacity="0.07"/>'
      f'<stop offset="100%" stop-color="{STAGE}" stop-opacity="0"/></radialGradient>')
    w(f'<radialGradient id="g-low" cx="50%" cy="116%" r="68%">'
      f'<stop offset="0%" stop-color="{C["go_b"]}" stop-opacity="0.22"/>'
      f'<stop offset="100%" stop-color="{STAGE}" stop-opacity="0"/></radialGradient>')
    w('<linearGradient id="g-icon" x1="0" y1="0" x2="0" y2="1">'
      '<stop offset="0%" stop-color="#ffffff"/><stop offset="100%" stop-color="#e9e9ef"/></linearGradient>')
    w('<linearGradient id="g-ti" x1="0" y1="0" x2="1" y2="1">'
      '<stop offset="0%" stop-color="#454a58"/><stop offset="48%" stop-color="#1b1f2a"/><stop offset="100%" stop-color="#343947"/></linearGradient>')
    w('<linearGradient id="g-rail" x1="0" y1="0" x2="1" y2="0">'
      '<stop offset="0%" stop-color="#ffffff" stop-opacity="0.06"/>'
      '<stop offset="50%" stop-color="#ffffff" stop-opacity="0.24"/>'
      '<stop offset="100%" stop-color="#ffffff" stop-opacity="0.06"/></linearGradient>')
    for name in ("go", "wait"):
        w(f'<linearGradient id="g-{name}" x1="0" y1="0" x2="0" y2="1">'
          f'<stop offset="0%" stop-color="{C[name + "_a"]}"/><stop offset="100%" stop-color="{C[name + "_b"]}"/></linearGradient>')
    w(wall_defs("w-home", C["wall_home"]))
    w(wall_defs("w-read", C["wall_read"]))

    # Crisp drop shadows
    w('<filter id="sh-lg" x="-12%" y="-10%" width="124%" height="128%">'
      '<feDropShadow dx="0" dy="22" stdDeviation="24" flood-color="#000000" flood-opacity="0.65"/></filter>')
    w('<filter id="sh-sm" x="-15%" y="-15%" width="130%" height="140%">'
      '<feDropShadow dx="0" dy="8" stdDeviation="10" flood-color="#000000" flood-opacity="0.24"/></filter>')
    w('<filter id="sh-icon" x="-70%" y="-50%" width="240%" height="260%">'
      '<feDropShadow dx="0" dy="14" stdDeviation="16" flood-color="#000000" flood-opacity="0.5"/></filter>')
    w('<filter id="sh-tile" x="-12%" y="-10%" width="124%" height="136%">'
      '<feDropShadow dx="0" dy="6" stdDeviation="8" flood-color="#020a1e" flood-opacity="0.32"/></filter>')
    w('<filter id="glow-o" x="-150%" y="-150%" width="400%" height="400%">'
      '<feGaussianBlur stdDeviation="5" result="b"/><feMerge><feMergeNode in="b"/><feMergeNode in="SourceGraphic"/></feMerge></filter>')

    # Clip paths
    w(f'<clipPath id="cp-stage"><rect width="{W}" height="{H}" rx="26"/></clipPath>')
    w('<clipPath id="cp-mac"><rect x="52" y="138" width="604" height="518" rx="15"/></clipPath>')
    w('<clipPath id="cp-ip"><rect x="9" y="9" width="296" height="572" rx="37"/></clipPath>')
    w(f'<clipPath id="cp-term"><path d="M0 184a26 26 0 0 1 26-26h338a26 26 0 0 1 26 26v{SCREEN_H - 184}H0z"/></clipPath>')
    for i in range(5):
        w(f'<clipPath id="cp-p{i}"><rect x="0" y="0" width="38" height="3.5" rx="1.75"/></clipPath>')

    # Official CLI symbols
    w(f'<symbol id="m-claude" viewBox="0 0 24 24"><path d="{MARK_CLAUDE}"/></symbol>')
    w(f'<symbol id="m-codex" viewBox="0 0 24 24"><path d="{MARK_CODEX}"/></symbol>')
    w(f'<symbol id="m-agy" viewBox="10.9 12.2 90 90"><path d="{MARK_AGY}"/></symbol>')
    w('<symbol id="app-sq" viewBox="0 0 64 64">'
      '<rect width="64" height="64" rx="15" fill="url(#g-icon)"/>'
      '<rect x="0.5" y="0.5" width="63" height="63" rx="14.5" fill="none" stroke="#ffffff" stroke-opacity="0.6"/>'
      '<path d="M18 17L33 31.5L18 46" fill="none" stroke="#18181B" stroke-width="7.2" stroke-linecap="round" stroke-linejoin="round"/>'
      '<rect x="36" y="40" width="15" height="7.5" rx="3.75" fill="#E67700"/></symbol>')
    # Lucide icons, as in the app
    for name, body in ICONS.items():
        w(f'<symbol id="i-{name}" viewBox="0 0 24 24">{body}</symbol>')
    w("</defs>")

    # Stage backdrop
    w('<g clip-path="url(#cp-stage)">')
    w(f'<rect width="{W}" height="{H}" fill="{STAGE}"/>')
    w(f'<rect width="{W}" height="{H}" fill="url(#g-top)"/>')
    w(f'<rect width="{W}" height="{H}" fill="url(#g-low)"/>')

    # =========================================================================
    # SCENE 1 & SCENE 2 CONTAINER (0.0 -> 12.8s, plus 24.6 -> 25.0s loop join)
    # =========================================================================
    k_s12 = kf.span((0.0, 12.55), (24.65, T), fade=0.32)
    w(f'<g {anim_style(k_s12, post=False)}>')

    # --- Header 1 (0.0 -> 7.2s, 24.65 -> 25.0s) ---
    k_h1 = kf.span((0.0, 7.05), (24.65, T), fade=0.3)
    w(f'<g {anim_style(k_h1, post=False)}>')
    w(f'<text x="{W/2}" y="44" text-anchor="middle" class="eye">'
      f'<tspan fill="{C["wait_a"]}">● </tspan>{esc(s["s1_eye"])}</text>')
    w(f'<text x="{W/2}" y="82" text-anchor="middle" class="h2">'
      f'{esc(s["s1_h1"])}<tspan fill="{MUTED}" font-weight="500">{esc(s["s1_h2"])}</tspan></text>')
    w("</g>")

    # --- Header 2 (7.25 -> 12.6s) ---
    k_h2 = kf.span((7.25, 12.55), fade=0.3)
    w(f'<g {anim_style(k_h2)}>')
    w(f'<text x="{W/2}" y="44" text-anchor="middle" class="eye">'
      f'<tspan fill="{C["wait_a"]}">● </tspan>{esc(s["s2_eye"])}</text>')
    w(f'<text x="{W/2}" y="82" text-anchor="middle" class="h2">'
      f'{esc(s["s2_h1"])}<tspan fill="{MUTED}" font-weight="500">{esc(s["s2_h2"])}</tspan></text>')
    w("</g>")

    # --- MacBook tmux Window & Relay Bridge (0.0 -> 7.15s, 24.65 -> 25.0s) ---
    k_mac_out = kf.add([
        ("0%", "opacity:1;transform:translateX(0)"),
        (pct(7.0), "opacity:1;transform:translateX(0)"),
        (pct(7.5), "opacity:0;transform:translateX(-48px)"),
        (pct(24.6), "opacity:0;transform:translateX(-24px)"),
        (pct(24.95), "opacity:1;transform:translateX(0)"),
        ("100%", "opacity:1;transform:translateX(0)"),
    ])
    w(f'<g {anim_style(k_mac_out, post=False)}>')

    # Mac Window shadow & frame (x=52, y=138, w=604, h=518)
    mx, my, mw, mh = 52, 138, 604, 518
    w(f'<rect x="{mx}" y="{my}" width="{mw}" height="{mh}" rx="15" {paint(C["term"])} filter="url(#sh-lg)"/>')
    w('<g clip-path="url(#cp-mac)">')
    w(f'<rect x="{mx}" y="{my}" width="{mw}" height="{mh}" {paint(C["term"])}/>')
    # Titlebar
    w(f'<rect x="{mx}" y="{my}" width="{mw}" height="36" fill="#111c36"/>')
    w(f'<line x1="{mx}" y1="{my+36}" x2="{mx+mw}" y2="{my+36}" stroke="#ffffff" stroke-opacity="0.08"/>')
    for idx, col in enumerate(("#ff5f57", "#febc2e", "#28c840")):
        w(f'<circle cx="{mx + 18 + idx * 18}" cy="{my + 18}" r="5.2" fill="{col}"/>')
    w(f'<text x="{mx + mw/2}" y="{my + 22.5}" text-anchor="middle" class="mono" font-size="11.5" fill="{MUTED}">'
      f'~/api — remote-agent claude — tmux</text>')

    # Terminal transcript rows
    tx = mx + 20
    w(f'<rect x="{mx+14}" y="{my+50}" width="{mw-28}" height="28" rx="6" fill="#ffffff" fill-opacity="0.065"/>')
    w(f'<text x="{tx}" y="{my+69}" class="mono" font-size="12.5" fill="#f5f5f7">'
      f'<tspan fill="#8793ad">❯ </tspan>{esc(s["mac_prompt"])}</text>')

    w(f'<circle cx="{tx+4}" cy="{my+100}" r="3.6" fill="#dfe6f3"/>')
    w(f'<text x="{tx+16}" y="{my+104}" class="mono" font-size="12.3" fill="#dfe6f3">{esc(s["mac_plan"])}</text>')

    w(f'<circle cx="{tx+4}" cy="{my+132}" r="3.6" fill="{C["green"]}"/>')
    w(f'<text x="{tx+16}" y="{my+136}" class="mono" font-size="12.3" fill="#f5f5f7">'
      f'<tspan font-weight="600">Update</tspan>(internal/handler/routes.go)</text>')
    w(f'<text x="{tx+18}" y="{my+156}" class="mono" font-size="11.8" fill="#8793ad" xml:space="preserve">'
      f'└ Updated 5 files (<tspan fill="{C["green"]}">+84</tspan> <tspan fill="{C["red"]}">−61</tspan>)</text>')

    w(f'<circle cx="{tx+4}" cy="{my+186}" r="3.6" fill="#dfe6f3"/>')
    w(f'<text x="{tx+16}" y="{my+190}" class="mono" font-size="12.3" fill="#dfe6f3">{esc(s["mac_split"])}</text>')

    # Pending permission prompt inside the desk's tmux
    k_mac_ask = kf.span((0.35, 4.6), fade=0.22)
    w(f'<g {anim_style(k_mac_ask, post=False)}>')
    w(f'<line x1="{tx}" y1="{my+212}" x2="{mx+mw-20}" y2="{my+212}" stroke="{C["wait_a"]}" stroke-opacity="0.45"/>')
    w(f'<text x="{tx}" y="{my+236}" class="mono" font-size="12.5" font-weight="600" fill="{C["wait_a"]}">Bash command</text>')
    w(f'<text x="{tx+14}" y="{my+260}" class="mono" font-size="12.8" font-weight="500" fill="#ffffff">go test ./... -count=1</text>')
    w(f'<text x="{tx+14}" y="{my+280}" class="mono" font-size="11.8" fill="#8793ad">{esc(s["mac_desc"])}</text>')
    w(f'<text x="{tx}" y="{my+310}" class="mono" font-size="12.3" fill="#dfe6f3">Do you want to proceed?</text>')
    w(f'<text x="{tx}" y="{my+331}" class="mono" font-size="12.3" font-weight="600" fill="{C["data"]}">❯ 1. Yes</text>')
    w(f'<text x="{tx}" y="{my+351}" class="mono" font-size="12.3" fill="#8793ad" xml:space="preserve">  2. No, and tell Claude what to do differently</text>')
    w("</g>")

    # The command that ran, and its output
    k_mac_ran = kf.span((4.7, 7.4), fade=0.25)
    w(f'<g {anim_style(k_mac_ran)}>')
    w(f'<circle cx="{tx+4}" cy="{my+226}" r="3.6" fill="{C["green"]}"/>')
    w(f'<text x="{tx+16}" y="{my+230}" class="mono" font-size="12.3" fill="#f5f5f7">'
      f'<tspan font-weight="600">Bash</tspan>(go test ./... -count=1)</text>')
    w(f'<text x="{tx+18}" y="{my+250}" class="mono" font-size="11.8" fill="#8793ad">'
      f'└ <tspan fill="{C["green"]}">ok</tspan>  api/internal/handler  0.42s (42 tests)</text>')
    w("</g>")

    k_mac_done = kf.span((5.4, 7.4), fade=0.25)
    w(f'<g {anim_style(k_mac_done)}>')
    w(f'<circle cx="{tx+4}" cy="{my+282}" r="3.6" fill="#dfe6f3"/>')
    w(f'<text x="{tx+16}" y="{my+286}" class="mono" font-size="12.3" fill="#f5f5f7">{esc(s["mac_done"])}</text>')
    w("</g>")

    # Green tmux status bar at bottom
    w(f'<rect x="{mx}" y="{my+mh-27}" width="{mw}" height="27" fill="#1f883d"/>')
    w(f'<text x="{mx+12}" y="{my+mh-9}" class="mono" font-size="11.5" font-weight="600" fill="#061a0b">[api] 0:claude*  1:codex  2:agy</text>')
    w(f'<text x="{mx+mw-12}" y="{my+mh-9}" text-anchor="end" class="mono" font-size="11.5" font-weight="600" fill="#061a0b">"MacBook-Pro" 09:41</text>')
    w("</g>")
    w(f'<rect x="{mx+0.5}" y="{my+0.5}" width="{mw-1}" height="{mh-1}" rx="14.5" fill="none" stroke="#ffffff" stroke-opacity="0.14"/>')

    # --- Center Zero-Knowledge Encrypted Relay Conduit (x=668..902, center=785) ---
    bx, by, bw, bh = 682, 344, 206, 78
    w(f'<rect x="{bx}" y="{by}" width="{bw}" height="{bh}" rx="16" fill="{CARD}" {paint(C["hair"], "stroke")} filter="url(#sh-sm)"/>')
    # Green lock icon + title
    lock_x = bx + (43 if lang == "zh" else 23)
    w(f'<g transform="translate({lock_x} {by+15})">'
      f'<rect x="2" y="7" width="11" height="8" rx="1.6" fill="none" stroke="{C["green"]}" stroke-width="1.8"/>'
      f'<path d="M4.5 7V4.8a3 3 0 0 1 6 0V7" fill="none" stroke="{C["green"]}" stroke-width="1.8" stroke-linecap="round"/></g>')
    w(f'<text x="{bx + bw/2 + 8}" y="{by + 27}" text-anchor="middle" font-size="12.5" font-weight="600" fill="#f5f5f7">{esc(s["relay_t"])}</text>')
    w(f'<text x="{bx + bw/2}" y="{by + 46}" text-anchor="middle" font-size="10.8" fill="{MUTED}">{esc(s["relay_s"])}</text>')
    w(f'<text x="{bx + bw/2}" y="{by + 64}" text-anchor="middle" class="mono" font-size="10.2" fill="{FAINT}">e15d 9a07 · 3fc8 b62e</text>')

    # Encrypted rail line (x=668..902)
    w('<rect x="668" y="438" width="234" height="2" rx="1" fill="url(#g-rail)"/>')
    # Request pulse Mac -> Phone (0.45 -> 1.35s)
    k_preq = kf.add([
        ("0%", "opacity:0;transform:translateX(0)"),
        (pct(0.45), "opacity:0;transform:translateX(0)"),
        (pct(0.6), "opacity:1;transform:translateX(35px)"),
        (pct(1.2), "opacity:1;transform:translateX(195px)"),
        (pct(1.38), "opacity:0;transform:translateX(230px)"),
        ("100%", "opacity:0;transform:translateX(230px)"),
    ])
    w(f'<g transform="translate(670 439)"><circle r="5" fill="{C["wait_a"]}" filter="url(#glow-o)" {anim_style(k_preq)}/></g>')

    # The answer travels back, phone -> desk (3.9 -> 4.65)
    k_pack = kf.add([
        ("0%", "opacity:0;transform:translateX(230px)"),
        (pct(3.9), "opacity:0;transform:translateX(230px)"),
        (pct(4.05), "opacity:1;transform:translateX(190px)"),
        (pct(4.5), "opacity:1;transform:translateX(35px)"),
        (pct(4.67), "opacity:0;transform:translateX(0)"),
        ("100%", "opacity:0;transform:translateX(0)"),
    ])
    w(f'<g transform="translate(670 439)"><circle r="5" {paint(C["green"])} filter="url(#glow-o)" {anim_style(k_pack)}/></g>')
    w("</g>")  # end Mac + Relay group

    # --- Scene 2 Left Editorial Callout (7.35 -> 12.55s) ---
    k_c3 = kf.span((7.35, 12.55), fade=0.35, dy=14)
    w(f'<g {anim_style(k_c3)}>')
    cx0 = 132
    w(f'<rect x="{cx0}" y="222" width="146" height="30" rx="15" fill="#ffffff" fill-opacity="0.06" stroke="#ffffff" stroke-opacity="0.13"/>')
    w(f'<circle cx="{cx0+16}" cy="237" r="4" fill="{C["green"]}"/>')
    w(f'<text x="{cx0+28}" y="241.5" font-size="12" font-weight="600" fill="#eaf0fb">{esc(s["c3_pill"])}</text>')

    w(f'<text x="{cx0}" y="294" font-size="34" font-weight="700" letter-spacing="-0.025em" fill="#f5f5f7">{esc(s["c3_h1"])}</text>')
    w(f'<text x="{cx0}" y="334" font-size="34" font-weight="700" letter-spacing="-0.025em" fill="#f5f5f7">{esc(s["c3_h2"])}</text>')

    w(f'<text x="{cx0}" y="378" font-size="16" fill="{MUTED}">{esc(s["c3_p1"])}</text>')
    w(f'<text x="{cx0}" y="402" font-size="16" fill="{MUTED}">{esc(s["c3_p2"])}</text>')

    for idx, btxt in enumerate((s["c3_b1"], s["c3_b2"])):
        by0 = 446 + idx * 36
        w(f'<circle cx="{cx0+12}" cy="{by0-4}" r="11" fill="#ffffff" fill-opacity="0.09"/>')
        w(f'<path d="m{cx0+7.5} {by0-4} 3 3 6-6.5" fill="none" stroke="#f5f5f7" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/>')
        w(f'<text x="{cx0+32}" y="{by0+1}" font-size="14.5" fill="#e2eaf8">{esc(btxt)}</text>')
    w("</g>")

    # --- The phone (x=914 in scene 1, glides 164 to the left in scene 2) ---
    k_ip_glide = kf.add([
        ("0%", "transform:translateX(0)"),
        (pct(7.0), "transform:translateX(0)"),
        (pct(7.65), "transform:translateX(-164px)"),
        (pct(12.6), "transform:translateX(-164px)"),
        (pct(24.55), "transform:translateX(0)"),
        ("100%", "transform:translateX(0)"),
    ])
    w(f'<g {anim_style(k_ip_glide, post=False)}>')
    px, py, pw, ph = 914, 114, 314, 590
    w(f'<g transform="translate({px} {py})">')
    w(f'<rect width="{pw}" height="{ph}" rx="45" fill="url(#g-ti)" filter="url(#sh-lg)"/>')
    w(f'<rect x="0.5" y="0.5" width="{pw-1}" height="{ph-1}" rx="44.5" fill="none" stroke="#ffffff" stroke-opacity="0.26"/>')
    w('<g clip-path="url(#cp-ip)">')
    w(f'<g transform="translate(9 9) scale({296 / SCREEN_W:.5f})">')
    ink, ink2 = paint(C["ink"]), paint(C["ink2"])

    w(f'<rect width="{SCREEN_W}" height="{SCREEN_H}" fill="{C["wall_read"]["stops"][-1][1]}"/>')

    # ================== THE HOME PAGE (until the tile is tapped) ==================
    k_home = kf.add([
        ("0%", "opacity:1;transform:translateX(0)"),
        (pct(2.55), "opacity:1;transform:translateX(0)"),
        (pct(3.0), "opacity:0.4;transform:translateX(-110px)"),
        (pct(12.7), "opacity:0;transform:translateX(-110px)"),
        (pct(24.5), "opacity:1;transform:translateX(0)"),
        ("100%", "opacity:1;transform:translateX(0)"),
    ])
    w(f'<g {anim_style(k_home, post=False)}>')
    w(wall("w-home", 0, 0, SCREEN_W, SCREEN_H))
    w(f'<text x="24" y="95" font-size="33" font-weight="700" letter-spacing="-0.01em" {ink}>{esc(s["home"])}</text>')
    w(icon("down", 172 if lang == "zh" else 210, 85, 19, C["ink"], 2.2))
    w(round_button(352, 83, "gear"))
    k_run = kf.span((0.0, 1.4), (24.5, T), fade=0.25)
    k_ask = kf.span((1.4, 24.4), fade=0.25)
    w(f'<text x="24" y="121" font-size="16" {ink2} {anim_style(k_run)}>{esc(s["home_run"])}</text>')
    w(f'<text x="24" y="121" font-size="16" {ink2} {anim_style(k_ask, post=False)}>{esc(s["home_wait"])}</text>')

    # The first tile: running until the request arrives, then it waits, then it is tapped
    k_tap_tile = kf.add([
        ("0%", "transform:scale(1)"),
        (pct(2.25), "transform:scale(1)"),
        (pct(2.4), "transform:scale(0.95)"),
        (pct(2.6), "transform:scale(1)"),
        ("100%", "transform:scale(1)"),
    ])
    names = s["tiles"]
    w(f'<g transform="translate(103 200)"><g {anim_style(k_tap_tile, post=False)}>')
    w(f'<g {anim_style(k_ask, post=False)}>{tile("wait", -87, -53, 174, 106, "claude", s["ask"], names[0])}</g>')
    w(f'<g {anim_style(k_run)}>{tile("on", -87, -53, 174, 106, "claude", "go vet ./...", names[0])}</g>')
    w("</g></g>")
    w(tile("on", 200, 147, 174, 106, "codex", "go test ./auth/…", names[1]))
    w(tile("on", 16, 263, 174, 106, "codex", "README.md", names[2]))
    for (x, y, mark), name in zip(((200, 263, "claude"), (16, 379, "agy"), (200, 379, "codex")), names[3:]):
        w(tile("quiet", x, y, 174, 106, mark, s["idle"], name))
    w(f'<text x="24" y="520" font-size="14" font-weight="600" {ink2}>{esc(s["today"])}</text>')
    for i, (name, at) in enumerate(s["ended"]):
        w(f'<text x="24" y="{559 + i * 45}" font-size="16" {ink}>{esc(name)}</text>')
        w(f'<text x="366" y="{558 + i * 45}" text-anchor="end" font-size="14" {ink2}>{at}</text>')

    # The two tabs and the button beside them
    by = SCREEN_H - 82
    bar = f'{paint(C["dock"])} stroke="#ffffff" stroke-opacity="0.12" stroke-width="0.8" filter="url(#sh-tile)"'
    w(f'<rect x="16" y="{by}" width="163" height="58" rx="29" {bar}/>')
    w(f'<rect x="21" y="{by + 5}" width="77" height="48" rx="24" {paint(C["sel"])}/>')
    for cx, name, label in ((59.5, "chat", s["tab_s"]), (136, "clock", s["tab_t"])):
        w(icon(name, cx, by + 23, 21, C["ink"]))
        w(f'<text x="{cx}" y="{by + 47}" text-anchor="middle" font-size="11" font-weight="600" {ink}>{esc(label)}</text>')
    nw_pill = 123 if lang == "zh" else 138
    w(f'<rect x="{374 - nw_pill}" y="{by}" width="{nw_pill}" height="58" rx="29" {bar}/>')
    w(icon("pen", 374 - nw_pill + 31, by + 29, 20, C["ink"]))
    w(f'<text x="{374 - nw_pill + 49}" y="{by + 35}" font-size="17" font-weight="600" {ink}>{esc(s["new"])}</text>')
    w("</g>")

    # ================== THE SESSION: chat, then its terminal ==================
    k_chat = kf.add([
        ("0%", "opacity:1;transform:translateX(396px)"),
        (pct(2.55), "opacity:1;transform:translateX(396px)"),
        (pct(3.0), "opacity:1;transform:translateX(0)"),
        (pct(12.7), "opacity:1;transform:translateX(0)"),
        (pct(12.75), "opacity:0;transform:translateX(396px)"),
        ("100%", "opacity:0;transform:translateX(396px)"),
    ])
    w(f'<g {anim_style(k_chat)}>')
    w(wall("w-read", 0, 0, SCREEN_W, SCREEN_H))

    k_body = kf.span((0.0, 8.15), (24.0, T), fade=0.25)
    w(f'<g {anim_style(k_body, post=False)}>')
    # What the user asked for, typed at the desk
    me_w = 246 if lang == "zh" else 250
    w(f'<rect x="{374 - me_w}" y="164" width="{me_w}" height="68" rx="22" {paint(C["soft"])}/>')
    w(f'<text x="{390 - me_w}" y="192" font-size="16" {ink}>{esc(s["me_l1"])}</text>')
    w(f'<text x="{390 - me_w}" y="215" font-size="16" {ink}>{esc(s["me_l2"])}</text>')
    w(f'<text x="370" y="251" text-anchor="end" font-size="13" {ink2}>{esc(s["me_src"])}</text>')
    w(icon("check", 28, 283, 16, C["ink2"], 2))
    w(f'<text x="44" y="288" font-size="14" {ink2} xml:space="preserve">{esc(s["edited"])}</text>')
    y = 324
    for line in s["ai"]:
        w(f'<text x="20" y="{y}" font-size="16" {ink}>{esc(line)}</text>')
        y += 25

    # The command that was allowed, and the reply after it
    k_c_app = kf.span((4.7, 12.6), fade=0.25)
    w(f'<g {anim_style(k_c_app)}>')
    y += 16
    w(icon("check", 28, y - 5, 16, C["ink2"], 2))
    w(f'<text x="44" y="{y}" class="mono" font-size="13.5" {ink}>go test ./... -count=1</text>')
    w(f'<text x="370" y="{y}" text-anchor="end" font-size="13.5" {ink2}>{esc(s["allowed"])}</text>')
    w("</g>")
    k_c_done = kf.span((5.4, 12.6), fade=0.25)
    w(f'<g {anim_style(k_c_done)}>')
    for i, line in enumerate(s["done"]):
        w(f'<text x="20" y="{y + 36 + i * 25}" font-size="16" {ink}>{esc(line)}</text>')
    w("</g>")

    # The card that waits for an answer (corner 26, padding 14, well 14, buttons round)
    k_dock = kf.add([
        ("0%", "opacity:1;transform:translateY(0)"),
        (pct(3.85), "opacity:1;transform:translateY(0)"),
        (pct(4.2), "opacity:0;transform:translateY(24px)"),
        (pct(24.0), "opacity:0;transform:translateY(24px)"),
        (pct(24.2), "opacity:1;transform:translateY(0)"),
        ("100%", "opacity:1;transform:translateY(0)"),
    ])
    w(f'<g {anim_style(k_dock, post=False)}>')
    dy = 452
    w(f'<rect x="12" y="{dy}" width="366" height="214" rx="26" {paint(C["dock"])} stroke="#ffffff" stroke-opacity="0.14" stroke-width="0.8" filter="url(#sh-tile)"/>')
    w(f'<circle cx="41" cy="{dy + 28}" r="13" fill="url(#g-wait)"/>')
    w(f'<use href="#m-claude" x="33.5" y="{dy + 20.5}" width="15" height="15" fill="#ffffff"/>')
    w(f'<text x="64" y="{dy + 33.5}" font-size="16" font-weight="600" {ink}>{esc(s["dock_k"])}</text>')
    w(f'<text x="{318 if lang == "zh" else 292}" y="{dy + 33}" text-anchor="end" font-size="13" {ink2}>{esc(s["dock_left"])}</text>')
    w(f'<text x="362" y="{dy + 33}" text-anchor="end" font-size="14" font-weight="500" {paint(C["link"])}>{esc(s["dock_col"])}</text>')
    w(f'<rect x="26" y="{dy + 54}" width="338" height="48" rx="14" {paint(C["code"])}/>')
    w(f'<text x="40" y="{dy + 83}" class="mono" font-size="14" {ink}>go test ./... -count=1</text>')
    w(f'<text x="28" y="{dy + 129}" font-size="15" {ink2}>{esc(s["dock_desc"])}</text>')
    w(f'<rect x="26" y="{dy + 150}" width="164" height="50" rx="25" {paint(C["soft"])}/>')
    w(f'<text x="108" y="{dy + 181}" text-anchor="middle" font-size="17" font-weight="600" {ink}>{esc(s["deny"])}</text>')
    k_btn_press = kf.add([
        ("0%", "transform:scale(1)"),
        (pct(3.55), "transform:scale(1)"),
        (pct(3.7), "transform:scale(0.95)"),
        (pct(3.88), "transform:scale(1)"),
        ("100%", "transform:scale(1)"),
    ])
    w(f'<g transform="translate(282 {dy + 175})"><g {anim_style(k_btn_press, post=False)}>')
    w(f'<rect x="-82" y="-25" width="164" height="50" rx="25" {paint(C["pri"])}/>')
    w(f'<text x="0" y="6" text-anchor="middle" font-size="17" font-weight="600" {paint(C["pri_ink"])}>{esc(s["allow"])}</text>')
    w("</g></g>")
    w("</g>")

    # The composer
    cy = SCREEN_H - 50
    w(f'<rect x="12" y="{cy - 27}" width="366" height="54" rx="27" {paint(C["glass"])} stroke="#ffffff" stroke-opacity="0.12" stroke-width="0.8"/>')
    w(icon("plus", 40, cy, 20, C["ink"]))
    k_wait_msg = kf.span((0.0, 3.85), (24.0, T), fade=0.2)
    k_msg = kf.span((3.95, 12.6), fade=0.2)
    w(f'<text x="70" y="{cy + 6}" font-size="17" {ink2} {anim_style(k_wait_msg, post=False)}>{esc(s["msg_wait"])}</text>')
    w(f'<text x="70" y="{cy + 6}" font-size="17" {ink2} {anim_style(k_msg)}>{esc(s["msg"])}</text>')
    w(f'<circle cx="351" cy="{cy}" r="20" {paint(C["soft"])}/>')
    k_stop = kf.span((0.0, 5.4), (24.0, T), fade=0.2)
    k_send = kf.span((5.45, 12.6), fade=0.2)
    w(f'<rect x="345.5" y="{cy - 5.5}" width="11" height="11" rx="2.4" {ink} {anim_style(k_stop, post=False)}/>')
    w(f'<g {anim_style(k_send)}>{icon("send", 351, cy, 19, C["ink2"])}</g>')
    w("</g>")  # end chat body

    # The live tmux screen, coming up under the same head
    k_term_on = kf.add([
        ("0%", "opacity:0;transform:translateY(36px)"),
        (pct(8.15), "opacity:0;transform:translateY(36px)"),
        (pct(8.5), "opacity:1;transform:translateY(0)"),
        (pct(12.6), "opacity:1;transform:translateY(0)"),
        (pct(12.7), "opacity:0;transform:translateY(0)"),
        ("100%", "opacity:0;transform:translateY(0)"),
    ])
    w(f'<g {anim_style(k_term_on)}><g clip-path="url(#cp-term)">')
    w(f'<rect x="0" y="158" width="{SCREEN_W}" height="{SCREEN_H - 158}" {paint(C["term"])}/>')
    w(f'<text x="16" y="182" font-size="13" {ink2}>{esc(s["fit"])}</text>')
    w(f'<text x="374" y="182" text-anchor="end" font-size="13" font-weight="500" {paint(C["link"])}>{esc(s["restore"])}</text>')
    w(f'<rect x="0" y="194" width="{SCREEN_W}" height="0.8" {paint(C["hair"])}/>')
    red, green, grey = paint(C["red"]), paint(C["green"]), 'fill="#8793ad"'
    lines = (
        (0, f'<tspan {grey}>• Edited</tspan> internal/handler/routes.go'),
        (1, f'<tspan {red}>  - mux.HandleFunc("/v1/users", fn)</tspan>'),
        (2, f'<tspan {green}>  + handler.RegisterUsers(mux, svc)</tspan>'),
        (3, f'<tspan {green}>  + handler.RegisterAuth(mux, auth)</tspan>'),
        (5, f'<tspan {grey}>• Bash</tspan>(go test ./... -count=1)'),
        (6, f'  <tspan {green}>ok</tspan>  api/internal/handler  <tspan {grey}>0.42s</tspan>'),
        (8, esc(s["tty_done"])),
    )
    for row, line in lines:
        w(f'<text x="16" y="{222 + row * 21}" class="mono" font-size="13" fill="#e6ebf5" xml:space="preserve">{line}</text>')
    prompt_y = 222 + 10 * 21
    w(f'<text x="16" y="{prompt_y}" class="mono" font-size="13" {paint(C["data"])}>❯</text>')
    k_typed = kf.span((9.3, 12.6), fade=0.35)
    w(f'<g {anim_style(k_typed)}><text x="34" y="{prompt_y}" class="mono" font-size="13" {ink}>{esc(s["tty_cmd"])}</text></g>')
    k_cur0 = kf.span((8.2, 9.3), fade=0.1)
    w(f'<rect x="34" y="{prompt_y - 12}" width="8" height="16" {paint(C["data"])} {anim_style(k_cur0)}/>')
    # The keys a phone's keyboard lacks
    ky = SCREEN_H - 118
    w(f'<rect x="12" y="{ky}" width="366" height="96" rx="26" {paint(C["dock"])} stroke="#ffffff" stroke-opacity="0.12" stroke-width="0.8"/>')
    for i, key in enumerate(("Esc", "←", "↑", "↓", "→", "↵")):
        w(f'<text x="{45 + i * 60}" y="{ky + 32}" text-anchor="middle" font-size="{14 if i == 0 else 17}" font-weight="600" {ink}>{key}</text>')
    w(f'<text x="91" y="{ky + 75}" text-anchor="middle" font-size="14" font-weight="600" {ink}>Tab</text>')
    w(f'<text x="242" y="{ky + 75}" text-anchor="middle" font-size="14" font-weight="600" {ink}>Ctrl+C</text>')
    w(f'<rect x="320" y="{ky + 50}" width="52" height="40" rx="20" {paint(C["sel"])}/>')
    w(icon("keyboard", 346, ky + 70, 20, C["ink"]))
    w("</g></g>")  # end terminal

    # The head both views share
    w(round_button(38, 83, "back"))
    w(round_button(352, 83, "more"))
    w(f'<text x="195" y="80" text-anchor="middle" font-size="17" font-weight="600" {ink}>{esc(s["ip_title"])}</text>')
    states = (("st_wait", kf.span((0.0, 3.85), (24.0, T), fade=0.15), False),
              ("st_run", kf.span((3.95, 5.35), fade=0.15), True),
              ("st_idle", kf.span((5.45, 12.6), fade=0.15), True))
    for key, k_state, later in states:
        w(f'<text x="195" y="100" text-anchor="middle" font-size="13" {ink2} {anim_style(k_state, post=later)}>{esc(s[key])}</text>')
    w(f'<rect x="106" y="112" width="178" height="36" rx="18" {paint(C["soft"])}/>')
    k_thumb = kf.add([
        ("0%", "transform:translateX(0)"),
        (pct(8.05), "transform:translateX(0)"),
        (pct(8.35), "transform:translateX(87px)"),
        (pct(12.7), "transform:translateX(87px)"),
        (pct(24.0), "transform:translateX(0)"),
        ("100%", "transform:translateX(0)"),
    ])
    w(f'<rect x="108.5" y="114.5" width="86" height="31" rx="15.5" {paint(C["seg_on"])} {anim_style(k_thumb, post=False)}/>')
    w(f'<text x="151.5" y="135" text-anchor="middle" font-size="14" font-weight="600" {ink}>{esc(s["seg_chat"])}</text>')
    w(f'<text x="238.5" y="135" text-anchor="middle" font-size="14" font-weight="600" {ink}>{esc(s["seg_term"])}</text>')
    w("</g>")  # end session

    # Status bar, above whichever page is up
    w(f'<text x="50" y="35" text-anchor="middle" font-size="16" font-weight="600" {ink}>9:41</text>')
    w(f'<text x="325" y="34.5" text-anchor="end" font-size="13" font-weight="600" {ink}>5G</text>')
    w('<rect x="333" y="23.5" width="25" height="12.5" rx="4" fill="none" stroke="#ffffff" stroke-opacity="0.5"/>')
    w('<rect x="335" y="25.5" width="18" height="8.5" rx="2.4" fill="#ffffff"/>')
    w('<path d="M359.7 27.6v4.4" stroke="#ffffff" stroke-opacity="0.5" stroke-width="1.6" stroke-linecap="round"/>')
    w('<rect x="128" y="744" width="134" height="4.5" rx="2.25" fill="#ffffff" fill-opacity="0.5"/>')

    # Where the finger lands: the tile, Allow, Terminal
    for tx_c, ty_c, t_tap in ((103, 200, 2.3), (282, 627, 3.6), (238.5, 130, 7.98)):
        k_tap = kf.add([
            ("0%", "opacity:0;transform:scale(0.5)"),
            (pct(t_tap), "opacity:0;transform:scale(0.5)"),
            (pct(t_tap + 0.08), "opacity:0.9;transform:scale(0.75)"),
            (pct(t_tap + 0.48), "opacity:0;transform:scale(1.4)"),
            ("100%", "opacity:0;transform:scale(1.4)"),
        ])
        w(f'<g transform="translate({tx_c} {ty_c})">'
          f'<circle r="26" {paint(C["data"])} fill-opacity="0.42" stroke="#ffffff" stroke-opacity="0.9" stroke-width="2" {anim_style(k_tap)}/></g>')
    w("</g>")  # end the screen's own scale

    w('<rect x="114" y="16" width="86" height="23" rx="11.5" fill="#000000"/>')
    w("</g>")  # end clipped screen
    w("</g></g>")  # end phone and glide

    w("</g>")  # end Scene 1 & 2 container

    # =========================================================================
    # SCENE 3: NOTIFICATIONS, FILES, SCHEDULES (12.65 -> 17.85s)
    # =========================================================================
    k_s3 = kf.span((12.65, 17.75), fade=0.35)
    w(f'<g {anim_style(k_s3)}>')
    w(f'<text x="{W/2}" y="44" text-anchor="middle" class="eye"><tspan fill="{C["wait_a"]}">● </tspan>{esc(s["s3_eye"])}</text>')
    w(f'<text x="{W/2}" y="82" text-anchor="middle" class="h2">'
      f'{esc(s["s3_h1"])}<tspan fill="{MUTED}" font-weight="500">{esc(s["s3_h2"])}</tspan></text>')

    cw, ch, cy_b = 374, 514, 134
    ink, ink2 = paint(C["ink"]), paint(C["ink2"])

    def card(i: int, tag: str, head: str, p1: str, p2: str, wall_name: str) -> None:
        """A card of this scene, left open inside the piece of app it holds."""
        x = (52, 453, 854)[i]
        w(f'<g {anim_style(kf.span((12.70 + 0.12 * i, 17.75), fade=0.38, dy=18))}>')
        w(f'<rect x="{x}" y="{cy_b}" width="{cw}" height="{ch}" rx="44" fill="{CARD}" {paint(C["hair"], "stroke")} filter="url(#sh-sm)"/>')
        w(f'<text x="{x + 28}" y="{cy_b + 38}" font-size="11" font-weight="600" letter-spacing="0.06em" fill="{MUTED}">{esc(tag)}</text>')
        w(f'<text x="{x + 28}" y="{cy_b + 66}" font-size="20.5" font-weight="700" letter-spacing="-0.015em" fill="#ffffff">{esc(head)}</text>')
        w(f'<text x="{x + 28}" y="{cy_b + 91}" font-size="12.8" fill="{MUTED}">{esc(p1)}</text>')
        w(f'<text x="{x + 28}" y="{cy_b + 110}" font-size="12.8" fill="{MUTED}">{esc(p2)}</text>')
        w(wall(wall_name, x + 14, cy_b + 128, cw - 28, 372, 30))
        # the app's own points again: 390 across the well
        w(f'<g transform="translate({x + 14} {cy_b + 128}) scale({(cw - 28) / SCREEN_W:.5f})">')

    # --- Notifications, on a lock screen ---
    card(0, s["b1_tag"], s["b1_h"], s["b1_p1"], s["b1_p2"], "w-home")

    def note(y: float, h: float, where: str, at: str, title: str, line: str = "") -> None:
        w(f'<rect x="14" y="{y}" width="362" height="{h}" rx="24" fill="#071a44" fill-opacity="0.62" stroke="#ffffff" stroke-opacity="0.12" stroke-width="0.8"/>')
        w(f'<use href="#app-sq" x="28" y="{y + 13}" width="20" height="20"/>')
        w(f'<text x="56" y="{y + 28}" font-size="13" {ink2}>remote-agent · {where}</text>')
        w(f'<text x="361" y="{y + 28}" text-anchor="end" font-size="13" {ink2}>{esc(at)}</text>')
        w(f'<text x="28" y="{y + 55}" font-size="15" font-weight="600" {ink}>{esc(title)}</text>')
        if line:
            w(f'<text x="28" y="{y + 76}" font-size="13.5" {ink2}>{esc(line)}</text>')

    w(f'<text x="195" y="32" text-anchor="middle" font-size="14.5" font-weight="500" {ink2}>{esc(s["b1_date"])}</text>')
    w(f'<text x="195" y="92" text-anchor="middle" font-size="66" font-weight="600" letter-spacing="-0.02em" {ink}>9:41</text>')
    w('<g opacity="0.8">')
    note(114, 91, "iMac", s["b1_ago"], s["b1_n1_t"], s["b1_n1_s"])
    w("</g>")
    ny = 215
    note(ny, 190, "MacBook", s["b1_now"], s["b1_n2_t"])
    w(f'<rect x="28" y="{ny + 70}" width="334" height="44" rx="13" {paint(C["code"])}/>')
    w(f'<text x="41" y="{ny + 97}" class="mono" font-size="14" {ink}>go test ./... -count=1</text>')
    w(f'<rect x="28" y="{ny + 128}" width="162" height="48" rx="24" {paint(C["soft"])}/>')
    w(f'<text x="109" y="{ny + 158}" text-anchor="middle" font-size="16" font-weight="600" {ink}>{esc(s["b1_open"])}</text>')
    w(f'<rect x="200" y="{ny + 128}" width="162" height="48" rx="24" {paint(C["pri"])}/>')
    w(f'<text x="281" y="{ny + 158}" text-anchor="middle" font-size="16" font-weight="600" {paint(C["pri_ink"])}>{esc(s["allow"])}</text>')
    w("</g></g>")

    # --- A screenshot out, a report and a recording back ---
    card(1, s["b2_tag"], s["b2_h"], s["b2_p1"], s["b2_p2"], "w-read")
    # the screenshot: a page whose price runs out of its card
    w('<g transform="translate(246 20)">'
      '<rect width="128" height="96" rx="16" fill="#eef4fd"/>'
      '<rect x="12" y="13" width="46" height="7" rx="3.5" fill="#8fa3c4"/>'
      '<rect x="12" y="30" width="86" height="52" rx="8" fill="#ffffff" stroke="#c9d6ea"/>'
      '<rect x="20" y="39" width="40" height="6" rx="3" fill="#b4c3da"/>'
      '<rect x="20" y="51" width="98" height="13" rx="4" fill="#1369cb"/>'
      f'<rect x="95" y="46" width="28" height="23" rx="5" fill="none" stroke="{C["wait_b"]}" stroke-width="2.4"/></g>')
    me2_w = 200 if lang == "zh" else 236
    w(f'<rect x="{374 - me2_w}" y="126" width="{me2_w}" height="42" rx="21" {paint(C["soft"])}/>')
    w(f'<text x="{374 - me2_w / 2:g}" y="153" text-anchor="middle" font-size="15.5" {ink}>{esc(s["b2_me"])}</text>')
    w(f'<text x="20" y="218" font-size="16" {ink}>{esc(s["b2_ai"])}</text>')
    for i, (name, fname, fsub) in enumerate((("file", "api-benchmark.pdf", s["b2_f1_s"]), ("video", "checkout-flow.mp4", s["b2_f2_s"]))):
        fy = 242 + i * 80
        w(f'<rect x="16" y="{fy}" width="300" height="68" rx="22" {paint(C["soft"])}/>')
        w(f'<rect x="27" y="{fy + 11}" width="46" height="46" rx="13" {paint(C["soft"])}/>')
        w(icon(name, 50, fy + 34, 22, C["ink"]))
        w(f'<text x="86" y="{fy + 30}" font-size="16" font-weight="600" {ink}>{fname}</text>')
        w(f'<text x="86" y="{fy + 51}" font-size="13.5" {ink2}>{esc(fsub)}</text>')
        w(f'<circle cx="286" cy="{fy + 34}" r="16" {paint(C["soft"])}/>')
        w(icon("save", 286, fy + 34, 17, C["link"], 2.1))
    w("</g></g>")

    # --- Schedules: a result, a run under way, and what comes next ---
    card(2, s["b3_tag"], s["b3_h"], s["b3_p1"], s["b3_p2"], "w-home")
    w(tile("quiet", 14, 14, 362, 126, "claude", s["b3_new"], (s["b3_t"],), "08:02", (s["b3_b1"], s["b3_b2"]), dot=True, repeat=True))
    w(tile("on", 14, 150, 362, 110, "codex", "gh pr view 482", (s["b3_r2_l"],), s["b3_r2_r"], repeat=True))
    for i, (mark, (at, l1, l2)) in enumerate(zip(("agy", "claude"), s["b3_next"])):
        w(tile("quiet", 14 + i * 186, 270, 176, 135, mark, at, (l1, l2)))
    w("</g></g>")
    w("</g>")  # end Scene 3

    # =========================================================================
    # SCENE 4: ZERO-KNOWLEDGE ARCHITECTURE & 1-LINE INSTALL (17.95 -> 21.7s)
    # =========================================================================
    k_s4 = kf.span((17.95, 21.7), fade=0.35, dy=14)
    w(f'<g {anim_style(k_s4)}>')
    w(f'<use href="#app-sq" x="{W/2 - 26}" y="116" width="52" height="52" filter="url(#sh-icon)"/>')

    # 3 Architecture nodes centered around x=640
    nw, nh, ny_a = 266, 68, 202
    nxs = [176, 507, 838]
    nodes = [
        (nxs[0], False, s["a5_n1_t"], s["a5_n1_s"]),
        (nxs[1], True, s["a5_n2_t"], s["a5_n2_s"]),
        (nxs[2], False, s["a5_n3_t"], s["a5_n3_s"]),
    ]
    for nx, is_mid, nt, ns in nodes:
        bg_op = "0.08" if is_mid else "0.05"
        bd_op = "0.22" if is_mid else "0.12"
        w(f'<rect x="{nx}" y="{ny_a}" width="{nw}" height="{nh}" rx="20" fill="{C["link"]}" fill-opacity="{bg_op}" stroke="{C["link"]}" stroke-opacity="{bd_op}"/>')
        tx_n = nx + 20
        if is_mid:
            w(f'<g transform="translate({tx_n} {ny_a+15})">'
              f'<rect x="1.5" y="6.5" width="11" height="8" rx="1.6" fill="none" stroke="{C["green"]}" stroke-width="1.8"/>'
              f'<path d="M4 6.5V4.5a3 3 0 0 1 6 0v2" fill="none" stroke="{C["green"]}" stroke-width="1.8" stroke-linecap="round"/></g>')
            w(f'<text x="{tx_n+19}" y="{ny_a+28}" font-size="14.5" font-weight="600" fill="#f5f5f7">{esc(nt)}</text>')
        else:
            w(f'<text x="{tx_n}" y="{ny_a+28}" font-size="14.5" font-weight="600" fill="#f5f5f7">{esc(nt)}</text>')
        w(f'<text x="{tx_n}" y="{ny_a+49}" font-size="11.5" fill="{MUTED}">{esc(ns)}</text>')

    for ax in (454, 785):
        w(f'<text x="{ax+19}" y="{ny_a+39}" text-anchor="middle" class="mono" font-size="14" fill="{FAINT}">──▶</text>')

    w(f'<text x="{W/2}" y="352" text-anchor="middle" font-size="44" font-weight="700" letter-spacing="-0.03em" fill="#f5f5f7">{esc(s["a5_h"])}</text>')
    w(f'<text x="{W/2}" y="392" text-anchor="middle" font-size="18" fill="{MUTED}">{esc(s["a5_sub"])}</text>')

    # Command pill
    pw_cmd = 824
    w(f'<rect x="{(W-pw_cmd)/2}" y="434" width="{pw_cmd}" height="54" rx="18" fill="{CARD}" stroke="#ffffff" stroke-opacity="0.16" filter="url(#sh-sm)"/>')
    w(f'<text x="{W/2}" y="466.5" text-anchor="middle" class="mono" font-size="14.2" fill="#f5f5f7">'
      f'<tspan fill="{C["wait_a"]}">$ </tspan>curl -fsSL https://raw.githubusercontent.com/Lewin671/remote-agent/main/install.sh | sh</text>')

    w(f'<text x="{W/2}" y="532" text-anchor="middle" font-size="12.8" fill="{FAINT}">{esc(s["a5_foot"])}</text>')
    w("</g>")

    # =========================================================================
    # SCENE 5: BRAND KEYNOTE LOCKUP (21.95 -> 24.4s, then loops into 0.0s)
    # =========================================================================
    k_s5 = kf.span((21.95, 24.4), fade=0.35, dy=14)
    w(f'<g {anim_style(k_s5)}>')
    w(f'<use href="#app-sq" x="{W/2 - 44}" y="156" width="88" height="88" filter="url(#sh-icon)"/>')
    w(f'<text x="{W/2}" y="280" text-anchor="middle" font-size="16" font-weight="600" fill="{MUTED}">remote-agent</text>')
    w(f'<text x="{W/2}" y="346" text-anchor="middle" font-size="54" font-weight="700" letter-spacing="-0.032em" fill="#f5f5f7">{esc(s["a0_h"])}</text>')
    w(f'<text x="{W/2}" y="392" text-anchor="middle" font-size="19" fill="{MUTED}">{esc(s["a0_sub"])}</text>')

    # 3 Official CLI monochrome mark pills centered at x=640 (total width = 174+14+134+14+172 = 508 -> x0 = 386)
    pills = [
        (386, 174, "#m-claude", "Claude Code"),
        (574, 134, "#m-codex", "Codex"),
        (722, 172, "#m-agy", "Antigravity"),
    ]
    for px_p, pw_p, sym, lbl in pills:
        w(f'<rect x="{px_p}" y="438" width="{pw_p}" height="42" rx="21" {paint(C["soft"])} stroke="#ffffff" stroke-opacity="0.12"/>')
        w(f'<use href="{sym}" x="{px_p+20}" y="450" width="17" height="17" fill="#f5f5f7"/>')
        w(f'<text x="{px_p+46}" y="464" font-size="14.5" font-weight="500" fill="#eaf0fb">{lbl}</text>')
    w("</g>")

    # =========================================================================
    # BOTTOM 5-CHAPTER PROGRESS RAIL
    # =========================================================================
    seg_windows = [(0.0, 7.25), (7.25, 12.65), (12.65, 17.75), (17.75, 21.75), (21.75, 25.0)]
    rail_x0 = W / 2 - (5 * 38 + 4 * 7) / 2
    for i, (c0, c1) in enumerate(seg_windows):
        sx = rail_x0 + i * 45
        w(f'<g transform="translate({sx:g} {H - 20})">')
        w('<rect width="38" height="3.5" rx="1.75" fill="#ffffff" fill-opacity="0.14"/>')
        stops = [("0%", "transform:translateX(-38px)" if c0 > 0 else "transform:translateX(-38px)")]
        if c0 > 0:
            stops.append((pct(c0), "transform:translateX(-38px)"))
        stops.append((pct(c1), "transform:translateX(0)"))
        stops.append((pct(24.98), "transform:translateX(0)"))
        stops.append(("100%", "transform:translateX(-38px)"))
        kp = kf.add(stops)
        w(f'<g clip-path="url(#cp-p{i})"><rect width="38" height="3.5" rx="1.75" fill="#ffffff" fill-opacity="0.76" {anim_style(kp, post=False)}/></g>')
        w("</g>")

    # Outer specular titanium rim
    w(f'<rect x="0.75" y="0.75" width="{W-1.5}" height="{H-1.5}" rx="25.25" fill="none" stroke="#ffffff" stroke-opacity="0.14" stroke-width="1.5"/>')
    w("</g>")  # end cp-stage

    # Stylesheet placed at end after all keyframes are registered
    w(f"""<style>
  svg {{
    font-family: -apple-system, BlinkMacSystemFont, "SF Pro Display", "SF Pro Text", "PingFang SC", "Segoe UI", system-ui, sans-serif;
    font-variant-numeric: tabular-nums;
    -webkit-font-smoothing: antialiased;
    text-rendering: geometricPrecision;
  }}
  .mono {{ font-family: ui-monospace, "SF Mono", "JetBrains Mono", Menlo, Consolas, monospace; }}
  .eye {{ font-size: 11.5px; font-weight: 600; letter-spacing: 0.09em; fill: #a9b8d4; }}
  .h2 {{ font-size: 32px; font-weight: 700; letter-spacing: -0.026em; fill: #f5f5f7; }}
  .post {{ opacity: 0; }}
  .an {{
    animation-duration: {T:g}s;
    animation-timing-function: cubic-bezier(0.22, 1, 0.36, 1);
    animation-iteration-count: infinite;
    animation-fill-mode: both;
    {delay_css}
  }}
  {kf.css()}
  @media (prefers-reduced-motion: reduce) {{
    .an {{ animation: none !important; }}
    .post {{ opacity: 0 !important; }}
  }}
</style>""")
    w("</svg>\n")
    return "".join(out)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--at", nargs="*", type=float, default=[], help="Write frozen preview SVGs at timestamps to /tmp")
    args = ap.parse_args()

    for lang, suf in (("en", ""), ("zh", ".zh-CN")):
        path = HERE / f"keynote{suf}.svg"
        path.write_text(build_svg(lang))
        print(f"Wrote {path} ({path.stat().st_size / 1024:.1f} KiB)")
        for ts in args.at:
            out_tmp = pathlib.Path(f"/tmp/ra-vec-{lang}-{ts:g}.svg")
            out_tmp.write_text(build_svg(lang, frozen_at=ts))


if __name__ == "__main__":
    main()
