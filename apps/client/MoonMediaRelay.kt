package dev.mygo

import java.io.ByteArrayOutputStream
import java.io.IOException
import java.io.InputStream
import java.io.OutputStream
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.ServerSocket
import java.net.Socket
import java.net.URL
import java.net.URLDecoder
import java.net.URLEncoder
import java.nio.charset.StandardCharsets
import java.util.Collections
import java.util.LinkedHashMap
import java.util.UUID
import java.util.concurrent.Executors
import javax.net.ssl.SSLSocket

/**
 * Loopback playback relay. MediaPlayer reaches http://127.0.0.1 without cleartext
 * exceptions on public hosts; this relay fetches the real stream with the source's
 * Referer/User-Agent/Cookie headers and rewrites HLS playlists so segments, sub-
 * playlists and encryption keys inherit the same headers. Plain HTTP upstreams are
 * fetched with raw sockets because Android's cleartext policy only grants loopback.
 */
object MoonMediaRelay {
    private data class Entry(val url: String, val headers: Map<String, String>)

    private const val MAX_ENTRIES = 256
    private const val MAX_PLAYLIST = 4 * 1024 * 1024
    private const val DEFAULT_UA = "Mozilla/5.0 (Linux; Android 13) AppleWebKit/537.36 Chrome/120.0 Mobile Safari/537.36"
    private val entries = Collections.synchronizedMap(object : LinkedHashMap<String, Entry>(128, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<String, Entry>?): Boolean = size > MAX_ENTRIES
    })
    private var server: ServerSocket? = null
    private var baseUrl = ""
    private val pool = Executors.newCachedThreadPool { r ->
        Thread(r, "media-relay").apply { isDaemon = true }
    }
    private val safeHeaderNames = setOf("referer", "user-agent", "cookie", "origin", "accept", "accept-language")

    @Synchronized
    fun register(rawUrl: String, headers: Map<String, String>?): String? {
        val target = normalizeTarget(rawUrl) ?: return null
        val clean = cleanHeaders(headers)
        val s = ensureServer() ?: return null
        val id = UUID.randomUUID().toString() + if (URL(target).path.endsWith(".m3u8", true)) ".m3u8" else ""
        entries[id] = Entry(target, clean)
        return "$baseUrl/m/$id"
    }

    private fun cleanHeaders(headers: Map<String, String>?): Map<String, String> {
        val clean = LinkedHashMap<String, String>()
        headers?.forEach { (k, v) ->
            val key = k.trim()
            val value = v.trim()
            if (safeHeaderNames.contains(key.lowercase()) && value.length <= 2048 && !value.contains('\r') && !value.contains('\n')) {
                clean[key] = value
            }
        }
        return clean
    }

    private fun normalizeTarget(raw: String): String? {
        val trimmed = raw.trim()
        if (!trimmed.startsWith("http://", true) && !trimmed.startsWith("https://", true)) return null
        return try {
            val u = URL(trimmed)
            if (trimmed.any { it <= ' ' } || u.host.isNullOrBlank() || u.userInfo != null || isLoopback(u.host.lowercase())) null else trimmed
        } catch (_: Exception) {
            null
        }
    }

    @Synchronized
    private fun ensureServer(): ServerSocket? {
        server?.let { if (!it.isClosed) return it }
        return try {
            val s = ServerSocket(0, 128, InetAddress.getByName("127.0.0.1"))
            server = s
            baseUrl = "http://127.0.0.1:" + s.localPort
            pool.execute {
                while (!s.isClosed) {
                    try {
                        val client = s.accept()
                        pool.execute { serve(client) }
                    } catch (_: IOException) {
                        if (s.isClosed) break
                    }
                }
            }
            s
        } catch (_: Exception) {
            null
        }
    }

    private fun serve(client: Socket) {
        client.use { socket ->
            socket.soTimeout = 20000
            try {
                val input = socket.getInputStream()
                val first = input.readLine()
                if (first.isEmpty()) return
                val parts = first.split(' ')
                val method = parts.getOrElse(0) { "GET" }.uppercase()
                val path = parts.getOrElse(1) { "" }
                var range: String? = null
                while (true) {
                    val line = input.readLine()
                    if (line.isEmpty()) break
                    val idx = line.indexOf(':')
                    if (idx > 0 && line.substring(0, idx).trim().equals("range", true)) {
                        range = line.substring(idx + 1).trim()
                    }
                }
                val out = socket.getOutputStream()
                if (method != "GET" && method != "HEAD") {
                    writeSimple(out, 405, "Method Not Allowed")
                    return
                }
                if (!path.startsWith("/m/")) {
                    writeSimple(out, 404, "Not Found")
                    return
                }
                val afterPrefix = path.removePrefix("/m/")
                val id = afterPrefix.substringBefore('?')
                val queryIdx = afterPrefix.indexOf('?')
                val query = if (queryIdx >= 0) afterPrefix.substring(queryIdx + 1) else ""
                var subUrl: String? = null
                for (pair in query.split('&')) {
                    val kv = pair.split('=', limit = 2)
                    if (kv.size == 2 && kv[0] == "u") {
                        subUrl = try { URLDecoder.decode(kv[1], "UTF-8") } catch (_: Exception) { null }
                    }
                }
                val entry = entries[id]
                if (entry == null) {
                    writeSimple(out, 404, "Expired")
                    return
                }
                val target = if (subUrl != null) {
                    val resolved = normalizeTarget(subUrl)
                    if (resolved == null || query != childQuery(id, resolved)) {
                        writeSimple(out, 403, "Forbidden")
                        return
                    }
                    resolved
                } else entry.url
                relay(id, out, target, entry.headers, range, method == "HEAD", 0)
            } catch (_: Exception) {
                // Client disconnected or upstream timed out; close quietly.
            }
        }
    }

    private fun relay(id: String, out: OutputStream, rawUrl: String, headers: Map<String, String>, range: String?, head: Boolean, depth: Int) {
        if (depth > 3) throw IOException("too many redirects")
        val u = URL(rawUrl)
        if (!isPublicHostName(u.host.lowercase()) || isLoopback(u.host.lowercase())) throw IOException("forbidden upstream")
        val port = if (u.port > 0) u.port else (if (u.protocol.equals("https", true)) 443 else 80)
        val rawSocket = Socket()
        var socket: Socket = rawSocket
        try {
            rawSocket.soTimeout = 20000
            val addr = InetAddress.getAllByName(u.host).filter { isPublicAddress(it) }
            if (addr.isEmpty()) throw IOException("private upstream")
            rawSocket.connect(InetSocketAddress(addr.first(), port), 10000)
            if (u.protocol.equals("https", ignoreCase = true)) {
                val ssl = SSLSocketFactoryHolder.factory.createSocket(rawSocket, u.host, port, true) as SSLSocket
                ssl.sslParameters = ssl.sslParameters.apply { endpointIdentificationAlgorithm = "HTTPS" }
                ssl.startHandshake()
                socket = ssl
            }
            val targetPath = (u.path.ifEmpty { "/" }) + (if (u.query != null) "?" + u.query else "")
            val headerLines = StringBuilder("GET ").append(targetPath).append(" HTTP/1.1\r\nHost: ").append(u.host)
            if (u.port > 0 && port != (if (u.protocol.equals("https", true)) 443 else 80)) headerLines.append(":$port")
            headerLines.append("\r\n")
            var wroteUA = false
            headers.forEach { (k, v) ->
                headerLines.append(k).append(": ").append(v).append("\r\n")
                if (k.equals("user-agent", true)) wroteUA = true
            }
            if (!wroteUA) headerLines.append("User-Agent: ").append(DEFAULT_UA).append("\r\n")
            headerLines.append("Accept-Encoding: identity\r\nConnection: close\r\n")
            if (range != null && range.matches(Regex("bytes=[0-9]+-[0-9]*"))) headerLines.append("Range: ").append(range).append("\r\n")
            headerLines.append("\r\n")
            val output = socket.getOutputStream()
            output.write(headerLines.toString().toByteArray(StandardCharsets.ISO_8859_1))
            output.flush()
            val input = socket.getInputStream()
            val statusLine = input.readLine()
            val status = statusLine.split(' ').getOrNull(1)?.toIntOrNull() ?: 502
            val respHeaders = LinkedHashMap<String, String>()
            while (true) {
                val line = input.readLine()
                if (line.isEmpty()) break
                val idx = line.indexOf(':')
                if (idx > 0) respHeaders[line.substring(0, idx).trim().lowercase()] = line.substring(idx + 1).trim()
            }
            if (status in listOf(301, 302, 303, 307, 308)) {
                val loc = respHeaders["location"] ?: throw IOException("redirect without location")
                socket.close()
                val next = URL(u, loc).toString()
                relay(id, out, normalizeTarget(next) ?: throw IOException("invalid redirect"), headers, range, head, depth + 1)
                return
            }
            val contentType = (respHeaders["content-type"] ?: "").lowercase()
            val finalPath = (u.path).lowercase()
            val chunked = respHeaders["transfer-encoding"]?.lowercase()?.contains("chunked") == true
            val isPlaylist = contentType.contains("mpegurl") || finalPath.endsWith(".m3u8")
            if (isPlaylist && status in 200..299) {
                val bytes = if (chunked) readChunked(input, MAX_PLAYLIST) else input.readBytesLimited(MAX_PLAYLIST)
                socket.close()
                val text = String(bytes, StandardCharsets.UTF_8)
                if (text.trimStart().startsWith("#EXTM3U")) {
                    val rewritten = rewritePlaylist(text, rawUrl, id)
                    val body = rewritten.toByteArray(StandardCharsets.UTF_8)
                    val h = StringBuilder("HTTP/1.1 200 OK\r\nContent-Type: application/vnd.apple.mpegurl\r\nContent-Length: ")
                        .append(body.size).append("\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n")
                    out.write(h.toString().toByteArray(StandardCharsets.ISO_8859_1))
                    if (!head) out.write(body)
                    out.flush()
                    return
                }
            }
            val headerBlock = StringBuilder("HTTP/1.1 ").append(status).append(" Relay\r\n")
            for (k in listOf("content-type", "content-length", "content-range", "accept-ranges")) {
                val v = respHeaders[k] ?: continue
                headerBlock.append(k).append(": ").append(v).append("\r\n")
            }
            if (!respHeaders.containsKey("content-type")) headerBlock.append("Content-Type: application/octet-stream\r\n")
            headerBlock.append("Cache-Control: no-store\r\nConnection: close\r\n\r\n")
            out.write(headerBlock.toString().toByteArray(StandardCharsets.ISO_8859_1))
            out.flush()
            if (!head && status !in listOf(204, 304)) {
                if (chunked) copyChunked(input, out) else input.copyTo(out)
            }
            socket.close()
        } catch (e: Exception) {
            try { socket.close() } catch (_: Exception) {}
            throw e
        }
    }

    private object SSLSocketFactoryHolder {
        val factory = javax.net.ssl.SSLSocketFactory.getDefault() as javax.net.ssl.SSLSocketFactory
    }

    private fun rewritePlaylist(text: String, base: String, id: String): String {
        val out = StringBuilder()
        val lines = text.split(Regex("\r?\n"))
        for (line in lines) {
            val trimmed = line.trim()
            when {
                trimmed.isEmpty() -> { out.append('\n') }
                !trimmed.startsWith("#") -> {
                    out.append(playlistChild(base, trimmed, id)).append('\n')
                }
                trimmed.startsWith("#EXT-X-KEY:") || trimmed.startsWith("#EXT-X-MAP:") || trimmed.startsWith("#EXT-X-MEDIA:") -> {
                    val m = Regex("URI=\"([^\"]+)\"").find(trimmed)
                    if (m != null) {
                        out.append(trimmed.replace(m.value, "URI=\"" + playlistChild(base, m.groupValues[1], id) + "\"")).append('\n')
                    } else out.append(line).append('\n')
                }
                else -> out.append(line).append('\n')
            }
        }
        return out.toString()
    }

    // A child URL is valid only for the playlist that supplied it.
    private val key = javax.crypto.spec.SecretKeySpec(java.security.SecureRandom().generateSeed(32), "HmacSHA256")
    private fun childQuery(id: String, target: String): String {
        val mac = javax.crypto.Mac.getInstance("HmacSHA256")
        mac.init(key)
        val tag = java.util.Base64.getUrlEncoder().withoutPadding().encodeToString(mac.doFinal("$id\n$target".toByteArray()))
        return "u=" + URLEncoder.encode(target, "UTF-8") + "&tag=" + tag
    }

    private fun playlistChild(base: String, uri: String, id: String): String {
        val abs = normalizeTarget(URL(URL(base), uri).toString()) ?: throw IOException("invalid playlist URI")
        return "$baseUrl/m/$id?" + childQuery(id, abs)
    }

    private fun InputStream.readLine(): String {
        val buf = ByteArrayOutputStream()
        while (buf.size() < 8192) {
            val b = read()
            if (b < 0 || b == '\n'.code) break
            if (b != '\r'.code) buf.write(b)
        }
        return buf.toString(StandardCharsets.ISO_8859_1)
    }

    private fun InputStream.readBytesLimited(max: Int): ByteArray {
        val buf = ByteArrayOutputStream()
        val tmp = ByteArray(8192)
        while (true) {
            val n = read(tmp)
            if (n < 0) break
            buf.write(tmp, 0, n)
            if (buf.size() > max) throw IOException("too large")
        }
        return buf.toByteArray()
    }

    private fun readChunked(input: InputStream, max: Int): ByteArray {
        val out = ByteArrayOutputStream()
        while (true) {
            val line = input.readLine()
            val size = line.substringBefore(';').trim().toIntOrNull(16) ?: throw IOException("bad chunk")
            if (size == 0) {
                while (input.readLine().isNotEmpty()) { }
                break
            }
            if (out.size() + size > max) throw IOException("too large")
            val data = input.readNBytes(size)
            out.write(data)
            input.readLine()
        }
        return out.toByteArray()
    }

    private fun copyChunked(input: InputStream, out: OutputStream) {
        while (true) {
            val line = input.readLine()
            val size = line.substringBefore(';').trim().toIntOrNull(16) ?: return
            if (size == 0) {
                while (input.readLine().isNotEmpty()) { }
                break
            }
            val data = input.readNBytes(size)
            out.write(data)
            out.flush()
            input.readLine()
        }
    }

    private fun writeSimple(out: OutputStream, code: Int, message: String) {
        val body = message.toByteArray(StandardCharsets.UTF_8)
        out.write(("HTTP/1.1 $code $message\r\nContent-Type: text/plain\r\nContent-Length: " + body.size + "\r\nConnection: close\r\n\r\n").toByteArray(StandardCharsets.ISO_8859_1))
        out.write(body)
        out.flush()
    }

    private fun isLoopback(host: String) = host == "localhost" || host == "127.0.0.1" || host == "::1" || host.endsWith(".localhost")

    private fun isPublicHostName(host: String): Boolean =
        host.matches(Regex("^[a-z0-9.-]+\\.[a-z]{2,}$")) && !host.endsWith(".local") && !host.endsWith(".internal") && !host.contains("..")

    private fun isPublicAddress(ip: InetAddress): Boolean {
        if (ip.isSiteLocalAddress || ip.isLoopbackAddress || ip.isLinkLocalAddress || ip.isAnyLocalAddress || ip.isMulticastAddress) return false
        val b = ip.address
        val a = b[0].toInt() and 255
        val c = b[1].toInt() and 255
        if (b.size == 16) return (a and 224) == 32 && !(a == 32 && c == 2)
        return a != 0 && a < 224 && !(a == 100 && c in 64..127) && !(a == 198 && (c == 18 || c == 19)) && !(a == 192 && c == 0)
    }
}

