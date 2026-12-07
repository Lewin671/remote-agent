// A session's live terminal with its toolbar and key bar (architecture §11;
// Android's term/TerminalPane.kt). Non-hot-path UI state (cards, toolbar copy,
// fit tracking, resized timer, reachability, unsent drafts) lives in clientcore.
import RACore
import RAProto
import SwiftUI

struct TerminalPane: View {
    let sessionId: String

    @Environment(AppModel.self) private var model
    @Environment(AccountContext.self) private var context
    @State private var terminal = RemoteTerminal()
    @State private var font = TerminalFont.preferred
    @State private var draftCopied = false

    private var ui: TerminalUiState { terminal.ui }
    private var active: Bool { ui.online && model.foreground }

    var body: some View {
        let ui = terminal.ui
        let history = terminal.history
        VStack(spacing: 0) {
            toolbar(ui)
            fontRow
            if let notice = ui.unsentDraftNotice, !ui.unsentDraftText.isEmpty {
                unsentDraftBanner(notice)
            }
            ZStack(alignment: .top) {
                TerminalScreen(terminal: terminal)
                    .overlay(alignment: .top) {
                        if ui.phase != .live && !history.reading {
                            ScrollView { notice(ui) }.scrollBounceBehavior(.basedOnSize)
                        }
                    }
                if history.open {
                    TerminalHistoryReader(
                        pages: history.pages, status: history.status, statusText: history.statusText,
                        canRetry: history.canRetry, canLoadEarlier: history.canLoadEarlier,
                        online: ui.phase == .live, entry: terminal.entryPull,
                        metrics: { (terminal.host.shownPoints, terminal.host.shownCell) },
                        offset: { terminal.host.horizontalOffset },
                        gridWidth: { terminal.host.gridWidth },
                        loadEarlier: { terminal.loadEarlier() }, retry: { terminal.retryHistory() },
                        leave: { terminal.leaveReading() }
                    )
                    .overlay(alignment: .bottomTrailing) { pill }
                } else if history.opening {
                    openingLine(statusText: history.statusText, canRetry: history.canRetry)
                }
            }
            TerminalKeyBar(enabled: ui.phase == .live, onKey: { terminal.send($0) }, onKeyboard: keyboard)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(TermColors.bg)
        .onAppear { start() }
        .onDisappear { terminal.dispose() }
        .onChange(of: ui.hasUi) { _, ready in
            guard ready else { return }
            syncReachability()
        }
        .onChange(of: active) { _, _ in
            guard ui.hasUi else { return }
            syncReachability()
        }
        .onChange(of: ui.waiting) { _, waiting in
            if ui.hasUi && !waiting && !ui.online && model.foreground { terminal.handleOffline() }
        }
        .onChange(of: ui.unsentDraftText) { _, _ in
            draftCopied = false
        }
        .terminalDebug(terminal, font: $font, reconnect: open)
    }

    private func syncReachability() {
        if !model.foreground { terminal.close() }
        else if ui.online {
            #if DEBUG
            if TerminalDebug.sample(terminal, demo: model.isDemo) { return }
            #endif
            terminal.connectIfNeeded()
        } else if !ui.waiting { terminal.handleOffline() }
    }

    private func start() {
        let (remote, app, sid, core, host) = (context.remote, model, sessionId, context.core, context.coreHost)
        let queue = SerialMainQueue()
        terminal.use(
            RemoteTerminal.Link(
                open: {
                    let machineId = await MainActor.run { core.sessions[sid]?.header.machineID ?? "" }
                    return try await remote.openTerminal(sid, listener: $0, terminalId: terminal.terminalId, machineId: machineId)
                },
                foreground: { app.foreground },
                hold: { app.holdTerminal($0) },
                release: { app.releaseTerminal($0) },
                reportStream: { id, kind, opened, uiArg, uiStr, uiDrafts in
                    queue.enqueue {
                        await host.sendTerminalStream(
                            terminalID: id, kind: kind, opened: opened,
                            uiArg: uiArg, uiStr: uiStr, uiDrafts: uiDrafts)
                    }
                },
                subscribeReopen: { id, handler in
                    let token = UUID()
                    let task = Task { await host.registerTerminalReopen(terminalID: id, token: token, handler: handler) }
                    return {
                        task.cancel()
                        Task { await host.unregisterTerminalReopen(terminalID: id, token: token) }
                    }
                },
                sendHistory: { id, kind, rawPage in
                    queue.enqueue {
                        await host.sendTerminalHistory(terminalID: id, kind: kind, rawPage: rawPage)
                    }
                },
                subscribeHistory: { id, onRequest, onUpdated in
                    let token = UUID()
                    queue.enqueue {
                        await host.registerTerminalHistory(
                            terminalID: id, token: token, onRequest: onRequest, onUpdated: onUpdated)
                    }
                    return {
                        queue.enqueue {
                            await host.unregisterTerminalHistory(terminalID: id, token: token)
                        }
                    }
                }),
            sessionId: sid)
        #if DEBUG
        if TerminalDebug.sample(terminal, demo: model.isDemo) { return }
        #endif
    }

    private func open() {
        #if DEBUG
        if TerminalDebug.sample(terminal, demo: model.isDemo) { return }
        #endif
        terminal.connect()
    }

    private func keyboard() {
        terminal.leaveReading()
        terminal.host.toggleKeyboard()
    }

    // MARK: The toolbar

    private func toolbar(_ ui: TerminalUiState) -> some View {
        let barText = renderCoreText(ui.toolbarText)
        let fitLabel = renderCoreText(ui.fitButtonLabel)
        return HStack(spacing: 8) {
            Text(barText).font(.footnote).ink(TermColors.tool)
                .lineLimit(2)
                .frame(maxWidth: .infinity, alignment: .leading)
            if !fitLabel.isEmpty {
                Button {
                    terminal.toggleFit()
                } label: {
                    Group {
                        if ui.fitted || ui.resizedElsewhere {
                            Text(fitLabel).font(.footnote.weight(.semibold)).ink(TermColors.link)
                        } else {
                            IconText("arrow.up.left.and.arrow.down.right", fitLabel, color: TermColors.link, style: .footnote.weight(.semibold))
                        }
                    }
                    .lineLimit(1).minimumScaleFactor(0.7)
                    .padding(.horizontal, 8)
                    .frame(minWidth: DS.minHit, minHeight: DS.minHit)
                    .contentShape(Rectangle())
                }
                .buttonStyle(PressStyle())
                .accessibilityHint(ui.fitted ? L10n.terminalIosRestoreHint() : L10n.terminalIosFitHint())
            }
        }
        .padding(.leading, 12).padding(.trailing, 4)
        .frame(minHeight: DS.minHit)
        .background(TermColors.bar)
        .bottomLine(TermColors.rule)
        .dynamicTypeSize(...DynamicTypeSize.accessibility1)
    }

    private func openingLine(statusText: PBCoreText?, canRetry: Bool) -> some View {
        HStack(spacing: 8) {
            Text(renderCoreText(statusText)).font(.footnote).ink(TermColors.tool)
            if canRetry {
                Button {
                    terminal.retryHistory()
                } label: {
                    Text(L10n.commonRetry()).font(.footnote.weight(.semibold)).ink(TermColors.link)
                        .padding(.vertical, 6)
                        .contentShape(Rectangle())
                }
                .buttonStyle(PressStyle())
                .accessibilityHint(L10n.terminalIosRetryHistory())
            }
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 12)
        .frame(minHeight: 26)
        .background(TermColors.bar)
        .bottomLine(TermColors.rule)
        .dynamicTypeSize(...DynamicTypeSize.accessibility1)
    }

    private var pill: some View {
        Button {
            terminal.leaveReading()
        } label: {
            Group {
                if terminal.hasNewOutput {
                    HStack(spacing: 6) {
                        Circle().fill(TermColors.link).frame(width: 7, height: 7)
                        Text(L10n.terminalFresh()).font(.subheadline.weight(.semibold)).ink(TermColors.fg)
                        SymbolImage("arrow.down", size: 15, color: TermColors.fg)
                    }
                } else {
                    IconText("arrow.down", L10n.terminalLive(), color: TermColors.fg, style: .subheadline.weight(.semibold))
                }
            }
            .lineLimit(1)
            .padding(.horizontal, 14).padding(.vertical, 9)
            .background(TermColors.key, in: Capsule())
            .overlay { Capsule().strokeBorder(TermColors.line, lineWidth: 1) }
            .compositingGroup()
            .shadow(color: .black.opacity(0.45), radius: 14, y: 4)
        }
        .buttonStyle(PressStyle())
        .padding(12)
        .accessibilityLabel(terminal.hasNewOutput ? L10n.terminalFreshLive() : L10n.terminalLive())
        .accessibilityHint(L10n.terminalIosLeaveHistory())
    }

    private var fontRow: some View {
        HStack(spacing: 20) {
            Text(L10n.terminalIosFont()).font(TerminalPane.fontStyle).ink(TermColors.dim).frame(maxWidth: .infinity, alignment: .leading)
            fontButton("A−", L10n.terminalIosFontSmaller(), font > TerminalFont.sizes.lowerBound) { setFont(font - 1) }
            Text("\(font)").font(TerminalPane.fontStyle).ink(TermColors.dim).accessibilityLabel(L10n.terminalIosFontValue(size: Int(font)))
            fontButton("A+", L10n.terminalIosFontLarger(), font < TerminalFont.sizes.upperBound) { setFont(font + 1) }
        }
        .lineLimit(1)
        .padding(.horizontal, 12)
        .frame(minHeight: 40)
        .background(TermColors.bar)
        .dynamicTypeSize(...DynamicTypeSize.accessibility1)
    }

    private func unsentDraftBanner(_ notice: PBCoreText) -> some View {
        HStack(spacing: 8) {
            Text(renderCoreText(notice))
                .font(.footnote)
                .ink(TermColors.fg)
                .frame(maxWidth: .infinity, alignment: .leading)
            Button {
                if terminal.copyUnsentDraft() { draftCopied = true }
            } label: {
                Text(draftCopied ? L10n.commonCopied() : L10n.commonCopy())
                    .font(.footnote.weight(.semibold))
                    .foregroundStyle(.black)
                    .padding(.horizontal, 10)
                    .frame(minHeight: 32)
                    .background(TermColors.fg, in: Capsule())
            }
            .buttonStyle(PressStyle())
            .accessibilityIdentifier("terminal.unsentDraft.copy")
            Button {
                terminal.dismissUnsentDraft()
            } label: {
                Text(L10n.commonClose())
                    .font(.footnote.weight(.semibold))
                    .ink(TermColors.fg)
                    .padding(.horizontal, 10)
                    .frame(minHeight: 32)
                    .background(TermColors.key, in: Capsule())
            }
            .buttonStyle(PressStyle())
            .accessibilityIdentifier("terminal.unsentDraft.close")
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(TermColors.bar)
        .bottomLine(TermColors.rule)
        .accessibilityElement(children: .contain)
        .accessibilityIdentifier("terminal.unsentDraft.banner")
        .dynamicTypeSize(...DynamicTypeSize.accessibility1)
    }

    private static let fontStyle: Font = .footnote

    private func fontButton(_ label: String, _ says: String, _ enabled: Bool, _ action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(label).font(TerminalPane.fontStyle.weight(.semibold)).ink(enabled ? TermColors.link : TermColors.tool)
                .fixedSize()
                .frame(minWidth: DS.minHit, minHeight: DS.minHit)
                .contentShape(Rectangle())
        }
        .buttonStyle(PressStyle())
        .disabled(!enabled)
        .accessibilityLabel(says)
    }

    private func setFont(_ points: Int) {
        font = min(max(points, TerminalFont.sizes.lowerBound), TerminalFont.sizes.upperBound)
        TerminalFont.preferred = font
        terminal.setFont(font)
    }

    // MARK: Not live

    private func notice(_ ui: TerminalUiState) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            switch ui.phase {
            case .connecting:
                IconText(Mark.progress, renderCoreText(ui.cardBody), color: TermColors.dim, style: .subheadline)
            case .confirm:
                Text(renderCoreText(ui.cardTitle)).font(.body.weight(.semibold)).ink(TermColors.fg)
                    .accessibilityAddTraits(.isHeader)
                Text(renderCoreText(ui.cardBody))
                    .font(.subheadline).ink(TermColors.dim)
                    .padding(.top, 6).padding(.bottom, 14)
                Btns {
                    Btn(L10n.terminalConfirmCloseAction(), kind: .secondary) { terminal.closeFromConfirm() }
                    Btn(L10n.terminalConfirmRebuildAction(), kind: .primary, enabled: ui.cardActionEnabled) {
                        if ui.cardActionEnabled { terminal.confirmRebuild() }
                    }
                }
            case .closed:
                Text(renderCoreText(ui.cardTitle)).font(.body.weight(.semibold)).ink(TermColors.fg)
                    .accessibilityAddTraits(.isHeader)
                Text(renderCoreText(ui.cardBody))
                    .font(.subheadline).ink(TermColors.dim)
                    .padding(.top, 6).padding(.bottom, 14)
                Btn(L10n.terminalReconnect(), kind: .primary, enabled: ui.cardActionEnabled) {
                    if ui.cardActionEnabled { open() }
                }
                let toggleLabel = renderCoreText(ui.detailsToggleLabel)
                if !toggleLabel.isEmpty {
                    Button {
                        terminal.toggleDetails()
                    } label: {
                        Text(toggleLabel).font(.footnote).ink(TermColors.link)
                            .frame(minHeight: DS.minHit, alignment: .leading)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(PressStyle())
                    if ui.detailsOpen {
                        Text(renderCoreText(ui.detailsText)).font(.footnote.monospaced()).ink(TermColors.dim).textSelection(.enabled)
                    }
                }
            case .live:
                EmptyView()
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(12)
        .background(TermColors.bar, in: RoundedRectangle(cornerRadius: DS.Radius.small, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: DS.Radius.small, style: .continuous).strokeBorder(TermColors.line, lineWidth: 1))
        .environment(\.colorScheme, .dark)
        .padding(12)
    }
}

/// Preserves FIFO order across fire-and-forget async actor calls from the main actor.
@MainActor
private final class SerialMainQueue {
    private var tail: Task<Void, Never>?

    func enqueue(_ operation: @escaping @Sendable () async -> Void) {
        let prev = tail
        tail = Task {
            await prev?.value
            await operation()
        }
    }
}
