import RACore
import RAProto
import SwiftUI

/// The same file entry in an editable draft (driven by `PBAttachmentDraftItemView`),
/// an expanded outbox row, and recorded history (`PBSessionFileRefView`).
struct FileChip: View {
    let name: String
    let head: String
    let tail: String
    let subtitle: String
    let errorText: String
    let progress: Double?
    let removeLabel: String
    var pause: (() -> Void)? = nil
    var resume: (() -> Void)? = nil
    var retry: (() -> Void)? = nil
    var remove: (() -> Void)? = nil
    /// As wide as the room it has; a file already sent is as wide as its name.
    var fills = true

    @Environment(\.dynamicTypeSize) private var typeSize
    @Environment(\.horizontalSizeClass) private var width

    init(
        name: String,
        head: String = "",
        tail: String = "",
        sizeText: String,
        fills: Bool = true
    ) {
        self.fills = fills
        self.name = name
        self.head = head
        self.tail = tail
        self.subtitle = sizeText
        self.errorText = ""
        self.progress = nil
        self.removeLabel = L10n.attachmentRemoveFile(name: name)
    }

    init(
        item: PBAttachmentDraftItemView,
        pause: (() -> Void)? = nil,
        resume: (() -> Void)? = nil,
        retry: (() -> Void)? = nil,
        remove: (() -> Void)? = nil
    ) {
        self.name = item.displayName
        self.head = item.nameHead
        self.tail = item.nameTail
        self.subtitle = item.hasMetaText ? item.metaText.rendered() : ""
        self.errorText = item.hasErrorCaption ? item.errorCaption.rendered() : ""
        self.progress = item.showProgress ? min(max(item.progress, 0), 1) : nil
        self.removeLabel = item.hasRemoveA11Y ? item.removeA11Y.rendered() : ""
        self.pause = pause
        self.resume = resume
        self.retry = retry
        self.remove = remove
    }

    var body: some View {
        let wide = width == .regular
        let bare = pause == nil && resume == nil && retry == nil && remove == nil
        HStack(spacing: 10) {
            SymbolImage("doc", size: 20, color: DS.ink2)
            VStack(alignment: .leading, spacing: 1) {
                if !head.isEmpty || !tail.isEmpty {
                    MiddleEllipsisName(name: name, head: head, tail: tail, large: typeSize >= .xxxLarge, font: .subheadline.weight(.medium), tracking: 0)
                        .foregroundStyle(DS.ink)
                        .accessibilityLabel(name)
                } else {
                    Text(name).font(.subheadline.weight(.medium)).ink(DS.ink).lineLimit(1).truncationMode(.middle)
                        .accessibilityLabel(name)
                }
                if !subtitle.isEmpty {
                    Text(subtitle).font(.footnote).ink(DS.ink2)
                }
                if let progress {
                    ProgressView(value: progress).tint(DS.ink)
                        .accessibilityLabel(L10n.attachmentFileProgress())
                }
                if !errorText.isEmpty {
                    Text(errorText).font(.footnote).ink(DS.red).fixedSize(horizontal: false, vertical: true)
                }
            }
            .frame(maxWidth: fills ? .infinity : nil, alignment: .leading)
            if let pause {
                Button(L10n.attachmentPauseUpload(), action: pause)
                    .font(.subheadline.weight(.semibold)).ink(DS.link).frame(minWidth: DS.minHit, minHeight: DS.minHit)
            }
            if let resume {
                Button(L10n.attachmentResumeUpload(), action: resume)
                    .font(.subheadline.weight(.semibold)).ink(DS.link).frame(minWidth: DS.minHit, minHeight: DS.minHit)
            }
            if let retry {
                Button(L10n.commonRetry(), action: retry)
                    .font(.subheadline.weight(.semibold)).ink(DS.link).frame(minWidth: DS.minHit, minHeight: DS.minHit)
            }
            if let remove {
                Button(action: remove) { SymbolImage("xmark", size: 16, color: DS.ink2).hitTarget() }
                    .accessibilityLabel(removeLabel)
            }
        }
        .buttonStyle(PressStyle())
        .padding(.leading, 14).padding(.trailing, bare ? 16 : 6).padding(.vertical, 6)
        .frame(minHeight: wide ? 44 : 52)
        .background(DS.soft, in: RoundedRectangle(cornerRadius: wide ? 10 : 18, style: .continuous))
        .accessibilityElement(children: .contain)
    }
}

/// The files of a sent message, above its words and against the same edge.
struct FileChips: View {
    private let refs: [PBSessionFileRefView]
    @Environment(\.dynamicTypeSize) private var typeSize

    init(refs: [PBSessionFileRefView]) {
        self.refs = refs
    }

    var body: some View {
        if !refs.isEmpty {
            VStack(alignment: .trailing, spacing: 6) {
                ForEach(Array(refs.enumerated()), id: \.offset) { _, ref in
                    let name = ref.displayName.isEmpty ? ref.name : ref.displayName
                    let sizeText = ref.hasSizeText ? ref.sizeText.rendered() : ""
                    TrailingFraction(fraction: 0.8, whole: typeSize.isAccessibilitySize) {
                        FileChip(name: name, head: ref.nameHead, tail: ref.nameTail, sizeText: sizeText, fills: false)
                    }
                }
            }
            .padding(.bottom, 6)
        }
    }
}
