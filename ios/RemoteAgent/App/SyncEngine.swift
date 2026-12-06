// Network path observation and local account storage wiring.
import Foundation
import Network
import RACore
import os

/// What the system says of this device's network. It is evidence, not
/// proof: a path that looks fine may reach nothing, and one that looks down
/// may still reach a relay on this machine (the simulator, a VPN). So it
/// only words the notice and hurries a reconnect; the engine keeps trying
/// either way, and a connection that is up outranks it (architecture §9
/// 「断线时显示什么」).
struct NetworkPath: Equatable, Sendable {
    /// The system has a route out. `requiresConnection` counts: the route comes up when asked for.
    var available: Bool
    /// What the route goes over, such as `en0`: a change of it is a change of network.
    var interface: String
    var ipv4: Bool? = nil
    var ipv6: Bool? = nil
    var dns: Bool? = nil
    var expensive: Bool? = nil
    var constrained: Bool? = nil
    var signature: String { "\(available)/\(interface)/\(String(describing:ipv4))/\(String(describing:ipv6))/\(String(describing:dns))/\(String(describing:expensive))/\(String(describing:constrained))" }
}

/// Follows the default route. Android's counterpart is the default-network callback in RaApp.kt.
protocol NetworkWatching: Sendable {
    /// Calls `onChange` for the path now and for each later one, on any thread, until `stop`.
    func start(_ onChange: @escaping @Sendable (NetworkPath) -> Void)
    func stop()
}

final class SystemNetwork: NetworkWatching {
    private let monitor = NWPathMonitor()
    private let queue = DispatchQueue(label: "ra.network")

    func start(_ onChange: @escaping @Sendable (NetworkPath) -> Void) {
        monitor.pathUpdateHandler = { path in
            onChange(NetworkPath(
                available: path.status != .unsatisfied,
                interface: path.availableInterfaces.filter { path.usesInterfaceType($0.type) }.map(\.name).sorted().joined(separator: ","),
                ipv4: path.supportsIPv4, ipv6: path.supportsIPv6, dns: path.supportsDNS,
                expensive: path.isExpensive, constrained: path.isConstrained))
        }
        monitor.start(queue: queue)
    }

    func stop() { monitor.cancel() }
}

/// Where the account and everything stored for it live. The real one is the
/// Keychain and the app's directories; tests give each run its own.
struct AccountStorage: Sendable {
    var vault: Vault
    var cacheRoot: URL
    var pending: PendingStore
    var sharedFileRoot: URL = SharedFileCenter.defaultRoot
    var connQualityFiles: ConnectionQualityFiles = ConnectionQualityFiles()

    static func standard() -> AccountStorage {
        let cacheRoot = CipherStore.defaultRoot
        let vault = Vault(onLegacyWipe: {
            try? CipherStore.eraseAll(root: cacheRoot)
        })
        return AccountStorage(
            vault: vault,
            cacheRoot: cacheRoot,
            pending: PendingStore(vault: vault),
            sharedFileRoot: SharedFileCenter.defaultRoot,
            connQualityFiles: ConnectionQualityFiles()
        )
    }
}
