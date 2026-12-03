package io.github.lewin671.remoteagent.core

import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.util.UUID

/** Moves [src] onto [dst] atomically when supported, falling back to replace/rename. */
fun moveFileAtomic(src: File, dst: File) {
    try {
        Files.move(src.toPath(), dst.toPath(), StandardCopyOption.REPLACE_EXISTING, StandardCopyOption.ATOMIC_MOVE)
    } catch (_: Throwable) {
        try {
            Files.move(src.toPath(), dst.toPath(), StandardCopyOption.REPLACE_EXISTING)
        } catch (_: Throwable) {
            if (!src.renameTo(dst)) throw IOException("atomic_move_failed")
        }
    }
}

/**
 * Writes [target] via a sibling `.tmp` file and [moveFileAtomic], deleting the temporary file on
 * exit. When [sync] is true, fsyncs the file descriptor before replacing [target].
 */
fun writeFileAtomic(
    target: File,
    uniqueTmp: Boolean = true,
    sync: Boolean = false,
    write: (FileOutputStream) -> Unit,
) {
    val parent = target.parentFile
    if (parent != null && !parent.exists()) parent.mkdirs()
    val tmpName = if (uniqueTmp) "${target.name}.${UUID.randomUUID()}.tmp" else "${target.name}.tmp"
    val tmp = File(parent, tmpName)
    try {
        FileOutputStream(tmp).use { out ->
            write(out)
            if (sync) out.fd.sync()
        }
        moveFileAtomic(tmp, target)
    } finally {
        tmp.delete()
    }
}
