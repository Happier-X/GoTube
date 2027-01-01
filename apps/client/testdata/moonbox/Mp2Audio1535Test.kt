package dev.mygo

import java.nio.ByteBuffer
import kotlin.math.PI
import kotlin.math.abs
import kotlin.math.cos
import kotlin.math.hypot
import kotlin.math.roundToInt
import kotlin.math.sin

private const val RATE = 48000
private const val FRAME = 768
private const val SAMPLES = 1152

// MPEG-1 Layer II, 256 kbps, allocation table A. Only L0 and R1 carry test signals.
private fun signal(index: Int, mono: Boolean = false, crc: Boolean = false): ByteArray {
    val data = ByteArray(FRAME)
    var bit = 0
    fun put(value: Int, width: Int) {
        for (i in width - 1 downTo 0) {
            val b = (value ushr i) and 1
            data[bit / 8] = (data[bit / 8].toInt() or (b shl (7 - bit % 8))).toByte()
            bit++
        }
    }
    put(if (crc) 0xfffc else 0xfffd, 16)
    put(0xc4, 8)
    put(if (mono) 0xc0 else 0, 8)
    if (crc) put(0xabcd, 16) // Exercise skipping the protection word.
    val channels = if (mono) 1 else 2
    repeat(27) { band ->
        val width = when {
            band < 11 -> 4
            band < 23 -> 3
            else -> 2
        }
        repeat(channels) { put(if (it == band) 15 else 0, width) }
    }
    repeat(channels) { put(2, 2) }
    repeat(channels) { put(3, 6) }
    // Subbands run at 1500 Hz. The second band mirrors 500 Hz to 1000 Hz.
    repeat(12) { group ->
        repeat(channels) { channel ->
            val hz = if (channel == 0) 440 else 500
            repeat(3) {
                val t = index * 36 + group * 3 + it
                put(32767 + (16384 * cos(2 * PI * hz * t / 1500)).roundToInt(), 16)
            }
        }
    }
    return data
}

private fun amplitude(pcm: ByteBuffer, channel: Int, hz: Int): Double {
    var re = 0.0
    var im = 0.0
    val n = RATE / 10
    repeat(n) {
        val sample = pcm.getShort(4 * (RATE / 20 + it) + 2 * channel)
        val angle = 2 * PI * hz * it / RATE
        re += sample * cos(angle)
        im += sample * sin(angle)
    }
    return hypot(re, im) * 2 / n / 32768
}

fun main() {
    val packet = ByteArray(9 * FRAME)
    repeat(9) { signal(it).copyInto(packet, it * FRAME) }
    val frames = Mp2Frames()
    val pcm = ByteBuffer.allocate(9 * SAMPLES * 4)
    repeat(9) {
        val start = it * FRAME
        val header = checkNotNull(Mp2Header.parse(packet, start, packet.size))
        check(header.sampleRate == RATE && header.channels == 2 && !header.hasCrc)
        check(frames.decode(packet, start, packet.size, pcm) == FRAME)
        check(pcm.position() == (it + 1) * SAMPLES * 4)
    }
    for (channel in 0..1) {
        val own = amplitude(pcm, channel, if (channel == 0) 440 else 1000)
        val leak = amplitude(pcm, channel, if (channel == 0) 1000 else 440)
        println("Channel $channel amplitude=$own leakage=$leak")
        check(abs(own - 0.5) <= 0.02 && leak < 0.01)
    }
    frames.reset()
    val mono = signal(0, mono = true, crc = true)
    val out = ByteBuffer.allocate(SAMPLES * 4)
    check(frames.decode(mono, 0, FRAME, out) == FRAME)
    repeat(SAMPLES) {
        check(out.getShort(4 * it) == pcm.getShort(4 * it))
        check(out.getShort(4 * it + 2) == out.getShort(4 * it))
    }
    check(Mp2Header.parse(packet, FRAME, 2 * FRAME - 1) == null)
    check(Mp2Header.parse(packet, 0, 3) == null)
    packet[1] = 0xfb.toByte() // Layer III
    check(Mp2Header.parse(packet, 0, packet.size) == null)
    println("MP2 regression passed")
}
