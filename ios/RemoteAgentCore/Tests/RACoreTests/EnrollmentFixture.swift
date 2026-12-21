import Corebind
import Foundation
import RAProto
import SwiftProtobuf

@testable import RACore

private let testRegisterContext = "remote-agent/v1/register\u{0}"
private let testPairApprovalContext = "remote-agent/v1/pair-approval\u{0}"
private let testPQPairApprovalContext = "ra-pq/pair-approval"

/// A synthetic authority phone backed by the Go `securityfixture` process and `MemorySecurityStoreV4`.
final class SyntheticPhone: @unchecked Sendable {
    let account: Account
    let accountPublicKey: Data
    let server: String
    let http: HTTP
    let api: TestApi
    let token: String
    let fixture: TestSecurity

    private init(
        account: Account,
        accountPublicKey: Data,
        server: String,
        http: HTTP,
        api: TestApi,
        token: String,
        fixture: TestSecurity
    ) {
        self.account = account
        self.accountPublicKey = accountPublicKey
        self.server = server
        self.http = http
        self.api = api
        self.token = token
        self.fixture = fixture
    }

    static func create(
        root: Data,
        server: String,
        http: HTTP,
        setupToken: String,
        recoverySeed: Data? = nil
    ) async throws -> SyntheticPhone {
        let accountPub = try testEdPublicKey(root)
        let accountId = deviceId(publicKey: accountPub)
        let edSeed = randomBytes(keySize)
        let edPub = try testEdPublicKey(edSeed)
        let devId = deviceId(publicKey: edPub)
        let api = try TestApi(server: server, http: http)
        let phoneAccount = Account(server: api.server, deviceId: devId, accountId: accountId)
        let (fixture, genesis) = try TestSecurity.initialize(
            phoneAccount,
            edSeed: edSeed,
            rootSeed: root,
            recovery: recoverySeed
        )
        let rec = try fixture.record(member: devId)
        var reg = PBDeviceRegistration()
        reg.accountPublicKey = accountPub
        reg.devicePublicKey = edPub
        reg.kind = .client
        reg.createdMs = Int64(Date().timeIntervalSince1970 * 1000)
        let regBytes = try reg.serializedData()
        let sig = try testEdSign(root, Data(testRegisterContext.utf8) + regBytes)
        var regReq = PBRegisterDeviceRequest()
        regReq.protocolVersion = relayProtocolVersion
        regReq.registration = regBytes
        regReq.signature = sig
        regReq.setupToken = setupToken
        regReq.deviceMlkemPublicKey = rec.mlkemPublic
        let regRes: PBRegisterDeviceResponse = try await api.unary("/remoteagent.v1.AuthService/RegisterDevice", regReq)
        guard regRes.deviceID == devId else { throw TestFailure("registered deviceId mismatch") }

        guard let store = fixture.store(devId) else { throw TestFailure("phone store missing") }
        let tok = try await testLoginWithStore(api: api, deviceId: devId, store: store).token
        var pinReq = PBPinSecurityDomainRequest()
        pinReq.genesisState = genesis
        let _: PBPinSecurityDomainResponse = try await api.unary("/remoteagent.v1.ClientService/PinSecurityDomain", pinReq, token: tok)
        var leaseReq = PBPutSecurityStateRequest()
        leaseReq.lease = rec.lease
        let _: PBPutSecurityStateResponse = try await api.unary("/remoteagent.v1.ClientService/PutSecurityState", leaseReq, token: tok)
        fixture.syncStoresForAll()
        return SyntheticPhone(
            account: phoneAccount,
            accountPublicKey: accountPub,
            server: api.server,
            http: http,
            api: api,
            token: tok,
            fixture: fixture
        )
    }

    @discardableResult
    func enroll(seed: Data, kind: PBDeviceKind) async throws -> (Account, FixtureRecord) {
        let authoritySeed = fixture.deviceSeeds[account.deviceId] ?? Data()
        let authorityPub = try testEdPublicKey(authoritySeed)
        let (rec, state) = try fixture.enroll(seed: seed, kind: kind)
        try await upload(state, lease: rec.lease)

        let now = Int64(Date().timeIntervalSince1970 * 1000)
        let candPub = try testEdPublicKey(seed)
        var reg = PBDeviceRegistration()
        reg.accountPublicKey = accountPublicKey
        reg.devicePublicKey = candPub
        reg.kind = kind
        reg.createdMs = now
        let regBytes = try reg.serializedData()

        var approval = PBPairApproval()
        approval.accountID = account.accountId
        approval.pairingID = randomBytes(16).hex
        approval.approverDeviceID = account.deviceId
        approval.approverPublicKey = authorityPub
        approval.candidateDevicePublicKey = candPub
        approval.candidateKind = kind
        approval.expiresMs = now + 10 * 60_000
        approval.nonce = randomBytes(16)
        let approvalBytes = try approval.serializedData()
        let approvalSig = try testEdSign(authoritySeed, Data(testPairApprovalContext.utf8) + approvalBytes)
        let authorityMLDSASeed = fixture.mldsaSeeds[account.deviceId] ?? Data()
        var pqErr: NSError?
        guard let approvalPqSig = CorebindMLDSA65Sign(authorityMLDSASeed, approvalBytes, testPQPairApprovalContext, &pqErr) else {
            throw pqErr ?? TestFailure("missing authority ML-DSA seed")
        }

        var req = PBRegisterDeviceRequest()
        req.protocolVersion = relayProtocolVersion
        req.registration = regBytes
        req.approval = approvalBytes
        req.approvalSignature = approvalSig
        req.approvalPqSignature = approvalPqSig
        req.deviceMlkemPublicKey = rec.mlkemPublic
        let res: PBRegisterDeviceResponse = try await api.unary("/remoteagent.v1.AuthService/RegisterDevice", req)
        guard res.deviceID == rec.member else { throw TestFailure("enrolled deviceId mismatch") }

        try fixture.seedMemberStore(rec, edSeed: seed)
        fixture.syncStoresForAll()
        return (Account(server: server, deviceId: rec.member, accountId: account.accountId), rec)
    }

    func remove(_ targets: [String]) async throws {
        let nextState = try fixture.remove(targets: targets)
        let rec = try fixture.record(member: account.deviceId)
        try await upload(nextState, lease: rec.lease)
        fixture.syncStoresForAll()
    }

    private func upload(_ state: Data, lease: Data) async throws {
        var req = PBPutSecurityStateRequest()
        req.lease = lease
        var s = PBSecurityState()
        s.state = state
        req.states = [s]
        let _: PBPutSecurityStateResponse = try await api.unary("/remoteagent.v1.ClientService/PutSecurityState", req, token: token)
    }
}
