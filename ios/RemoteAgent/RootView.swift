import RACore
import RAProto
import SwiftUI

/// The root of the window: routes strictly on Go `clientcore`'s `AppRootViewModel.stage`
/// (matching Android `MainActivity.kt` / Web `App.tsx`).
struct RootView: View {
    @Environment(AppModel.self) private var model

    var body: some View {
        Self.stageView(for: model.screens.appRoot, context: model.context, coreHost: model.coreHost)
            .modifier(ExitConfirmOverlay())
            .task(id: model.screens.appRoot.stage) {
                await LaunchDriver.stageChanged(model)
                #if DEBUG
                await ScheduleAcceptance.bootstrap(model)
                #endif
            }
    }

    @ViewBuilder static func stageView(
        for root: PBAppRootViewModel,
        context: AccountContext?,
        coreHost: CoreHost
    ) -> some View {
        switch root.stage {
        case .unspecified, .loading, .UNRECOGNIZED:
            StartupShell()
        case .bootstrapError:
            let err = root.bootstrapError
            Page {
                VStack(spacing: 12) {
                    Spacer()
                    ErrorRow(err.message.rendered().or(VaultError.unreadable.localizedDescription)) {
                        if err.canRetry {
                            Task { await coreHost.appRootRetryBootstrap() }
                        }
                    }
                    if err.canReset {
                        Button(L10n.securityExitAndStartOver(), role: .destructive) {
                            Task { await coreHost.exitRequest(intent: .setupReset) }
                        }
                    }
                    Spacer()
                }
            }
        case .onboarding:
            JoinScreen()
        case .retainedDenied:
            RetainedIdentityDeniedScreen()
        case .removed:
            RemovedScreen()
        case .ready:
            if let context {
                // A new account is a new stack: nothing of the one before stays on it.
                MainView(context: context, start: LaunchDriver.startRoute)
                    .id(ObjectIdentifier(context))
            } else {
                StartupShell()
            }
        }
    }
}

/// Core-driven exit/reset confirmation dialog rendered at root from `ExitConfirmView`.
/// Tapping confirm ONLY dispatches `ExitConfirmAction(confirm: true)` and never cancels first.
struct ExitConfirmOverlay: ViewModifier {
    @Environment(AppModel.self) private var model

    func body(content: Content) -> some View {
        Self.apply(to: content, vm: model.screens.exitConfirm, coreHost: model.coreHost)
    }

    static func apply<V: View>(to content: V, vm: PBExitConfirmView, coreHost: CoreHost) -> some View {
        content.confirm(
            isPresented: vm.showDialog,
            title: vm.title.rendered(),
            text: vm.warningBody.rendered(),
            confirm: vm.confirmLabel.rendered(),
            danger: true,
            busy: !vm.canConfirm,
            canDismiss: vm.canDismiss,
            onCancel: {
                Task { await coreHost.exitConfirm(false) }
            },
            onConfirm: {
                Task { await coreHost.exitConfirm(true) }
            }
        )
    }
}
