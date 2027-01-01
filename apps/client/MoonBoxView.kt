package dev.mygo

import android.content.Context
import android.graphics.Matrix
import android.graphics.SurfaceTexture
import android.media.MediaPlayer
import android.view.Surface
import android.view.TextureView
import androidx.media3.common.*
import androidx.media3.datasource.okhttp.OkHttpDataSource
import androidx.media3.exoplayer.*
import androidx.media3.exoplayer.mediacodec.MediaCodecSelector
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import okhttp3.*
import org.json.JSONArray
import org.json.JSONObject
import java.io.IOException
import java.net.Proxy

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

class MoonBoxView(context: Context, private val id: Long, private val source: String) :
    TextureView(context), TextureView.SurfaceTextureListener, Player.Listener {
    private val factory = DefaultMediaSourceFactory(OkHttpDataSource.Factory(transport(source)))
    // One source per view. Neither READY nor a rendered frame replenishes retries.
    private var recoveries = 0
    private fun buildDecoder(): ExoPlayer {
        val renderers = DefaultRenderersFactory(context).setEnableDecoderFallback(true)
        if (recoveries == 2) {
            renderers.setMediaCodecSelector(MediaCodecSelector { mime, secure, tunneling ->
                val codecs = MediaCodecSelector.DEFAULT.getDecoderInfos(mime, secure, tunneling)
                if (secure || !MimeTypes.isVideo(mime)) codecs else codecs.sortedBy { !it.softwareOnly }
            })
        }
        return ExoPlayer.Builder(context, renderers)
            .setMediaSourceFactory(factory)
            .setLoadControl(DefaultLoadControl.Builder().setBufferDurationsMs(15000,30000,1000,2000).build())
            .build()
    }
    var decoder = buildDecoder()
        private set
    var ready = false
        private set
    var buffer: java.util.function.IntConsumer? = null
    private var surface: Surface? = null
    private var output: Surface? = null
    fun setOutput(target: Surface?) {
        if (closed) return
        // MoonRender releases its temporary direct Surface after reconnecting.
        output = target
        decoder.setVideoSurface(target)
        watchPicture()
    }
    private var prepared = false
    private var closed = false
    private var error = ""
    private var triedHls = false
    private var firstFrame = false
    private val pictureTimeout = Runnable {
        if (!closed && error.isEmpty() && output?.isValid == true && !firstFrame &&
            decoder.isPlaying && decoder.currentTracks.isTypeSelected(C.TRACK_TYPE_VIDEO))
            recover("Media3 ERROR_CODE_DECODING_FAILED first frame timeout")
    }
    private val ticker = object : Runnable {
        override fun run() {
            if (closed || error.isNotEmpty()) return
            if (ready) {
                buffer?.accept(decoder.bufferedPercentage)
                if (decoder.playWhenReady) send()
            }
            postDelayed(this, 250)
        }
    }

    init {
        surfaceTextureListener = this
        decoder.addListener(this)
        addOnLayoutChangeListener { _,_,_,_,_,_,_,_,_ -> fit() }
    }

    private fun fit() {
        val size = decoder.videoSize
        if (size.width <= 0 || size.height <= 0 || width <= 0 || height <= 0) return
        val ratio = size.width * size.pixelWidthHeightRatio * height / size.height / width
        setTransform(Matrix().apply { setScale(minOf(1f,ratio), minOf(1f,1f/ratio), width/2f,height/2f) })
    }

    override fun onVideoSizeChanged(videoSize: VideoSize) { fit() }
    override fun onRenderedFirstFrame() {
        firstFrame = true
        removeCallbacks(pictureTimeout)
    }
    private fun watchPicture() {
        removeCallbacks(pictureTimeout)
        if (!closed && error.isEmpty() && output != null && decoder.isPlaying && !firstFrame)
            postDelayed(pictureTimeout,5000)
    }
    override fun onIsPlayingChanged(isPlaying: Boolean) {
        watchPicture()
        send()
    }

    private fun recover(reason: String) {
        if (recoveries >= 2) return fail(reason)
        val old = decoder
        val item = old.currentMediaItem ?: return fail(reason)
        val position = old.currentPosition.coerceAtLeast(0)
        val params = old.playbackParameters
        val play = old.playWhenReady
        val tracks = old.trackSelectionParameters
        recoveries++
        removeCallbacks(pictureTimeout)
        firstFrame = false
        ready = false
        old.removeListener(this)
        old.release()
        decoder = buildDecoder()
        decoder.addListener(this)
        if (output?.isValid == false) output = surface?.takeIf { it.isValid }
        decoder.setVideoSurface(output)
        decoder.trackSelectionParameters = tracks
        decoder.playbackParameters = params
        decoder.setMediaItem(item, position)
        decoder.playWhenReady = play
        decoder.prepare()
        send()
    }

    private fun fail(reason: String) {
        removeCallbacks(pictureTimeout)
        error = reason
        ready = false
        decoder.pause()
        send()
    }
    override fun onPlayerError(e: PlaybackException) {
        if (closed || error.isNotEmpty()) return
        when (e.errorCode) {
            PlaybackException.ERROR_CODE_DECODER_INIT_FAILED,
            PlaybackException.ERROR_CODE_DECODING_FAILED,
            PlaybackException.ERROR_CODE_DECODING_RESOURCES_RECLAIMED ->
                return recover("Media3 " + e.errorCodeName)
        }
        if (!ready && !triedHls && e.errorCode == PlaybackException.ERROR_CODE_PARSING_CONTAINER_UNSUPPORTED) {
            triedHls = true
            decoder.setMediaItem(MediaItem.Builder().setUri(source).setMimeType(MimeTypes.APPLICATION_M3U8).build(), false)
            decoder.prepare()
            return
        }
        fail("Media3 " + e.errorCodeName)
    }
    override fun onPlaybackStateChanged(state: Int) {
        if (state == Player.STATE_READY && error.isEmpty()) ready = true
        send()
    }
    fun send() {
        if (closed) return
        PluginHost.emit("moonandroid","boxState", JSONObject().put("id",id).put("ready",ready)
            .put("playing",decoder.isPlaying).put("ended",decoder.playbackState == Player.STATE_ENDED)
            .put("position",decoder.currentPosition.coerceAtLeast(0)).put("duration",decoder.duration.coerceAtLeast(0))
            .put("width",decoder.videoSize.width).put("height",decoder.videoSize.height).put("error",error))
    }
    fun command(op: String, args: JSONObject) {
        if (closed) return
        when (op) {
            "play" -> decoder.playWhenReady = args.getBoolean("value")
            "seek" -> decoder.seekTo(args.getLong("value").coerceAtLeast(0))
            "rate" -> decoder.setPlaybackSpeed(args.getDouble("value").toFloat().coerceIn(0.25f,4f))
            "dispose" -> {
                closed = true
                removeCallbacks(ticker)
                removeCallbacks(pictureTimeout)
                decoder.removeListener(this)
                decoder.release()
                output = null
                surface?.release()
                surface = null
                return
            }
        }
        send()
    }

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
            require(selection.getInt("generation") == token && selected != null)
            decoder.trackSelectionParameters = decoder.trackSelectionParameters.buildUpon().setOverrideForType(selected).build()
        }
        return JSONObject().put("generation",token).put("tracks",list)
    }

    override fun onSurfaceTextureAvailable(t: SurfaceTexture, w: Int, h: Int) {
        if (closed) return
        surface = Surface(t)
        setOutput(surface)
        if (!prepared) {
            prepared = true
            decoder.setMediaItem(MediaItem.fromUri(source))
            decoder.prepare()
            post(ticker)
        }
    }
    override fun onSurfaceTextureSizeChanged(t: SurfaceTexture,w: Int,h: Int) {}
    override fun onSurfaceTextureUpdated(t: SurfaceTexture) {}
    override fun onSurfaceTextureDestroyed(t: SurfaceTexture): Boolean {
        setOutput(null)
        surface?.release()
        surface = null
        return true
    }
}
