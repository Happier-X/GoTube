package dev.mygo

import android.app.ActivityManager
import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Matrix
import android.graphics.SurfaceTexture
import android.graphics.drawable.BitmapDrawable
import android.media.MediaPlayer
import android.media.MediaCodecList
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.util.Base64
import android.view.Surface
import android.view.TextureView
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleOwner
import androidx.media3.common.*
import androidx.media3.datasource.okhttp.OkHttpDataSource
import androidx.media3.exoplayer.*
import androidx.media3.exoplayer.analytics.AnalyticsListener
import androidx.media3.exoplayer.mediacodec.MediaCodecSelector
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import okhttp3.*
import org.json.JSONArray
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.net.Proxy
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.Executors
import kotlin.math.roundToInt

/** The ASS and GPU renderers work against the active decoder, including the
 * original MediaPlayer still used for non-TVBox views. */
class MoonDecoder(private val stock: MediaPlayer?, private val box: MoonBoxView?) {
    val videoWidth get() = stock?.videoWidth ?: box!!.decoder.videoSize.width
    val videoHeight get() = stock?.videoHeight ?: box!!.decoder.videoSize.height
    val currentPosition get() = stock?.currentPosition?.toLong() ?: box!!.decoder.currentPosition
    val isPlaying get() = stock?.isPlaying ?: box!!.decoder.isPlaying
    fun setSurface(s: Surface?) {
        if (stock != null) stock.setSurface(s) else box!!.setOutput(s)
    }
}

private val mediaHttp = OkHttpClient.Builder().proxy(Proxy.NO_PROXY)
    .followRedirects(false).followSslRedirects(false)
    .dns(object : Dns {
        override fun lookup(hostname: String) = Dns.SYSTEM.lookup(hostname).also { addresses ->
            if (!addresses.all(MoonMediaRelay::isPublicAddress)) throw java.net.UnknownHostException()
        }
    }).build()

// Only the loopback origin selected by Go may serve local segments. All
// external manifest children and redirects stay on public HTTPS.
private fun transport(source: String): Call.Factory {
    val root = android.net.Uri.parse(source)
    val local = root.host == "127.0.0.1" && root.scheme == "http"
    val builder = mediaHttp.newBuilder()
    if (local) builder.dns(object : Dns {
        override fun lookup(hostname: String) =
            if (hostname == "127.0.0.1") Dns.SYSTEM.lookup(hostname)
            else mediaHttp.dns.lookup(hostname)
    })
    return builder.addInterceptor { chain ->
        var request = chain.request()
        var hops = 0
        while (true) {
            val u = request.url
            val origin = local && u.host == "127.0.0.1" && u.port == root.port && u.scheme == "http"
            if (!origin && (!u.isHttps || !MoonMediaRelay.isPublicHostName(u.host) ||
                    u.username.isNotEmpty() || u.password.isNotEmpty())) throw IOException("Invalid media URL")
            val res = chain.proceed(request)
            if (!res.isRedirect) return@addInterceptor res
            val next = res.header("Location")?.let { u.resolve(it) }
            res.close()
            if (next == null || ++hops > 5) throw IOException("Invalid media redirect")
            request = request.newBuilder().url(next).build()
        }
        @Suppress("UNREACHABLE_CODE")
        throw IOException()
    }.build()
}

// Adapted from MyDouyin DecoderSizeSupport.kt (Apache-2.0). Some devices
// declare landscape only. Unknown capabilities are not evidence of failure.
private class BoxSizeWatch(private val unsupported: (Format) -> Unit) : AnalyticsListener {
    var name: String? = null
        private set
    private var pendingFormat: Format? = null

    override fun onVideoDecoderInitialized(eventTime: AnalyticsListener.EventTime, decoderName: String,
        initializedTimestampMs: Long, initializationDurationMs: Long) {
        name = decoderName
        pendingFormat?.let { checkSize(decoderName, it) }
        pendingFormat = null
    }

    override fun onVideoDecoderReleased(eventTime: AnalyticsListener.EventTime, decoderName: String) {
        if (name == decoderName) name = null
    }

    override fun onVideoInputFormatChanged(eventTime: AnalyticsListener.EventTime, format: Format,
        decoderReuseEvaluation: DecoderReuseEvaluation?) {
        // Input format often arrives before initialization on the first play.
        val codec = decoderReuseEvaluation?.decoderName ?: name
        if (codec == null) {
            pendingFormat = format
            return
        }
        checkSize(codec, format)
    }

