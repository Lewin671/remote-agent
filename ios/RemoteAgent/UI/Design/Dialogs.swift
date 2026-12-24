import RACore
// Dialogs and the action menu (docs/design-system.md §6). The design gives
// them their own look (a card of r-lg, the title in the text colour, 取消 at
// the left and the action at the right, the one place a solid red button
// appears), so they are drawn here and not the system's alert; what the
// system does for its own is kept: they sit above everything, sheets
// included, VoiceOver stays inside them, the escape gesture cancels, a
// confirmation ticks, and with reduced motion they only fade.
import SwiftUI

/// Presents `overlay` over the whole window on a scrim, without the system's
/// slide from the bottom: what the dialogs here stand on, and what a
/// screen's own dialog should (`overlayCover`).
struct OverlayCover<Overlay: View>: ViewModifier {
    @Binding var isPresented: Bool
    let alignment: Alignment
    /// Whether a tap on the scrim or the escape gesture may close it now.
    let canDismiss: () -> Bool
    @ViewBuilder let overlay: () -> Overlay
    /// The cover is up; it comes down only after the overlay has faded out.
    @State private var covered = false

    func body(content: Content) -> some View {
        content
            .fullScreenCover(isPresented: $covered) {
                OverlayStage(isPresented: $isPresented, covered: $covered, alignment: alignment, canDismiss: canDismiss, overlay: overlay)
                    .presentationBackground(.clear)
            }
            .onChange(of: isPresented, initial: true) { _, shown in
                guard shown, !covered else { return }
                var now = Transaction()
                now.disablesAnimations = true
                withTransaction(now) { covered = true }
            }
    }
}

private struct OverlayStage<Overlay: View>: View {
    @Binding var isPresented: Bool
    @Binding var covered: Bool
    let alignment: Alignment
    let canDismiss: () -> Bool
    @ViewBuilder let overlay: () -> Overlay
    @State private var shown = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        ZStack(alignment: alignment) {
            DS.scrim.ignoresSafeArea()
                .opacity(shown ? 1 : 0)
                .contentShape(Rectangle())
                .onTapGesture { if canDismiss() { isPresented = false } }
                .accessibilityHidden(true)
            overlay()
                // Whatever page it is over, a dialog's own surface is the card.
                .opacity(shown ? 1 : 0)
                .scaleEffect(shown || reduceMotion || alignment != .center ? 1 : 0.94)
                .offset(y: shown || reduceMotion || alignment == .center ? 0 : 24)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: alignment)
        .accessibilityAddTraits(.isModal)
        .accessibilityAction(.escape) { if canDismiss() { isPresented = false } }
        .tint(DS.link)
        .onAppear { withAnimation(.easeOut(duration: 0.18)) { shown = true } }
        .onChange(of: isPresented) { _, still in
            guard !still else { return }
            withAnimation(.easeIn(duration: 0.14)) {
                shown = false
            } completion: {
                var now = Transaction()
                now.disablesAnimations = true
                withTransaction(now) { covered = false }
            }
        }
    }
}

/// The card of a dialog: radius 26 (20 on a wide window), at most 340 wide (380), with the shadow of what floats; it
/// scrolls when text at a large size outgrows the screen. What it says is set from the left, over buttons that share
/// its width.
struct DialogCard<Content: View>: View {
    private let content: Content
    @Environment(\.horizontalSizeClass) private var width

    init(@ViewBuilder content: () -> Content) { self.content = content() }

    var body: some View {
        let wide = width == .regular
        let radius: CGFloat = wide ? 20 : DS.Radius.card
        let shape = RoundedRectangle(cornerRadius: radius, style: .continuous)
        let card = VStack(alignment: .leading, spacing: 0) { content }
            .padding(.init(top: 22, leading: 20, bottom: 20, trailing: 20))
            .frame(maxWidth: wide ? 380 : 340)
            .background(DS.pop, in: shape)
            .specularRim(shape)
            .floatShadow(in: shape)
            .padding(.horizontal, 28).padding(.vertical, 20)
        ViewThatFits(in: .vertical) {
            card
            ScrollView { card }.scrollBounceBehavior(.basedOnSize)
        }
    }
}

/// What a dialog asks (17 semibold), what it means (15), and in red how it failed; 8 apart, and 18 over the buttons.
struct DialogWords: View {
    let title: String
    var text = ""
    var errorText = ""

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(title).font(.headline).ink(DS.ink).accessibilityAddTraits(.isHeader)
            if !text.isEmpty { Text(text).font(.subheadline).ink(DS.ink2) }
            if !errorText.isEmpty { Text(errorText).font(.subheadline).ink(DS.red) }
        }
        .multilineTextAlignment(.leading)
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.bottom, text.isEmpty && errorText.isEmpty ? 20 : 18)
    }
}

