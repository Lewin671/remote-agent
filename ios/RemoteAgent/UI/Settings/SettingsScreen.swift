import RACore
import RAProto
import SwiftUI

private let paletteSwatchIdPrefix = "palette-swatch-"

/// 设置, 4 groups (`电脑` / `本机` / `账户与设备` / `关于`) + separated bottom danger card.
/// Keeps iOS Store-compliant Privacy Policy, Support Feedback, and Account Deletion links.
struct SettingsScreen: View {
    @Environment(AppModel.self) private var model
    @Environment(SettingsStore.self) private var settingsStore
    @Environment(AccountContext.self) private var context
    @Environment(Navigator.self) private var nav
    @Environment(\.horizontalSizeClass) private var sizeClass
    @State private var deletingAccount = false
    @Environment(\.openURL) private var openURL

    var body: some View {
        let vm = context.core.settings
        Page(wall: .home, gray: true) {
            ScrollView {
                VStack(alignment: .leading, spacing: 0) {
                    LargeTitle(L10n.commonSettings())
                    ConnectionBar()
                    banners(vm)
                    computers(vm)
                    thisDevice(vm)
                    accountAndDevices(vm)
                    aboutSection()
                    dangerSection(vm)
                    Color.clear.frame(height: 24)
                }
            }
            .startAtEndForScreenshots()
        }
        .sheet(isPresented: $deletingAccount) { AccountDeletionScreen() }
        // Read each time the page comes back: an image may have been viewed or sent meanwhile.
        .task {
            await context.coreHost.openSettings()
            let files: LocalImageFiles = model.isDemo
                ? .demoFiles
                : .stores(cache: model.imageCache, pending: model.pendingImages, shared: SharedFileCenter.of(context))
            let (pending, cache, received) = await Task.detached { (files.pendingUsed(), files.cacheUsed(), files.receivedUsed()) }.value
            await context.coreHost.reportLocalStorage(
                loaded: true,
                pendingBytes: pending,
                pendingLimitBytes: ImageDiskPolicy.draftLimit,
                cacheBytes: cache,
                cacheLimitBytes: CipherStore.defaultImageLimit,
                receivedBytes: received
            )
        }
    }

    // MARK: Banners

    @ViewBuilder private func banners(_ vm: PBSettingsViewModel) -> some View {
        let recMsg = vm.recoveryBannerText.rendered()
        if !recMsg.isEmpty {
            if vm.recoveryPending && vm.isManager {
                GroupBanner(recMsg, tone: .warn, action: L10n.dockHandle()) {
                    nav.open(.accountSecurity)
                }
            } else {
                GroupBanner(recMsg, tone: .warn)
            }
        }
        if vm.unlinked {
            let unlinkedMsg = vm.unlinkedBannerText.rendered()
            if !unlinkedMsg.isEmpty {
                GroupBanner(unlinkedMsg, tone: .plain)
            }
        }
    }

    // MARK: Groups

