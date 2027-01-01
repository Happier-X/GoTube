package dev.mygo

// Standalone JVM checks. Compile with MoonBoxView.kt, run dev.mygo.BoxRecoveryTestKt.
fun main() {
    val session = BoxRecovery()
    check(!session.softwareAudio)
    check(session.audio() && session.softwareAudio && !session.audio())
    check(!session.softwareVideo)
    check(session.video(false) && !session.softwareVideo)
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