/// A dialog that asks for a few words: its title, the box, what is good to know about them or how saving them failed
/// (13), and the buttons.
struct InputDialogCard<Field: View, Buttons: View>: View {
    let title: String
    var note = ""
    var errorText = ""
    @ViewBuilder let field: Field
    @ViewBuilder let buttons: Buttons

    var body: some View {
        let line = errorText.isEmpty ? note : errorText
        DialogCard {
            Text(title).font(.headline).ink(DS.ink).multilineTextAlignment(.leading)
                .frame(maxWidth: .infinity, alignment: .leading)
                .accessibilityAddTraits(.isHeader)
                .padding(.bottom, 12)
            field
            if !line.isEmpty {
                Text(line).font(.footnote).ink(errorText.isEmpty ? DS.ink2 : DS.red).multilineTextAlignment(.leading)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.top, 8)
            }
            Btns { buttons }.padding(.top, 16)
        }
    }
}

/// One row of a ⋯ menu.
///
/// `value`: what a setting is now; the row then reads 「名称 …… 值 ›」 and
/// opens where it is changed, and `danger` (完全放行) or `warn` (a nearly
/// full context) colour the value. Without one, `danger` makes the row red
/// (中断, 结束会话…). Not `enabled`: greyed and not tappable. `note`: a
/// small line under it, why it is not available or (`noteError`) how it
/// failed. `busy`: it is running, shown with a spinner; the other choices are
/// then given not enabled and the menu stays until it ends. `keepOpen`:
/// tapping it leaves the menu open.
struct SheetAction {
    var text: String
    var value: String?
    var danger = false
    var warn = false
    var enabled = true
    var note = ""
    var noteError = false
    var busy = false
    var keepOpen = false
    var action: () -> Void

    init(_ text: String, value: String? = nil, danger: Bool = false, warn: Bool = false, enabled: Bool = true, note: String = "", noteError: Bool = false, busy: Bool = false, keepOpen: Bool = false, action: @escaping () -> Void) {
        self.text = text
        self.value = value
        self.danger = danger
        self.warn = warn
        self.enabled = enabled
        self.note = note
        self.noteError = noteError
        self.busy = busy
        self.keepOpen = keepOpen
        self.action = action
    }
}

private struct InputDialog: View {
    let title: String
    let placeholder: String
    let confirm: String?
    let text: String?
    let limit: Int
    /// What may be typed, as a title without line breaks; applied to every change.
    let filter: ((String) -> String)?
    let onDismiss: () -> Void
    let running: Bool
    let canSubmit: Bool
    let errorMessage: String
    let submitAction: (String) -> Void
    /// Says whether the dialog may be left now: not while it saves.
    let busy: Binding<Bool>
    /// A signal that saves `debugText()` as if it had been typed (debug builds).
    let debugSignal: String?
    let debugText: () -> String
    @State var value: String

    private func typed(_ new: String) {
        var kept = filter?(new) ?? new
        if limit > 0, kept.count > limit { kept = String(kept.prefix(limit)) }
        if kept != new { value = kept }
    }

    private func submit() {
        guard canSubmit && !running else { return }
        submitAction(value)
    }

    var body: some View {
        InputDialogCard(title: title, note: text ?? "", errorText: errorMessage) {
            // The keyboard comes up with the dialog: there is nothing else to do in it.
            InputField(text: $value, placeholder: placeholder, focusOnAppear: true, onSubmit: submit)
            .onChange(of: value) { _, new in typed(new) }
            .onChange(of: limit) { _, newLimit in
                if newLimit > 0 { typed(value) }
            }
        } buttons: {
            Btn(L10n.commonCancel(), enabled: !running, action: onDismiss)
            Btn(running ? L10n.commonIosSaving() : (confirm ?? L10n.commonSave()), kind: .primary, enabled: canSubmit && !running, action: submit)
        }
        .onChange(of: running, initial: true) { _, now in busy.wrappedValue = now }
        .modifier(DebugSave(name: debugSignal) {
            value = filter?(debugText()) ?? debugText()
            submit()
        })
    }
}

/// `debugSignal` when there is a name for it.
private struct DebugSave: ViewModifier {
    let name: String?
    let action: () -> Void

    func body(content: Content) -> some View {
        if let name { content.debugSignal(name, action) } else { content }
    }
}

/// An input dialog with whether it is saving, which decides whether it may be left.
private struct InputAlert: ViewModifier {
    @Binding var isPresented: Bool
    let title: String
    let initial: String
    let placeholder: String
    let confirm: String?
    let text: String?
    let limit: Int
    let filter: ((String) -> String)?
    let debugSignal: String?
    let debugText: () -> String
    let running: Bool
    let canSubmit: Bool
    let error: String
    let submit: (String) -> Void
    @State private var busy = false

