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
    @State private var coreQueue = SerialMainQueue()
    @State private var font = TerminalFont.preferred
    @State private var draftCopied = false

    private var ui: TerminalUiState { terminal.ui }
    private static let offlineSymbol = "icloud.slash"
    private static let failedSymbol = "terminal"

    var body: some View {
        let ui = terminal.ui
        let history = terminal.history
        VStack(spacing: 0) {
            let barText = renderCoreText(ui.toolbarText)
            let fitLabel = renderCoreText(ui.fitButtonLabel)
            if !barText.isEmpty || !fitLabel.isEmpty {
                toolbar(ui, barText: barText, fitLabel: fitLabel)
                fontRow
            } else if !history.reading {
                statusStrip(ui)
            }
            if let notice = ui.unsentDraftNotice, !ui.unsentDraftText.isEmpty {
                unsentDraftBanner(notice)
            }
            ZStack(alignment: .top) {
                TerminalScreen(terminal: terminal)
                    .overlay {
                        if ui.phase != .live && ui.phase != .paused && !history.reading {
                            statusOverlay(ui)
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
                    .overlay(alignment: .bottom) {
                        pill.padding(.bottom, TerminalKeyBar.height + 4)
                    }
                } else if history.opening {
                    openingLine(statusText: history.statusText, canRetry: history.canRetry)
                }
            }
            .overlay(alignment: .bottom) {
                TerminalKeyBar(
                    enabled: ui.phase == .live,
                    keyboardUp: terminal.keyboard,
                    onKey: { terminal.send($0) },
                    onKeyboard: keyboard
                )
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(TermColors.bg)
        .onAppear { start() }
        .onDisappear { terminal.dispose() }
        .onChange(of: model.foreground) { _, fg in
            guard ui.hasUi else { return }
            if !fg { terminal.close() }
            else {
                #if DEBUG
                if TerminalDebug.sample(terminal, demo: model.isDemo) { return }
                #endif
                terminal.connectIfNeeded()
            }
        }
        .onChange(of: ui.online) { _, online in
            if ui.hasUi && !online && !ui.waiting && model.foreground { terminal.handleOffline() }
        }
        .onChange(of: ui.waiting) { _, waiting in
            if ui.hasUi && !waiting && !ui.online && model.foreground { terminal.handleOffline() }
        }
        .onChange(of: ui.unsentDraftText) { _, _ in
            draftCopied = false
        }
        .terminalDebug(terminal, font: $font, reconnect: open)
    }

    private func start() {
        let (remote, app, sid, core, host, queue, terminalID) = (
            context.remote, model, sessionId, context.core, context.coreHost, coreQueue, terminal.terminalId
        )
        #if DEBUG
        let demoSample = model.isDemo
        #else
        let demoSample = false
        #endif
        terminal.use(
            RemoteTerminal.Link(
                open: {
                    let machineId = await MainActor.run { core.sessions[sid]?.header.machineID ?? "" }
                    return try await remote.openTerminal(sid, listener: $0, terminalId: terminalID, machineId: machineId)
                },
                foreground: { app.foreground },
                hold: { app.holdTerminal($0) },
                release: { app.releaseTerminal($0) },
                reportStream: { event in
                    queue.enqueue { await host.sendTerminalStream(event) }
                },
                subscribeReopen: { id, handler in
                    let token = UUID()
                    queue.enqueue { await host.registerTerminalReopen(terminalID: id, token: token, handler: handler) }
                    return {
                        queue.enqueue { await host.unregisterTerminalReopen(terminalID: id, token: token) }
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
            sessionId: sid,
            autoStart: !demoSample)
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

    private func toolbar(_ ui: TerminalUiState, barText: String, fitLabel: String) -> some View {
        HStack(spacing: 8) {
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

    private var capsuleBg: Color { PalettesGenerated.resolve(DS.palette, dark: true).pop.opacity(0.88) }

    /// Non-blocking status strip rendered in the top toolbar slot ABOVE `TerminalScreen`
    /// so row 1 and the bottom input line of the terminal are never covered.
    @ViewBuilder
    private func statusStrip(_ ui: TerminalUiState) -> some View {
        let showCapsule = ui.phase == .reconnecting ||
            (ui.frameReceived && (ui.phase == .waitingMachine || ui.phase == .ended))
        let showFailedBar = ui.phase == .failed && ui.frameReceived
        if showCapsule {
            HStack {
                Spacer(minLength: 0)
                statusCapsule(renderCoreText(ui.statusMessage), spinning: ui.phase == .reconnecting)
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 12).padding(.vertical, 8)
            .background(TermColors.bar)
            .bottomLine(TermColors.rule)
        } else if showFailedBar {
            let msg = renderCoreText(ui.statusMessage)
            let toggleLabel = renderCoreText(ui.detailsToggleLabel)
            VStack(alignment: .leading, spacing: 0) {
                HStack(spacing: 8) {
                    Text(msg)
                        .font(.footnote)
                        .ink(TermColors.fg.opacity(0.88))
                        .lineLimit(1)
                        .truncationMode(.tail)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    if !toggleLabel.isEmpty {
                        Button {
                            terminal.toggleDetails()
                        } label: {
                            Text(toggleLabel)
                                .font(.footnote)
                                .ink(TermColors.link)
                                .padding(.horizontal, 6)
                                .frame(minHeight: 30)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(PressStyle())
                    }
                    Button {
                        if ui.actionEnabled { open() }
                    } label: {
                        Text(L10n.commonRetry())
                            .font(.footnote.weight(.semibold))
                            .foregroundStyle(.black)
                            .padding(.horizontal, 12)
                            .frame(minHeight: 30)
                            .background(TermColors.fg.opacity(ui.actionEnabled ? 0.92 : 0.35), in: Capsule())
                    }
                    .buttonStyle(PressStyle())
                    .disabled(!ui.actionEnabled)
                }
                .padding(.leading, 12).padding(.trailing, 8).padding(.vertical, 7)
                if ui.detailsOpen, ui.detailsText != nil {
                    Text(renderCoreText(ui.detailsText))
                        .font(.caption.monospaced())
                        .ink(TermColors.dim)
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 12).padding(.vertical, 8)
                        .background(Color.black.opacity(0.22))
                }
            }
            .background(TermColors.bar)
            .bottomLine(TermColors.rule)
        }
    }

    @ViewBuilder
    private func statusOverlay(_ ui: TerminalUiState) -> some View {
        let dimmed = ui.frameReceived && (
            ui.phase == .waitingMachine || ui.phase == .reconnecting || ui.phase == .failed || ui.phase == .confirmRebuild
        )
        ZStack {
            if dimmed {
                Color.black.opacity(0.26).ignoresSafeArea()
            }
            switch ui.phase {
            case .connecting:
                VStack(spacing: 10) {
                    ProgressView().tint(TermColors.dim)
                    Text(renderCoreText(ui.statusMessage))
                        .font(.footnote)
                        .ink(TermColors.dim)
                        .multilineTextAlignment(.center)
                }
                .padding(24)
            case .waitingMachine:
                if !ui.frameReceived {
                    let msg = renderCoreText(ui.statusMessage)
                    VStack(spacing: 10) {
                        SymbolImage(Self.offlineSymbol, size: 28, color: TermColors.dim.opacity(0.65))
                        Text(msg).font(.footnote).ink(TermColors.dim).multilineTextAlignment(.center)
                    }
                    .padding(24)
                }
            case .ended:
                if !ui.frameReceived {
                    Text(renderCoreText(ui.statusMessage)).font(.footnote).ink(TermColors.dim).multilineTextAlignment(.center).padding(24)
                }
            case .confirmRebuild:
                VStack {
                    Spacer(minLength: 0)
                    VStack(alignment: .leading, spacing: 0) {
                        Text(renderCoreText(ui.statusTitle)).font(.body.weight(.semibold)).ink(TermColors.fg)
                            .accessibilityAddTraits(.isHeader)
                        Text(renderCoreText(ui.statusMessage))
                            .font(.subheadline).ink(TermColors.dim)
                            .padding(.top, 6).padding(.bottom, 14)
                        Btns {
                            Btn(L10n.terminalConfirmCloseAction(), kind: .secondary) { terminal.closeFromConfirm() }
                            Btn(L10n.terminalConfirmRebuildAction(), kind: .primary, enabled: ui.actionEnabled) {
                                if ui.actionEnabled { terminal.confirmRebuild() }
                            }
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(14)
                    .background(TermColors.bar, in: RoundedRectangle(cornerRadius: DS.Radius.small, style: .continuous))
                    .overlay(RoundedRectangle(cornerRadius: DS.Radius.small, style: .continuous).strokeBorder(TermColors.line, lineWidth: 1))
                    .environment(\.colorScheme, .dark)
                    .padding(12)
                }
            case .failed:
                if !ui.frameReceived {
                    let msg = renderCoreText(ui.statusMessage)
                    VStack(spacing: 8) {
                        SymbolImage(Self.failedSymbol, size: 28, color: TermColors.fg.opacity(0.42))
                            .padding(.bottom, 2)
                        Text(renderCoreText(ui.statusTitle))
                            .font(.body.weight(.semibold))
                            .ink(TermColors.fg)
                            .multilineTextAlignment(.center)
                            .accessibilityAddTraits(.isHeader)
                        Text(msg)
                            .font(.footnote)
                            .ink(TermColors.dim)
                            .multilineTextAlignment(.center)
                            .lineLimit(2)
                            .frame(maxWidth: 300)
                        Button {
                            if ui.actionEnabled { open() }
                        } label: {
                            Text(L10n.commonRetry())
                                .font(.subheadline.weight(.semibold))
                                .foregroundStyle(.black)
                                .padding(.horizontal, 22)
                                .frame(minWidth: 104, minHeight: 38)
                                .background(TermColors.fg.opacity(ui.actionEnabled ? 0.92 : 0.35), in: Capsule())
                        }
                        .buttonStyle(PressStyle())
                        .disabled(!ui.actionEnabled)
                        .padding(.top, 6)
                        let toggleLabel = renderCoreText(ui.detailsToggleLabel)
                        if !toggleLabel.isEmpty {
                            Button {
                                terminal.toggleDetails()
                            } label: {
                                Text(toggleLabel)
                                    .font(.footnote)
                                    .ink(TermColors.link)
                                    .padding(.horizontal, 12)
                                    .frame(minHeight: 36)
                                    .contentShape(Rectangle())
                            }
                            .buttonStyle(PressStyle())
                            if ui.detailsOpen {
                                Text(renderCoreText(ui.detailsText))
                                    .font(.caption.monospaced())
                                    .ink(TermColors.dim)
                                    .textSelection(.enabled)
                                    .frame(maxWidth: 320, alignment: .leading)
                                    .padding(.horizontal, 12).padding(.vertical, 8)
                                    .background(Color.white.opacity(0.06), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                                    .overlay(RoundedRectangle(cornerRadius: 10, style: .continuous).strokeBorder(Color.white.opacity(0.1), lineWidth: 0.5))
                            }
                        }
                    }
                    .padding(24)
                }
            case .reconnecting, .live, .paused, .UNRECOGNIZED:
                EmptyView()
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private func statusCapsule(_ message: String, spinning: Bool) -> some View {
        HStack(spacing: 7) {
            if spinning {
                ProgressView().controlSize(.mini).tint(TermColors.fg.opacity(0.85))
            } else {
                Circle().fill(TermColors.fg.opacity(0.55)).frame(width: 6, height: 6)
            }
            Text(message)
                .font(.caption)
                .ink(TermColors.fg.opacity(0.9))
                .lineLimit(1)
                .truncationMode(.tail)
        }
        .padding(.horizontal, 12).padding(.vertical, 6)
        .background(capsuleBg, in: Capsule())
        .overlay(Capsule().strokeBorder(Color.white.opacity(0.14), lineWidth: 0.5))
        .shadow(color: .black.opacity(0.35), radius: 10, y: 3)
        .padding(.horizontal, 12)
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
