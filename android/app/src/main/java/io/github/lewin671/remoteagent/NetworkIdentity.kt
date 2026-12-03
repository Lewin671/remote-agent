package io.github.lewin671.remoteagent

import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import java.net.Inet4Address
import java.net.Inet6Address
import java.net.InetAddress

private val NUMERIC_IP_REGEX = Regex("""^[0-9a-fA-F:.]+$""")

/**
 * Normalizes a LinkAddress string for network-switch detection:
 * - Drops link-local addresses (fe80::/10, 169.254.0.0/16) that do not determine internet routing.
 * - Normalizes global/ULA IPv6 addresses to their network prefix so RFC 4941 temporary privacy
 *   address rotation on the same subnet does not trigger spurious WS/Direct teardowns.
 */
internal fun normalizeLinkAddress(raw: String): String? {
    val slash = raw.indexOf('/')
    val hostPart = (if (slash >= 0) raw.substring(0, slash) else raw).substringBefore('%').trim()
    val prefixPart = if (slash >= 0) raw.substring(slash + 1).trim().toIntOrNull() else null
    if (hostPart.isEmpty() || !NUMERIC_IP_REGEX.matches(hostPart)) return raw
    val addr = runCatching { InetAddress.getByName(hostPart) }.getOrNull() ?: return raw
    if (addr.isLinkLocalAddress) return null
    if (addr is Inet6Address && prefixPart != null && prefixPart in 0..128) {
        val bytes = addr.address
        val fullBytes = prefixPart / 8
        val remBits = prefixPart % 8
        if (fullBytes < bytes.size) {
            if (remBits > 0) {
                val mask = (0xff shl (8 - remBits)) and 0xff
                bytes[fullBytes] = (bytes[fullBytes].toInt() and mask).toByte()
                for (i in fullBytes + 1 until bytes.size) bytes[i] = 0
            } else {
                for (i in fullBytes until bytes.size) bytes[i] = 0
            }
        }
        val prefixAddr = InetAddress.getByAddress(bytes).hostAddress ?: hostPart
        return "$prefixAddr/$prefixPart"
    }
    return raw
}

private fun isLinkLocalRoute(route: String): Boolean {
    val trimmed = route.trim().lowercase()
    return trimmed.startsWith("fe80:") || trimmed.startsWith("169.254.")
}

private enum class IpFamily { V4, V6, OTHER }

private fun classifyHostFamily(host: String): IpFamily {
    val clean = host.substringBefore('%').trim()
    if (clean.isEmpty() || !NUMERIC_IP_REGEX.matches(clean)) return IpFamily.OTHER
    val addr = runCatching { InetAddress.getByName(clean) }.getOrNull() ?: return IpFamily.OTHER
    return when (addr) {
        is Inet4Address -> IpFamily.V4
        is Inet6Address -> IpFamily.V6
        else -> IpFamily.OTHER
    }
}

private fun classifyLinkAddress(normalized: String): IpFamily =
    classifyHostFamily(normalized.substringBefore('/'))

private fun classifyRoute(route: String): IpFamily {
    val destination = route.trim()
        .substringBefore("->")
        .substringBefore(' ')
        .substringBefore('/')
        .trim()
    return classifyHostFamily(destination)
}

/** Structured observation for a default route; never logged or persisted. */
internal data class NetworkSnapshot(
    val available: Boolean,
    val handle: Long?,
    val name: String?,
    val ipv4Addresses: List<String>,
    val ipv6Addresses: List<String>,
    val otherAddresses: List<String>,
    val ipv4Routes: List<String>,
    val ipv6Routes: List<String>,
    val otherRoutes: List<String>,
    val ipv4Dns: List<String>,
    val ipv6Dns: List<String>,
    val otherDns: List<String>,
    val transports: List<Int>,
    val capabilities: List<Int>,
    val signature: String,
)

/**
 * Returns true when [next] is purely an additive IPv6 update (e.g. SLAAC/RA arriving 0.5-0.65s
 * after IPv4 DHCP) on the exact same already-usable IPv4 network. Existing IPv4 WS/Direct paths
 * remain valid, so this must not trigger a second networkChanged teardown/rebuild.
 */
