package dev.mygo

import java.io.ByteArrayOutputStream
import java.io.EOFException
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
import java.util.zip.GZIPInputStream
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
    private data class Entry(
        val url: String, val headers: Map<String, String>, val adBlock: Boolean, val synced: Boolean = false
    )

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
    fun register(rawUrl: String, headers: Map<String, String>?, adBlock: Boolean = false): String? {
        val target = normalizeTarget(rawUrl) ?: return null
        if (!isPublicHostName(URL(target).host.lowercase())) return null
        val clean = cleanHeaders(headers)
        val s = ensureServer() ?: return null
        // Header-free HTTPS is relayed only for filtered HLS, including variants
        // whose signed URLs have no extension.
        val playlist = isManifestPath(URL(target).path) ||
            (adBlock && clean.isEmpty() && target.startsWith("https://", true))
        val id = UUID.randomUUID().toString() + if (playlist) ".m3u8" else ""
        entries[id] = Entry(target, clean, adBlock)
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
                val declaredPlaylist = query.endsWith("&playlist=1")
                val keepTimeline = query.endsWith("&sync=1&playlist=1")
                val target = if (subUrl != null) {
                    val resolved = normalizeTarget(subUrl)
                    if (resolved == null || query != childQuery(id, resolved, declaredPlaylist, keepTimeline)) {
                        writeSimple(out, 403, "Forbidden")
                        return
                    }
                    resolved
                } else entry.url
                val playlist = if (subUrl == null) id.endsWith(".m3u8") else declaredPlaylist
                val playback = if (keepTimeline) entry.copy(adBlock = false, synced = true) else entry
                relay(id, out, target, playback, range, method == "HEAD", 0, playlist)
            } catch (_: Exception) {
                // Client disconnected or upstream timed out; close quietly.
            }
        }
    }

    internal fun requestTarget(u: URL): String {
        val target = u.path.ifEmpty { "/" } + (if (u.query != null) "?" + u.query else "")
        // The HTTP header writer uses Latin-1. Escape only raw non-ASCII
        // bytes so existing escapes, '+' and signed query order survive.
        if (target.all { it.code < 128 }) return target
        val hex = "0123456789ABCDEF"
        return buildString(target.length) {
            for (byte in target.toByteArray(StandardCharsets.UTF_8)) {
                val n = byte.toInt() and 255
                if (n < 128) append(n.toChar())
                else append('%').append(hex[n shr 4]).append(hex[n and 15])
            }
        }
    }

    private fun relay(id: String, out: OutputStream, rawUrl: String, entry: Entry, range: String?, head: Boolean, depth: Int, playlist: Boolean, retryIncomplete: Boolean = true) {
        if (depth > 3) throw IOException("too many redirects")
        val u = URL(rawUrl)
        val manifestRequest = playlist || isManifestPath(u.path)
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
            val targetPath = requestTarget(u)
            val headerLines = StringBuilder("GET ").append(targetPath).append(" HTTP/1.1\r\nHost: ").append(u.host)
            if (u.port > 0 && port != (if (u.protocol.equals("https", true)) 443 else 80)) headerLines.append(":$port")
            headerLines.append("\r\n")
            var wroteUA = false
            entry.headers.forEach { (k, v) ->
                headerLines.append(k).append(": ").append(v).append("\r\n")
                if (k.equals("user-agent", true)) wroteUA = true
            }
            if (!wroteUA) headerLines.append("User-Agent: ").append(DEFAULT_UA).append("\r\n")
            headerLines.append("Accept-Encoding: identity\r\nConnection: close\r\n")
            if (!manifestRequest && range != null && range.matches(Regex("bytes=[0-9]+-[0-9]*"))) headerLines.append("Range: ").append(range).append("\r\n")
            headerLines.append("\r\n")
            val output = socket.getOutputStream()
            output.write(headerLines.toString().toByteArray(StandardCharsets.ISO_8859_1))
            output.flush()
            val input = socket.getInputStream().buffered()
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
                relay(id, out, normalizeTarget(next) ?: throw IOException("invalid redirect"), entry, range, head, depth + 1, manifestRequest, retryIncomplete)
                return
            }
            val contentType = (respHeaders["content-type"] ?: "").lowercase()
            val chunked = respHeaders["transfer-encoding"]?.lowercase()?.contains("chunked") == true
            val isPlaylist = manifestRequest || contentType.contains("mpegurl")
            if (isPlaylist && status in 200..299) {
                val bytes = try {
                    readManifest(input, status, respHeaders)
                } catch (e: IOException) {
                    socket.close()
                    // No player bytes have been sent yet. Retry only a truncated
                    // manifest, once, without forwarding the original byte range.
                    if (retryIncomplete && e is EOFException) {
                        relay(id, out, rawUrl, entry, null, head, depth, true, false)
                    } else {
                        writeSimple(out, 502, "Invalid playlist response")
                    }
                    return
                }
                socket.close()
                val text = String(bytes, StandardCharsets.UTF_8)
                val manifest = text.removePrefix("\uFEFF")
                if (manifest.trimStart().startsWith("#EXTM3U")) {
                    val rewritten = rewritePlaylist(manifest, rawUrl, id, entry.adBlock, entry.synced)
                    val body = rewritten.toByteArray(StandardCharsets.UTF_8)
                    val h = StringBuilder("HTTP/1.1 200 OK\r\nContent-Type: application/vnd.apple.mpegurl\r\nContent-Length: ")
                        .append(body.size).append("\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n")
                    out.write(h.toString().toByteArray(StandardCharsets.ISO_8859_1))
                    if (!head) out.write(body)
                    out.flush()
                    return
                }
                writeSimple(out, 502, "Invalid playlist")
                return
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

    // Require a boundary after the entire optional number. A normal segment
    // or CDN shard named ad2fb08e... is not a numbered ad like ad2.ts.
    private val adPath = Regex("""(?:^|/)(?:ads?|advert(?:isement)?|sponsor|preroll|midroll|postroll|adjump|redtraffic)[0-9]*(?:/|[._-]|$)""", RegexOption.IGNORE_CASE)
    private val escapedByte = Regex("%[0-9A-Fa-f]{2}")

    // Compare path components only. Decode unreserved ASCII once, never
    // encoded separators, query parameters or the signed URL sent upstream.
    private fun decodeUnreserved(path: String): String =
        if ('%' !in path) path else escapedByte.replace(path) {
            val c = it.value.substring(1).toInt(16).toChar()
            if (c in 'a'..'z' || c in 'A'..'Z' || c in '0'..'9' || c in "-._~") c.toString() else it.value
        }

    private fun isManifestPath(path: String): Boolean = decodeUnreserved(path).endsWith(".m3u8", true)

    private fun isAdPath(path: String): Boolean {
        val decoded = decodeUnreserved(path)
        if (!adPath.containsMatchIn(decoded)) return false
        if ("/../" !in decoded && !decoded.endsWith("/..")) return true
        // A relative reference such as ads/../episode.ts resolves outside ads.
        return try {
            adPath.containsMatchIn(java.net.URI(decoded).normalize().rawPath ?: return false)
        } catch (_: java.net.URISyntaxException) {
            false
        }
    }

    // Only edit complete VOD playlists. Removing segments changes sequence numbers
    // (implicit IVs) and may invalidate byte offsets or initialization sections.
    private fun rewriteVodBreaks(lines: List<String>, skipAds: Boolean): List<String> {
        if (!skipAds && lines.none { it.trimStart().startsWith("#EXT-X-CUE-OUT") }) return lines
        if (lines.none { it.trim() == "#EXT-X-ENDLIST" }) return lines
        val result = ArrayList<String>()
        var cue = false
        val segmentTags = ArrayList<String>()
        var durationIndex = -1
        var splice = false
        var kept = 0
        var removed = 0
        var boundary = false
        var copied = 0
        for ((index, raw) in lines.withIndex()) {
            val line = raw.trim()
            if (!skipAds && line.startsWith("#EXT-X-DISCONTINUITY-SEQUENCE:")) return lines
            when {
                // METHOD=NONE explicitly signals clear segments. Any other key
                // declaration anywhere still keeps the entire playlist intact.
                (line.startsWith("#EXT-X-KEY:") && line != "#EXT-X-KEY:METHOD=NONE") ||
                    line.startsWith("#EXT-X-MAP:") ||
                    line.startsWith("#EXT-X-BYTERANGE:") || line.startsWith("#EXT-X-STREAM-INF:") ||
                    line.startsWith("#EXT-X-PART:") || line.startsWith("#EXT-X-SKIP:") -> return lines
                line == "#EXT-X-CUE-OUT" || line.startsWith("#EXT-X-CUE-OUT:") -> {
                    if (cue || (!skipAds && boundary)) return lines
                    cue = true
                    boundary = true
                }
                line == "#EXT-X-CUE-IN" || line.startsWith("#EXT-X-CUE-IN:") -> {
                    if (!cue || (!skipAds && boundary)) return lines
                    cue = false
                    boundary = true
                }
                line.startsWith("#EXT-X-CUE-OUT-CONT:") && cue -> continue
                line == "#EXT-X-DISCONTINUITY" -> splice = true
                line == "#EXT-X-GAP" || line.startsWith("#EXT-X-PROGRAM-DATE-TIME:") ||
                    line.startsWith("#EXT-X-BITRATE:") -> if (skipAds) segmentTags.add(raw)
                line.startsWith("#EXTINF:") -> {
                    if (durationIndex >= 0) return lines
                    // Cues and discontinuities can appear on either side of
                    // EXTINF. Commit this segment only when its URI arrives.
                    durationIndex = index
                    if (skipAds) segmentTags.add(raw)
                }
                line.isEmpty() || line.startsWith("#") -> if (skipAds) {
                    if (durationIndex >= 0) segmentTags.add(raw) else result.add(raw)
                }
                else -> {
                    if (durationIndex < 0) return lines
                    val uri = line.substringBefore('?').substringBefore('#')
                    val path = when {
                        uri.startsWith("//") -> uri.drop(2).substringAfter('/', "")
                        "://" in uri -> uri.substringAfter("://").substringAfter('/', "")
                        else -> uri
                    }
                    if (!skipAds) {
                        // MediaPlayer can finish early when TS timestamps restart at
                        // a cue. Keep every original line and add only missing splits.
                        if (!decodeUnreserved(path).endsWith(".ts", ignoreCase = true)) return lines
                        if (boundary && !splice && kept > 0) {
                            result.addAll(lines.subList(copied, durationIndex))
                            result.add("#EXT-X-DISCONTINUITY")
                            copied = durationIndex
                        }
                        kept++
                        splice = false
                    } else if (cue || isAdPath(path)) {
                        removed++
                        splice = true
                    } else {
                        if (splice && kept > 0) result.add("#EXT-X-DISCONTINUITY")
                        result.addAll(segmentTags)
                        result.add(raw)
                        kept++
                        splice = false
                    }
                    segmentTags.clear()
                    boundary = false
                    durationIndex = -1
                }
            }
        }
        if (cue || durationIndex >= 0 || kept == 0) return lines
        if (skipAds) return if (removed == 0) lines else result
        if (boundary || copied == 0) return lines
        result.addAll(lines.subList(copied, lines.size))
        return result
    }

    private val uriAttribute = Regex("""(?:^|[:,])URI="([^"]+)"""")

    // External renditions can have different segment boundaries and ad markers.
    // A unilateral cut would put audio or subtitles ahead of the picture.
    private val trackTypes = setOf("AUDIO", "VIDEO", "SUBTITLES")

    // Consume complete attributes, including quoted fields we don't use.
    // A comma followed by TYPE= in a display name or URL is still data.
    private val attribute = Regex("""[:,]([A-Za-z0-9-]+)=("[^"]*"|[^",]*)(?=,|$)""")

    private fun trackAttributes(line: String): Map<String, String> = buildMap {
        for (field in attribute.findAll(line)) {
            val key = field.groupValues[1].uppercase()
            if (key in trackTypes || key == "TYPE" || key == "GROUP-ID" || key == "URI") {
                put(key, field.groupValues[2].removeSurrounding("\""))
            }
        }
    }

    // Some providers add spaces around HLS attribute separators. Normalize
    // declarations before both track matching and forwarding to MediaPlayer.
    // Quoted names, group IDs and signed URLs must remain byte-for-byte intact.
    private fun normalizeDeclaration(raw: String): String {
        val line = raw.trim()
        if (!line.startsWith("#EXT") || (' ' !in line && '\t' !in line)) return raw
        val colon = line.indexOf(':')
        if (colon < 0) return raw
        val tag = line.substring(0, colon).trimEnd()
        when (tag) {
            // Only normalize the tag separator here. Titles and cue payloads
            // can contain arbitrary commas, equals signs and other colons.
            "#EXTINF", "#EXT-X-BYTERANGE", "#EXT-X-PART", "#EXT-X-SKIP",
            "#EXT-X-CUE-OUT", "#EXT-X-CUE-OUT-CONT", "#EXT-X-CUE-IN",
            "#EXT-X-PROGRAM-DATE-TIME", "#EXT-X-BITRATE", "#EXT-X-MEDIA-SEQUENCE",
            "#EXT-X-DISCONTINUITY-SEQUENCE" ->
                return tag + ":" + line.substring(colon + 1).trimStart()
            "#EXT-X-MEDIA", "#EXT-X-STREAM-INF", "#EXT-X-I-FRAME-STREAM-INF",
            "#EXT-X-KEY", "#EXT-X-MAP" -> Unit
            else -> return raw
        }
        return buildString(line.length) {
            var quoted = false
            var start = 0
            for ((i, ch) in line.withIndex()) {
                if (ch == '"') quoted = !quoted
                if (!quoted && ch in ":,=") {
                    append(line.subSequence(start, i).trim()).append(ch)
                    start = i + 1
                }
            }
            append(line.subSequence(start, line.length).trim())
        }
    }

    private fun externalTracks(lines: List<String>): Set<Pair<String, String>> = buildSet {
        for (raw in lines) {
            val line = raw.trim()
            if (!line.startsWith("#EXT-X-MEDIA:")) continue
            val attrs = trackAttributes(line)
            if (attrs["URI"].isNullOrEmpty()) continue
            val type = attrs["TYPE"]?.uppercase() ?: continue
            if (type !in trackTypes) continue
            val group = attrs["GROUP-ID"] ?: continue
            add(type to group)
        }
    }

    internal fun rewritePlaylist(text: String, base: String, id: String, adBlock: Boolean, synced: Boolean = false): String {
        val out = StringBuilder(text.length)
        val lines = text.lineSequence().map(::normalizeDeclaration).toList()
        val tracks = externalTracks(lines)
        var keepTimeline = false
        var variant = false
        for (line in if (synced) lines else rewriteVodBreaks(lines, adBlock)) {
            val trimmed = line.trim()
            val rewritten = when {
                trimmed.startsWith("#EXT-X-STREAM-INF:") -> {
                    // The following URI is a playlist even without an extension or a correct MIME type.
                    variant = true
                    // Independent TS variants still need splice markers when
                    // retaining ads. Inherit timeline protection from a parent.
                    keepTimeline = synced || (tracks.isNotEmpty() &&
                        trackAttributes(trimmed).any { (key, value) -> (key to value) in tracks })
                    line
                }
                trimmed.isNotEmpty() && !trimmed.startsWith("#") -> {
                    val child = playlistChild(base, trimmed, id, variant, keepTimeline)
                    variant = false
                    keepTimeline = false
                    child
                }
                trimmed.startsWith("#EXT-X-MEDIA:") || trimmed.startsWith("#EXT-X-I-FRAME-STREAM-INF:") ->
                    rewriteAttribute(trimmed, base, id, true)
                trimmed.startsWith("#EXT-X-KEY:") || trimmed.startsWith("#EXT-X-MAP:") -> rewriteAttribute(trimmed, base, id, false)
                else -> line
            }
            out.append(rewritten).append('\n')
        }
        return out.toString()
    }

    private fun rewriteAttribute(line: String, base: String, id: String, playlist: Boolean): String {
        val uri = uriAttribute.find(line)?.groups?.get(1) ?: return line
        val file = line.startsWith("#EXT-X-MEDIA:") &&
            decodeUnreserved(uri.value.substringBefore('?').substringBefore('#')).substringAfterLast('.', "").lowercase() in standaloneMedia
        return line.replaceRange(uri.range, playlistChild(base, uri.value, id, playlist && !file, line.startsWith("#EXT-X-MEDIA:")))
    }

    // A child URL is valid only for the playlist that supplied it.
    private val key = javax.crypto.spec.SecretKeySpec(java.security.SecureRandom().generateSeed(32), "HmacSHA256")
    private fun childQuery(id: String, target: String, playlist: Boolean, keepTimeline: Boolean): String {
        val mac = javax.crypto.Mac.getInstance("HmacSHA256")
        mac.init(key)
        val tag = java.util.Base64.getUrlEncoder().withoutPadding().encodeToString(mac.doFinal("$id\n$playlist\n$keepTimeline\n$target".toByteArray()))
        val flags = when {
            keepTimeline -> "&sync=1&playlist=1"
            playlist -> "&playlist=1"
            else -> ""
        }
        return "u=" + URLEncoder.encode(target, "UTF-8") + "&tag=" + tag + flags
    }

    // Some providers reference a standalone subtitle or audio file in EXT-X-MEDIA.
    private val standaloneMedia = setOf("vtt", "srt", "ttml", "aac", "ac3", "m4a", "mp3", "mp4", "ts", "m4s")

    private fun playlistChild(base: String, uri: String, id: String, playlist: Boolean, keepTimeline: Boolean): String {
        val abs = normalizeTarget(URL(URL(base), uri).toString()) ?: throw IOException("invalid playlist URI")
        return "$baseUrl/m/$id?" + childQuery(id, abs, playlist, playlist && keepTimeline)
    }

    private fun InputStream.readLine(): String {
        val buf = ByteArrayOutputStream()
        while (buf.size() < 8192) {
            val b = read()
            if (b < 0 || b == '\n'.code) break
            if (b != '\r'.code) buf.write(b)
        }
        return buf.toString("ISO-8859-1")
    }

    // A partial playlist can still start with #EXTM3U. Never publish that
    // prefix as a successful, complete manifest to the native player.
    internal fun readManifest(input: InputStream, status: Int, headers: Map<String, String>): ByteArray {
        val rangeLength = if (status == 206) {
            val fields = Regex("""bytes 0-([0-9]+)/([0-9]+)""", RegexOption.IGNORE_CASE)
                .matchEntire(headers["content-range"].orEmpty()) ?: throw EOFException("partial playlist")
            val total = fields.groupValues[2].toIntOrNull() ?: throw IOException("invalid playlist size")
            if (total !in 1..MAX_PLAYLIST) throw IOException("invalid playlist size")
            if (fields.groupValues[1].toIntOrNull() != total - 1) throw EOFException("partial playlist")
            total
        } else null
        val bytes = when (headers["transfer-encoding"]?.lowercase()) {
            "chunked" -> readChunked(input, MAX_PLAYLIST)
            null, "identity" -> {
                val length = headers["content-length"]?.let {
                    it.toIntOrNull()?.takeIf { size -> size in 0..MAX_PLAYLIST }
                        ?: throw IOException("invalid playlist size")
                } ?: rangeLength
                if (length == null) input.readBytesLimited(MAX_PLAYLIST) else input.readChunk(length)
            }
            else -> throw IOException("unsupported transfer encoding")
        }
        if (rangeLength != null && rangeLength != bytes.size) throw EOFException("partial playlist")
        return when (headers["content-encoding"]?.lowercase()) {
            null, "identity" -> bytes
            "gzip", "x-gzip" -> GZIPInputStream(bytes.inputStream()).use { it.readBytesLimited(MAX_PLAYLIST) }
            else -> throw IOException("unsupported content encoding")
        }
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

    private fun InputStream.readChunk(size: Int): ByteArray {
        val data = ByteArray(size)
        java.io.DataInputStream(this).readFully(data)
        return data
    }

    private fun readChunked(input: InputStream, max: Int): ByteArray {
        val out = ByteArrayOutputStream()
        while (true) {
            val line = input.readLine()
            if (line.isEmpty()) throw EOFException("missing chunk size")
            val size = line.substringBefore(';').trim().toIntOrNull(16) ?: throw IOException("bad chunk")
            if (size == 0) {
                while (input.readLine().isNotEmpty()) { }
                break
            }
            if (size < 0 || size > max - out.size()) throw IOException("too large")
            val data = input.readChunk(size)
            out.write(data)
            if (input.read() != '\r'.code || input.read() != '\n'.code) throw EOFException("missing chunk boundary")
        }
        return out.toByteArray()
    }

    private fun copyChunked(input: InputStream, out: OutputStream) {
        val buffer = ByteArray(16384)
        while (true) {
            val line = input.readLine()
            val size = line.substringBefore(';').trim().toIntOrNull(16) ?: return
            if (size == 0) {
                while (input.readLine().isNotEmpty()) { }
                break
            }
            var left = size
            if (left < 0) throw IOException("bad chunk")
            while (left > 0) {
                val n = input.read(buffer, 0, minOf(left, buffer.size))
                if (n < 0) throw IOException("incomplete chunk")
                out.write(buffer, 0, n)
                left -= n
            }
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

    internal fun isPublicHostName(host: String): Boolean =
        host.matches(Regex("^[a-z0-9.-]+\\.[a-z]{2,}$")) && !host.endsWith(".local") && !host.endsWith(".internal") && !host.contains("..")

    internal fun isPublicAddress(ip: InetAddress): Boolean {
        if (ip.isSiteLocalAddress || ip.isLoopbackAddress || ip.isLinkLocalAddress || ip.isAnyLocalAddress || ip.isMulticastAddress) return false
        val b = ip.address
        val a = b[0].toInt() and 255
        val c = b[1].toInt() and 255
        if (b.size == 16) return (a and 224) == 32 && !(a == 32 && c == 2)
        return a != 0 && a < 224 && !(a == 100 && c in 64..127) && !(a == 198 && (c == 18 || c == 19)) && !(a == 192 && c == 0)
    }
}

