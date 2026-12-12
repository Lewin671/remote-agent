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
from xml.sax.saxutils import escape as esc

HERE = pathlib.Path(__file__).resolve().parent
W, H = 1280, 740
T = 25.0

# Official monochrome vector paths from docs/design/client-v68.html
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
        st_wait="Needs approval · Ask",
        st_run="Running · Ask",
        st_idle="Idle · Ask",
        seg_chat="Chat",
        seg_term="Terminal",
        me_l1="Split the HTTP handlers into",
        me_l2="internal/handler",
        me_src="MacBook terminal",
        edited="Edited 5 files   +84 −61",
        ai_l1="Split done. Running the test suite",
        ai_l2="to verify nothing broke.",
        allowed="Allowed",
        done_l1="All 42 tests pass. Handlers now",
        done_l2="live cleanly in internal/handler.",
        dock_k="Run command",
        dock_left="8 min left",
        dock_col="Collapse",
        dock_desc="Run all tests after package split",
        deny="Deny",
        allow="Allow",
        msg="Message",
        fit="Fitted to screen · 40×26",
        restore="Restore",
        kbd="⌨ Keyboard",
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
        b1_now="now",
        b1_open="Open",
        b2_tag="IMAGES & 100 MIB FILES",
        b2_h="Send photos. Receive builds.",
        b2_p1="Attach screenshots or files from your phone, and",
        b2_p2="receive agent reports or videos as file cards.",
        b2_me="Fix overflow & export report",
        b2_f1_s="PDF · 1.8 MB · E2E encrypted",
        b2_f2_s="Video · 24.3 MB · From MacBook",
        b2_open="Open",
        b2_save="Save",
        b3_tag="SCHEDULED RUNS & MCP",
        b3_h="Recurring tasks on autopilot",
        b3_p1="Run prompts on a calendar or interval — or ask",
        b3_p2="the agent in chat to schedule a job for you.",
        b3_t="Daily build & dependency check",
        b3_b1="Build and unit tests passed. 2 patch updates",
        b3_b2="ready; 1 major update needs manual review.",
        b3_f="Every day 08:00 · Claude Code",
        b3_more="Read full ›",
        b3_r2_l="Watch PR #482 comments",
        b3_r2_r="Hourly · Running",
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
        ai_l1="拆分完成，跑一遍测试确认没有破坏",
        ai_l2="现有行为。",
        allowed="已允许",
        done_l1="42 项测试全部通过，handler 已迁移",
        done_l2="至 internal/handler。",
        dock_k="请求执行",
        dock_left="剩 8 分钟",
        dock_col="收起",
        dock_desc="运行全部测试，确认拆包没有回归",
        deny="拒绝",
        allow="允许",
        msg="消息",
        fit="已适配这块屏幕 · 40×26",
        restore="还原",
        kbd="⌨ 键盘",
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
        b1_now="刚刚",
        b1_open="查看",
        b2_tag="图片与 100 MIB 文件互传",
        b2_h="发截图排障，收成品文件",
        b2_p1="手机拍张截图就能发给 CLI；Agent 也能调用",
        b2_p2="send_file 把报告、视频或压缩包发回手机下载。",
        b2_me="修掉溢出并导出压测报告",
        b2_f1_s="PDF · 1.8 MB · 端到端加密",
        b2_f2_s="视频 · 24.3 MB · 来自 MacBook",
        b2_open="打开",
        b2_save="保存",
        b3_tag="定时运行与结果收件箱",
        b3_h="定时巡检，跑完收摘要",
        b3_p1="按日历或固定间隔自动唤醒 CLI 执行任务，也可",
        b3_p2="在聊天里一句话让 Agent 替你建好定时计划。",
        b3_t="每日构建与依赖巡检",
        b3_b1="构建与单元测试均已通过；整理出 2 项补丁更新、",
        b3_b2="1 项需手动确认的大版本升级。",
        b3_f="每天 08:00 · Claude Code",
        b3_more="看全文 ›",
        b3_r2_l="盯 PR #482 的评审回复",
        b3_r2_r="每小时 · 正在运行",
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


