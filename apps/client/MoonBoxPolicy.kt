package dev.mygo

// MyDouyin PlaybackController.targetBufferBytes (Apache-2.0).
internal fun boxBufferBytes(lowRam: Boolean) = (if (lowRam) 16 else 32) * 1024 * 1024

// MyDouyin PlaybackController.BACKGROUND_HOLD_MS. A live window goes
// stale while paused, and low-memory devices should free codecs at once.
internal fun boxBackgroundHoldMs(lowRam: Boolean, live: Boolean, healthy: Boolean): Long =
    if (!lowRam && !live && healthy) 90_000L else 0L

// One policy per source, retained across player replacements and READY events.
internal class BoxRecovery {
    private var timeoutRetried = false
    var softwareAudio = false
        private set
    private var videoRetried = false
    // -1 means the current label names a resolution above another verified
    // choice. Automatic quality requires an actual decoder format instead.
    var qualityFloor = 0
    fun canStepDown(lines: Int, skipHardware: Boolean): Boolean =
        (skipHardware || videoRetried) && (qualityFloor == -1 || qualityFloor > 0 && lines > qualityFloor)
    var softwareVideo = false
        private set
    private var lastLiveRetry: Long? = null
    private var liveRetries = 0
    private var lastLimit = Long.MAX_VALUE

    // Only descend through the available variants. Repeated failures of
    // the lowest one must reach Go's same-episode/line recovery.
    fun lowerTrack(current: Long, pixels: Map<Int, Long>): Int? {
        val ceiling = minOf(current, lastLimit)
        val track = pixels.entries.filter { it.value > 0 && it.value < ceiling }
            .maxByOrNull { it.value } ?: return null
        lastLimit = track.value
        return track.key
    }

    fun timeout(): Boolean {
        if (timeoutRetried) return false
        timeoutRetried = true
        return true
    }

    fun audio(): Boolean {
        if (softwareAudio) return false
        softwareAudio = true
        return true
    }

    fun video(skipHardware: Boolean): Boolean {
        if (softwareVideo) return false
        softwareVideo = skipHardware || videoRetried
        videoRetried = true
        return true
    }

    fun live(now: Long): Boolean {
        lastLiveRetry?.let { if (now - it > 30_000L) liveRetries = 0 }
        if (liveRetries >= 3) return false
        lastLiveRetry = now
        liveRetries++
        return true
    }
}
