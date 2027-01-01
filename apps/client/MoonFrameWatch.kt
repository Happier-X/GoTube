package dev.mygo

// Adapted from MyDouyin TV (dev.margbug.mydouyin.tv.player, Apache-2.0):
// PlaybackDiagnostics.kt / VodFreezeTracker and DecoderSizeSupport.kt / SoftwareDecodeLag.
internal class MoonFrameWatch {
    enum class Fault { FREEZE, LAG }

    private var reported = false
    private var lastMs = -1L
    private var lastPosition = 0L
    private var lastRendered = 0
    private var lastDropped = 0
    private var lastSoftware = false
    private var frozenSince = 0L
    private var startedMs = 0L
    private var windowMs = -1L
    private var windowRendered = 0
    private var windowDropped = 0
    private var behind = false

    // The first sample after reset establishes all baselines. Report once per playback attempt.
    fun reset() {
        reported = false
        lastMs = -1L
    }

    fun observe(nowMs: Long, positionMs: Long, rendered: Int, dropped: Int, software: Boolean,
                detectFreeze: Boolean = true): Fault? {
        if (reported) return null
        if (nowMs < 0 || positionMs < 0 || rendered < 0 || dropped < 0) {
            reset()
            return null
        }

        // Compare counters with every sample, including samples inside a lag window.
        if (lastMs < 0 || nowMs - lastMs !in 1L..MAX_GAP_MS ||
            positionMs - lastPosition !in 1L..MAX_STEP_MS || software != lastSoftware ||
            rendered < lastRendered || dropped < lastDropped
        ) {
            startedMs = nowMs
            frozenSince = nowMs
            windowMs = -1L
            behind = false
        } else if (rendered != lastRendered || !detectFreeze) {
            frozenSince = nowMs
        }
        lastMs = nowMs
        lastPosition = positionMs
        lastRendered = rendered
        lastDropped = dropped
        lastSoftware = software

        val fault = when {
            nowMs - frozenSince >= FREEZE_MS -> Fault.FREEZE
            software && lagging(nowMs, rendered, dropped) -> Fault.LAG
            else -> return null
        }
        reported = true
        return fault
    }

    private fun lagging(nowMs: Long, rendered: Int, dropped: Int): Boolean {
        if (nowMs - startedMs < SETTLE_MS) return false
        if (windowMs >= 0 && nowMs - windowMs < WINDOW_MS) return false

        val wasBehind = behind
        val lost = dropped - windowDropped
        behind = windowMs >= 0 && lost >= MIN_DROPPED && lost > rendered - windowRendered
        windowMs = nowMs
        windowRendered = rendered
        windowDropped = dropped
        return wasBehind && behind
    }

    private companion object {
        const val MAX_STEP_MS = 4_000L
        const val MAX_GAP_MS = 4_000L
        const val FREEZE_MS = 8_000L
        const val SETTLE_MS = 2_000L
        const val WINDOW_MS = 2_000L
        const val MIN_DROPPED = 10
    }
}