    func body(content: Content) -> some View {
        content.modifier(OverlayCover(isPresented: $isPresented, alignment: .center, canDismiss: { !busy }) {
            InputDialog(
                title: title, placeholder: placeholder, confirm: confirm, text: text, limit: limit,
                filter: filter, onDismiss: { isPresented = false }, running: running, canSubmit: canSubmit, errorMessage: error,
                submitAction: submit, busy: $busy, debugSignal: debugSignal, debugText: debugText, value: initial)
        })
    }
}

/// Builds the dismissal binding for Core-driven confirmation dialogs: only invokes `onCancel`
/// when dismissing while dismissible and not busy; confirming bypasses this binding entirely.
@MainActor
func coreConfirmDismissBinding(
    isPresented: Bool,
    canDismiss: Bool,
    busy: Bool,
    onCancel: @escaping () -> Void
) -> Binding<Bool> {
    Binding<Bool>(
        get: { isPresented },
        set: { next in
            if !next && canDismiss && !busy {
                onCancel()
            }
        }
    )
}

extension View {
    /// A confirmation: the title in the text colour, the danger is the
    /// button's. 取消 at the left, the action at the right, solid red when it
    /// deletes, removes, leaves, ends, or switches to full access.
    func confirm(isPresented: Binding<Bool>, title: String, text: String = "", confirm: String, cancel: String = L10n.commonCancel(), danger: Bool = false, onConfirm: @escaping () -> Void) -> some View {
        self.confirm(
            isPresented: isPresented.wrappedValue,
            title: title,
            text: text,
            confirm: confirm,
            cancel: cancel,
            danger: danger,
            onCancel: { isPresented.wrappedValue = false },
            onConfirm: {
                isPresented.wrappedValue = false
                onConfirm()
            }
        )
    }

    /// Asked before what was typed or changed is thrown away: everywhere in the same words.
    func confirmDiscard(isPresented: Binding<Bool>, onConfirm: @escaping () -> Void) -> some View {
        confirm(isPresented: isPresented, title: L10n.commonDiscardChangesTitle(), confirm: L10n.commonDiscardChanges(),
                cancel: L10n.commonKeepEditing(), danger: true, onConfirm: onConfirm)
    }

    /// Core-driven confirmation: tapping confirm ONLY calls `onConfirm` and NEVER invokes
    /// `onCancel`; cancel button, scrim tap, and escape gesture invoke `onCancel`.
    func confirm(
        isPresented: Bool,
        title: String,
        text: String,
        confirm: String,
        cancel: String = L10n.commonCancel(),
        danger: Bool = false,
        busy: Bool = false,
        errorText: String = "",
        canDismiss: Bool = true,
        onCancel: @escaping () -> Void,
        onConfirm: @escaping () -> Void
    ) -> some View {
        let dismissBinding = coreConfirmDismissBinding(
            isPresented: isPresented,
            canDismiss: canDismiss,
            busy: busy,
            onCancel: onCancel
        )
        return modifier(OverlayCover(isPresented: dismissBinding, alignment: .center, canDismiss: { canDismiss && !busy }) {
            DialogCard {
                DialogWords(title: title, text: text, errorText: errorText)
                Btns {
                    Btn(cancel, enabled: !busy) { onCancel() }
                    Btn(confirm, kind: danger ? .danger : .primary, enabled: !busy) {
                        if danger { Haptics.destructive() } else { Haptics.confirm() }
                        onConfirm()
                    }
                }
            }
        })
    }

    /// Input dialog whose busy/error state is owned externally (for Core semantic actions).
    func inputAlert(
        isPresented: Binding<Bool>, title: String, initial: String = "", placeholder: String, confirm: String? = nil,
        text: String? = nil, limit: Int = 40,
        filter: ((String) -> String)? = nil, debugSignal: String? = nil, debugText: @escaping () -> String = { "" },
        running: Bool, canSubmit: Bool = true, error: String, submit: @escaping (String) -> Void
    ) -> some View {
        modifier(InputAlert(
            isPresented: isPresented, title: title, initial: initial, placeholder: placeholder, confirm: confirm,
            text: text, limit: limit, filter: filter, debugSignal: debugSignal, debugText: debugText,
            running: running, canSubmit: canSubmit, error: error, submit: submit))
    }

    /// A ⋯ menu of `actions` as the system's bottom sheet (`menuSheet`), `info`
    /// at the top: the rows in one group, and what ends or removes in a red
    /// group of its own under them.
    func actionMenu<Info: View>(isPresented: Binding<Bool>, actions: [SheetAction], @ViewBuilder info: @escaping () -> Info) -> some View {
        let ending = actions.filter { $0.danger && $0.value == nil }
        let rest = actions.filter { !($0.danger && $0.value == nil) }
        return menuSheet(isPresented: isPresented, groups: [rest, ending], info: info)
    }

    func actionMenu(isPresented: Binding<Bool>, actions: [SheetAction]) -> some View {
        actionMenu(isPresented: isPresented, actions: actions) { EmptyView() }
    }
}
