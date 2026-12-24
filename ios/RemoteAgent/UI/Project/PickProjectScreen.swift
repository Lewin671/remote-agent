// 选项目: the projects as a pick list, and behind its 新项目… the folders.
import RACore
import RAProto
import SwiftUI

/// 选项目, and behind its 新项目… the folders (新项目 · 选目录). With no project yet there is nothing to choose from, so the
/// folders come first.
struct PickProjectSheet: View {
    let pickerKey: String
    /// The only computer to look on; nil lets the reader choose one.
    var machine: String?
    @Binding var browsing: Bool
    /// Back to the step this one was opened from; nil when it is the sheet's first, which is cancelled.
    var onBack: (() -> Void)?
    let onClose: () -> Void
    let onPick: (NewTaskTarget) -> Void
    @Environment(AccountContext.self) private var context
    @State private var folderFirst = false

    var body: some View {
        let listing = context.core.home.sidebarProjects
        let folderFirst = folderFirst || !browsing && listing.none
        Group {
            if browsing || folderFirst {
                head(L10n.projectsNewChooseDirectory(), back: folderFirst ? onBack : { browsing = false })
                CoreDirPicker(pickerKey: pickerKey, machine: machine) { machine, path in
                    onPick(NewTaskTarget(key: path, machine: machine))
                }
            } else {
                head(L10n.projectsChoose(), back: onBack)
                CoreProjectList(
                    listing: listing,
                    onSearch: { q in context.dispatch { $0.navigation.projectSetSearch.query = q } },
                    onNew: { browsing = true },
                    sheet: true
                ) { pr in
                    CoreProjectRow(row: pr, action: { onPick(NewTaskTarget(key: pr.key)) }) { Arrow(DS.ink3, style: .body) }
                }
            }
        }
        .onAppear {
            guard !browsing, listing.none else { return }
            self.folderFirst = true
            browsing = true
        }
    }

    @ViewBuilder private func head(_ title: String, back: (() -> Void)?) -> some View {
        if let back { SheetHead(title, onBack: back) } else { SheetHead(title, action: L10n.commonCancel(), onAction: onClose) }
    }
}

extension PBCoreProjectListingView {
    /// No project at all, not just none that matches a search.
    var none: Bool { pinned.isEmpty && others.isEmpty && !searching && !loading }

    /// How tall 选项目 is: as the list, or the whole screen when that is searched and for the folders.
    func pickerSize(browsing: Bool) -> SheetSize { browsing || canSearch || none ? .large : .fit }
}
