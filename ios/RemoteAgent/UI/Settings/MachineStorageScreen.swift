import RACore
import RAProto
import SwiftUI

/// Dedicated Attachment Storage management screen (`.machineStorage(id:)`), reachable
/// from Computer Screen -> 附件存储 and MachineStatusScreen disk card.
struct MachineStorageScreen: View {
    let id: String
    @Environment(AccountContext.self) private var context

    var body: some View {
        let host = context.coreHost
        let current = context.core.machineSettings
        let vm = current.machineID == id ? current : PBMachineSettingsViewModel()
        let refreshAction: (@MainActor @Sendable () async -> Void)? = if vm.editable {
            { @Sendable in await host.openMachineSettings(machineID: id) }
        } else {
            nil
        }

        MachineStorageContent(
            vm: vm,
            onRefresh: refreshAction,
            onRetry: { Task { await host.openMachineSettings(machineID: id) } },
            onSelectQuota: { bytes in
                context.dispatch {
                    $0.settings.updateMachineDaemonSettings = .with {
                        $0.machineID = id
                        $0.imageUploadQuotaBytes = bytes
                    }
                }
            },
            onClear: {
                context.dispatch {
                    $0.settings.updateMachineDaemonSettings = .with {
                        $0.machineID = id
                        $0.cleanImages = true
                    }
                }
            }
        )
        .task(id: id) {
            let token = await host.acquireMachineSettingsWatch(machineID: id)
            if Task.isCancelled {
                await host.releaseMachineSettingsWatch(token)
                return
            }
            await waitUntilCancelled()
            await host.releaseMachineSettingsWatch(token)
        }
    }
}

struct MachineStorageContent: View {
    let vm: PBMachineSettingsViewModel
    let onRefresh: (@MainActor @Sendable () async -> Void)?
    let onRetry: () -> Void
    let onSelectQuota: (Int64) -> Void
    let onClear: () -> Void

    @State private var pickingQuota = false
    @State private var confirmingClear = false

    var body: some View {
        let title = L10n.settingsAttachmentStorage()
        let sub = vm.found ? vm.name.or(vm.machineID) : nil

        SettingsPage(refresh: onRefresh) {
            if !vm.found {
                let missing = vm.offlineOrMismatchBanner.rendered()
                if !missing.isEmpty { PageNote(missing) }
            } else {
                content(vm)
            }
        }
        .navBar(title, subtitle: sub)
        .kitSheet(isPresented: $pickingQuota) {
            quotaPickerSheet(vm.attachmentStorage)
        }
        .confirm(
            isPresented: $confirmingClear,
            title: L10n.settingsClearReclaimableAttachmentsAndCache(),
            text: L10n.settingsClearsReclaimableOriginalsPreviewsAndUnsyncedLargeImageCache(),
            confirm: L10n.settingsClearSettings()
        ) {
            onClear()
        }
    }

    @ViewBuilder private func content(_ vm: PBMachineSettingsViewModel) -> some View {
        MachineStateBanner(vm: vm)
        MachineSettingsBanners(vm: vm, onRetry: onRetry)
        if vm.attachmentStorage.loaded {
            loadedStorage(vm, s: vm.attachmentStorage)
        } else if vm.online && !vm.hasSettingsError {
            PageNote(L10n.commonLoading())
        }
    }

    @ViewBuilder private func loadedStorage(_ vm: PBMachineSettingsViewModel, s: PBAttachmentStorageView) -> some View {
        let busy = vm.savePending || !vm.editable
        let enabled = !busy
        let quotaLabel = s.limitLabel.rendered()
            .or(s.quotaChoices.first(where: \.selected)?.label.rendered() ?? "")
        let usedText = s.usedTotalText.rendered().or("—")
        let uploaded = s.uploadedText.rendered().or("—")
        let uploadedDetail = s.uploadedDetail.rendered()
        let previewCache = s.previewCacheText.rendered().or("—")
        let footer = s.footerText.rendered()

        GroupCard {
            VStack(alignment: .leading, spacing: 12) {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    Text(L10n.settingsStorageUsedHeadline(used: usedText))
                        .font(.body.weight(.semibold))
                        .foregroundStyle(DS.ink)
                    Spacer(minLength: 8)
                    Text(L10n.settingsStorageLimitHeadline(limit: quotaLabel))
                        .font(.subheadline)
                        .foregroundStyle(s.summaryWarn ? DS.waitInk : DS.ink2)
                }

                StorageCompositionBar(
                    uploadedPercent: Int(s.uploadedPercent),
                    previewPercent: Int(s.previewPercent),
                    reservePercent: s.showEmergencyReserve ? Int(s.reservePercent) : 0
                )

                HStack(spacing: 14) {
                    StorageLegendDot(color: DS.data, label: L10n.settingsStorageLegendUploaded())
                    StorageLegendDot(color: DS.ink3, label: L10n.settingsStorageLegendPreview())
                    if s.showEmergencyReserve {
                        StorageLegendDot(color: DS.faint, label: L10n.settingsStorageLegendReserve())
                    }
                    Spacer(minLength: 0)
                }
            }
            .padding(16)
        }

