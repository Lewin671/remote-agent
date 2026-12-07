import Foundation
import Testing

@testable import RemoteAgent

@MainActor
@Suite struct SessionStoreTests {
    let store = SessionStore()

    @Test func aRefusalReasonStaysWithItsApprovalAndIsNotCarriedToAnother() {
        store.setReason("A1", "先别删")
        #expect(store.reason("A1") == "先别删")
        #expect(store.reason("A2").isEmpty)
        #expect(store.reason("A1") == "先别删")
    }
}
