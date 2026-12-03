package io.github.lewin671.remoteagent.core

import io.github.lewin671.remoteagent.corebind.Corebind
import java.io.File
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.Locale

const val KEY_SIZE = 32

private val random = SecureRandom()

fun randomBytes(n: Int): ByteArray = ByteArray(n).also { random.nextBytes(it) }

fun ByteArray.hex(): String = buildString(size * 2) {
    for (b in this@hex) append(String.format(Locale.ROOT, "%02x", b.toInt() and 0xff))
}

fun sha256(vararg parts: ByteArray): ByteArray {
    val md = MessageDigest.getInstance("SHA-256")
    for (p in parts) md.update(p)
    return md.digest()
}

/** Streams a file through SHA-256; when [exactBytes] >= 0, returns null if EOF occurs early. */
fun sha256File(file: File, exactBytes: Long = -1L): ByteArray? {
    val md = MessageDigest.getInstance("SHA-256")
    if (exactBytes == 0L) return md.digest()
    val buf = ByteArray(64 * 1024)
    file.inputStream().use { input ->
        if (exactBytes < 0L) {
            while (true) {
                val read = input.read(buf)
                if (read < 0) break
                md.update(buf, 0, read)
            }
        } else {
            var remaining = exactBytes
            while (remaining > 0L) {
                val read = input.read(buf, 0, minOf(buf.size.toLong(), remaining).toInt())
                if (read <= 0) return null
                md.update(buf, 0, read)
                remaining -= read
            }
        }
    }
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
