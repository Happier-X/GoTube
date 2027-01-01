package dev.mygo

// Standalone JVM checks. Compile with MoonBoxPolicy.kt, run dev.mygo.BoxRecoveryTestKt.
fun main() {
    check(boxBackgroundHoldMs(false, false, true) == 90_000L)
    check(boxBackgroundHoldMs(true, false, true) == 0L)
    check(boxBackgroundHoldMs(false, true, true) == 0L)
    check(boxBackgroundHoldMs(false, false, false) == 0L)
    check(boxBufferBytes(true) == 16 * 1024 * 1024)
    check(boxBufferBytes(false) == 32 * 1024 * 1024)
    val adaptive = BoxRecovery()
    val tracks = mapOf(0 to 1920L * 1080, 1 to 640L * 360, 2 to 1280L * 720, 3 to -1L)
    check(adaptive.lowerTrack(1920L * 1080, tracks) == 2)
    // A stale report for the original variant must not select 720p again.
    check(adaptive.lowerTrack(1920L * 1080, tracks) == 1)
    check(adaptive.lowerTrack(640L * 360, tracks) == null)
    check(adaptive.lowerTrack(1920L * 1080, tracks) == null)
    check(BoxRecovery().lowerTrack(0, tracks) == null)
    val session = BoxRecovery()
    check(!session.canStepDown(1080, true))
    session.qualityFloor = 720
    check(!session.canStepDown(1080, false))
    check(session.canStepDown(1080, true))
    check(!session.canStepDown(720, true))
    check(!session.canStepDown(0, true))
    check(!session.softwareAudio)
    check(session.audio() && session.softwareAudio && !session.audio())
    check(!session.softwareVideo)
    check(session.video(false) && !session.softwareVideo)
    check(session.canStepDown(1080, false))
    session.qualityFloor = -1
    check(session.canStepDown(0, false))
    check(session.timeout() && !session.timeout())
    check(session.video(false) && session.softwareVideo)
    check(!session.video(false) && !session.timeout())

    val oversized = BoxRecovery()
    check(oversized.video(true) && oversized.softwareVideo)
    check(!oversized.video(true))
    check(oversized.timeout() && oversized.softwareVideo)
    check(oversized.audio() && oversized.softwareVideo)

    check(session.live(0))
    check(session.live(20_000))
    check(session.live(40_000))
    check(!session.live(70_000))
    check(session.live(70_001))
    check(session.live(70_002))
    check(session.live(70_003))
    check(!session.live(70_004))
    check(!session.timeout() && !session.video(false))
}
