package io.github.lewin671.remoteagent.core

import io.github.lewin671.remoteagent.corebind.Corebind
import java.security.MessageDigest
import java.security.SecureRandom

const val KEY_SIZE = 32

private val random = SecureRandom()

fun randomBytes(n: Int): ByteArray = ByteArray(n).also { random.nextBytes(it) }

fun ByteArray.hex(): String = joinToString("") { "%02x".format(it) }

fun sha256(vararg parts: ByteArray): ByteArray {
    val md = MessageDigest.getInstance("SHA-256")
    for (p in parts) md.update(p)
    return md.digest()
}

fun hmacSha256(key: ByteArray, message: ByteArray): ByteArray =
    javax.crypto.Mac.getInstance("HmacSHA256").apply {
        init(javax.crypto.spec.SecretKeySpec(key, "HmacSHA256"))
    }.doFinal(message)

/** HKDF-SHA256 with the given salt and info. */
fun hkdf(secret: ByteArray, salt: ByteArray?, info: ByteArray, size: Int): ByteArray =
    Corebind.hkdfSha256(secret, salt ?: ByteArray(0), info, size)

fun deriveScopeKey(key: ByteArray, purpose: String): ByteArray =
    hkdf(key, null, ("remote-agent/v1/$purpose").toByteArray(), KEY_SIZE)

object Secret {
    /** The server's origin; plain http only for local addresses. */
    fun checkServer(url: String, allowPlainHttp: Boolean = false): String {
        val u = try {
            java.net.URI(url.trim())
        } catch (e: java.net.URISyntaxException) {
            throw MessageArgumentException(UiMessages.errorsAndroidInvalidServerAddress().messageText())
        }
        val host = u.host ?: throw MessageArgumentException(UiMessages.errorsAndroidInvalidServerAddress().messageText())
        requireMessage(u.rawUserInfo == null) { UiMessages.errorsTheServerAddressCannotIncludeAUsernameOrPassword().messageText() }
        val local = host in setOf("localhost", "127.0.0.1", "[::1]", "::1") || (allowPlainHttp && host == "10.0.2.2")
        when (u.scheme) {
            "https" -> {}
            "http" -> if (!local) throw MessageArgumentException(UiMessages.errorsTheServerMustUseHttps().messageText())
            else -> throw MessageArgumentException(UiMessages.errorsAndroidInvalidServerAddress().messageText())
        }
        val port = if (u.port == -1) "" else ":${u.port}"
        return "${u.scheme}://$host$port"
    }
}

fun newRequestId(): String = randomBytes(16).hex()

val RETIRED_HISTORY_ERROR = UiMessages.errorsThisHistoryUsesAnOldEncryptionFormatAndCan().messageText()