def build_svg(lang: str, frozen_at: float | None = None) -> str:
    s = COPY[lang]
    kf = Keyframes()
    out = []
    w = out.append

    def anim_style(kname: str, post: bool = True) -> str:
        cls = "an post" if post else "an"
        return f'class="{cls}" style="animation-name:{kname}"'

    # ---------------- TIMELINE (25.0s seamless loop, opens directly on Act 1 Mac + Relay + Phone Hero!) ----------------
    # Scene 1 (0.0 -> 7.3s, wraps 24.6 -> 25.0s): Desk tmux -> Encrypted Relay -> iPhone Approval
    #   t=0.5..1.4s : Orange request pulse Mac -> Phone
    #   t=2.85s     : Tap Allow on iPhone
    #   t=3.15s     : Dock dismisses; Green approval pulse Phone -> Mac (3.15..3.85s)
    #   t=3.95s     : Mac runs go test -> ok 0.42s; Phone shows Allowed row
    #   t=4.75s     : Final reply appears on Mac & Phone
    # Scene 2 (7.3 -> 12.8s): Mac & Relay glide away, iPhone glides left (-170px), Left Callout enters,
    #   t=8.0s      : Tap Terminal segment -> Dark Live tmux Terminal on iPhone
    #   t=9.3..11.1s: Command typed live in terminal
    # Scene 3 (12.8 -> 17.8s): 3-Card Apple Bento (Notifications, 100 MiB Files, Scheduled Runs)
    # Scene 4 (17.8 -> 21.8s): Zero-Knowledge Architecture + 1-line curl install
    # Scene 5 (21.8 -> 24.6s): Brand Keynote Lockup (Claude Code · Codex · Antigravity) -> loops to 0.0s

    delay_css = f"animation-delay:-{frozen_at:.3f}s;animation-play-state:paused;" if frozen_at is not None else ""

    w(f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" width="{W}" height="{H}" role="img">')
    w("<defs>")
    # Studio lighting gradients
    w('<radialGradient id="g-top" cx="50%" cy="-8%" r="68%">'
      '<stop offset="0%" stop-color="#ffffff" stop-opacity="0.085"/>'
      '<stop offset="52%" stop-color="#ffffff" stop-opacity="0.018"/>'
      '<stop offset="100%" stop-color="#09090c" stop-opacity="0"/></radialGradient>')
    w('<radialGradient id="g-warm" cx="78%" cy="60%" r="48%">'
      '<stop offset="0%" stop-color="#ff9f2e" stop-opacity="0.045"/>'
      '<stop offset="100%" stop-color="#09090c" stop-opacity="0"/></radialGradient>')
    w('<linearGradient id="g-icon" x1="0" y1="0" x2="0" y2="1">'
      '<stop offset="0%" stop-color="#ffffff"/><stop offset="100%" stop-color="#e9e9ef"/></linearGradient>')
    w('<linearGradient id="g-ti" x1="0" y1="0" x2="1" y2="1">'
      '<stop offset="0%" stop-color="#424248"/><stop offset="48%" stop-color="#1d1d21"/><stop offset="100%" stop-color="#323238"/></linearGradient>')
    w('<linearGradient id="g-rail" x1="0" y1="0" x2="1" y2="0">'
      '<stop offset="0%" stop-color="#ffffff" stop-opacity="0.06"/>'
      '<stop offset="50%" stop-color="#ffffff" stop-opacity="0.24"/>'
      '<stop offset="100%" stop-color="#ffffff" stop-opacity="0.06"/></linearGradient>')
    w('<linearGradient id="g-pdf" x1="0" y1="0" x2="0" y2="1">'
      '<stop offset="0%" stop-color="#ff6259"/><stop offset="100%" stop-color="#d70015"/></linearGradient>')
    w('<linearGradient id="g-mp4" x1="0" y1="0" x2="0" y2="1">'
      '<stop offset="0%" stop-color="#5e9eff"/><stop offset="100%" stop-color="#0066cc"/></linearGradient>')

    # Crisp drop shadows
    w('<filter id="sh-lg" x="-12%" y="-10%" width="124%" height="128%">'
      '<feDropShadow dx="0" dy="22" stdDeviation="24" flood-color="#000000" flood-opacity="0.65"/></filter>')
    w('<filter id="sh-sm" x="-15%" y="-15%" width="130%" height="140%">'
      '<feDropShadow dx="0" dy="8" stdDeviation="10" flood-color="#000000" flood-opacity="0.24"/></filter>')
    w('<filter id="sh-glass" x="-15%" y="-15%" width="130%" height="140%">'
      '<feDropShadow dx="0" dy="3" stdDeviation="5" flood-color="#000000" flood-opacity="0.09"/></filter>')
    w('<filter id="glow-o" x="-150%" y="-150%" width="400%" height="400%">'
      '<feGaussianBlur stdDeviation="5" result="b"/><feMerge><feMergeNode in="b"/><feMergeNode in="SourceGraphic"/></feMerge></filter>')

    # Clip paths
    w(f'<clipPath id="cp-stage"><rect width="{W}" height="{H}" rx="26"/></clipPath>')
    w('<clipPath id="cp-mac"><rect x="52" y="138" width="604" height="518" rx="15"/></clipPath>')
    w('<clipPath id="cp-ip"><rect x="9" y="9" width="296" height="572" rx="37"/></clipPath>')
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
    w("</defs>")

    # Stage backdrop
    w('<g clip-path="url(#cp-stage)">')
    w(f'<rect width="{W}" height="{H}" fill="#09090c"/>')
    w(f'<rect width="{W}" height="{H}" fill="url(#g-top)"/>')
    w(f'<rect width="{W}" height="{H}" fill="url(#g-warm)"/>')

    # =========================================================================
    # SCENE 1 & SCENE 2 CONTAINER (0.0 -> 12.8s, plus 24.6 -> 25.0s loop join)
    # =========================================================================
    k_s12 = kf.span((0.0, 12.55), (24.65, T), fade=0.32)
    w(f'<g {anim_style(k_s12, post=False)}>')

    # --- Header 1 (0.0 -> 7.2s, 24.65 -> 25.0s) ---
    k_h1 = kf.span((0.0, 7.05), (24.65, T), fade=0.3)
    w(f'<g {anim_style(k_h1, post=False)}>')
    w(f'<text x="{W/2}" y="44" text-anchor="middle" class="eye">'
      f'<tspan fill="#ff9f2e">● </tspan>{esc(s["s1_eye"])}</text>')
    w(f'<text x="{W/2}" y="82" text-anchor="middle" class="h2">'
      f'{esc(s["s1_h1"])}<tspan fill="#8e8e98" font-weight="500">{esc(s["s1_h2"])}</tspan></text>')
    w("</g>")

    # --- Header 2 (7.25 -> 12.6s) ---
    k_h2 = kf.span((7.25, 12.55), fade=0.3)
    w(f'<g {anim_style(k_h2)}>')
    w(f'<text x="{W/2}" y="44" text-anchor="middle" class="eye">'
      f'<tspan fill="#ff9f2e">● </tspan>{esc(s["s2_eye"])}</text>')
    w(f'<text x="{W/2}" y="82" text-anchor="middle" class="h2">'
      f'{esc(s["s2_h1"])}<tspan fill="#8e8e98" font-weight="500">{esc(s["s2_h2"])}</tspan></text>')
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
    w(f'<rect x="{mx}" y="{my}" width="{mw}" height="{mh}" rx="15" fill="#0f1014" filter="url(#sh-lg)"/>')
    w('<g clip-path="url(#cp-mac)">')
    w(f'<rect x="{mx}" y="{my}" width="{mw}" height="{mh}" fill="#0f1014"/>')
    # Titlebar
    w(f'<rect x="{mx}" y="{my}" width="{mw}" height="36" fill="#181920"/>')
    w(f'<line x1="{mx}" y1="{my+36}" x2="{mx+mw}" y2="{my+36}" stroke="#ffffff" stroke-opacity="0.08"/>')
    for idx, col in enumerate(("#ff5f57", "#febc2e", "#28c840")):
        w(f'<circle cx="{mx + 18 + idx * 18}" cy="{my + 18}" r="5.2" fill="{col}"/>')
    w(f'<text x="{mx + mw/2}" y="{my + 22.5}" text-anchor="middle" class="mono" font-size="11.5" fill="#9a9ca6">'
      f'~/api — remote-agent claude — tmux</text>')

    # Terminal transcript rows
    tx = mx + 20
    w(f'<rect x="{mx+14}" y="{my+50}" width="{mw-28}" height="28" rx="6" fill="#ffffff" fill-opacity="0.065"/>')
    w(f'<text x="{tx}" y="{my+69}" class="mono" font-size="12.5" fill="#f5f5f7">'
      f'<tspan fill="#8e929f">❯ </tspan>{esc(s["mac_prompt"])}</text>')

    w(f'<circle cx="{tx+4}" cy="{my+100}" r="3.6" fill="#e5e7eb"/>')
    w(f'<text x="{tx+16}" y="{my+104}" class="mono" font-size="12.3" fill="#e5e7eb">{esc(s["mac_plan"])}</text>')

    w(f'<circle cx="{tx+4}" cy="{my+132}" r="3.6" fill="#32d15d"/>')
    w(f'<text x="{tx+16}" y="{my+136}" class="mono" font-size="12.3" fill="#f5f5f7">'
      f'<tspan font-weight="600">Update</tspan>(internal/handler/routes.go)</text>')
    w(f'<text x="{tx+18}" y="{my+156}" class="mono" font-size="11.8" fill="#8f95a3" xml:space="preserve">'
      f'└ Updated 5 files (<tspan fill="#32d15d">+84</tspan> <tspan fill="#ff6961">−61</tspan>)</text>')

    w(f'<circle cx="{tx+4}" cy="{my+186}" r="3.6" fill="#e5e7eb"/>')
    w(f'<text x="{tx+16}" y="{my+190}" class="mono" font-size="12.3" fill="#e5e7eb">{esc(s["mac_split"])}</text>')

    # Pending Permission Prompt inside Mac tmux (0.0 -> 3.9s, 24.6 -> 25.0s)
    k_mac_ask = kf.span((0.0, 3.85), (24.6, T), fade=0.22)
    w(f'<g {anim_style(k_mac_ask, post=False)}>')
    w(f'<line x1="{tx}" y1="{my+212}" x2="{mx+mw-20}" y2="{my+212}" stroke="#ff9f2e" stroke-opacity="0.45"/>')
    w(f'<text x="{tx}" y="{my+236}" class="mono" font-size="12.5" font-weight="600" fill="#ff9f2e">Bash command</text>')
    w(f'<text x="{tx+14}" y="{my+260}" class="mono" font-size="12.8" font-weight="500" fill="#ffffff">go test ./... -count=1</text>')
    w(f'<text x="{tx+14}" y="{my+280}" class="mono" font-size="11.8" fill="#8f95a3">{esc(s["mac_desc"])}</text>')
    w(f'<text x="{tx}" y="{my+310}" class="mono" font-size="12.3" fill="#e5e7eb">Do you want to proceed?</text>')
    w(f'<text x="{tx}" y="{my+331}" class="mono" font-size="12.3" font-weight="600" fill="#58a6ff">❯ 1. Yes</text>')
    w(f'<text x="{tx}" y="{my+351}" class="mono" font-size="12.3" fill="#8f95a3" xml:space="preserve">  2. No, and tell Claude what to do differently</text>')
    w("</g>")

    # Executed command & pass output inside Mac tmux (3.95 -> 7.4s)
    k_mac_ran = kf.span((3.95, 7.4), fade=0.25)
    w(f'<g {anim_style(k_mac_ran)}>')
    w(f'<circle cx="{tx+4}" cy="{my+226}" r="3.6" fill="#32d15d"/>')
    w(f'<text x="{tx+16}" y="{my+230}" class="mono" font-size="12.3" fill="#f5f5f7">'
      f'<tspan font-weight="600">Bash</tspan>(go test ./... -count=1)</text>')
    w(f'<text x="{tx+18}" y="{my+250}" class="mono" font-size="11.8" fill="#8f95a3">'
      f'└ <tspan fill="#32d15d">ok</tspan>  api/internal/handler  0.42s (42 tests)</text>')
    w("</g>")

    k_mac_done = kf.span((4.75, 7.4), fade=0.25)
    w(f'<g {anim_style(k_mac_done)}>')
    w(f'<circle cx="{tx+4}" cy="{my+282}" r="3.6" fill="#e5e7eb"/>')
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
    w(f'<rect x="{bx}" y="{by}" width="{bw}" height="{bh}" rx="14" fill="#16161b" stroke="#ffffff" stroke-opacity="0.12" filter="url(#sh-sm)"/>')
    # Green lock icon + title
    lock_x = bx + (43 if lang == "zh" else 23)
    w(f'<g transform="translate({lock_x} {by+15})">'
      f'<rect x="2" y="7" width="11" height="8" rx="1.6" fill="none" stroke="#32d15d" stroke-width="1.8"/>'
      f'<path d="M4.5 7V4.8a3 3 0 0 1 6 0V7" fill="none" stroke="#32d15d" stroke-width="1.8" stroke-linecap="round"/></g>')
    w(f'<text x="{bx + bw/2 + 8}" y="{by + 27}" text-anchor="middle" font-size="12.5" font-weight="600" fill="#f5f5f7">{esc(s["relay_t"])}</text>')
    w(f'<text x="{bx + bw/2}" y="{by + 46}" text-anchor="middle" font-size="10.8" fill="#8e8e98">{esc(s["relay_s"])}</text>')
    w(f'<text x="{bx + bw/2}" y="{by + 64}" text-anchor="middle" class="mono" font-size="10.2" fill="#686c78">e15d 9a07 · 3fc8 b62e</text>')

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
    w(f'<g transform="translate(670 439)"><circle r="5" fill="#ff9f2e" filter="url(#glow-o)" {anim_style(k_preq)}/></g>')

    # Approval pulse Phone -> Mac (3.15 -> 3.9s)
    k_pack = kf.add([
        ("0%", "opacity:0;transform:translateX(230px)"),
        (pct(3.15), "opacity:0;transform:translateX(230px)"),
        (pct(3.3), "opacity:1;transform:translateX(190px)"),
        (pct(3.75), "opacity:1;transform:translateX(35px)"),
        (pct(3.92), "opacity:0;transform:translateX(0)"),
        ("100%", "opacity:0;transform:translateX(0)"),
    ])
    w(f'<g transform="translate(670 439)"><circle r="5" fill="#32d15d" filter="url(#glow-o)" {anim_style(k_pack)}/></g>')
    w("</g>")  # end Mac + Relay group

    # --- Scene 2 Left Editorial Callout (7.35 -> 12.55s) ---
    k_c3 = kf.span((7.35, 12.55), fade=0.35, dy=14)
    w(f'<g {anim_style(k_c3)}>')
    cx0 = 132
    w(f'<rect x="{cx0}" y="222" width="146" height="30" rx="15" fill="#ffffff" fill-opacity="0.06" stroke="#ffffff" stroke-opacity="0.13"/>')
    w(f'<circle cx="{cx0+16}" cy="237" r="4" fill="#32d15d"/>')
    w(f'<text x="{cx0+28}" y="241.5" font-size="12" font-weight="600" fill="#ebebf0">{esc(s["c3_pill"])}</text>')

    w(f'<text x="{cx0}" y="294" font-size="34" font-weight="700" letter-spacing="-0.025em" fill="#f5f5f7">{esc(s["c3_h1"])}</text>')
    w(f'<text x="{cx0}" y="334" font-size="34" font-weight="700" letter-spacing="-0.025em" fill="#f5f5f7">{esc(s["c3_h2"])}</text>')

    w(f'<text x="{cx0}" y="378" font-size="16" fill="#9898a2">{esc(s["c3_p1"])}</text>')
    w(f'<text x="{cx0}" y="402" font-size="16" fill="#9898a2">{esc(s["c3_p2"])}</text>')

    for idx, btxt in enumerate((s["c3_b1"], s["c3_b2"])):
        by0 = 446 + idx * 36
        w(f'<circle cx="{cx0+12}" cy="{by0-4}" r="11" fill="#ffffff" fill-opacity="0.09"/>')
        w(f'<path d="m{cx0+7.5} {by0-4} 3 3 6-6.5" fill="none" stroke="#f5f5f7" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/>')
        w(f'<text x="{cx0+32}" y="{by0+1}" font-size="14.5" fill="#e5e5ea">{esc(btxt)}</text>')
    w("</g>")

    # --- Titanium iPhone Hardware + client-v68 UI (x=914 in Scene 1, glides -164px to x=750 in Scene 2) ---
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
    # Outer Titanium bezel
    w(f'<rect width="{pw}" height="{ph}" rx="45" fill="url(#g-ti)" filter="url(#sh-lg)"/>')
    w(f'<rect x="0.5" y="0.5" width="{pw-1}" height="{ph-1}" rx="44.5" fill="none" stroke="#ffffff" stroke-opacity="0.24"/>')

    # Clipped Screen (x=9, y=9, w=296, h=572, rx=37)
    w('<g clip-path="url(#cp-ip)">')

    # ================== LAYER A: LIGHT CONVERSATION VIEW ==================
    w('<rect x="9" y="9" width="296" height="572" fill="#ffffff"/>')

    # Status bar (Light)
    w('<text x="33" y="31" font-size="11.8" font-weight="600" fill="#1d1d1f">9:41</text>')
    w('<text x="255" y="30.5" font-size="9.5" font-weight="600" fill="#1d1d1f">5G</text>')
    w('<rect x="271" y="22" width="18" height="9" rx="2.5" fill="none" stroke="#1d1d1f" stroke-opacity="0.7" stroke-width="1"/>')
    w('<rect x="272.5" y="23.5" width="12" height="6" rx="1.2" fill="#1d1d1f"/>')

    # Top bar circles & title (Light)
    w('<circle cx="37" cy="63" r="16.5" fill="#ffffff" fill-opacity="0.88" stroke="#000000" stroke-opacity="0.08" filter="url(#sh-glass)"/>')
    w('<path d="m39.5 57.5-5.5 5.5 5.5 5.5" fill="none" stroke="#1d1d1f" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"/>')
    w(f'<text x="157" y="60" text-anchor="middle" font-size="13.2" font-weight="600" fill="#1d1d1f">{esc(s["ip_title"])}</text>')

    # Status subtitle switches Waiting -> Running -> Idle
    k_st_w = kf.span((0.0, 3.1), (24.6, T), fade=0.15)
    k_st_r = kf.span((3.15, 4.7), fade=0.15)
    k_st_i = kf.span((4.75, 8.25), fade=0.15)
    w(f'<text x="157" y="74" text-anchor="middle" font-size="10" fill="#6e6e73" {anim_style(k_st_w, post=False)}>{esc(s["st_wait"])}</text>')
    w(f'<text x="157" y="74" text-anchor="middle" font-size="10" fill="#6e6e73" {anim_style(k_st_r)}>{esc(s["st_run"])}</text>')
    w(f'<text x="157" y="74" text-anchor="middle" font-size="10" fill="#6e6e73" {anim_style(k_st_i)}>{esc(s["st_idle"])}</text>')

    w('<circle cx="277" cy="63" r="16.5" fill="#ffffff" fill-opacity="0.88" stroke="#000000" stroke-opacity="0.08" filter="url(#sh-glass)"/>')
    for dx in (-4.5, 0, 4.5):
        w(f'<circle cx="{277+dx}" cy="63" r="1.15" fill="#1d1d1f"/>')

    # Segmented control: Chat | Terminal (Light)
    w('<rect x="83" y="86" width="148" height="29" rx="14.5" fill="#f2f2f5" stroke="#000000" stroke-opacity="0.07"/>')
    w('<rect x="85.5" y="88.5" width="71" height="24" rx="12" fill="#ffffff" filter="url(#sh-glass)"/>')
    w(f'<text x="121" y="104.5" text-anchor="middle" font-size="10.8" font-weight="600" fill="#1d1d1f">{esc(s["seg_chat"])}</text>')
    w(f'<text x="193" y="104.5" text-anchor="middle" font-size="10.8" font-weight="500" fill="#6e6e73">{esc(s["seg_term"])}</text>')

    # User message bubble
    w('<rect x="76" y="128" width="214" height="46" rx="14" fill="#f0f0f3"/>')
    w(f'<text x="88" y="147" font-size="11.8" fill="#1d1d1f">{esc(s["me_l1"])}</text>')
    w(f'<text x="88" y="164" font-size="11.8" fill="#1d1d1f">{esc(s["me_l2"])}</text>')
    w(f'<text x="287" y="187" text-anchor="end" font-size="9.5" fill="#6e6e73">{esc(s["me_src"])}</text>')

    # Edited 5 files tool line
    w('<path d="m26 205 3 3 6.5-6.5" fill="none" stroke="#6e6e73" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"/>')
    w(f'<text x="41" y="208" font-size="10.8" fill="#6e6e73" xml:space="preserve">{esc(s["edited"])}</text>')

    # AI split done text
    w(f'<text x="25" y="232" font-size="12" fill="#1d1d1f">{esc(s["ai_l1"])}</text>')
    w(f'<text x="25" y="249" font-size="12" fill="#1d1d1f">{esc(s["ai_l2"])}</text>')

    # Approved command row & completion text (appear after t=3.95s / 4.75s)
    k_c_app = kf.span((3.95, 12.6), fade=0.25)
    w(f'<g {anim_style(k_c_app)}>')
    w('<path d="m26 272 3 3 6.5-6.5" fill="none" stroke="#6e6e73" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"/>')
    w('<rect x="40" y="261" width="138" height="18" rx="5" fill="#000000" fill-opacity="0.05"/>')
    w('<text x="46" y="274" class="mono" font-size="10.2" fill="#1d1d1f">go test ./... -count=1</text>')
    w(f'<text x="289" y="274" text-anchor="end" font-size="10" fill="#6e6e73">{esc(s["allowed"])}</text>')
    w("</g>")

    k_c_done = kf.span((4.75, 12.6), fade=0.25)
    w(f'<g {anim_style(k_c_done)}>')
    w(f'<text x="25" y="300" font-size="12" fill="#1d1d1f">{esc(s["done_l1"])}</text>')
    w(f'<text x="25" y="317" font-size="12" fill="#1d1d1f">{esc(s["done_l2"])}</text>')
    w("</g>")

    # Authentic client-v68 Dark Concentric Approval Dock (R_outer=20, pad=10, R_inner=10)
    k_dock = kf.add([
        ("0%", "opacity:1;transform:translateY(0)"),
        (pct(3.1), "opacity:1;transform:translateY(0)"),
        (pct(3.42), "opacity:0;transform:translateY(18px)"),
        (pct(24.6), "opacity:0;transform:translateY(14px)"),
        (pct(24.95), "opacity:1;transform:translateY(0)"),
        ("100%", "opacity:1;transform:translateY(0)"),
    ])
    w(f'<g {anim_style(k_dock, post=False)}>')
    dx, dy, dw, dh = 19, 372, 276, 144
    w(f'<rect x="{dx}" y="{dy}" width="{dw}" height="{dh}" rx="20" fill="#18181b" filter="url(#sh-sm)"/>')
    w(f'<circle cx="{dx+15}" cy="{dy+19}" r="3.5" fill="#ff9f2e"/>')
    w(f'<text x="{dx+24}" y="{dy+23}" font-size="10.8" font-weight="600" fill="#ff9f2e">{esc(s["dock_k"])}</text>')
    w(f'<text x="{dx+dw-58}" y="{dy+23}" text-anchor="end" font-size="10.2" fill="#9a9aa2">{esc(s["dock_left"])}</text>')
    w(f'<text x="{dx+dw-13}" y="{dy+23}" text-anchor="end" font-size="10.2" fill="#6cb4ff">{esc(s["dock_col"])}</text>')

    # Pure black sunken command well
    w(f'<rect x="{dx+10}" y="{dy+33}" width="{dw-20}" height="34" rx="10" fill="#000000" stroke="#ffffff" stroke-opacity="0.09" stroke-width="0.6"/>')
    w(f'<text x="{dx+19}" y="{dy+54}" class="mono" font-size="11" fill="#f0f0f4"><tspan fill="#ff9f2e">❯ </tspan>go test ./... -count=1</text>')
    w(f'<text x="{dx+13}" y="{dy+84}" font-size="10.8" fill="#b4b4bc">{esc(s["dock_desc"])}</text>')

    # Deny / Allow buttons
    bw_btn = (dw - 26) / 2  # 125
    w(f'<rect x="{dx+10}" y="{dy+96}" width="{bw_btn:g}" height="36" rx="10" fill="#ffffff" fill-opacity="0.12"/>')
    w(f'<text x="{dx+10+bw_btn/2:g}" y="{dy+118.5}" text-anchor="middle" font-size="12.2" font-weight="600" fill="#f5f5f7">{esc(s["deny"])}</text>')

    ax_center = dx + 16 + bw_btn + bw_btn / 2
    ay_center = dy + 114
    k_btn_press = kf.add([
        ("0%", "transform:scale(1)"),
        (pct(2.75), "transform:scale(1)"),
        (pct(2.92), "transform:scale(0.94)"),
        (pct(3.12), "transform:scale(1)"),
        ("100%", "transform:scale(1)"),
    ])
    w(f'<g transform="translate({ax_center:g} {ay_center:g})"><g {anim_style(k_btn_press, post=False)}>')
    w(f'<rect x="{-bw_btn/2:g}" y="-18" width="{bw_btn:g}" height="36" rx="10" fill="#f5f5f7"/>')
    w(f'<text x="0" y="4.5" text-anchor="middle" font-size="12.2" font-weight="600" fill="#0c0c0e">{esc(s["allow"])}</text>')
    w("</g></g>")
    w("</g>")  # end dock

    # Bottom Composer Bar (Light)
    w('<rect x="19" y="526" width="276" height="37" rx="18.5" fill="#f7f7f9" stroke="#000000" stroke-opacity="0.08" filter="url(#sh-glass)"/>')
    w('<circle cx="37" cy="544.5" r="11.5" fill="#000000" fill-opacity="0.05"/>')
    w('<path d="M37 539.5v10M32 544.5h10" stroke="#1d1d1f" stroke-width="1.6" stroke-linecap="round"/>')
    w(f'<text x="56" y="548.5" font-size="11.8" fill="#a1a1a6">{esc(s["msg"])}</text>')
    w('<circle cx="276" cy="544.5" r="12.5" fill="#000000" fill-opacity="0.08"/>')
    w('<rect x="272.2" y="540.7" width="7.6" height="7.6" rx="1.6" fill="#1d1d1f"/>')

    # Home indicator (Light)
    w('<rect x="108" y="571" width="98" height="4" rx="2" fill="#1d1d1f" fill-opacity="0.26"/>')

    # ================== LAYER B: DARK LIVE TMUX TERMINAL VIEW (8.2 -> 12.65s) ==================
    k_term_on = kf.span((8.2, 12.6), fade=0.32)
    w(f'<g {anim_style(k_term_on)}>')
    w('<rect x="9" y="9" width="296" height="572" fill="#0c0c0f"/>')

    # Status bar (Dark)
    w('<text x="33" y="31" font-size="11.8" font-weight="600" fill="#f5f5f7">9:41</text>')
    w('<text x="255" y="30.5" font-size="9.5" font-weight="600" fill="#f5f5f7">5G</text>')
    w('<rect x="271" y="22" width="18" height="9" rx="2.5" fill="none" stroke="#f5f5f7" stroke-opacity="0.7" stroke-width="1"/>')
    w('<rect x="272.5" y="23.5" width="12" height="6" rx="1.2" fill="#f5f5f7"/>')

    # Top bar (Dark)
    w('<circle cx="37" cy="63" r="16.5" fill="#26262b" stroke="#ffffff" stroke-opacity="0.13"/>')
    w('<path d="m39.5 57.5-5.5 5.5 5.5 5.5" fill="none" stroke="#f5f5f7" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"/>')
    w(f'<text x="157" y="60" text-anchor="middle" font-size="13.2" font-weight="600" fill="#f5f5f7">{esc(s["ip_title"])}</text>')
    w(f'<text x="157" y="74" text-anchor="middle" font-size="10" fill="#a1a1a8">{esc(s["st_idle"])}</text>')
    w('<circle cx="277" cy="63" r="16.5" fill="#26262b" stroke="#ffffff" stroke-opacity="0.13"/>')
    for dx2 in (-4.5, 0, 4.5):
        w(f'<circle cx="{277+dx2}" cy="63" r="1.15" fill="#f5f5f7"/>')

    # Segmented control (Dark — Terminal selected)
    w('<rect x="83" y="86" width="148" height="29" rx="14.5" fill="#222227" stroke="#ffffff" stroke-opacity="0.12"/>')
    w('<rect x="157.5" y="88.5" width="71" height="24" rx="12" fill="#3a3a42"/>')
    w(f'<text x="121" y="104.5" text-anchor="middle" font-size="10.8" font-weight="500" fill="#a1a1a8">{esc(s["seg_chat"])}</text>')
    w(f'<text x="193" y="104.5" text-anchor="middle" font-size="10.8" font-weight="600" fill="#f5f5f7">{esc(s["seg_term"])}</text>')

    # Fitted screen status strip + A- 14 A+
    w('<rect x="20" y="123" width="204" height="26" rx="13" fill="#1c1c21" stroke="#ffffff" stroke-opacity="0.11"/>')
    w(f'<text x="31" y="139.5" font-size="9.8" fill="#a1a1a8">{esc(s["fit"])}</text>')
    w(f'<text x="213" y="139.5" text-anchor="end" font-size="9.8" font-weight="500" fill="#6cb4ff">{esc(s["restore"])}</text>')
    w('<rect x="230" y="123" width="64" height="26" rx="13" fill="#1c1c21" stroke="#ffffff" stroke-opacity="0.11"/>')
    w('<text x="262" y="139.5" text-anchor="middle" font-size="9.8" fill="#e5e5ea">A−  <tspan font-weight="700">14</tspan>  A+</text>')

    # Terminal ANSI screen lines
    ty0 = 172
    w(f'<text x="22" y="{ty0}" class="mono" font-size="10.3" fill="#8f95a3">• Edited internal/handler/routes.go</text>')
    w(f'<text x="22" y="{ty0+18}" class="mono" font-size="10.1" fill="#ff6961">  - mux.HandleFunc("/v1/users", fn)</text>')
    w(f'<text x="22" y="{ty0+35}" class="mono" font-size="10.1" fill="#32d15d">  + handler.RegisterUsers(mux, svc)</text>')
    w(f'<text x="22" y="{ty0+52}" class="mono" font-size="10.1" fill="#32d15d">  + handler.RegisterAuth(mux, auth)</text>')

    w(f'<text x="22" y="{ty0+80}" class="mono" font-size="10.3" fill="#8f95a3">• Bash(go test ./... -count=1)</text>')
    w(f'<text x="22" y="{ty0+98}" class="mono" font-size="10.3" fill="#e5e7eb">  <tspan fill="#32d15d">ok</tspan>  api/internal/handler  0.42s</text>')
    w(f'<text x="22" y="{ty0+126}" class="mono" font-size="10.3" fill="#f5f5f7">{esc(s["tty_done"])}</text>')

    # Prompt + smooth reveal of typed follow-up command (9.2 -> 10.9s)
    w(f'<text x="22" y="{ty0+156}" class="mono" font-size="10.6" fill="#58a6ff">❯</text>')
    k_typed = kf.span((9.3, 12.6), fade=0.35)
    w(f'<g {anim_style(k_typed)}>')
    w(f'<text x="35" y="{ty0+156}" class="mono" font-size="10.6" fill="#f5f5f7">{esc(s["tty_cmd"])}</text>')
    w("</g>")
    # Subtle cursor block before typing
    k_cur0 = kf.span((8.2, 9.3), fade=0.1)
    w(f'<rect x="35" y="{ty0+145}" width="6.5" height="13" fill="#ff9f2e" {anim_style(k_cur0)}/>')

    # 2-Row Tactile Special Key Bar at bottom (y=492..564)
    w('<rect x="18" y="490" width="278" height="73" rx="16" fill="#232328" stroke="#ffffff" stroke-opacity="0.13"/>')
    keys_r1 = ["Esc", "←", "↑", "↓", "→", "↵"]
    kw1 = (278 - 10 - 5 * 4) / 6  # 41.33
    for i, kl in enumerate(keys_r1):
        kx = 23 + i * (kw1 + 4)
        w(f'<rect x="{kx:.1f}" y="495" width="{kw1:.1f}" height="29" rx="8.5" fill="#ffffff" fill-opacity="0.09"/>')
        w(f'<text x="{kx + kw1/2:.1f}" y="513.5" text-anchor="middle" font-size="10.5" font-weight="500" fill="#f5f5f7">{kl}</text>')
    # Row 2: Tab (68), Ctrl+C (68), Keyboard (124)
    r2_specs = [(23, 66, "Tab"), (93, 66, "Ctrl+C"), (163, 128, s["kbd"])]
    for kx, kw2, kl in r2_specs:
        w(f'<rect x="{kx}" y="529" width="{kw2}" height="29" rx="8.5" fill="#ffffff" fill-opacity="0.09"/>')
        w(f'<text x="{kx + kw2/2}" y="547.5" text-anchor="middle" font-size="10.5" font-weight="500" fill="#f5f5f7">{esc(kl)}</text>')

    w('<rect x="108" y="571" width="98" height="4" rx="2" fill="#f5f5f7" fill-opacity="0.28"/>')
    w("</g>")  # end dark terminal layer

    # Dynamic Island (always on top of screen layers)
    w('<rect x="114" y="16" width="86" height="23" rx="11.5" fill="#000000"/>')

    # Tactile Orange Touch Ripples inside iPhone screen
    for tx_c, ty_c, t_tap in ((222, 486, 2.82), (193, 100, 7.98)):
        k_tap = kf.add([
            ("0%", "opacity:0;transform:scale(0.5)"),
            (pct(t_tap), "opacity:0;transform:scale(0.5)"),
            (pct(t_tap + 0.08), "opacity:0.85;transform:scale(0.75)"),
            (pct(t_tap + 0.48), "opacity:0;transform:scale(1.45)"),
            ("100%", "opacity:0;transform:scale(1.45)"),
        ])
        w(f'<g transform="translate({tx_c} {ty_c})">'
          f'<circle r="20" fill="#ff9f2e" fill-opacity="0.32" stroke="#ff9f2e" stroke-width="2" {anim_style(k_tap)}/></g>')

    w("</g>")  # end clipped screen
    w("</g></g>")  # end iphone-wrap & glide

    w("</g>")  # end Scene 1 & 2 container

    # =========================================================================
    # SCENE 3: 3-CARD APPLE BENTO SHOWCASE (12.65 -> 17.85s)
    # =========================================================================
    k_s3 = kf.span((12.65, 17.75), fade=0.35)
    w(f'<g {anim_style(k_s3)}>')
    w(f'<text x="{W/2}" y="44" text-anchor="middle" class="eye"><tspan fill="#ff9f2e">● </tspan>{esc(s["s3_eye"])}</text>')
    w(f'<text x="{W/2}" y="82" text-anchor="middle" class="h2">'
      f'{esc(s["s3_h1"])}<tspan fill="#8e8e98" font-weight="500">{esc(s["s3_h2"])}</tspan></text>')

    cw, ch, cy_b = 374, 514, 134
    xs_b = [52, 453, 854]

    # --- Bento Card 1: Notifications ---
    k_b1 = kf.span((12.70, 17.75), fade=0.38, dy=18)
    x0 = xs_b[0]
    w(f'<g {anim_style(k_b1)}>')
    w(f'<rect x="{x0}" y="{cy_b}" width="{cw}" height="{ch}" rx="22" fill="#131317" stroke="#ffffff" stroke-opacity="0.10" filter="url(#sh-sm)"/>')
    w(f'<text x="{x0+24}" y="{cy_b+36}" font-size="11" font-weight="600" letter-spacing="0.06em" fill="#8f8f99">{esc(s["b1_tag"])}</text>')
    w(f'<text x="{x0+24}" y="{cy_b+64}" font-size="20.5" font-weight="700" letter-spacing="-0.015em" fill="#f5f5f7">{esc(s["b1_h"])}</text>')
    w(f'<text x="{x0+24}" y="{cy_b+90}" font-size="12.8" fill="#94949e">{esc(s["b1_p1"])}</text>')
    w(f'<text x="{x0+24}" y="{cy_b+109}" font-size="12.8" fill="#94949e">{esc(s["b1_p2"])}</text>')

    # Inner dark well
    wx, wy, ww, wh = x0 + 18, cy_b + 130, cw - 36, 364
    w(f'<rect x="{wx}" y="{wy}" width="{ww}" height="{wh}" rx="16" fill="#0b0b0e" stroke="#ffffff" stroke-opacity="0.07"/>')
    # Muted finished turn push
    w(f'<g opacity="0.72">')
    w(f'<rect x="{wx+14}" y="{wy+38}" width="{ww-28}" height="82" rx="14" fill="#1c1c21" stroke="#ffffff" stroke-opacity="0.11"/>')
    w(f'<rect x="{wx+26}" y="{wy+50}" width="16" height="16" rx="4" fill="#f5f5f7"/>')
    w(f'<text x="{wx+34}" y="{wy+61.5}" text-anchor="middle" class="mono" font-size="9" font-weight="700" fill="#1d1d1f">&gt;_</text>')
    w(f'<text x="{wx+48}" y="{wy+62}" font-size="10.5" fill="#a1a1a8">remote-agent · iMac</text>')
    w(f'<text x="{wx+ww-26}" y="{wy+62}" text-anchor="end" font-size="10.5" fill="#a1a1a8">2m</text>')
    w(f'<text x="{wx+26}" y="{wy+84}" font-size="12.5" font-weight="600" fill="#f5f5f7">{esc(s["b1_n1_t"])}</text>')
    w(f'<text x="{wx+26}" y="{wy+103}" font-size="11.2" fill="#a1a1a8">{esc(s["b1_n1_s"])}</text>')
    w("</g>")
    # Actionable approval notification
    ny = wy + 136
    w(f'<rect x="{wx+14}" y="{ny}" width="{ww-28}" height="154" rx="14" fill="#1c1c21" stroke="#ffffff" stroke-opacity="0.14" filter="url(#sh-sm)"/>')
    w(f'<rect x="{wx+26}" y="{ny+14}" width="16" height="16" rx="4" fill="#f5f5f7"/>')
    w(f'<text x="{wx+34}" y="{ny+25.5}" text-anchor="middle" class="mono" font-size="9" font-weight="700" fill="#1d1d1f">&gt;_</text>')
    w(f'<text x="{wx+48}" y="{ny+26}" font-size="10.5" fill="#a1a1a8">remote-agent · MacBook</text>')
    w(f'<text x="{wx+ww-26}" y="{ny+26}" text-anchor="end" font-size="10.5" fill="#a1a1a8">{esc(s["b1_now"])}</text>')
    w(f'<text x="{wx+26}" y="{ny+49}" font-size="12.8" font-weight="600" fill="#f5f5f7">{esc(s["b1_n2_t"])}</text>')
    w(f'<rect x="{wx+26}" y="{ny+60}" width="{ww-52}" height="32" rx="8" fill="#000000"/>')
    w(f'<text x="{wx+36}" y="{ny+80}" class="mono" font-size="11.2" fill="#f0f0f4"><tspan fill="#ff9f2e">❯ </tspan>go test ./... -count=1</text>')
    nbw = (ww - 60) / 2
    w(f'<rect x="{wx+26}" y="{ny+104}" width="{nbw:g}" height="34" rx="8.5" fill="#ffffff" fill-opacity="0.10"/>')
    w(f'<text x="{wx+26+nbw/2:g}" y="{ny+125}" text-anchor="middle" font-size="12" font-weight="600" fill="#f5f5f7">{esc(s["b1_open"])}</text>')
    w(f'<rect x="{wx+34+nbw:g}" y="{ny+104}" width="{nbw:g}" height="34" rx="8.5" fill="#f5f5f7"/>')
    w(f'<text x="{wx+34+nbw*1.5:g}" y="{ny+125}" text-anchor="middle" font-size="12" font-weight="600" fill="#0c0c0e">{esc(s["allow"])}</text>')
    w("</g>")

    # --- Bento Card 2: Bidirectional 100 MiB Files ---
    k_b2 = kf.span((12.82, 17.75), fade=0.38, dy=18)
    x1 = xs_b[1]
    w(f'<g {anim_style(k_b2)}>')
    w(f'<rect x="{x1}" y="{cy_b}" width="{cw}" height="{ch}" rx="22" fill="#131317" stroke="#ffffff" stroke-opacity="0.10" filter="url(#sh-sm)"/>')
    w(f'<text x="{x1+24}" y="{cy_b+36}" font-size="11" font-weight="600" letter-spacing="0.06em" fill="#8f8f99">{esc(s["b2_tag"])}</text>')
    w(f'<text x="{x1+24}" y="{cy_b+64}" font-size="20.5" font-weight="700" letter-spacing="-0.015em" fill="#f5f5f7">{esc(s["b2_h"])}</text>')
    w(f'<text x="{x1+24}" y="{cy_b+90}" font-size="12.8" fill="#94949e">{esc(s["b2_p1"])}</text>')
    w(f'<text x="{x1+24}" y="{cy_b+109}" font-size="12.8" fill="#94949e">{esc(s["b2_p2"])}</text>')

    wx1 = x1 + 18
    w(f'<rect x="{wx1}" y="{wy}" width="{ww}" height="{wh}" rx="16" fill="#0b0b0e" stroke="#ffffff" stroke-opacity="0.07"/>')
    # User sent screenshot bubble
    w(f'<rect x="{wx1+48}" y="{wy+56}" width="{ww-62}" height="36" rx="13" fill="#26262b"/>')
    w(f'<rect x="{wx1+56}" y="{wy+64}" width="84" height="20" rx="5" fill="#ffffff" fill-opacity="0.12"/>')
    w(f'<text x="{wx1+98}" y="{wy+77.5}" text-anchor="middle" class="mono" font-size="9.8" fill="#ebebf0">IMG_4082.png</text>')
    w(f'<text x="{wx1+148}" y="{wy+78}" font-size="11.2" fill="#ebebf0">{esc(s["b2_me"])}</text>')

    # File card 1: PDF
    for idx_f, (grad, lbl, fname, fsub, act_lbl) in enumerate((
        ("url(#g-pdf)", "PDF", "api-benchmark-report.pdf", s["b2_f1_s"], s["b2_open"]),
        ("url(#g-mp4)", "MP4", "checkout-flow-capture.mp4", s["b2_f2_s"], s["b2_save"]),
    )):
        fy = wy + 114 + idx_f * 84
        w(f'<rect x="{wx1+14}" y="{fy}" width="{ww-28}" height="68" rx="14" fill="#1e1e23" stroke="#ffffff" stroke-opacity="0.11"/>')
        w(f'<rect x="{wx1+26}" y="{fy+13}" width="42" height="42" rx="9.5" fill="{grad}"/>')
        w(f'<text x="{wx1+47}" y="{fy+38}" text-anchor="middle" font-size="11" font-weight="700" fill="#ffffff">{lbl}</text>')
        w(f'<text x="{wx1+80}" y="{fy+31}" font-size="12.8" font-weight="600" fill="#f5f5f7">{fname}</text>')
        w(f'<text x="{wx1+80}" y="{fy+49}" font-size="10.8" fill="#a1a1a8">{esc(fsub)}</text>')
        w(f'<rect x="{wx1+ww-76}" y="{fy+20}" width="50" height="28" rx="14" fill="#ffffff" fill-opacity="0.13"/>')
        w(f'<text x="{wx1+ww-51}" y="{fy+38}" text-anchor="middle" font-size="11.2" font-weight="600" fill="#f5f5f7">{esc(act_lbl)}</text>')
    w("</g>")

    # --- Bento Card 3: Scheduled Runs ---
    k_b3 = kf.span((12.94, 17.75), fade=0.38, dy=18)
    x2 = xs_b[2]
    w(f'<g {anim_style(k_b3)}>')
    w(f'<rect x="{x2}" y="{cy_b}" width="{cw}" height="{ch}" rx="22" fill="#131317" stroke="#ffffff" stroke-opacity="0.10" filter="url(#sh-sm)"/>')
    w(f'<text x="{x2+24}" y="{cy_b+36}" font-size="11" font-weight="600" letter-spacing="0.06em" fill="#8f8f99">{esc(s["b3_tag"])}</text>')
    w(f'<text x="{x2+24}" y="{cy_b+64}" font-size="20.5" font-weight="700" letter-spacing="-0.015em" fill="#f5f5f7">{esc(s["b3_h"])}</text>')
    w(f'<text x="{x2+24}" y="{cy_b+90}" font-size="12.8" fill="#94949e">{esc(s["b3_p1"])}</text>')
    w(f'<text x="{x2+24}" y="{cy_b+109}" font-size="12.8" fill="#94949e">{esc(s["b3_p2"])}</text>')

    wx2 = x2 + 18
    w(f'<rect x="{wx2}" y="{wy}" width="{ww}" height="{wh}" rx="16" fill="#0b0b0e" stroke="#ffffff" stroke-opacity="0.07"/>')
    sy = wy + 66
    w(f'<rect x="{wx2+14}" y="{sy}" width="{ww-28}" height="140" rx="15" fill="#1c1c21" stroke="#ffffff" stroke-opacity="0.12"/>')
    w(f'<circle cx="{wx2+30}" cy="{sy+25}" r="4" fill="#4da3ff"/>')
    w(f'<text x="{wx2+42}" y="{sy+29}" font-size="13.2" font-weight="600" fill="#f5f5f7">{esc(s["b3_t"])}</text>')
    w(f'<text x="{wx2+ww-28}" y="{sy+29}" text-anchor="end" font-size="11" fill="#a1a1a8">08:02</text>')
    w(f'<text x="{wx2+28}" y="{sy+58}" font-size="11.8" fill="#c8c8d0">{esc(s["b3_b1"])}</text>')
    w(f'<text x="{wx2+28}" y="{sy+77}" font-size="11.8" fill="#c8c8d0">{esc(s["b3_b2"])}</text>')
    w(f'<text x="{wx2+28}" y="{sy+116}" font-size="11" fill="#8e8e96">{esc(s["b3_f"])}</text>')
    w(f'<text x="{wx2+ww-28}" y="{sy+116}" text-anchor="end" font-size="11" font-weight="500" fill="#4da3ff">{esc(s["b3_more"])}</text>')

    sy2 = sy + 156
    w(f'<rect x="{wx2+14}" y="{sy2}" width="{ww-28}" height="44" rx="12" fill="#ffffff" fill-opacity="0.04" stroke="#ffffff" stroke-opacity="0.08"/>')
    w(f'<text x="{wx2+28}" y="{sy2+26.5}" font-size="11.8" font-weight="500" fill="#e5e5ea">{esc(s["b3_r2_l"])}</text>')
    w(f'<text x="{wx2+ww-28}" y="{sy2+26.5}" text-anchor="end" font-size="11" fill="#a1a1a8">{esc(s["b3_r2_r"])}</text>')
    w("</g>")
    w("</g>")  # end Scene 3

    # =========================================================================
    # SCENE 4: ZERO-KNOWLEDGE ARCHITECTURE & 1-LINE INSTALL (17.75 -> 21.85s)
    # =========================================================================
    k_s4 = kf.span((17.75, 21.75), fade=0.35, dy=14)
    w(f'<g {anim_style(k_s4)}>')
    w(f'<use href="#app-sq" x="{W/2 - 26}" y="116" width="52" height="52" filter="url(#sh-sm)"/>')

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
        w(f'<rect x="{nx}" y="{ny_a}" width="{nw}" height="{nh}" rx="15" fill="#ffffff" fill-opacity="{bg_op}" stroke="#ffffff" stroke-opacity="{bd_op}"/>')
        tx_n = nx + 20
        if is_mid:
            w(f'<g transform="translate({tx_n} {ny_a+15})">'
              f'<rect x="1.5" y="6.5" width="11" height="8" rx="1.6" fill="none" stroke="#32d15d" stroke-width="1.8"/>'
              f'<path d="M4 6.5V4.5a3 3 0 0 1 6 0v2" fill="none" stroke="#32d15d" stroke-width="1.8" stroke-linecap="round"/></g>')
            w(f'<text x="{tx_n+19}" y="{ny_a+28}" font-size="14.5" font-weight="600" fill="#f5f5f7">{esc(nt)}</text>')
        else:
            w(f'<text x="{tx_n}" y="{ny_a+28}" font-size="14.5" font-weight="600" fill="#f5f5f7">{esc(nt)}</text>')
        w(f'<text x="{tx_n}" y="{ny_a+49}" font-size="11.5" fill="#9696a0">{esc(ns)}</text>')

    for ax in (454, 785):
        w(f'<text x="{ax+19}" y="{ny_a+39}" text-anchor="middle" class="mono" font-size="14" fill="#6e6e78">──▶</text>')

    w(f'<text x="{W/2}" y="352" text-anchor="middle" font-size="44" font-weight="700" letter-spacing="-0.03em" fill="#f5f5f7">{esc(s["a5_h"])}</text>')
    w(f'<text x="{W/2}" y="392" text-anchor="middle" font-size="18" fill="#9898a2">{esc(s["a5_sub"])}</text>')

    # Command pill
    pw_cmd = 824
    w(f'<rect x="{(W-pw_cmd)/2}" y="434" width="{pw_cmd}" height="54" rx="14" fill="#131317" stroke="#ffffff" stroke-opacity="0.16" filter="url(#sh-sm)"/>')
    w(f'<text x="{W/2}" y="466.5" text-anchor="middle" class="mono" font-size="14.2" fill="#f5f5f7">'
      f'<tspan fill="#ff9f2e">$ </tspan>curl -fsSL https://raw.githubusercontent.com/Lewin671/remote-agent/main/install.sh | sh</text>')

    w(f'<text x="{W/2}" y="532" text-anchor="middle" font-size="12.8" fill="#7c7c86">{esc(s["a5_foot"])}</text>')
    w("</g>")

    # =========================================================================
    # SCENE 5: BRAND KEYNOTE LOCKUP (21.75 -> 24.65s -> loops into 0.0s)
    # =========================================================================
    k_s5 = kf.span((21.75, 24.65), fade=0.35, dy=14)
    w(f'<g {anim_style(k_s5)}>')
    w(f'<use href="#app-sq" x="{W/2 - 44}" y="156" width="88" height="88" filter="url(#sh-lg)"/>')
    w(f'<text x="{W/2}" y="280" text-anchor="middle" font-size="16" font-weight="600" fill="#9e9ea8">remote-agent</text>')
    w(f'<text x="{W/2}" y="346" text-anchor="middle" font-size="54" font-weight="700" letter-spacing="-0.032em" fill="#f5f5f7">{esc(s["a0_h"])}</text>')
    w(f'<text x="{W/2}" y="392" text-anchor="middle" font-size="19" fill="#94949e">{esc(s["a0_sub"])}</text>')

    # 3 Official CLI monochrome mark pills centered at x=640 (total width = 174+14+134+14+172 = 508 -> x0 = 386)
    pills = [
        (386, 174, "#m-claude", "Claude Code"),
        (574, 134, "#m-codex", "Codex"),
        (722, 172, "#m-agy", "Antigravity"),
    ]
    for px_p, pw_p, sym, lbl in pills:
        w(f'<rect x="{px_p}" y="438" width="{pw_p}" height="42" rx="21" fill="#ffffff" fill-opacity="0.06" stroke="#ffffff" stroke-opacity="0.12"/>')
        w(f'<use href="{sym}" x="{px_p+20}" y="450" width="17" height="17" fill="#f5f5f7"/>')
        w(f'<text x="{px_p+46}" y="464" font-size="14.5" font-weight="500" fill="#ebebf0">{lbl}</text>')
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
  .eye {{ font-size: 11.5px; font-weight: 600; letter-spacing: 0.09em; fill: #a1a1aa; }}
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
