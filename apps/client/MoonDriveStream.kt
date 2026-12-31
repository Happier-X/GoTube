package dev.mygo

import android.content.*
import android.database.Cursor
import android.net.Uri
import android.os.*
import android.os.storage.StorageManager
import android.system.ErrnoException
import android.system.OsConstants
import okhttp3.*
import java.io.FileNotFoundException
import java.net.Proxy
import java.util.UUID
import java.util.concurrent.TimeUnit

// Runs in :drive. Only a single opaque, read-only content URI crosses the
// process boundary. No CookieManager, redirects, proxy or player-supplied URL.
internal class MoonDriveStream : ContentProvider() {
    companion object {
        private val http = OkHttpClient.Builder().proxy(Proxy.NO_PROXY)
            .followRedirects(false).followSslRedirects(false)
            .dns(object : Dns {
                override fun lookup(hostname: String) =
                    Dns.SYSTEM.lookup(hostname).filter { MoonMediaRelay.isPublicAddress(it) }
            }).callTimeout(15, TimeUnit.SECONDS).build()
        private val main = Handler(Looper.getMainLooper())
        @Volatile private var active: Stream? = null

        fun prepare(context: Context, provider: String, url: String): Uri {
            require(MoonDriveTarget.media(provider, url))
            val uri = Uri.Builder().scheme("content").authority(context.packageName + ".gotube.drive")
                .appendPath(UUID.randomUUID().toString()).build()
            val file = Stream(uri, url)
            file.read(0, 0)
            synchronized(this) {
                active?.stop()
                active = file
            }
            main.postDelayed({ expire(uri) }, 60000)
            return uri
        }

        private fun expire(uri: Uri) {
            val file = active?.takeIf { it.uri == uri } ?: return
            val remaining = 1800000L - (SystemClock.elapsedRealtime() - file.lastRead)
            if (!file.opened || remaining <= 0) revoke(uri)
            else main.postDelayed({ expire(uri) }, remaining)
        }

        @Synchronized fun revoke(uri: Uri) {
            val file = active ?: return
            if (file.uri == uri) {
                active = null
                file.stop()
            }
        }
    }

    private class Stream(val uri: Uri, val url: String) {
        @Volatile var opened = false
        @Volatile var lastRead = SystemClock.elapsedRealtime()
        @Volatile var stopped = false
        @Volatile var current: Call? = null
        var length = 0L
        private var base = 0L
        private var bytes = ByteArray(0)
        private var etag: String? = null

        fun stop() {
            stopped = true
            current?.cancel()
        }

        fun read(start: Long, end: Long) {
            val request = Request.Builder().url(url).header("Range", "bytes=$start-$end")
                .header("Accept-Encoding", "identity")
            etag?.let { request.header("If-Range", it) }
            val call = http.newCall(request.build())
            current = call
            check(!stopped)
            call.execute().use { response ->
                val total = MoonDriveTarget.rangeSize(response.header("Content-Range"), start, end)
                val mime = response.header("Content-Type").orEmpty().substringBefore(";").trim()
                check(response.code == 206 && total > 0 && (length == 0L || total == length))
                check(mime.startsWith("video/") || mime == "application/octet-stream")
                check(response.header("Content-Encoding", "identity") == "identity")
                val body = checkNotNull(response.body)
                check(body.contentLength() == end - start + 1 && end - start < 1048576)
                val data = body.bytes()
                check(!stopped)
                if (length == 0L) etag = response.header("ETag")?.takeIf { it.startsWith('"') }
                length = total
                base = start
                bytes = data
            }
        }

        @Synchronized fun copy(offset: Long, count: Int, data: ByteArray): Int {
            check(!stopped && offset >= 0)
            lastRead = SystemClock.elapsedRealtime()
            if (offset >= length || count == 0) return 0
            if (bytes.size == 1 || offset < base || offset >= base + bytes.size)
                read(offset, minOf(length - 1, offset + 1048575))
            val pos = (offset - base).toInt()
            val n = minOf(bytes.size - pos, count, data.size)
            bytes.copyInto(data, 0, pos, pos + n)
            return n
        }
    }

    override fun onCreate() = true
    override fun getType(uri: Uri) = if (active?.uri == uri) "video/*" else null
    override fun query(uri: Uri, columns: Array<out String>?, where: String?, args: Array<out String>?, sort: String?): Cursor? = null
    override fun insert(uri: Uri, values: ContentValues?): Uri? = null
    override fun update(uri: Uri, values: ContentValues?, where: String?, args: Array<out String>?) = 0
    override fun delete(uri: Uri, where: String?, args: Array<out String>?): Int {
        revoke(uri)
        return 1
    }

    override fun openFile(uri: Uri, mode: String): ParcelFileDescriptor {
        val file = active?.takeIf { mode == "r" && it.uri == uri } ?: throw FileNotFoundException()
        val storage = context?.getSystemService(StorageManager::class.java) ?: throw FileNotFoundException()
        val worker = HandlerThread("DriveRead").apply { start() }
        val callback = object : ProxyFileDescriptorCallback() {
            override fun onGetSize() = file.length
            override fun onRead(offset: Long, size: Int, data: ByteArray): Int =
                try { file.copy(offset, size, data) }
                catch (_: Exception) { throw ErrnoException("read", OsConstants.EIO) }
            override fun onRelease() { worker.quitSafely() }
        }
        try {
            return storage.openProxyFileDescriptor(ParcelFileDescriptor.MODE_READ_ONLY, callback,
                Handler(worker.looper)).also { file.opened = true }
        } catch (e: Exception) {
            worker.quitSafely()
            throw FileNotFoundException()
        }
    }
}
