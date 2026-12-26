import Corebind
import Foundation
import RAProto
import SwiftProtobuf

public enum CoreClientError: Error, Sendable {
    case unavailable
    case bind(String)
}

/// Thin SwiftProtobuf wrapper around the gomobile `CorebindCore` handle.
public final class CoreClient: @unchecked Sendable {
    private let raw: CorebindCore
    private var closed = false

    public init() throws {
        guard let core = CorebindNew() else {
            throw CoreClientError.unavailable
        }
        self.raw = core
    }

    public func dispatch(_ event: PBCoreEvent) throws -> PBCoreEffectBatch {
        guard !closed else { throw CoreClientError.unavailable }
        let input = try event.serializedData()
        do {
            let output = try raw.dispatch(input)
            return try PBCoreEffectBatch(serializedBytes: output)
        } catch let error as NSError where error.domain == "Foundation._GenericObjCError" && error.code == 0 {
            // Go returns an empty []byte(nil) for an empty batch, which gomobile maps to (nil, nil).
            return PBCoreEffectBatch()
        } catch {
            throw CoreClientError.bind(error.localizedDescription)
        }
    }

    public func viewBytes(_ screen: PBCoreScreen) throws -> Data {
        guard !closed else { throw CoreClientError.unavailable }
        let input = try screen.serializedData()
        do {
            return try raw.view(input)
        } catch let error as NSError where error.domain == "Foundation._GenericObjCError" && error.code == 0 {
            return Data()
        } catch {
            throw CoreClientError.bind(error.localizedDescription)
        }
    }

    public func view(_ screen: PBCoreScreen) throws -> PBCoreViewModel {
        let output = try viewBytes(screen)
        if output.isEmpty { return PBCoreViewModel() }
        do {
            return try PBCoreViewModel(serializedBytes: output)
        } catch {
            throw CoreClientError.bind(error.localizedDescription)
        }
    }

    public func close() {
        guard !closed else { return }
        closed = true
        raw.close()
    }

    deinit {
        if !closed { raw.close() }
    }
}

/// Derives the account-specific HMAC key used to obfuscate remembered home scopes on disk.
public func scopeHmacKey(localKey: Data) -> Data {
    deriveScopeKey(key: localKey, purpose: "home-scope")
}
