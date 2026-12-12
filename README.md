<div align="center">

<img src="web/public/icon-192.png" width="76" height="76" alt="remote-agent icon">

# remote-agent

**Your coding agents on your computer — controlled from your phone.**

Drive **Claude Code**, **Codex**, and **Antigravity** running natively in `tmux` on your Mac or Linux<br>from Web, Android, or iOS. End-to-end encrypted and self-hostable.

[Try in 60s](#quick-start-on-the-public-relay) · [Self-host](#host-your-own) · [How it works](#how-it-works) · [Comparison](#how-it-compares) · [FAQ](#faq) · [Reference](docs/reference.md) · [简体中文](README.zh-CN.md)

[![Latest release](https://img.shields.io/github/v/release/Lewin671/remote-agent?label=release&color=1d1d1f)](https://github.com/Lewin671/remote-agent/releases/latest) [![License: AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-0066cc)](LICENSE) [![Android APK](https://img.shields.io/badge/Android-Download_APK-248a3d?logo=android&logoColor=white)](https://github.com/Lewin671/remote-agent/releases/latest) [![US App Store](https://img.shields.io/badge/App_Store-iOS_Preview-0066cc?logo=apple&logoColor=white)](https://apps.apple.com/us/app/remote-agent/id6831608344)

<br>

<img src="docs/assets/keynote.webp" width="920" alt="Product tour: Start a Claude Code, Codex, or Antigravity task in tmux on your Mac or Linux computer; approve permission requests with one tap on your phone over an end-to-end encrypted relay; switch instantaneously to the live tmux terminal fitted to your phone screen; receive push notifications, exchange 100 MiB files, and run scheduled tasks.">

</div>

---

## Why remote-agent?

Start a refactor at your desk, walk away, approve `go test` from the train, and sit back down at your keyboard to the **exact same session**.

| The Real CLI, Not a Wrapper | Designed for a Phone Screen | Zero-Knowledge Privacy |
|---|---|---|
| Runs [Claude Code](https://github.com/anthropics/claude-code), [Codex CLI](https://github.com/openai/codex), and Antigravity (`agy`) natively inside `tmux` on macOS or Linux — using your existing CLI login, hooks, MCP servers, and local tools. | Follow clean chat replies and diffs, tap **Allow** on permission cards, exchange 100 MiB files, and schedule runs — or flip to the live `tmux` screen in one tap. | Everything is encrypted on your devices before leaving the machine. The relay only forwards ciphertext, with no open ports, public IP, or VPN required. |

## Quick start on the public relay

You can try `remote-agent` in about a minute using the maintainer's public relay before hosting your own.

### 1. Create an account on your phone or browser

Open one of the clients, create an account, and **save the one-time recovery code offline**:

- **Web (PWA, iPhone & Desktop):** [remote-agent.top](https://remote-agent.top) *(on iPhone, tap Share › Add to Home Screen for Web Push)*
- **Android (8.0+):** Download the `.apk` under **Assets** in the [latest release](https://github.com/Lewin671/remote-agent/releases/latest)
- **iOS Preview (17+):** [US App Store](https://apps.apple.com/us/app/remote-agent/id6831608344) *(iPhone & iPad)*

Then open **Settings › Add device** in that client to get a pairing code.

### 2. Connect your Mac or Linux computer

**Option A — Let your coding agent set it up for you (easiest)**

Paste this prompt into Claude Code, Codex, or Antigravity on your computer (`tmux` 3.2+ required):

```text
Install remote-agent on this computer by following
https://github.com/Lewin671/remote-agent#quick-start-on-the-public-relay
Run the installer and `remote-agent-service install`, then stop and ask me for
the pairing code before running `remote-agent account join`.
```

**Option B — Run four commands in your terminal**

```sh
curl -fsSL https://raw.githubusercontent.com/Lewin671/remote-agent/main/install.sh | sh
remote-agent-service install                                                         # keep daemon running in background
remote-agent account join --server https://relay.remote-agent.top --code <PAIR_CODE>
remote-agent claude                                                                  # or: remote-agent codex / agy
```

Your terminal session now appears live on your phone.

> [!NOTE]
> `relay.remote-agent.top` and `remote-agent.top` are run by the maintainer for evaluation. Traffic is still end-to-end encrypted, though using the hosted web page trusts the maintainer's copy of that static bundle. Limits: up to 8 devices, 2 computers, and 200 sessions per account, with no uptime SLA. For full sovereignty, [host your own](#host-your-own).

## What you can do from your phone

| Capability | Details |
|---|---|
| **Follow & steer** | Read replies, reasoning summaries, tool calls, and diffs cleanly formatted for mobile. Send follow-ups, queue messages, interrupt, compact context, or switch model and effort where supported. |
| **One-tap approvals** | Command permissions, agent questions, and execution plans appear as focused bottom cards (`Allow` / `Deny` or multiple-choice). Long commands require scrolling to the end before `Allow` unlocks. On Android, approve short commands straight from the notification. |
| **Live `tmux` terminal** | View and type in the real `tmux` screen at any time — auto-fitted to your phone's width with a tactile bar for `Esc`, `Tab`, `Ctrl+C`, and arrow keys. |
| **Images & 100 MiB files** | Attach screenshots, photos, or any file (up to 100 MiB, 6 per message). Agents can also offer generated reports, videos, or archives back to your phone as downloadable cards via `send_file`. |
| **Multi-machine sessions** | Launch Claude Code, Codex, or Antigravity in any project across your paired computers, inspect computer disk/memory status, and track CLI quota or token output speed. |
| **Scheduled runs** | Run prompts once, on an interval, or on a daily/weekly calendar — either in a fresh session or resuming an existing conversation — with unread result summaries in a dedicated inbox. |
| **Push notifications** | Get alerted via Web Push or Android push when a turn finishes, an approval is waiting, a scheduled run completes, or disk space runs low. |
| **Built-in MCP tools** | Managed sessions automatically get session-scoped MCP tools (`send_file`, `notify_user`, and `schedule_*`) without modifying your global or repo config. |

## How it works

```text
┌─────────────────────────────┐         ciphertext only          ┌─────────────────────────────┐
│  Your Mac or Linux          │ ◄══════ Relay (HTTPS/WS) ══════► │  Web · Android · iOS        │
│  remote-agent + tmux        │ ◄── optional WebRTC direct ────► │  Holds authority & keys     │
│  claude · codex · agy       │    end-to-end encrypted (E2EE)   │  Decrypts locally           │
└─────────────────────────────┘                                  └─────────────────────────────┘
         outbound only                                                    outbound only
   (no open ports or VPN)
```

1. **Daemon on your computer (`remote-agent`):** A single Go binary runs each CLI natively in `tmux`, follows its transcripts and hooks, and encrypts every payload before it leaves the machine. Because it dials out to the relay, you never open inbound ports or configure a VPN.
2. **Untrusted relay (`remote-agent-server`):** Authenticates devices and stores/forwards ciphertext. It never holds decryption keys and cannot read prompts, code, terminal output, file contents, or project paths.
3. **Clients (`Web PWA`, `Android`, `iOS preview`):** Decrypt locally on your device. Where network conditions allow (such as IPv6 or LAN), peers can upgrade to an end-to-end authenticated WebRTC direct path automatically and fall back to the relay seamlessly.

The client that creates the account acts as its sole **authority** and signs device membership with its hardware/local key; new devices join via pairing code after verifying four symbols, removing a device rotates content keys immediately, and remote control is bounded by a 72-hour lease. Full details in [Reference › Security model](docs/reference.md#security-model).

## Host your own

Self-hosting requires three lightweight pieces: the **relay** on a Linux server, the **web client** on a static HTTPS host (kept separate from the relay so a compromised relay cannot swap client JavaScript), and the **daemon** on your computer. Full walkthrough in the [self-hosting guide](docs/self-hosting.md).

**1. Relay** — on a Linux server with Docker and a domain pointing to it:

```sh
curl -fsSL https://raw.githubusercontent.com/Lewin671/remote-agent/main/install.sh | sh -s -- server
# Edit remote-agent-server/.env to set RELAY_DOMAIN and ALLOWED_ORIGINS, then:
cd remote-agent-server && docker compose up -d --build
```

**2. Web client** — static files deployed to Cloudflare Pages or any HTTPS static host:

```sh
curl -fsSL https://raw.githubusercontent.com/Lewin671/remote-agent/main/install.sh | sh -s -- web
npx wrangler pages deploy remote-agent-web --project-name <your-project>
```

> [!IMPORTANT]
> Put the relay and web client under the **same registrable domain** (for example `ra.example.com` and `app.example.com`). Content blockers such as AdGuard drop cross-site WebSockets, causing the web client to sign in without connecting.

**3. Computer** — macOS or Linux with `tmux` 3.2+ and a signed-in CLI:

```sh
curl -fsSL https://raw.githubusercontent.com/Lewin671/remote-agent/main/install.sh | sh
remote-agent-service install
remote-agent account join --server https://ra.example.com --code <PAIR_CODE>
remote-agent codex                                          # or: remote-agent claude / agy
```

Create your account in a client first (using the relay's setup token), grab a pairing code from **Settings › Add device**, and join your computer.

## How it compares

| | remote-agent | Phone SSH + tmux | Claude Code Remote Control |
|---|---|---|---|
| **Supported agents** | Claude Code, Codex, and Antigravity | Any CLI | Claude Code only |
| **Mobile experience** | Native chat, approval cards, push notifications, files, schedules + live terminal | Raw terminal only | Chat in the Claude app or on claude.ai |
| **Network setup** | Zero inbound setup (outbound HTTPS/WS + optional direct WebRTC) | SSH reachability / VPN / tailnet required | Zero inbound setup (outbound to Anthropic) |
| **Where traffic goes** | Your relay or public relay — **ciphertext only** | Direct SSH tunnel | Anthropic's servers |
| **Session lifetime** | Persists in `tmux`; survives closing terminal or phone app | Persists in `tmux` | Ends if the local Claude Code process exits |
| **Open source & self-hosted** | Yes (AGPL-3.0) | Yes | No |

## FAQ

**Does it use API keys, and does it cost anything extra?**
No extra cost. `remote-agent` drives the CLI you are already signed in to on your computer, so usage counts toward your existing Claude, Codex, or Antigravity subscription/key. `remote-agent` itself makes zero model calls and is free under AGPL-3.0.

**Can the relay read my source code, prompts, or file names?**
No. Messages, tool output, terminal streams, images, files, project names, machine names, and directory paths are all encrypted end-to-end on your devices. The relay sees only opaque IDs, public keys, timestamps, ciphertext sizes, and IP addresses. See [what the relay can see](docs/reference.md#security-model).

**Can I type on my computer and my phone in the same session?**
Yes. Starting a session with `remote-agent claude`, `remote-agent codex`, or `remote-agent agy` (or attaching via `remote-agent session attach <id>`) attaches to the exact `tmux` session shown on your phone. Input from any device goes into the same session in arrival order.

**What happens if my phone loses signal or I close the app?**
The agent keeps running inside `tmux` on your computer. When your phone reconnects, it catches up from encrypted snapshots and events automatically. If the computer sleeps, the CLI pauses with the OS; if the daemon restarts, it reattaches to running `tmux` sessions.

**Does the daemon run on Windows?**
Not natively — the daemon runs on **macOS** and **Linux** (arm64 and amd64).

## Status and limitations

- **Pre-1.0:** Upgrade relay, daemon, and clients together and check release notes; protocol or storage format updates may require re-pairing or clearing local state.
- **Client UI language:** The client interface currently defaults to **Simplified Chinese** (bilingual localization infrastructure is underway).
- **Antigravity session controls:** Model and reasoning effort for Antigravity (`agy`) are chosen when creating a session.
- **iOS preview:** Available on the [US App Store](https://apps.apple.com/us/app/remote-agent/id6831608344) (iOS 17+, iPhone & iPad) or built from source with Xcode; native iOS push notifications are not yet implemented (use the Web PWA added to Home Screen if you need iOS Web Push).
- **Android push on self-hosted relays:** The prebuilt release APK receives FCM push only via the maintainer's relay; on a self-hosted relay, use the Web PWA's Web Push (or build the APK with your own Firebase config).
- **Single-user accounts:** One account belongs to one person across their devices; a single relay can host many independent accounts.

## Documentation

- **[Reference](docs/reference.md)** — Components, CLI & MCP commands, security model, SHA-256 verification, and updates
- **[Self-hosting guide](docs/self-hosting.md)** — Production setup for the relay, web client, and daemon
- **[Development](docs/development.md)** — Building, testing, and running from source *(in Chinese)*
- **[AGENTS.md](AGENTS.md)** — Contributor and coding-agent guidelines *(in Chinese)*
- **Issues & Security** — Report bugs in [Issues](https://github.com/Lewin671/remote-agent/issues) *(never paste keys, tokens, pairing codes, or raw logs)* · Report vulnerabilities privately via [Security Advisories](https://github.com/Lewin671/remote-agent/security/advisories/new)

## License

[AGPL-3.0](LICENSE). If you run a modified version as a network service, you must make its complete source code available to that service's users.
