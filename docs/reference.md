# Reference

English · [简体中文](reference.zh-CN.md)

The details behind the [README](../README.md): the components, everyday commands, the security model, downloads and verification, and updating. To set up your own relay, see the [self-hosting guide](self-hosting.md).

## Components

| Component | Runs on | Role |
|---|---|---|
| **Daemon** (`remote-agent`) | Each computer with your code — macOS or Linux | Hosts agent sessions in tmux, reads their transcripts, relays approvals through CLI hooks, injects input. The same binary is the command-line interface. |
| **Relay** (`remote-agent-server`) | A Linux server you control | Authenticates devices, stores and forwards ciphertext, sends push notifications. Cannot read content. |
| **Web client** | Any static HTTPS host | Installable PWA: conversation view, live terminal, approvals, Web Push. |
| **Android app** | Android 8.0 or later | Native client with a native terminal and approvals from the notification; can be the sole account authority (pairing, removal, lease renewal and recovery), like Web and iOS. |
| **iOS app** (preview) | iPhone and iPad, iOS 17 or later | Native SwiftUI client with a native terminal, approvals and images. Available on the [US App Store](https://apps.apple.com/us/app/remote-agent/id6831608344); see [Status and limitations](../README.md#status-and-limitations). |

The client that creates the account holds the account root; the relay holds none. Devices added later join through an authority-signed membership and receive content-key grants, not the root. The optional root (`account secret`) remains account-signing and offline backup material; current clients no longer decrypt pre-protocol-10 history with it. Devices join by scanning a QR code or entering a pairing code, and both sides confirm a short emoji sequence before keys are exchanged.

## Commands

Sessions started from a client and sessions started in a terminal are the same kind of session. From the command line:

| Command | Purpose |
|---|---|
| `remote-agent codex` / `remote-agent claude` / `remote-agent agy` | Start a session in the current directory and attach to it |
| `remote-agent models [codex\|claude\|agy] [--json]` | List available models, valid effort levels, Antigravity Orchestrator planners/executors, and this computer's effective new-session defaults |
| `remote-agent session create [flags] [-- args]` | Start a session in the background and print its ID (`--agent`, `--cwd`, `--model`, `--effort`, `--planner`, `--executor`, `--mode`, `--standard-context`, `--swarm`, `--title`, `--prompt`, `--login-shell`; see `remote-agent session create help`) |
| `remote-agent session list [-a] [--json]` | List sessions (`remote-agent session get ID [--json]` inspects one; IDs may be shortened to any unique prefix) |
| `remote-agent session attach ID` | Attach to a running session |
| `remote-agent session send [--queue] [--swarm] ID TEXT` | Send a message without attaching (`-` reads stdin; `--queue` waits for the current turn to end; `--swarm` starts Antigravity Swarm mode for `agy` sessions) |
| `remote-agent session events ID -f [--json]` | Follow a session's events (for approvals, questions, model/mode changes, stop/resume/fork, see `remote-agent session help`) |
| `remote-agent schedule OPERATION` | Manage persistent scheduled tasks on this computer (see `remote-agent schedule help`) |
| `remote-agent doctor` | Check that the installed CLIs behave as remote-agent expects. The daemon runs it by itself after a CLI is upgraded; exit status 3 means a check failed, 1 that the check could not be made |
| `remote-agent account join --server URL --code CODE` | Join an account with the code shown by the current authority |
| `remote-agent account secret` | Print retained root backup material; it cannot enroll a device, recover management, or make retired history readable in current clients |

`remote-agent --help` lists every command.

### CLI vs built-in MCP

Both surfaces talk to the same local daemon over `daemon.sock`, with distinct roles:

| Surface | Scope | Responsibility |
|---|---|---|
| **`remote-agent` CLI** | Machine-wide | Complete local control for terminals, scripts and authorized orchestrating agents: create, list, inspect, steer, approve, rename, resume or stop any session, and manage all scheduled tasks on this computer. |
| **`remote-agent mcp`** (`remote_agent`) | Bound to one session (`RA_SESSION`) | Automatically injected into every managed session without modifying global or repository config. Exposes only turn- and conversation-bound tools (`send_file` for offering downloadable file cards in that conversation, `notify_user` during a scheduled run, and delegated `schedule_*` within the session's project and permission scope). |

## Security model

The relay is untrusted. The current authority is a Client member (Web, Android or iOS) and signs membership states with its device key; every device signs its own envelopes. Adding a device is started and approved only on the current authority, after both sides compare four symbols. Removal rotates the content key and the relay revokes the removed device as soon as it receives the new state; the relay retains the encrypted archive; deleting computer records is a separate confirmed action. Retained devices install the new state in the background within 60 seconds. A removed device cannot decrypt new content; it also cannot authorize new control once the removing executor has installed the new state, at worst when its previous head's 72-hour lease expires if the relay withholds the removal.

Retained endpoints, their OS/client code, randomness and local security state must remain trusted and must not be rolled back. Already downloaded content cannot be erased. The current authority cannot be removed normally and there is no second authority. Its membership lease lasts at most 72 hours: open the authority daily and check its actual expiry time; when it expires, controls and new content uploads pause; stored history and the local CLI remain available. A recovery code transfers management to a new client after 48 hours, during which the current authority can veto; the recovery state removes the current authority from membership. The code is an emergency authority credential: it does not directly decrypt stored ciphertext, but successful recovery gives control of retained computers; a malicious relay holding it can bypass the delay. Normal transfer uses a handoff approved by the current authority and preserves reachable history. Retained computers keep running and re-publish their current session metadata, keys and current-state snapshots under the new content key, so live sessions reappear; older history stays readable only on devices that already had it. Pre-protocol-10 version-1 history and images are no longer readable in current clients; an explicit unsupported-format error is shown. See the [full security boundary](scope.md#设备加入与移除) and [protocol 10 upgrade steps](self-hosting.md#upgrading-to-the-phone-authority-protocol-10).

Any Client can be the sole authority; a Machine cannot. On Web, clearing site data or switching browsers loses the management key. Save the recovery code offline; persistent-storage permission is not a backup. Daily use of a native app is recommended. iOS has no background security notifications: open it daily to check recovery requests. Web Push delivery is also not guaranteed. Scheduled notifications show locally decrypted task names and summaries by default; Web notifications may also show them on the lock screen. See the [notification boundary](scope.md#4-信任边界).

| Data | Visible to the relay |
|---|---|
| Messages, tool calls, terminal output, approval requests, images | No |
| Project names, paths, git remotes, session titles, machine names | No |
| Private account/device keys, the recovery code, content and session keys | No |
| Device, machine and session IDs, public keys, membership, state epochs and lease times, timestamps, ciphertext sizes | Yes — public signed states and routing metadata |
| Whether and when a session ended | Yes |
| Your devices' IP addresses | Yes — as to any server |

The web client is deliberately **not** served by the relay: a compromised relay could otherwise replace the page's JavaScript and defeat the encryption. Host it elsewhere, such as Cloudflare Pages. Report vulnerabilities privately through [GitHub security advisories](https://github.com/Lewin671/remote-agent/security/advisories/new), not in public issues.

## Downloads and verification

Install the iOS preview from the [US App Store](https://apps.apple.com/us/app/remote-agent/id6831608344) (iPhone and iPad, iOS 17+). It is distributed separately from GitHub Releases and may have a different product version.

Each [GitHub release](https://github.com/Lewin671/remote-agent/releases/latest) ships the following components at the same version:

| File | Contents | Platforms |
|---|---|---|
| `remote-agent-vX.Y.Z-<os>-<arch>.tar.gz` | Daemon and command line, plus `remote-agent-service` for running it in the background | macOS and Linux, arm64 and amd64 |
| `remote-agent-server-vX.Y.Z-linux-<arch>.tar.gz` | Relay, with a Docker Compose setup that includes HTTPS | Linux, arm64 and amd64 |
| `remote-agent-web-vX.Y.Z.tar.gz` | Web client as static files | Any HTTPS static host |
| `remote-agent-vX.Y.Z.apk` | Android app | Android 8.0 and later |
| `SHA256SUMS` | Checksums of all of the above | |

`install.sh` selects the right file, verifies it against `SHA256SUMS`, and installs without root. To inspect it first, download it, read it, and run it with `sh install.sh`. To verify a download by hand:

```sh
sha256sum --check --ignore-missing SHA256SUMS   # macOS: shasum -a 256 --check --ignore-missing SHA256SUMS
```

The Android app is always signed with the same key. Its certificate's SHA-256 fingerprint:

```
8f:ea:c3:68:de:87:29:d5:25:ca:65:f7:40:36:83:27:17:76:68:af:e3:de:06:2a:df:09:3e:df:89:3f:20:cc
```

## Updating

- **iOS app:** update through the App Store.
- **Android app:** updates itself from this repository's releases — **Settings › Version**.
- **Daemon:** `remote-agent update check`, `remote-agent update`, and `remote-agent update status`. Automatic updates are off by default; enable them per computer with `remote-agent update auto enable --time 04:00` (local time) and disable them with `remote-agent update auto disable`. The updater verifies size and SHA-256 over HTTPS, swaps the binary atomically, keeps tmux sessions running, and rolls back if the new daemon fails to start. Upgrades that change the protocol or stored data are not applied automatically; follow the release notes instead.
- **Relay and web client:** rerun the installer for the new version.

## Source tree

| Path | Contents |
|---|---|
| `cmd/remote-agent`, `cmd/remote-agent-server` | Entry points of the daemon/CLI and the relay (Go) |
| `internal/` | Go packages: daemon, relay server, encryption, Codex, Claude Code and Antigravity integration, updater |
| `proto/`, `gen/` | Protocol definitions (Protocol Buffers, Connect) and generated code |
| `web/` | Web client (TypeScript, React, Vite) |
| `android/`, `ios/` | Native clients (Kotlin with Jetpack Compose; Swift with SwiftUI) |
| `deploy/` | Container image and the self-hosting templates shipped with the relay |
| `scripts/` | Build, test, release and deployment tooling |
| `docs/` | Scope, architecture, measurements of external tools, plan and acceptance records |

To build and run from source, see the [development guide](development.md) (in Chinese).