    @ViewBuilder private func computers(_ vm: PBSettingsViewModel) -> some View {
        let wide = sizeClass == .regular
        let countText = vm.machineCountText.rendered()
        GroupLabel(L10n.settingsSectionComputers(), trailing: countText)
        if vm.machines.isEmpty {
            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 10) {
                    SymbolImage("laptopcomputer", size: 20, color: DS.ink2)
                    Text(vm.emptyMachinesText.rendered().or(L10n.settingsIosNoComputersYet()))
                        .font(.body.weight(.semibold))
                        .foregroundStyle(DS.ink)
                }
                let bodyText = vm.emptyMachinesBody.rendered()
                if !bodyText.isEmpty {
                    Text(bodyText)
                        .font(.footnote)
                        .foregroundStyle(DS.ink2)
                } else if !vm.canAddDevice {
                    let hint = vm.addDeviceHint.rendered()
                    if !hint.isEmpty {
                        Text(hint)
                            .font(.footnote)
                            .foregroundStyle(DS.ink2)
                    }
                }
                if !vm.machinesLoading && vm.canAddDevice {
                    Button {
                        nav.open(.addDevice())
                    } label: {
                        HStack(spacing: 6) {
                            SymbolImage("plus", size: 16, color: DS.priInk)
                            Text(L10n.settingsAddFirstComputer())
                                .font(.subheadline.weight(.semibold))
                                .foregroundStyle(DS.priInk)
                        }
                        .padding(.horizontal, 18)
                        .frame(minHeight: wide ? 36 : 44)
                        .background(
                            DS.pri,
                            in: Capsule()
                        )
                    }
                    .buttonStyle(PressScale())
                    .padding(.top, 8)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 18)
            .padding(.vertical, 20)
            .background { CardGround(shape: RoundedRectangle(cornerRadius: wide ? DS.Radius.wide : DS.Radius.card, style: .continuous)) }
            .padding(.horizontal, 16)
            .padding(.bottom, 12)
        } else {
            if wide && vm.machines.count >= 2 {
                let pairs = stride(from: 0, to: vm.machines.count, by: 2).map { idx in
                    Array(vm.machines[idx..<min(idx + 2, vm.machines.count)])
                }
                VStack(spacing: 12) {
                    ForEach(Array(pairs.enumerated()), id: \.offset) { _, pair in
                        HStack(alignment: .top, spacing: 12) {
                            MachineCard(machine: pair[0])
                                .frame(maxWidth: .infinity, maxHeight: .infinity)
                            if pair.count > 1 {
                                MachineCard(machine: pair[1])
                                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                            } else {
                                Color.clear.frame(maxWidth: .infinity)
                            }
                        }
                        .fixedSize(horizontal: false, vertical: true)
                    }
                }
                .padding(.horizontal, 16)
                .padding(.bottom, 10)
            } else {
                VStack(spacing: 10) {
                    ForEach(vm.machines, id: \.machineID) { MachineCard(machine: $0) }
                }
                .padding(.horizontal, 16)
                .padding(.bottom, 10)
            }
            if vm.canAddDevice {
                Button {
                    nav.open(.addDevice())
                } label: {
                    HStack(spacing: 6) {
                        SymbolImage("plus", size: 17, color: DS.link)
                        Text(L10n.settingsAddDeviceItem())
                            .font(.system(size: wide ? 15 : 17, weight: .semibold))
                            .foregroundStyle(DS.link)
                    }
                    .frame(maxWidth: .infinity, minHeight: wide ? 44 : 50)
                    .background { CardGround(shape: RoundedRectangle(cornerRadius: wide ? DS.Radius.wide : DS.Radius.card, style: .continuous)) }
                    .contentShape(RoundedRectangle(cornerRadius: wide ? DS.Radius.wide : DS.Radius.card, style: .continuous))
                }
                .buttonStyle(PressScale())
                .padding(.horizontal, 16)
                .padding(.bottom, 12)
            } else {
                let hint = vm.addDeviceHint.rendered()
                if !hint.isEmpty { GroupNote(hint) }
            }
        }
    }

    @ViewBuilder private func thisDevice(_ vm: PBSettingsViewModel) -> some View {
        let notifSummary = vm.notifications.summaryText.rendered().or(L10n.settingsNotificationsSummaryOff())
        GroupLabel(L10n.settingsSectionThisDevice())
        GroupCard {
            GRow(
                L10n.settingsNotificationsTitle(),
                value: notifSummary,
                chevron: true,
                valueColor: vm.notifications.summaryWarn ? DS.waitInk : DS.ink2
            ) {
                nav.open(.notifications)
            }
            themeRow(vm)
            paletteRow(vm)
            let cacheSummary = vm.localStorage.summaryText.rendered()
            GRow(L10n.settingsLocalCache(), value: cacheSummary.isEmpty ? nil : cacheSummary, chevron: true) {
                nav.open(.imageStorage)
            }
        }
    }

    @ViewBuilder private func accountAndDevices(_ vm: PBSettingsViewModel) -> some View {
        let clientsSummary = vm.clientsSummaryText.rendered()
        GroupLabel(L10n.settingsSectionAccountAndDevices())
        GroupCard {
            GRow(
                L10n.settingsClientsTitle(),
                value: clientsSummary.isEmpty ? nil : clientsSummary,
                chevron: true,
                valueColor: vm.clientsSummaryWarn ? DS.waitInk : DS.ink2
            ) {
                nav.open(.devices)
            }
            GRow(
                L10n.settingsAccountSecurityTitle(),
                value: vm.security.summaryText.rendered(),
                chevron: true,
                valueColor: vm.security.recoveryPending ? DS.waitInk : DS.ink2
            ) {
                nav.open(.accountSecurity)
            }
            GRow(L10n.settingsServerAndConnection(), value: vm.connCheck.serverHost, chevron: true) {
                nav.open(.connectionCheck)
            }
            .valueLead { machineStatusDotView(vm.connCheck.settingsDot) }
        }
    }

    @ViewBuilder private func aboutSection() -> some View {
        GroupLabel(L10n.settingsAbout())
        GroupCard {
            GRow(L10n.settingsVersionLabel(), value: AppInfo.versionLine)
            GRow(L10n.settingsOpenSourceLicenses(), chevron: true) { nav.open(.licenses) }
            GRow(L10n.settingsIosPrivacyPolicy(), chevron: true) { openURL(PublicInformation.privacy) }
            GRow(L10n.settingsIosSupportAndFeedback(), chevron: true) { openURL(PublicInformation.support) }
        }
    }

    @ViewBuilder private func dangerSection(_ vm: PBSettingsViewModel) -> some View {
        GroupCard {
            // It asks first, as every row that ends in an ellipsis does (design-system §8).
            if vm.canExitAccount || model.isDemo {
                GRow(L10n.settingsExitAndDeleteLocalKeys(), danger: true) {
                    if model.isDemo {
                        Task { await model.logout() }
                    } else {
                        Task {
                            await model.coreHost.exitRequest(
                                intent: .leaveAccount,
                                server: context.account.server
                            )
                        }
                    }
                }
            }
            GRow(L10n.settingsIosDeleteEntireAccount(), danger: true) { deletingAccount = true }
        }
        .padding(.top, 8)
    }

    @ViewBuilder private func themeRow(_ vm: PBSettingsViewModel) -> some View {
        let modes: [(PBThemePreference, String)] = [(.auto, L10n.modesAuto()), (.light, L10n.settingsLight()), (.dark, L10n.settingsDark())]
        let selected = Binding<Int>(
            get: { modes.firstIndex { $0.0 == vm.appearance.theme } ?? 0 },
            set: { i in context.dispatch { $0.settings.setAppearancePref.theme = modes[i].0 } })
        let pick = SegPick(modes.map(\.1), selected: selected).accessibilityLabel(L10n.settingsAppearance())
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 10) {
                Text(L10n.settingsAppearance()).font(.body).ink(DS.ink).lineLimit(1).fixedSize()
                Spacer(minLength: 10)
                pick
            }
            VStack(alignment: .leading, spacing: 0) {
                Text(L10n.settingsAppearance()).font(.body).ink(DS.ink).padding(.top, 8)
                ScrollView(.horizontal, showsIndicators: false) { pick }
            }
        }
        .padding(.horizontal, 14)
        .frame(maxWidth: .infinity, minHeight: 50, alignment: .leading)
    }

    @ViewBuilder private func paletteRow(_ vm: PBSettingsViewModel) -> some View {
        PaletteSwatchRow(
            appearance: vm.appearance,
            selectedPalette: settingsStore.settings.palette
        ) { picked in
            settingsStore.update { $0.palette = picked }
            context.dispatch { $0.settings.setPalettePref.palette = picked.pbPreference }
        }
    }
}