internal fun isAdditiveIpv6Supplement(previous: NetworkSnapshot, next: NetworkSnapshot): Boolean {
    if (!previous.available || !next.available) return false
    if (previous.handle == null || previous.handle != next.handle) return false
    if (previous.name != next.name) return false
    if (previous.transports != next.transports) return false
    if (previous.capabilities != next.capabilities) return false
    if (previous.ipv4Addresses.isEmpty()) return false
    if (previous.ipv4Addresses != next.ipv4Addresses) return false
    if (previous.otherAddresses != next.otherAddresses) return false
    if (previous.ipv4Routes != next.ipv4Routes) return false
    if (previous.otherRoutes != next.otherRoutes) return false
    if (previous.ipv4Dns != next.ipv4Dns) return false
    if (previous.otherDns != next.otherDns) return false
    if (!next.ipv6Addresses.containsAll(previous.ipv6Addresses)) return false
    if (!next.ipv6Routes.containsAll(previous.ipv6Routes)) return false
    if (!next.ipv6Dns.containsAll(previous.ipv6Dns)) return false
    return next.ipv6Addresses.size > previous.ipv6Addresses.size ||
        next.ipv6Routes.size > previous.ipv6Routes.size ||
        next.ipv6Dns.size > previous.ipv6Dns.size
}

internal fun networkSnapshot(
    available: Boolean,
    handle: Long?,
    name: String?,
    addresses: List<String>?,
    routes: List<String>?,
    dns: List<String>?,
    transports: List<Int>,
    capabilities: List<Int>,
): NetworkSnapshot {
    val normAddresses = addresses?.mapNotNull(::normalizeLinkAddress)?.distinct()?.sorted()
    val normRoutes = routes?.filterNot(::isLinkLocalRoute)?.distinct()?.sorted()
    val normDns = dns?.distinct()?.sorted()
    val normTransports = transports.distinct().sorted()
    val normCapabilities = capabilities
        .filterNot { it == NetworkCapabilities.NET_CAPABILITY_VALIDATED }
        .distinct()
        .sorted()
    val sig = listOf(
        handle,
        name,
        normAddresses,
        normRoutes,
        normDns,
        normTransports,
        normCapabilities,
    ).toString()

    val ipv4Addrs = ArrayList<String>()
    val ipv6Addrs = ArrayList<String>()
    val otherAddrs = ArrayList<String>()
    normAddresses?.forEach { addr ->
        when (classifyLinkAddress(addr)) {
            IpFamily.V4 -> ipv4Addrs.add(addr)
            IpFamily.V6 -> ipv6Addrs.add(addr)
            IpFamily.OTHER -> otherAddrs.add(addr)
        }
    }

    val ipv4Routes = ArrayList<String>()
    val ipv6Routes = ArrayList<String>()
    val otherRoutes = ArrayList<String>()
    normRoutes?.forEach { route ->
        when (classifyRoute(route)) {
            IpFamily.V4 -> ipv4Routes.add(route)
            IpFamily.V6 -> ipv6Routes.add(route)
            IpFamily.OTHER -> otherRoutes.add(route)
        }
    }

    val ipv4Dns = ArrayList<String>()
    val ipv6Dns = ArrayList<String>()
    val otherDns = ArrayList<String>()
    normDns?.forEach { host ->
        when (classifyHostFamily(host)) {
            IpFamily.V4 -> ipv4Dns.add(host)
            IpFamily.V6 -> ipv6Dns.add(host)
            IpFamily.OTHER -> otherDns.add(host)
        }
    }

    return NetworkSnapshot(
        available = available,
        handle = handle,
        name = name,
        ipv4Addresses = ipv4Addrs,
        ipv6Addresses = ipv6Addrs,
        otherAddresses = otherAddrs,
        ipv4Routes = ipv4Routes,
        ipv6Routes = ipv6Routes,
        otherRoutes = otherRoutes,
        ipv4Dns = ipv4Dns,
        ipv6Dns = ipv6Dns,
        otherDns = otherDns,
        transports = normTransports,
        capabilities = normCapabilities,
        signature = sig,
    )
}

