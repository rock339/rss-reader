package com.rssreader.mobile.data

import android.content.Context
import java.io.File
import java.security.MessageDigest

/**
 * Disk cache for article images served by /api/v1/assets/{id}. Images need the
 * Bearer token, so they are fetched through ApiClient rather than a plain image
 * loader, then written to filesDir for offline reading.
 */
class ArticleImageCache(
    context: Context,
    private val api: ApiClient,
    private val maxBytes: Long = 100L * 1024 * 1024
) {
    private val dir: File = File(context.filesDir, "images").apply { mkdirs() }

    fun cachedFile(pathOrUrl: String): File? {
        val file = File(dir, key(pathOrUrl))
        return file.takeIf { it.isFile && it.length() > 0 }
    }

    suspend fun ensureCached(pathOrUrl: String): File? {
        cachedFile(pathOrUrl)?.let { return it }
        return runCatching {
            val bytes = api.assetBytes(pathOrUrl)
            val target = File(dir, key(pathOrUrl))
            val tmp = File(dir, key(pathOrUrl) + ".tmp")
            tmp.writeBytes(bytes)
            if (!tmp.renameTo(target)) {
                target.writeBytes(bytes)
                tmp.delete()
            }
            evictIfNeeded()
            target
        }.getOrNull()
    }

    private fun key(pathOrUrl: String): String {
        val digest = MessageDigest.getInstance("SHA-256").digest(api.absoluteUrl(pathOrUrl).toByteArray())
        return digest.joinToString("") { "%02x".format(it) }
    }

    private fun evictIfNeeded() {
        val files = dir.listFiles()?.filter { it.isFile }?.sortedBy { it.lastModified() } ?: return
        var total = files.sumOf { it.length() }
        for (file in files) {
            if (total <= maxBytes) break
            total -= file.length()
            file.delete()
        }
    }
}