struct PaletteSwatchItem: Equatable, Sendable {
    let id: PaletteId
    let label: String
}

/// Five-palette swatch picker row (`design.md` §7; `home.html` `.sw`):
/// 深海蓝, 青蓝, 松绿, 石墨, 酒红 — 28 pt dot / 44 pt hit target on phone (22 / 34×44 on wide),
/// 2 pt `DS.ink` outer ring with 2.5 pt gap when selected.
struct PaletteSwatchRow: View {
    let appearance: PBAppearanceView
    let selectedPalette: PaletteId
    let onSelect: (PaletteId) -> Void

    @Environment(\.horizontalSizeClass) private var sizeClass

    static func items(from appearance: PBAppearanceView) -> [PaletteSwatchItem] {
        if !appearance.paletteChoices.isEmpty {
            return appearance.paletteChoices.map { choice in
                let pal = PaletteId(choice.palette)
                let text = choice.label.rendered()
                return PaletteSwatchItem(id: pal, label: text.isEmpty ? pal.localizedLabel : text)
            }
        }
        return PaletteId.allCases.map { PaletteSwatchItem(id: $0, label: $0.localizedLabel) }
    }

    var body: some View {
        let wide = sizeClass == .regular
        let title = appearance.paletteRowLabel.rendered().or(L10n.settingsPalette())
        let swatches = Self.items(from: appearance)
        let dotSize: CGFloat = wide ? 22 : 28
        let cellWidth: CGFloat = wide ? 34 : 44
        let trailingNudge: CGFloat = wide ? -6 : -7
        let picker = HStack(spacing: 0) {
            ForEach(swatches, id: \.id) { item in
                let isSelected = item.id == selectedPalette
                Button {
                    onSelect(item.id)
                } label: {
                    ZStack {
                        Circle()
                            .fill(DS.swatchGradient(item.id))
                            .frame(width: dotSize, height: dotSize)
                            .overlay {
                                Circle().strokeBorder(Color.white.opacity(0.4), lineWidth: 0.5)
                            }
                        if isSelected {
                            Circle()
                                .strokeBorder(DS.ink, lineWidth: 2)
                                .frame(width: dotSize + 9, height: dotSize + 9)
                        }
                    }
                    .frame(width: cellWidth, height: DS.minHit)
                    .contentShape(Rectangle())
                }
                .buttonStyle(PressScale())
                .accessibilityIdentifier(paletteSwatchIdPrefix + item.id.rawValue)
                .accessibilityLabel(item.label)
                .accessibilityAddTraits(isSelected ? .isSelected : [])
            }
        }
        .padding(.trailing, trailingNudge)

        ViewThatFits(in: .horizontal) {
            HStack(spacing: 10) {
                Text(title)
                    .font(.system(size: wide ? 14.5 : 17))
                    .ink(DS.ink)
                    .lineLimit(1)
                    .fixedSize()
                Spacer(minLength: 10)
                picker
            }
            VStack(alignment: .leading, spacing: 2) {
                Text(title)
                    .font(.system(size: wide ? 14.5 : 17))
                    .ink(DS.ink)
                    .padding(.top, 8)
                ScrollView(.horizontal, showsIndicators: false) {
                    picker.padding(.trailing, -trailingNudge)
                }
            }
        }
        .padding(.horizontal, 16)
        .frame(maxWidth: .infinity, minHeight: wide ? 46 : 54, alignment: .leading)
    }
}

extension LocalImageFiles {
    fileprivate static var demoFiles: LocalImageFiles {
        #if DEBUG
            .demo(nil)
        #else
            LocalImageFiles(pendingUsed: { 0 }, cacheUsed: { 0 }, clearCache: {})
        #endif
    }
}