internal fun networkSnapshot(
    network: Network?,
    properties: LinkProperties?,
    capabilities: NetworkCapabilities?,
): NetworkSnapshot = networkSnapshot(
    available = network != null,
    handle = network?.networkHandle,
    name = properties?.interfaceName,
    addresses = properties?.linkAddresses?.map { it.toString() },
    routes = properties?.routes?.map { it.toString() },
    dns = properties?.dnsServers?.mapNotNull { it.hostAddress },
    transports = (0..7).filter { capabilities?.hasTransport(it) == true },
    capabilities = listOf(
        NetworkCapabilities.NET_CAPABILITY_INTERNET,
        NetworkCapabilities.NET_CAPABILITY_NOT_METERED,
        NetworkCapabilities.NET_CAPABILITY_NOT_VPN,
    ).filter { capabilities?.hasCapability(it) == true },
)

/** Canonical in-memory identity for a default route; never logged or persisted. */
internal fun networkIdentity(
    handle: Long?, name: String?, addresses: List<String>?, routes: List<String>?, dns: List<String>?,
    transports: List<Int>, capabilities: List<Int>,
): String = networkSnapshot(
    available = handle != null,
    handle = handle,
    name = name,
    addresses = addresses,
    routes = routes,
    dns = dns,
    transports = transports,
    capabilities = capabilities,
).signature

/**
 * Both baseline attachment and callbacks describe the same observed route.
 * Excludes NET_CAPABILITY_VALIDATED because probe-state churn during Wi-Fi setup or transient
 * reachability checks is not a real route change and must not tear down WS/Direct.
 */
internal fun networkIdentity(
    network: Network?, properties: LinkProperties?, capabilities: NetworkCapabilities?,
): String = networkSnapshot(network, properties, capabilities).signature

/**
 * Coalesces rapid ConnectivityManager NetworkCallback bursts (onAvailable -> onCapabilitiesChanged ->
 * onLinkPropertiesChanged, plus IPv6 SLAAC arrival) into a single network observation while delivering
 * offline loss immediately and bounding maximum coalesce delay.
 */
internal class NetworkObservationCoalescer<T>(
    private val scope: CoroutineScope,
    private val debounceMs: Long = 150L,
    private val maxWaitMs: Long = 500L,
    private val monotonic: () -> Long = { System.nanoTime() / 1_000_000L },
    private val emit: (observation: T, available: Boolean) -> Unit,
) {
    private val lock = Any()
    private var pendingJob: Job? = null
    private var firstPendingAtMs: Long = -1L
    private var pendingObservation: T? = null
    private var pendingAvailable: Boolean = true

    /** Cancels any pending debounced update and dispatches immediately on [scope]. */
    fun emitNow(observation: T, available: Boolean) {
        val jobToCancel: Job?
        synchronized(lock) {
            jobToCancel = pendingJob
            pendingJob = null
            firstPendingAtMs = -1L
            pendingObservation = null
        }
        jobToCancel?.cancel()
        scope.launch { emit(observation, available) }
    }

    /** Debounces bursts on [scope] up to [debounceMs], capped at [maxWaitMs] from the first burst event. */
    fun schedule(observation: T, available: Boolean) {
        val oldJob: Job?
        synchronized(lock) {
            val now = monotonic()
            if (firstPendingAtMs < 0L) firstPendingAtMs = now
            pendingObservation = observation
            pendingAvailable = available
            val remainingMax = (firstPendingAtMs + maxWaitMs - now).coerceAtLeast(0L)
            val delayMs = minOf(debounceMs, remainingMax)
            oldJob = pendingJob
            pendingJob = scope.launch {
                if (delayMs > 0L) delay(delayMs)
                val toEmit = synchronized(lock) {
                    val obs = pendingObservation ?: return@synchronized null
                    val avail = pendingAvailable
                    pendingObservation = null
                    pendingJob = null
                    firstPendingAtMs = -1L
                    obs to avail
                }
                if (toEmit != null) emit(toEmit.first, toEmit.second)
            }
        }
        oldJob?.cancel()
    }
}
