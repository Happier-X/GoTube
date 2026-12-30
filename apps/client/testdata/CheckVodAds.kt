package dev.mygo

import java.net.URLDecoder

fun main() {
    fun wire(url: String) = MoonMediaRelay.requestTarget(java.net.URL(url))
        .toByteArray(Charsets.ISO_8859_1).toString(Charsets.ISO_8859_1)
    val signedQuery = "sig=a%2Bb+c%2f%25&v=1&v=2"
    check(wire("https://cdn.example?$signedQuery#片段") == "/?$signedQuery")
    val mixedSegment = "剧/%E9%9B%86/🎬.ts?$signedQuery&名=é#skip"
    val mixedPath = wire("https://cdn.example/$mixedSegment")
    check(mixedPath == "/%E5%89%A7/%E9%9B%86/%F0%9F%8E%AC.ts?$signedQuery&%E5%90%8D=%C3%A9") {
        "incorrect upstream target: $mixedPath"
    }
    fun rewrite(text: String, enabled: Boolean = true): String =
        MoonMediaRelay.rewritePlaylist(text, "https://cdn.example/video/index.m3u8", "sample", enabled)
    fun segments(text: String) = text.lines().filter { it.contains("?u=") }.map {
        URLDecoder.decode(it.substringAfter("?u=").substringBefore("&tag="), "UTF-8").substringAfter("/video/")
    }
    val vod = """#EXTM3U
#EXT-X-TARGETDURATION:2
#EXTINF:2,
one.ts?ref=/ads/
#EXT-X-DISCONTINUITY
#EXTINF:2,
ads/two.ts
#EXT-X-DISCONTINUITY
#EXTINF:2,
three.ts
#EXT-X-ENDLIST"""
    val body = vod.toByteArray()
    fun read(bytes: ByteArray, vararg headers: Pair<String, String>, status: Int = 200) =
        MoonMediaRelay.readManifest(bytes.inputStream(), status, headers.toMap())
    val size = "content-length" to body.size.toString()
    check(read(body + "extra".toByteArray(), size).contentEquals(body))
    check(read(body, "content-range" to "bytes 0-${body.lastIndex}/${body.size}", status = 206).contentEquals(body))
    check(runCatching { read(body.dropLast(1).toByteArray(), size) }.exceptionOrNull() is java.io.EOFException)
    check(runCatching { read(body, "content-range" to "bytes 0-12/130", status = 206) }.exceptionOrNull() is java.io.EOFException)
    check(runCatching { read(body, "content-length" to "4194305") }.exceptionOrNull() is java.io.IOException)
    val compressed = java.io.ByteArrayOutputStream().apply {
        java.util.zip.GZIPOutputStream(this).use { it.write(body) }
    }.toByteArray()
    val chunks = "${compressed.size.toString(16)};ext=1\r\n".toByteArray() + compressed + "\r\n0\r\n\r\n".toByteArray()
    val chunked = "transfer-encoding" to "chunked"
    check(read(chunks, chunked, "content-encoding" to "gzip").contentEquals(body))
    check(runCatching { read("3\r\nabc\r\n".toByteArray(), chunked) }.exceptionOrNull() is java.io.EOFException)
    println("PASS playlist length, partial ranges, truncated chunks, gzip and size limits")
    val filtered = rewrite(vod)
    for (enabled in listOf(false, true)) {
        val first = rewrite(vod.replace("one.ts?ref=/ads/", mixedSegment), enabled)
            .lineSequence().first { it.contains("?u=") }
        val child = URLDecoder.decode(first.substringAfter("?u=").substringBefore("&tag="), "UTF-8")
        check(wire(child) == "/video$mixedPath") { "changed signed Unicode segment" }
    }
    check(segments(filtered) == listOf("one.ts?ref=/ads/", "three.ts"))
    check(filtered.lines().count { it.startsWith("#EXTINF") } == 2)
    check(filtered.lines().count { it == "#EXT-X-DISCONTINUITY" } == 1)
    check(segments(rewrite(vod, false)).size == 3)
    val clear = vod.replace("#EXTM3U", "#EXTM3U\n#EXT-X-KEY: METHOD = NONE")
    check(segments(rewrite(clear)) == segments(filtered)) { "METHOD=NONE suppressed ad filtering" }
    check(segments(rewrite(clear, false)).size == 3)
    for (tag in listOf("METHOD=AES-128,URI=\"key.bin\"", "METHOD=NONE,URI=\"unexpected\"", "METHOD=SAMPLE-AES")) {
        val mixedKeys = clear.replace("#EXT-X-ENDLIST", "#EXT-X-KEY:$tag\n#EXT-X-ENDLIST")
        check(rewrite(mixedKeys) == rewrite(mixedKeys, false)) { "unsafe edit with $tag" }
    }
    val hashed = vod.replace("one.ts", "ad2fb08eb441457184e77c9594b45cb3.ts")
        .replace("three.ts", "AD4c8620/three.ts")
    val mixed = hashed.replace("AD4c8620/three.ts", "three.ts")
    check(segments(rewrite(mixed)) == listOf("ad2fb08eb441457184e77c9594b45cb3.ts?ref=/ads/", "three.ts")) {
        "removed normal segment: ${segments(rewrite(mixed))}"
    }
    check(segments(rewrite(hashed)) == listOf("ad2fb08eb441457184e77c9594b45cb3.ts?ref=/ads/", "AD4c8620/three.ts")) {
        "ordinary content hashes were treated as ad paths: ${segments(rewrite(hashed))}"
    }
    for (numbered in listOf("ad1.ts", "Ad002-1.ts", "ads3/clip.ts", "preroll4_2.ts")) {
        check(segments(rewrite(vod.replace("ads/two.ts", numbered))) == segments(filtered))
    }
    for (encoded in listOf("%61ds/two.ts", "a%64%73/two.ts", "ad%32%2Ets", "midroll%2d2.ts", "AD%5Fclip.ts")) {
        val signed = "$encoded?token=a%2Bb&next=%2Fads%2F"
        val input = vod.replace("ads/two.ts", signed)
        check(rewrite(input) == filtered) { "missed encoded ad path: $encoded" }
        check(segments(rewrite(input, false))[1] == signed) { "changed signed path: $encoded" }
    }
    for (ordinary in listOf("ad%32fb08.ts", "%2561ds/two.ts", "path%2Fads/two.ts",
        "a+d.ts", "main.ts?ref=/%61ds/", "main.ts#/%61ds/", "ad%GG.ts", "ads/../chapter.ts",
        "ads/%2e%2E/chapter.ts")) {
        val input = vod.replace("ads/two.ts", ordinary)
        check(rewrite(input) == rewrite(input, false)) { "cut regular content: $ordinary" }
    }
    val edgeCuts = vod.replace("one.ts?ref=/ads/", "preroll1.ts")
        .replace("ads/two.ts", "chapter.ts?next=/ads/trailer.ts")
        .replace("three.ts", "postroll2.ts")
    val chapter = rewrite(edgeCuts)
    check(segments(chapter) == listOf("chapter.ts?next=/ads/trailer.ts"))
    check("#EXT-X-DISCONTINUITY" !in chapter && chapter.lines().count { it.startsWith("#EXTINF") } == 1)
    val adjacent = vod.replace("ads/two.ts", "ads/two.ts\n#EXTINF:2,\nad2.ts")
    check(rewrite(adjacent) == filtered)
    for (tag in listOf("#EXT-X-BYTERANGE:188@0", "#EXT-X-MAP:URI=\"init.mp4\"",
        "#EXT-X-PART:DURATION=0.5,URI=\"clip.m4s\"", "#EXT-X-SKIP:SKIPPED-SEGMENTS=2")) {
        val complex = vod.replaceFirst("#EXTINF:", "$tag\n#EXTINF:")
        check(rewrite(complex) == rewrite(complex, false)) { "unexpected cut with $tag" }
        val padded = complex.replace(tag, tag.replaceFirst(":", " \t: "))
        check(rewrite(padded) == rewrite(padded, false)) { "unexpected cut with padded $tag" }
        check(rewrite(padded) == rewrite(complex)) { "lost padded declaration $tag" }
    }
    println("PASS hashed segments, numbered ads, edge cuts, adjacent ads and complex playlists")
    val adTags = "#EXT-X-GAP\n#EXT-X-PROGRAM-DATE-TIME:2026-01-01T00:00:02Z\n#EXT-X-BITRATE:100"
    val nextTag = "#EXT-X-PROGRAM-DATE-TIME:2026-01-01T00:00:04Z"
    val tagged = vod.replace("#EXTINF:2,\nads/", "$adTags\n#EXTINF:2,\nads/")
        .replace("#EXTINF:2,\nthree.ts", "$nextTag\n#EXTINF:2,\nthree.ts")
    val clean = rewrite(tagged)
    check(adTags.lines().none { clean.contains(it) })
    check(clean.contains("#EXT-X-DISCONTINUITY\n$nextTag\n#EXTINF:2,"))
    check(rewrite(tagged, false).contains(adTags))
    val paddedTimes = tagged.replace("TIME:", "TIME : ").replace("BITRATE:", "BITRATE\t: ")
    check(rewrite(paddedTimes) == clean)
    val variant = MoonMediaRelay.register("https://cdn.example/quality?id=2", emptyMap(), true)
    check(variant != null && variant.endsWith(".m3u8"))
    val master = """#EXTM3U
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="main",URI="audio?id=1"
#EXT-X-I-FRAME-STREAM-INF:BANDWIDTH=80000,URI="preview?id=2"
#EXT-X-STREAM-INF:BANDWIDTH=2000000,AUDIO="main"
# a comment between the declaration and the URI

quality?id=3&token=a%2Bb
#EXT-X-STREAM-INF:BANDWIDTH=900000
low.m3u8"""
    for (enabled in listOf(true, false)) {
        val nested = rewrite(master, enabled)
        check(segments(nested) == listOf("audio?id=1", "preview?id=2", "quality?id=3&token=a%2Bb", "low.m3u8"))
        check(nested.lines().count { it.contains("&playlist=1") } == 4)
        val paired = nested.lines().filter { it.contains("&sync=1") }
        check(paired.size == 2)
        check(paired.first().contains("TYPE=AUDIO"))
        check(paired[1].contains("quality"))
        check(nested.lines().single { it.contains("low.m3u8") }.contains("&sync=1").not())
        val inherited = MoonMediaRelay.rewritePlaylist(master, "https://cdn.example/video/index.m3u8", "sample", enabled, synced = true)
        check(inherited.lines().single { it.contains("low.m3u8") }.contains("&sync=1"))
        val media = rewrite(vod.replace("#EXTM3U", "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXT-X-KEY:METHOD=AES-128,URI=\"k.key\""), enabled)
        check(!media.contains("&playlist=1") && segments(media).take(2) == listOf("init.mp4", "k.key"))
    }
    val alternate = master.replace("AUDIO", "SUBTITLES").replace("audio?id=1", "captions.m3u8")
    check(rewrite(alternate).lines().count { it.contains("&sync=1") } == 2)
    val spaced = master.replace("TYPE=AUDIO,GROUP-ID=", " TYPE = AUDIO , GROUP-ID = ")
        .replace(",URI=", ", URI = ").replace(",AUDIO=", ", AUDIO = ")
    val paired = rewrite(spaced)
    check(segments(paired) == segments(rewrite(master))) { "missed rendition URI after whitespace" }
    check(paired.lines().count { it.contains("&sync=1") } == 2) { "lost paired audio timeline" }
    check(paired == rewrite(master))
    val paddedTags = spaced.replace("#EXT-X-MEDIA:", "#EXT-X-MEDIA : ")
        .replace("#EXT-X-STREAM-INF:", "#EXT-X-STREAM-INF\t: ")
        .replace("#EXT-X-I-FRAME-STREAM-INF:", "#EXT-X-I-FRAME-STREAM-INF : ")
    for (enabled in listOf(true, false)) {
        check(rewrite(paddedTags, enabled) == rewrite(master, enabled)) { "lost rendition after padded tag" }
    }
    val quoted = spaced.replace("\"main\"", "\"main, stereo = 2\"")
        .replace("audio?id=1", "audio?id=1&sig=x%20y,a=b")
    for (enabled in listOf(true, false)) {
        val result = rewrite(quoted, enabled)
        check(result.contains("GROUP-ID=\"main, stereo = 2\""))
        check(segments(result).first() == "audio?id=1&sig=x%20y,a=b")
        check(result.lines().count { it.contains("&sync=1") } == 2)
    }
    val inBand = master.replace(",URI=\"audio?id=1\"", "")
    check(!rewrite(inBand).contains("&sync=1"))
    for (type in listOf("AUDIO", "VIDEO", "SUBTITLES")) {
        val other = if (type == "VIDEO") "AUDIO" else "VIDEO"
        val ref = "track.m3u8?meta=x,TYPE=$other,y&sig=a%2Bb"
        val mixed = master.replace("TYPE=AUDIO,GROUP-ID=\"main\",URI=\"audio?id=1\"",
            "NAME=\"Original,TYPE=$other, Commentary\",URI=\"$ref\",GROUP-ID=\"main\",TYPE=$type")
            .replace(",AUDIO=\"main\"", ",$type=\"main\"")
        val result = rewrite(mixed)
        check(segments(result).first() == ref)
        check(result.lines().single { it.contains("quality%3F") }.contains("&sync=1")) {
            "quoted TYPE displaced the actual $type track"
        }
        check(!result.lines().single { it.contains("low.m3u8") }.contains("&sync=1"))
    }
    println("PASS external track pairing, whitespace, quoted names and signed URIs")
    val subtitles = rewrite("#EXTM3U\n#EXT-X-MEDIA:TYPE=SUBTITLES,URI=\"sub.vtt?token=1\"")
    check(segments(subtitles).single() == "sub.vtt?token=1" && !subtitles.contains("&playlist=1"))
    val headers = mapOf("Referer" to "https://origin.example/")
    for (enabled in listOf(true, false)) {
        for (name in listOf("sub%2Evtt?token=a%2Bb", "audio.%61ac", "sound%2em4a#id", "clip.%74s")) {
            val track = rewrite("#EXTM3U\n#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"g\",URI=\"$name\"", enabled)
            check(segments(track).single() == name && "&playlist=1" !in track) { "file treated as playlist: $name" }
        }
        for (name in listOf("sub%252Evtt", "track?sig=x%2Evtt", "audio%2Em3u8")) {
            val track = rewrite("#EXTM3U\n#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"g\",URI=\"$name\"", enabled)
            check(segments(track).single() == name && "&playlist=1" in track)
        }
        for (name in listOf("film%2Em3u8?sig=x", "film.m%33u8", "film.M3U8")) {
            check(MoonMediaRelay.register("https://cdn.example/$name", headers, enabled)?.endsWith(".m3u8") == true)
        }
        check(MoonMediaRelay.register("https://cdn.example/film.mp4?sig=x%2Em3u8", headers, enabled)?.endsWith(".m3u8") == false)
    }
    val cue = vod.replace("ads/two.ts", "two.ts").replaceFirst("#EXT-X-DISCONTINUITY", "#EXT-X-CUE-OUT:2").replace("#EXT-X-DISCONTINUITY", "#EXT-X-CUE-IN")
    check(segments(rewrite(cue)) == segments(filtered))
    val titled = cue.replaceFirst("#EXTINF:2,", "#EXTINF:2,Chapter 1 : A = B , C")
    val paddedCue = titled.replace("#EXT-X-CUE-OUT:", "#EXT-X-CUE-OUT : ").replace("#EXTINF:", "#EXTINF\t: ")
    check(rewrite(paddedCue) == rewrite(titled))
    check(rewrite(paddedCue).contains("Chapter 1 : A = B , C"))
    check(rewrite(paddedCue, false) == rewrite(titled, false))
    val continued = cue.replace("#EXT-X-CUE-IN", "#EXT-X-CUE-IN : 0")
        .replace("#EXT-X-CUE-OUT:2", "#EXT-X-CUE-OUT:2\n#EXT-X-CUE-OUT-CONT : 1/2")
    check(rewrite(continued) == rewrite(cue))
    // Segment tags still describe the following URI when placed after EXTINF.
    fun afterDuration(input: String, tag: String) =
        input.replace("$tag\n#EXTINF:2,", "#EXTINF:2,\n$tag")
    val lateBreak = afterDuration(vod, "#EXT-X-DISCONTINUITY")
    val lateOut = afterDuration(cue, "#EXT-X-CUE-OUT:2")
    val lateIn = afterDuration(cue, "#EXT-X-CUE-IN")
    val lateBoth = afterDuration(lateOut, "#EXT-X-CUE-IN")
    // Clear standalone TS can restart PTS at both edges of an inserted break.
    // With filtering off the player must receive all segments and both boundaries.
    fun breaks(text: String) = text.lines().count { it.trim() == "#EXT-X-DISCONTINUITY" }
    for (name in listOf("two%2Ets", "two.%74s", "two%2e%54%53")) {
        val signed = "$name?sig=A%2Bb&v=.m4s"
        val input = lateBoth.replace("two.ts", signed)
        val retained = rewrite(input, false)
        check(breaks(retained) == 2) { "missing splice for encoded TS: $name" }
        check(segments(retained)[1] == signed)
        check(rewrite(input) == rewrite(cue))
    }
    for (name in listOf("two%252Ets", "two%2Em4s", "two?name=clip.ts", "two.ts%2Fpart")) {
        check(breaks(rewrite(cue.replace("two.ts", name), false)) == 0)
    }
    for (sample in listOf(cue, lateBoth, lateIn, lateOut, continued)) {
        val retained = rewrite(sample, false)
        check(breaks(retained) == 2) { "missing TS splice when retaining ads: $sample" }
        check(segments(retained) == listOf("one.ts?ref=/ads/", "two.ts", "three.ts"))
        check(retained.contains("#EXT-X-CUE-IN") && retained.contains("#EXT-X-CUE-OUT:"))
    }
    val marked = cue.replace("#EXT-X-CUE-", "#EXT-X-DISCONTINUITY\n#EXT-X-CUE-")
    for (sample in listOf(marked, marked.replaceFirst("#EXT-X-DISCONTINUITY\n", ""),
        marked.replace("#EXT-X-DISCONTINUITY\n#EXT-X-CUE-IN", "#EXT-X-CUE-IN"))) {
        check(breaks(rewrite(sample, false)) == 2)
    }
    val twice = cue.replace("#EXT-X-ENDLIST", cue.substringAfter("one.ts?ref=/ads/\n"))
    check(breaks(rewrite(twice, false)) == 4 && segments(rewrite(twice, false)).size == 5)
    val synced = MoonMediaRelay.rewritePlaylist(cue, "https://cdn.example/video/index.m3u8", "sample", false, synced = true)
    check(breaks(synced) == 0 && segments(synced).size == 3)
    for (input in listOf(cue.replace("two.ts", "two.m4s"), cue.replace("#EXT-X-ENDLIST", ""),
        cue.replace("two.ts", "#EXT-X-MAP:URI=\"init.mp4\"\ntwo.ts"),
        cue.replace("two.ts", "#EXT-X-CUE-IN\ntwo.ts"),
        twice.replace("three.ts\n#EXT-X-ENDLIST", "#EXT-X-CUE-OUT\nthree.ts\n#EXT-X-ENDLIST"),
        cue.replace("#EXTM3U", "#EXTM3U\n#EXT-X-DISCONTINUITY-SEQUENCE : 3"),
        cue.replace("#EXT-X-CUE-IN", ""), cue.replace("two.ts", "#EXT-X-BYTERANGE:188@0\ntwo.ts"),
        cue.replace("two.ts", "#EXT-X-KEY:METHOD=AES-128,URI=\"k.key\"\ntwo.ts"),
        cue.replace("two.ts", "#EXT-X-DISCONTINUITY-SEQUENCE:8\ntwo.ts"))) {
        check(breaks(rewrite(input, false)) == 0)
    }
    val normalOrder = rewrite(vod)
    for (input in listOf(lateBreak, lateOut, lateIn, lateBoth)) {
        check(rewrite(input) == normalOrder) { "missed ad boundary after EXTINF: $input" }
        check(segments(rewrite(input, false)).size == 3)
    }
    val annotated = lateBoth.replace("two.ts", "#EXT-X-GAP\n# ad\ntwo.ts")
        .replace("three.ts", "# original\n#EXT-X-BITRATE:123\nthree.ts")
    val expected = normalOrder.replace("#EXT-X-DISCONTINUITY\n#EXTINF:2,",
        "#EXT-X-DISCONTINUITY\n#EXTINF:2,\n# original\n#EXT-X-BITRATE:123")
    check(rewrite(annotated) == expected)
    for (input in listOf(lateBoth.replace("#EXT-X-CUE-IN", ""), lateBoth.replace("#EXT-X-CUE-OUT:2", ""),
        lateBoth.replace("two.ts", "#EXTINF:2,\ntwo.ts"), lateBreak.replace("ads/two.ts", "#EXT-X-BYTERANGE:188@0\nads/two.ts"))) {
        check(rewrite(input) == rewrite(input, false))
    }
    // The last implicit offset depends on the cue segment in the same file.
    // Skipping that range would replay the middle bytes instead of the end.
    val ranges = cue.replace("one.ts?ref=/ads/", "#EXT-X-BYTERANGE : 188@0\nshared.ts")
        .replace("two.ts", "#EXT-X-BYTERANGE : 188\nshared.ts")
        .replace("three.ts", "#EXT-X-BYTERANGE : 188\nshared.ts")
    val intact = rewrite(ranges)
    check(intact == rewrite(ranges, false))
    check(segments(intact) == List(3) { "shared.ts" })
    check(intact.lines().count { it.startsWith("#EXT-X-BYTERANGE:188") } == 3)
    val sequenced = vod.replace("#EXTM3U", "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE : 257\n#EXT-X-KEY : METHOD=AES-128,URI=\"k.key\"")
    check(rewrite(sequenced) == rewrite(sequenced, false))
    check(rewrite(sequenced).contains("#EXT-X-MEDIA-SEQUENCE:257\n"))
    for (original in listOf(vod.replace("#EXT-X-ENDLIST", ""), cue.replace("#EXT-X-CUE-IN", ""),
        vod.replace("ads/two.ts", "two.ts"), vod.replace("#EXTM3U", "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"k.key\""),
        vod.replace("one.ts", "ads/one.ts").replace("three.ts","ads/three.ts"))) {
        check(rewrite(original) == rewrite(original, false))
    }
    println("PASS HLS filter on/off, CUE, splices, live, encrypted, all-ad and incomplete markers")
    for (enabled in listOf(false, true)) {
        println("PLAYLIST " + enabled + " " + rewrite(vod, enabled).lines().joinToString("|") {
            if (it.contains("?u=")) segments(it).single().substringBefore('?') else it
        })
    }
}