    private fun checkSize(codec: String, format: Format) {
        val mime = format.sampleMimeType ?: return
        val w = format.width
        val h = format.height
        if (w <= 0 || h <= 0) return
        val rejected = runCatching {
            val caps = MediaCodecList(MediaCodecList.ALL_CODECS).codecInfos
                .firstOrNull { !it.isEncoder && it.name == codec }
                ?.getCapabilitiesForType(mime)?.videoCapabilities ?: return
            !caps.isSizeSupported(w, h) && !caps.isSizeSupported(h, w)
        }.getOrDefault(false)
        if (rejected) unsupported(format)
    }
}

private val Format.decodeKey get() = "$sampleMimeType $codecs ${width}x$height"

class MoonBoxView(context: Context, private val id: Long, private val source: String, private val live: Boolean) :
    TextureView(context), TextureView.SurfaceTextureListener, Player.Listener {
    // Verified offline TVBox files are flat media, never remote playlists.
    // Do not enable file: for playlists obtained over the network.
    private val offline = source.startsWith("/") && source.endsWith(".media")
    // Count payload as it arrives, including streams whose request never ends.
    // The factory survives decoder replacement. Loader threads only touch total.
    private class LiveTraffic : androidx.media3.datasource.TransferListener {
        val total = java.util.concurrent.atomic.AtomicLong()
        var lastSent = -1000L
        override fun onBytesTransferred(source: androidx.media3.datasource.DataSource,
            dataSpec: androidx.media3.datasource.DataSpec, isNetwork: Boolean, bytesTransferred: Int) {
            if (isNetwork) total.addAndGet(bytesTransferred.toLong())
        }
        override fun onTransferInitializing(source: androidx.media3.datasource.DataSource,
            dataSpec: androidx.media3.datasource.DataSpec, isNetwork: Boolean) = Unit
        override fun onTransferStart(source: androidx.media3.datasource.DataSource,
            dataSpec: androidx.media3.datasource.DataSpec, isNetwork: Boolean) = Unit
        override fun onTransferEnd(source: androidx.media3.datasource.DataSource,
            dataSpec: androidx.media3.datasource.DataSpec, isNetwork: Boolean) = Unit
    }
    private val traffic = if (live && !offline) LiveTraffic() else null
    private val factory = if (offline) {
        DefaultMediaSourceFactory(androidx.media3.datasource.FileDataSource.Factory())
    } else DefaultMediaSourceFactory(OkHttpDataSource.Factory(transport(source)).apply {
        traffic?.let { setTransferListener(it) }
    })
    private val recovery = BoxRecovery()
    private val frameWatch = MoonFrameWatch()
    private val softwareCodecs = ConcurrentHashMap.newKeySet<String>()
    private lateinit var sizeWatch: BoxSizeWatch
    private val lowRam = (context.getSystemService(Context.ACTIVITY_SERVICE) as? ActivityManager)?.isLowRamDevice == true
    private val captions = MoonBoxText(id)
    private val playedFormats = mutableSetOf<String>()
    private fun buildDecoder(): ExoPlayer {
        val renderers = MoonAudioRenderers(context, recovery.softwareAudio).setEnableDecoderFallback(true)
        // An automatic Media3 fallback can select software even on the first attempt.
        // Record the candidates on the playback thread and check the active codec by name.
        val preferSoftware = recovery.softwareVideo
        renderers.setMediaCodecSelector(MediaCodecSelector { mime, secure, tunneling ->
            val codecs = MediaCodecSelector.DEFAULT.getDecoderInfos(mime, secure, tunneling)
            if (!MimeTypes.isVideo(mime)) return@MediaCodecSelector codecs
            for (codec in codecs) if (codec.softwareOnly) softwareCodecs.add(codec.name)
            if (secure || !preferSoftware) codecs else codecs.sortedBy { !it.softwareOnly }
        })
        return ExoPlayer.Builder(context, renderers)
            // Prepared views stay paused. Media3 requests focus only for playback.
            .setAudioAttributes(AudioAttributes.Builder().setUsage(C.USAGE_MEDIA)
                .setContentType(C.AUDIO_CONTENT_TYPE_MOVIE).build(), true)
            .setHandleAudioBecomingNoisy(true)
            .setMediaSourceFactory(factory)
            .setLoadControl(DefaultLoadControl.Builder()
                .setBufferDurationsMs(15_000, 30_000, 1_000, 2_000)
                .setTargetBufferBytes(boxBufferBytes(lowRam))
                .setPrioritizeTimeOverSizeThresholds(true)
                .build())
            .build().also { player ->
                sizeWatch = BoxSizeWatch { format ->
                    // Analytics callbacks may still arrive from a released player.
                    post {
                        if (!closed && error.isEmpty() && decoder === player &&
                            player.videoFormat?.decodeKey == format.decodeKey)
                            recoverVideo("Media3 ERROR_CODE_DECODING_FORMAT_EXCEEDS_CAPABILITIES ${format.decodeKey}", true)
                    }
                }
                player.addAnalyticsListener(sizeWatch)
            }
    }
    var decoder: ExoPlayer = buildDecoder()
        private set
    var ready = false
        private set
    var buffer: java.util.function.IntConsumer? = null
    private var surface: Surface? = null
    private var output: Surface? = null
    fun setOutput(target: Surface?) {
        if (closed) return
        frameWatch.reset()
        // MoonRender releases its temporary direct Surface after reconnecting.
        output = target
        decoder.setVideoSurface(target)
        watchPicture()
    }
    private var prepared = false
    private var closed = false
    private val lifecycle = (PluginHost.activity as? LifecycleOwner)?.lifecycle
    private var backgrounded = lifecycle != null && !canPlay()
    private var needsPrepare = false
    // A TextureView can detach before the deadline. Use the main looper, not View.postDelayed.
    private val backgroundTimeout = Runnable {
        if (!closed && backgrounded && !inPictureInPicture()) stopForBackground()
    }
    private fun inPictureInPicture() = PluginHost.activity?.isInPictureInPictureMode == true

    private fun stopForBackground() {
        if (!prepared || needsPrepare) return
        removeCallbacks(pictureTimeout)
        clearEpisodeFrame()
        frameWatch.reset()
        firstFrame = false
        textureUpdated = false
        ready = false
        needsPrepare = error.isEmpty() && decoder.playerError == null
        // stop keeps the VOD position (including pending seeks), speed and track overrides.
        decoder.stop()
    }

    private val audioLifecycle = object : DefaultLifecycleObserver {
        override fun onStop(owner: LifecycleOwner) {
            if (closed || backgrounded || inPictureInPicture()) return
            backgrounded = true
            frameMain.removeCallbacks(ticker)
            decoder.pause()
            if (!prepared) return
            val hold = boxBackgroundHoldMs(lowRam, live || decoder.isCurrentMediaItemLive,
                error.isEmpty() && decoder.playerError == null && decoder.playbackState == Player.STATE_READY)
            if (hold > 0) {
                frameMain.postDelayed(backgroundTimeout, hold)
            } else stopForBackground()
        }

        override fun onStart(owner: LifecycleOwner) {
            if (closed || !backgrounded) return
            backgrounded = false
            frameMain.removeCallbacks(backgroundTimeout)
            if (!prepared || error.isNotEmpty()) return
            if (needsPrepare) {
                needsPrepare = false
                // Reopen at the fresh manifest's default position, not the old live window.
                if (live || decoder.isCurrentMediaItemLive) decoder.currentMediaItem?.let { decoder.setMediaItem(it) }
                // Go's applyPlay owns user intent. Preloads and paused episodes stay silent.
                decoder.prepare()
            }
            frameMain.post(ticker)
        }

        override fun onDestroy(owner: LifecycleOwner) = disposePlayer()
    }
    private var audioEpoch = 0L
    private val focusHeldBack get() = decoder.playWhenReady &&
        decoder.playbackSuppressionReason == Player.PLAYBACK_SUPPRESSION_REASON_TRANSIENT_AUDIO_FOCUS_LOSS
    private fun canPlay() = lifecycle?.currentState?.isAtLeast(Lifecycle.State.STARTED) == true
    private var error = ""
    private var triedHls = false
    private var firstFrame = false
    private var textureUpdated = false
    private var detached = false
    private var episodeFrame: BitmapDrawable? = null
    private var episodeTimeout: Runnable? = null

    private companion object {
        const val MAX_EDGE = 960
        const val MAX_JPEG = 512 * 1024
        val frameWorker = Executors.newSingleThreadExecutor()
        // View.post can wait forever after the Go view has been unbound.
        val frameMain = Handler(Looper.getMainLooper())
    }

    fun captureEpisodeFrame(reply: PluginReply) {
        val target = surface
        if (closed || error.isNotEmpty() || !firstFrame || !textureUpdated || !isAttachedToWindow ||
            !isAvailable || target?.isValid != true || width <= 0 || height <= 0) return reply.success(null)
        val scale = MAX_EDGE.toDouble() / maxOf(width, height, MAX_EDGE)
        val bitmap = runCatching {
            getBitmap((width * scale).roundToInt().coerceAtLeast(1),
                (height * scale).roundToInt().coerceAtLeast(1))
        }.getOrNull() ?: return reply.success(null)
        frameWorker.execute {
            val encoded = runCatching {
                val bytes = ByteArrayOutputStream()
                if (bitmap.compress(Bitmap.CompressFormat.JPEG, 80, bytes) && bytes.size() in 1..MAX_JPEG)
                    Base64.encodeToString(bytes.toByteArray(), Base64.NO_WRAP)
                else null
            }.getOrNull()
            bitmap.recycle()
            frameMain.post {
                reply.success(if (closed || detached || surface !== target || error.isNotEmpty()) null else encoded)
            }
        }
    }

    fun presentEpisodeFrame(encoded: String) {
        // A new view may still be waiting for its first layout.
        if (closed || detached || firstFrame || error.isNotEmpty() ||
            encoded.length !in 1..((MAX_JPEG + 2) / 3 * 4)) return
        clearEpisodeFrame()
        val timeout = Runnable { clearEpisodeFrame() }
        episodeTimeout = timeout
        frameMain.postDelayed(timeout, 5000)
        frameWorker.execute {
            val bitmap = runCatching {
                val bytes = Base64.decode(encoded, Base64.NO_WRAP)
                if (bytes.size !in 1..MAX_JPEG) return@runCatching null
                val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
                BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
                if (bounds.outMimeType != "image/jpeg" || bounds.outWidth !in 1..MAX_EDGE ||
                    bounds.outHeight !in 1..MAX_EDGE) return@runCatching null
                BitmapFactory.decodeByteArray(bytes, 0, bytes.size)
            }.getOrNull()
            frameMain.post {
                // The timeout also identifies this request across asynchronous detach/rebind.
                if (episodeTimeout !== timeout) {
                    bitmap?.recycle()
                } else if (bitmap == null || closed || detached || firstFrame || error.isNotEmpty()) {
                    bitmap?.recycle()
                    clearEpisodeFrame()
                } else {
                    val drawable = BitmapDrawable(resources, bitmap)
                    episodeFrame = drawable
                    layoutEpisodeFrame()
                    overlay.add(drawable)
                }
            }
        }
    }

    private fun layoutEpisodeFrame() {
        val frame = episodeFrame ?: return
        val w = frame.bitmap.width
        val h = frame.bitmap.height
        val scale = minOf(width.toFloat() / w, height.toFloat() / h)
        val dx = (width - (w * scale).roundToInt()) / 2
        val dy = (height - (h * scale).roundToInt()) / 2
        frame.setBounds(dx, dy, width - dx, height - dy)
    }

    private fun clearEpisodeFrame() {
        episodeTimeout?.let { frameMain.removeCallbacks(it) }
        episodeTimeout = null
        episodeFrame?.let { overlay.remove(it) }
        episodeFrame = null
    }

    override fun onAttachedToWindow() {
        super.onAttachedToWindow()
        detached = false
    }

    override fun onDetachedFromWindow() {
        detached = true
        clearEpisodeFrame()
        super.onDetachedFromWindow()
    }
    private val pictureTimeout = Runnable {
        if (!closed && error.isEmpty() && output?.isValid == true && !firstFrame &&
            decoder.isPlaying && decoder.currentTracks.isTypeSelected(C.TRACK_TYPE_VIDEO))
            recoverVideo("Media3 ERROR_CODE_DECODING_FAILED first frame timeout")
    }
    private val ticker = object : Runnable {
        override fun run() {
            if (closed || backgrounded || error.isNotEmpty()) return
            if (ready) {
                monitorFrames()
                buffer?.accept(decoder.bufferedPercentage)
            }
            // Refresh the meter during initial buffering and user pauses too.
            if (ready && decoder.playWhenReady ||
                traffic?.let { SystemClock.elapsedRealtime() - it.lastSent >= 1000 } == true) send()
            if (!closed && !backgrounded && error.isEmpty()) frameMain.postDelayed(this, 250)
        }
    }

    init {
        surfaceTextureListener = this
        lifecycle?.addObserver(audioLifecycle)
        decoder.addListener(this)
        addOnLayoutChangeListener { _,_,_,_,_,_,_,_,_ ->
            layoutEpisodeFrame()
            if (!closed) fit()
        }
    }

    private val picturePrefs = context.getSharedPreferences("player_video_orientation", Context.MODE_PRIVATE)
    private fun savedPicture() = picturePrefs.all.let {
        MoonVideoOrientation.restore(it["rotation"] as? Int ?: 0, it["mirror"] as? String)
    }
    private var picture = savedPicture()

    fun videoOrientation(args: JSONObject): JSONObject {
        if (args.has("rotation") && args.has("mirror")) {
            picture = MoonVideoOrientation.restore(args.optInt("rotation"), args.optString("mirror"))
            picturePrefs.edit().putInt("rotation", picture.rotation).putString("mirror", picture.mirror).apply()
            fit()
        }
        return JSONObject().put("rotation", picture.rotation).put("mirror", picture.mirror)
    }

    private fun fit() {
        val size = decoder.videoSize
        val (sx, sy) = picture.fit(width, height, size.width, size.height, size.pixelWidthHeightRatio) ?: return
        val x = width / 2f
        val y = height / 2f
        setTransform(Matrix().apply {
            setScale(sx, sy, x, y)
            postRotate(picture.rotation.toFloat(), x, y)
            // Mirror in screen coordinates, including after a quarter turn.
            when (picture.mirror) {
                "horizontal" -> postScale(-1f, 1f, x, y)
                "vertical" -> postScale(1f, -1f, x, y)
            }
        })
    }

    override fun onVideoSizeChanged(videoSize: VideoSize) { fit() }
    override fun onRenderedFirstFrame() {
        if (closed || needsPrepare) return
        clearEpisodeFrame()
        frameWatch.reset()
        firstFrame = true
        decoder.videoFormat?.let { playedFormats.add(it.decodeKey) }
        removeCallbacks(pictureTimeout)
    }
    private fun watchPicture() {
        removeCallbacks(pictureTimeout)
        if (!closed && error.isEmpty() && output != null && decoder.isPlaying && !firstFrame)
            postDelayed(pictureTimeout,5000)
    }
    override fun onIsPlayingChanged(isPlaying: Boolean) {
        frameWatch.reset()
        watchPicture()
        send()
    }

    override fun onPlaybackSuppressionReasonChanged(playbackSuppressionReason: Int) = send()

    override fun onPositionDiscontinuity(oldPosition: Player.PositionInfo, newPosition: Player.PositionInfo, reason: Int) {
        frameWatch.reset()
    }

    override fun onPlayWhenReadyChanged(playWhenReady: Boolean, reason: Int) {
        if (!playWhenReady && (reason == Player.PLAY_WHEN_READY_CHANGE_REASON_AUDIO_BECOMING_NOISY ||
                reason == Player.PLAY_WHEN_READY_CHANGE_REASON_AUDIO_FOCUS_LOSS)) {
            // Invalidate play commands already queued by Go before this interruption.
            audioEpoch++
        }
        send()
    }

    override fun onTracksChanged(tracks: Tracks) {
        if (closed || error.isNotEmpty() || !tracks.containsType(C.TRACK_TYPE_VIDEO) ||
            tracks.isTypeSupported(C.TRACK_TYPE_VIDEO, true)) return
        val failed = decoder.videoFormat ?: tracks.groups.firstOrNull {
            it.type == C.TRACK_TYPE_VIDEO && it.length > 0
        }?.getTrackFormat(0)
        if (!stepDown(failed, true)) fail("Media3 ERROR_CODE_DECODING_FORMAT_UNSUPPORTED 视频解码器不支持此格式")
    }

    // Sample in the existing UI-thread ticker, never in a Media3 callback
    // that could still be dispatching events for a player we are replacing.
    private fun monitorFrames() {
        val counters = decoder.videoDecoderCounters
        val format = decoder.videoFormat
        if (!decoder.isPlaying || !firstFrame || output?.isValid != true ||
            counters == null || format == null || !canPlay()) {
            frameWatch.reset()
            return
        }
        val software = sizeWatch.name?.let { it in softwareCodecs } ?: recovery.softwareVideo
        counters.ensureUpdated()
        // A static live room can still be healthy, even after a software retry.
        val fault = frameWatch.observe(SystemClock.elapsedRealtime(), decoder.currentPosition,
            counters.renderedOutputBufferCount, counters.droppedBufferCount, software,
            detectFreeze = decoder.audioFormat != null && !(live && software)) ?: return
        val reason = when (fault) {
            MoonFrameWatch.Fault.FREEZE -> "Media3 ERROR_CODE_DECODING_FAILED video_freeze"
            MoonFrameWatch.Fault.LAG -> "Media3 ERROR_CODE_DECODING_FAILED software_decode_lag"
        }
        if (software) {
            if (!reduceVideoQuality(format) && !stepDown(format, true)) fail(reason)
        } else if (stepDown(format, false)) {
            return
        } else if (recovery.video(live)) {
            rebuild(reason)
        } else if (!reduceVideoQuality(format)) {
            fail(reason)
        }
    }

    private fun reduceVideoQuality(current: Format): Boolean {
        if (current.width <= 0 || current.height <= 0) return false
        val group = decoder.currentTracks.groups.firstOrNull {
            it.type == C.TRACK_TYPE_VIDEO && it.isSelected
        } ?: return false
        val candidates = mutableMapOf<Int, Long>()
        for (i in 0 until group.length) {
            if (!group.isTrackSupported(i)) continue
            val f = group.getTrackFormat(i)
            if (f.width > 0 && f.height > 0) candidates[i] = f.width.toLong() * f.height
        }
        val next = recovery.lowerTrack(current.width.toLong() * current.height, candidates) ?: return false
        frameWatch.reset()
        decoder.trackSelectionParameters = decoder.trackSelectionParameters.buildUpon()
            .setOverrideForType(TrackSelectionOverride(group.mediaTrackGroup, next)).build()
        return true
    }

    private fun stepDown(format: Format?, skipHardware: Boolean): Boolean {
        if (live || offline) return false
        val lines = format?.let { minOf(it.width, it.height).coerceIn(0, 16384) } ?: 0
        if (!recovery.canStepDown(lines, skipHardware)) return false
        fail("Media3 ERROR_CODE_DECODING_FAILED lower_quality $lines")
        return true
    }

    private fun recoverVideo(reason: String, skipHardware: Boolean = false, failed: Format? = null) {
        if (stepDown(failed ?: decoder.videoFormat, skipHardware)) return
        if (!recovery.video(skipHardware)) return fail("$reason 视频解码器失败")
        rebuild(reason)
    }

    private fun rebuild(reason: String) {
        frameWatch.reset()
        val old = decoder
        val item = old.currentMediaItem ?: return fail(reason)
        val position = old.currentPosition.coerceAtLeast(0)
        val params = old.playbackParameters
        // A replacement decoder cannot inherit a pending focus grant.
        if (focusHeldBack) audioEpoch++
        val play = old.playWhenReady && !focusHeldBack && canPlay()
        val tracks = old.trackSelectionParameters
        removeCallbacks(pictureTimeout)
        firstFrame = false
        ready = false
        old.removeListener(this)
        frameMain.removeCallbacks(backgroundTimeout)
        old.release()
        decoder = buildDecoder()
        decoder.addListener(this)
        if (output?.isValid == false) output = surface?.takeIf { it.isValid }
        decoder.setVideoSurface(output)
        decoder.trackSelectionParameters = tracks
        captions.replace(decoder)
        decoder.playbackParameters = params
        if (live) decoder.setMediaItem(item) else decoder.setMediaItem(item, position)
        decoder.playWhenReady = play
        needsPrepare = backgrounded
        if (!needsPrepare) decoder.prepare()
        send()
    }

    private fun fail(reason: String) {
        clearEpisodeFrame()
        removeCallbacks(pictureTimeout)
        error = reason
        ready = false
        decoder.pause()
        send()
    }
    override fun onPlayerError(e: PlaybackException) {
        clearEpisodeFrame()
        if (closed || error.isNotEmpty()) return
        val reason = "Media3 " + e.errorCodeName
        when (e.errorCode) {
            PlaybackException.ERROR_CODE_TIMEOUT ->
                if (recovery.timeout()) return rebuild(reason)
            PlaybackException.ERROR_CODE_BEHIND_LIVE_WINDOW -> {
                // The error itself identifies a live stream even if the timeline was cleared.
                if (recovery.live(SystemClock.elapsedRealtime())) {
                    removeCallbacks(pictureTimeout)
                    firstFrame = false
                    ready = false
                    decoder.seekToDefaultPosition()
                    decoder.prepare()
                    send()
                    return
                }
            }
            PlaybackException.ERROR_CODE_DECODER_INIT_FAILED,
            PlaybackException.ERROR_CODE_DECODING_FAILED,
            PlaybackException.ERROR_CODE_DECODING_FORMAT_EXCEEDS_CAPABILITIES,
            PlaybackException.ERROR_CODE_DECODING_FORMAT_UNSUPPORTED,
            PlaybackException.ERROR_CODE_DECODING_RESOURCES_RECLAIMED -> {
                val renderer = (e as? ExoPlaybackException)?.takeIf { it.type == ExoPlaybackException.TYPE_RENDERER }
                val format = renderer?.rendererFormat
                val mime = format?.sampleMimeType
                val type = renderer?.rendererIndex?.takeIf { it in 0 until decoder.rendererCount }
                    ?.let { decoder.getRendererType(it) }
                val audioOnly = decoder.currentTracks.isTypeSelected(C.TRACK_TYPE_AUDIO) &&
                    !decoder.currentTracks.containsType(C.TRACK_TYPE_VIDEO)
                if (MimeTypes.isAudio(mime) || type == C.TRACK_TYPE_AUDIO ||
                    (mime == null && type == null && audioOnly)) {
                    if (recovery.audio()) return rebuild(reason)
                    return fail("$reason 音频解码器失败")
                }
                if (mime != null && !MimeTypes.isVideo(mime)) return fail(reason)
                val beyond = e.errorCode == PlaybackException.ERROR_CODE_DECODING_FORMAT_EXCEEDS_CAPABILITIES ||
                    e.errorCode == PlaybackException.ERROR_CODE_DECODING_FORMAT_UNSUPPORTED ||
                    (e.errorCode == PlaybackException.ERROR_CODE_DECODER_INIT_FAILED &&
                        renderer?.rendererFormatSupport == C.FORMAT_EXCEEDS_CAPABILITIES &&
                        format?.decodeKey !in playedFormats)
                return recoverVideo(reason, beyond, format)
            }
        }
        if (!offline && !ready && !triedHls && e.errorCode == PlaybackException.ERROR_CODE_PARSING_CONTAINER_UNSUPPORTED) {
            triedHls = true
            decoder.setMediaItem(MediaItem.Builder().setUri(source).setMimeType(MimeTypes.APPLICATION_M3U8).build(), false)
            decoder.prepare()
            return
        }
        fail(reason)
    }
    override fun onPlaybackStateChanged(state: Int) {
        if (state == Player.STATE_READY && error.isEmpty()) ready = true
        send()
    }
    private fun liveSample(): JSONObject? {
        val meter = traffic ?: return null
        val now = SystemClock.elapsedRealtime()
        if (now - meter.lastSent < 1000) return null
        meter.lastSent = now
        val video = decoder.videoFormat
        val audio = decoder.audioFormat
        val frames = decoder.videoDecoderCounters
        frames?.ensureUpdated()
        return JSONObject().put("atMs", now).put("bytes", meter.total.get())
            .put("playing", decoder.isPlaying).put("bufferMs", decoder.totalBufferedDuration)
            .put("delayMs", decoder.currentLiveOffset.takeIf { it >= 0 })
            .put("video", video?.sampleMimeType).put("audio", audio?.sampleMimeType)
            .put("width", video?.width?.takeIf { it > 0 } ?: decoder.videoSize.width)
            .put("height", video?.height?.takeIf { it > 0 } ?: decoder.videoSize.height)
            .put("fps", video?.frameRate?.takeIf { it.isFinite() && it > 0 })
            .put("videoBits", video?.bitrate).put("audioBits", audio?.bitrate)
            .put("sampleHz", audio?.sampleRate).put("channels", audio?.channelCount)
            .put("decoder", sizeWatch.name).put("rendered", frames?.renderedOutputBufferCount)
            .put("dropped", frames?.droppedBufferCount)
    }

    fun send() {
        if (closed) return
        PluginHost.emit("moonandroid","boxState", JSONObject().put("id",id).put("ready",ready)
            .put("audioEpoch",audioEpoch).put("focusHeldBack",focusHeldBack)
            .put("playing",decoder.isPlaying).put("ended",decoder.playbackState == Player.STATE_ENDED)
            .put("position",decoder.currentPosition.coerceAtLeast(0)).put("duration",decoder.duration.coerceAtLeast(0))
            .put("bufferedPosition",decoder.bufferedPosition.coerceAtLeast(0))
            .put("buffering",decoder.playbackState == Player.STATE_BUFFERING)
            .put("width",decoder.videoSize.width).put("height",decoder.videoSize.height).put("error",error)
            .put("liveInfo", liveSample()))
    }
    fun command(op: String, args: JSONObject) {
        if (closed) return
        when (op) {
            "qualityFloor" -> recovery.qualityFloor = args.getInt("value")
            "textAttach" -> captions.attach(decoder)
            "textSelect" -> captions.select(args.getJSONObject("value"))
            "play" -> {
                if (!args.getBoolean("value")) decoder.pause()
                else if (canPlay() && !decoder.playWhenReady && args.optLong("audioEpoch") == audioEpoch) {
                    val epoch = audioEpoch
                    decoder.play()
                    // A denied initial request may leave playWhenReady unchanged.
                    if (!decoder.playWhenReady && epoch == audioEpoch) audioEpoch++
                }
            }
            "seek" -> decoder.seekTo(args.getLong("value").coerceAtLeast(0))
            "rate" -> decoder.setPlaybackSpeed(args.getDouble("value").toFloat().coerceIn(0.25f,4f))
            "dispose" -> return disposePlayer()
        }
        send()
    }

    private fun disposePlayer() {
        if (closed) return
        closed = true
        lifecycle?.removeObserver(audioLifecycle)
        frameMain.removeCallbacks(backgroundTimeout)
        frameMain.removeCallbacks(ticker)
        removeCallbacks(pictureTimeout)
        clearEpisodeFrame()
        captions.detach()
        decoder.removeListener(this)
        decoder.release()
        output = null
        surface?.release()
        surface = null
    }

    private var audioChosen = false
    fun audioTracks(selection: JSONObject): JSONObject {
        val token = System.identityHashCode(decoder)
        val wanted = selection.optInt("index",-1)
        val list = JSONArray()
        var selected: TrackSelectionOverride? = null
        for (group in decoder.currentTracks.groups) {
            if (group.type != C.TRACK_TYPE_AUDIO) continue
            for (i in 0 until group.length) {
                if (!group.isTrackSupported(i)) continue
                val index = list.length()
                if (index == wanted) selected = TrackSelectionOverride(group.mediaTrackGroup, i)
                val f = group.getTrackFormat(i)
                list.put(JSONObject().put("index",index).put("language",f.label ?: f.language ?: "und")
                    .put("selected",if (wanted < 0) group.isTrackSelected(i) else index == wanted))
            }
        }
        if (selection.has("index")) {
            val restoring = selection.optString("op") == "restoreAudio"
            if (restoring && audioChosen) return JSONObject()
            require(selection.getInt("generation") == token && selected != null)
            decoder.trackSelectionParameters = decoder.trackSelectionParameters.buildUpon().setOverrideForType(selected).build()
            if (!restoring) audioChosen = true
        }
        return JSONObject().put("generation",token).put("tracks",list)
    }

    override fun onSurfaceTextureAvailable(t: SurfaceTexture, w: Int, h: Int) {
        if (closed) return
        // A preloaded episode may have been created before the last change.
        picture = savedPicture()
        fit()
        surface = Surface(t)
        setOutput(surface)
        if (!prepared) {
            prepared = true
            decoder.setMediaItem(MediaItem.fromUri(source))
            needsPrepare = backgrounded
            if (!needsPrepare) {
                decoder.prepare()
                frameMain.post(ticker)
            }
        }
    }
    override fun onSurfaceTextureSizeChanged(t: SurfaceTexture,w: Int,h: Int) {}
    override fun onSurfaceTextureUpdated(t: SurfaceTexture) { textureUpdated = true }
    override fun onSurfaceTextureDestroyed(t: SurfaceTexture): Boolean {
        textureUpdated = false
        clearEpisodeFrame()
        setOutput(null)
        surface?.release()
        surface = null
        return true
    }
}
