package dev.mygo

import android.content.Context
import android.os.Handler
import androidx.media3.exoplayer.DefaultRenderersFactory
import androidx.media3.exoplayer.Renderer
import androidx.media3.exoplayer.audio.AudioRendererEventListener
import androidx.media3.exoplayer.audio.AudioSink
import androidx.media3.exoplayer.mediacodec.MediaCodecSelector

// Keep platform decoding and passthrough first. If the platform advertises
// support but fails to decode, give software priority on the one audio retry.
internal class MoonAudioRenderers(context: Context, private val preferSoftware: Boolean) :
    DefaultRenderersFactory(context) {
    override fun buildAudioRenderers(
        context: Context, extensionRendererMode: Int, mediaCodecSelector: MediaCodecSelector,
        enableDecoderFallback: Boolean, audioSink: AudioSink, eventHandler: Handler,
        eventListener: AudioRendererEventListener, out: ArrayList<Renderer>,
    ) {
        val start = out.size
        super.buildAudioRenderers(context, extensionRendererMode, mediaCodecSelector,
            enableDecoderFallback, audioSink, eventHandler, eventListener, out)
        val index = if (preferSoftware) start else out.size
        out.add(index, Mp2AudioRenderer(eventHandler, eventListener, audioSink))
        out.add(index + 1, FfmpegAudioRenderer(eventHandler, eventListener, audioSink))
    }
}