        GroupLabel(L10n.settingsStorageSectionDetails())
        GroupCard {
            GRow(
                L10n.settingsUploadedImagesAndFiles(),
                sub: uploadedDetail.isEmpty ? nil : uploadedDetail,
                value: uploaded,
                valueLines: nil
            )
            GRow(L10n.settingsPreviewCache(), value: previewCache)
            if s.showEmergencyReserve {
                StorageReserveRow(text: s.emergencyReserveText.rendered())
            }
            GRow(L10n.settingsStorageLimitRow(), value: quotaLabel, chevron: true, enabled: enabled) {
                pickingQuota = true
            }
        }

        GroupCard {
            GRow(
                L10n.settingsStorageClearRow(),
                value: s.clearButtonLabel_p.rendered(),
                action: true,
                enabled: enabled && s.canClear && !s.cleaning
            ) {
                confirmingClear = true
            }
        }

        GroupNote(footer)
    }

    @ViewBuilder private func quotaPickerSheet(_ s: PBAttachmentStorageView) -> some View {
        let choices = s.quotaChoices
        SheetHead(L10n.settingsStorageLimitRow())
        SheetGroup {
            ForEach(Array(choices.enumerated()), id: \.offset) { idx, c in
                ListItem(
                    c.label.rendered(),
                    checked: c.selected,
                    last: idx == choices.count - 1
                ) {
                    pickingQuota = false
                    onSelectQuota(c.bytes)
                }
            }
        }
    }
}

private struct StorageCompositionBar: View {
    let uploadedPercent: Int
    let previewPercent: Int
    let reservePercent: Int

    var body: some View {
        let u = max(0, uploadedPercent)
        let p = max(0, previewPercent)
        let r = max(0, reservePercent)
        GeometryReader { geo in
            let w = geo.size.width
            // The track is only under what is free, so that each part has the colour of its legend.
            HStack(spacing: 1) {
                if u > 0 {
                    Rectangle()
                        .fill(DS.data)
                        .frame(width: max(3, w * CGFloat(min(100, u)) / 100))
                }
                if p > 0 {
                    Rectangle()
                        .fill(DS.ink3)
                        .frame(width: max(3, w * CGFloat(min(100, p)) / 100))
                }
                if r > 0 {
                    Rectangle()
                        .fill(DS.faint)
                        .frame(width: max(3, w * CGFloat(min(100, r)) / 100))
                }
                Rectangle().fill(DS.soft)
            }
            .clipShape(Capsule())
        }
        .frame(height: 10)
        .accessibilityHidden(true)
    }
}

private struct StorageLegendDot: View {
    let color: Color
    let label: String

    var body: some View {
        HStack(spacing: 5) {
            Circle().fill(color).frame(width: 7, height: 7)
            Text(label).font(.caption).foregroundStyle(DS.ink2)
        }
    }
}

private struct StorageReserveRow: View {
    let text: String

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            HStack(alignment: .firstTextBaseline, spacing: 10) {
                Text(L10n.machineStatusEmergencyReserve()).font(.body).foregroundStyle(DS.ink)
                Spacer(minLength: 0)
                if !text.isEmpty {
                    Text(text).font(.callout).foregroundStyle(DS.ink2)
                }
            }
            Text(L10n.machineStatusEmergencyReserveNote()).font(.footnote).foregroundStyle(DS.ink2)
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 11)
        .frame(maxWidth: .infinity, alignment: .leading)
        .accessibilityElement(children: .combine)
    }
}
