import Foundation
import RAProto
import Testing

@testable import RACore

/// Shell-side viewer fetch status & saved filename formatting.
/// Image collection, indexing, source captions, dimensions, and display-copy rules live in `clientcore/domain/images`.
@Suite(.timeLimit(.minutes(2))) struct ImageViewingTests {
    @Test func eachStateSaysWhatIsThereToSee() {
        #expect(viewerNote(.loading, sync: .synced) == nil)
        #expect(viewerNote(.ready, sync: .synced) == nil)
        #expect(viewerNote(.notSynced, sync: .previewOnly) == L10n.imageOriginalOnComputer())
        #expect(viewerNote(.notSynced, sync: .nameOnly) == L10n.imageIosNameOnly())
        #expect(viewerNote(.expired, sync: .synced) == L10n.imageOriginalExpired())
        #expect(viewerNote(.offline, sync: .synced) == L10n.imageLoadConnected())
        #expect(viewerNote(.failed(why: "超时"), sync: .synced) == "没能下载：超时 · 点按重试")
        #expect(viewerNote(.corrupt(why: "图片内容和格式对不上"), sync: .synced) == "图片校验失败：图片内容和格式对不上")
    }

    @Test func onlyAFetchThatMayWorkNextTimeIsRetried() {
        #expect(viewerCanRetry(.failed(why: "x")) && viewerCanRetry(.offline))
        for b in [BigImage.loading, .ready, .notSynced, .expired, .corrupt(why: "x")] {
            #expect(!viewerCanRetry(b))
        }
    }

    @Test func howAFetchEndedBecomesAState() {
        #expect(viewerNote(.retiredHistory, sync: .synced) == L10n.errorsThisHistoryUsesAnOldEncryptionFormatAndCan())
        let ok = PBSessionImageLoadedEffect.with {
            $0.status = .ok
            $0.format = .png
            $0.data = Data([1, 2, 3])
        }
        let loaded = viewerOutcome(.success(ok), online: true)
        #expect(loaded.state == .ready && loaded.data == Data([1, 2, 3]) && loaded.format == .png)
        #expect(viewerOutcome(.success(.with { $0.status = .expired }), online: true).state == .expired)
        #expect(viewerOutcome(.success(.with { $0.status = .missing }), online: true).state == .notSynced)
        let bad = PBSessionImageLoadedEffect.with {
            $0.status = .bad
            $0.errorText = .with { $0.literal = "坏了" }
        }
        #expect(viewerOutcome(.success(bad), online: true).state == .corrupt(why: "坏了"))
        // Without a connection a failure is no failure of the image's: it loads once there is one.
        #expect(viewerOutcome(.failure(UserError("断了")), online: false).state == .offline)
        #expect(viewerOutcome(.failure(UserError("断了")), online: true).state == .failed(why: "断了"))
        #expect(viewerOutcome(.failure(UserError("断了")), online: true).data == nil)
    }
}
