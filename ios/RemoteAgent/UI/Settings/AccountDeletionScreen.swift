import RACore
import SwiftUI

struct AccountDeletionScreen: View {
    @Environment(AppModel.self) private var model
    @Environment(AccountContext.self) private var context
    @Environment(\.dismiss) private var dismiss
    @State private var confirmation = ""
    @State private var asking = false

    var body: some View {
        let vm = context.core.accountSecurity
        let working = vm.deleteAccountBusy
        let failure = vm.deleteAccountError.rendered()
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    Text(L10n.securityIosPermanentlyDeleteAccount()).font(.title2.bold()).ink(DS.ink)
                    Text(L10n.securityIosThisDeletesTheEntireAccountOnTheCurrentRelay()).ink(DS.ink)
                    Text(L10n.securityIosOriginalCliSessionsAndProjectFilesOnComputersAnd())
                        .foregroundStyle(DS.ink2)
                    if vm.canDeleteAccount {
                        InputField(text: $confirmation, placeholder: L10n.securityIosEnterDeleteAccountToConfirm())
                            .accessibilityLabel(L10n.securityIosEnterDeleteAccountToConfirm136())
                            .disabled(working)
                        if !failure.isEmpty {
                            Text(failure).foregroundStyle(DS.red)
                            Text(L10n.securityIosIfTheNetworkDropsAfterTheRequestIsSent())
                                .font(.footnote).foregroundStyle(DS.ink2)
                        }
                        Btn(
                            working ? L10n.securityIosDeleting() : L10n.securityIosPermanentlyDeleteAccount(),
                            kind: .danger,
                            enabled: confirmation == L10n.securityIosDeleteAccount() && !working,
                            busy: working
                        ) { asking = true }
                    } else {
                        Text(model.isDemo ? L10n.securityIosDemoDataWillNotSendADeletionRequest() : L10n.securityIosDeleteFromTheCurrentAccountSManagingClientIf())
                            .ink(DS.ink2)
                    }
                }.padding(20)
            }
            .pageScroll()
            .navigationTitle(L10n.securityIosDeleteAccount())
            .navigationBarTitleDisplayMode(.inline)
            .sheetSurface()
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button(L10n.commonClose()) { dismiss() }.disabled(working) } }
            .interactiveDismissDisabled(working)
            .task {
                await context.coreHost.openAccountDeletion()
            }
            .onDisappear {
                let host = context.coreHost
                Task { await host.closeAccountDeletion() }
            }
            .confirmationDialog(L10n.securityIosPermanentlyDeleteTheEntireAccount(), isPresented: $asking, titleVisibility: .visible) {
                Button(L10n.securityIosConfirmPermanentDeletion(), role: .destructive) {
                    let host = context.coreHost
                    Task { await host.deleteAccount() }
                }
                Button(L10n.commonCancel(), role: .cancel) {}
            } message: { Text(L10n.securityIosAllDevicesWillDisconnectDataOnTheRelayCannot()) }
        }
    }
}
