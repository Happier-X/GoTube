package dev.mygo

import dev.mygo.MoonFrameWatch.Fault

// Standalone JVM checks. Compile with MoonFrameWatch.kt, run dev.mygo.FrameWatchTestKt.
fun main() {
    val live = MoonFrameWatch()
    for (ms in 0L..12_000L step 250L) {
        check(live.observe(ms, ms, 4, 0, true, detectFreeze = false) == null)
    }
    check(live.observe(14_000, 14_000, 5, 11, true, detectFreeze = false) == null)
    check(live.observe(16_000, 16_000, 6, 22, true, detectFreeze = false) == Fault.LAG)
    val watch = MoonFrameWatch()
    fun sample(ms: Long, shown: Int, lost: Int = 0, software: Boolean = true,
               position: Long = ms, expected: Fault? = null) {
        val actual = watch.observe(ms, position, shown, lost, software)
        check(actual == expected) { "At ${ms}ms expected $expected, got $actual" }
    }

    for (software in listOf(false, true)) {
        watch.reset()
        sample(0, 0, software = software)
        sample(2_000, 1, software = software)
        sample(6_000, 1, software = software)
        sample(9_999, 1, software = software)
        sample(10_000, 1, software = software, expected = Fault.FREEZE)
        sample(12_000, 1, software = software)
    }

    // Ignore warm-up drops. Require two full windows even at the minimum drop count.
    watch.reset()
    sample(0, 0)
    sample(2_000, 1, 100)
    sample(4_000, 10, 110)
    sample(5_999, 19, 120)
    sample(6_000, 19, 120, expected = Fault.LAG)
    sample(8_000, 20, 150)
    sample(10_000, 20, 180)

    // Nine drops or a tie breaks the streak. Hardware decoding never reports lag.
    for (software in listOf(false, true)) {
        watch.reset()
        sample(0, 0, 0, software)
        sample(2_000, 1, 0, software)
        sample(4_000, 2, 10, software)
        sample(6_000, 3, 19, software)
        sample(8_000, 4, 29, software)
        sample(10_000, 14, 39, software)
        sample(12_000, 15, 49, software)
        sample(14_000, 16, 59, software, expected = if (software) Fault.LAG else null)
    }

    // A counter can fall within a window while still exceeding its starting value.
    for (resetRendered in listOf(false, true)) {
        watch.reset()
        sample(0, 0)
        sample(2_000, 1)
        sample(4_000, 2, 10)
        sample(5_000, 5, 25)
        sample(6_000, if (resetRendered) 3 else 6, if (resetRendered) 26 else 20)
        sample(8_000, 7, 40)
        sample(10_000, 8, 50)
        sample(12_000, 9, 60, expected = Fault.LAG)
    }

    // Stopped, reversed or jumping position, or a long gap with a small position step.
    for ((time, pos) in listOf(8_000L to 6_000L, 8_000L to 5_000L,
                              8_000L to 10_001L, 10_001L to 7_000L)) {
        watch.reset()
        sample(0, 3)
        sample(3_000, 3)
        sample(6_000, 3)
        sample(time, 3, position = pos)
        sample(time + 4_000, 3, position = pos + 4_000)
        sample(time + 8_000, 3, position = pos + 8_000, expected = Fault.FREEZE)
    }

    watch.reset()
    sample(0, 0)
    sample(2_000, 1)
    sample(4_000, 2, 10)
    sample(5_000, 3, 11, software = false)
    sample(6_000, 4, 20)
    sample(8_000, 5, 30)
    sample(10_000, 6, 40)
    sample(12_000, 7, 50, expected = Fault.LAG)
}
