package dev.mygo

import android.graphics.Bitmap
import android.os.Handler
import android.os.Looper
import android.util.Base64
import androidx.media3.common.*
import androidx.media3.common.text.CueGroup
import androidx.media3.exoplayer.ExoPlayer
import org.json.JSONArray
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.util.Locale
import java.util.concurrent.ArrayBlockingQueue
import java.util.concurrent.ThreadPoolExecutor
import java.util.concurrent.TimeUnit

// Only the mounted player subscribes. An inactive preloader has no Go menu.
internal class MoonBoxText(private val id: Long) : Player.Listener {
    private data class Row(val group: TrackGroup, val index: Int, val label: String, val default: Boolean)
    private var rows = listOf<Row>()
    private var player: ExoPlayer? = null
    private var revision = 0
    private var picked = -1
    private var serial = 0L
    private var choice = 0
    private val main = Handler(Looper.getMainLooper())
    @Volatile private var frame = 0L

    fun detach() {
        frame++
        player?.removeListener(this)
        player = null
        rows = emptyList()
        picked = -1
    }

    fun attach(p: ExoPlayer) {
        if (p === player) return
        detach()
        player = p
        p.addListener(this)
        publish(p.currentTracks, true)
    }

    fun replace(p: ExoPlayer) {
        if (player != null) attach(p)
    }

    override fun onTracksChanged(tracks: Tracks) = publish(tracks, false)

    private fun publish(tracks: Tracks, force: Boolean) {
        val list = mutableListOf<Row>()
        for (g in tracks.groups) {
            if (g.type != C.TRACK_TYPE_TEXT) continue
            for (i in 0 until g.length) {
                if (!g.isTrackSupported(i) || list.size >= 32) continue
                val f = g.getTrackFormat(i)
                val mime = if (f.sampleMimeType == MimeTypes.APPLICATION_MEDIA3_CUES) f.codecs else f.sampleMimeType
                if (mime == MimeTypes.APPLICATION_CEA608 || mime == MimeTypes.APPLICATION_CEA708) continue
                val lang = f.language?.takeUnless { it == "und" }?.let { Locale.forLanguageTag(it).getDisplayName(Locale.CHINA) }
                val name = listOfNotNull(f.label, lang).map { it.trim() }.filter { it.isNotBlank() }
                    .distinct().joinToString(" · ").take(80).ifBlank { "字幕 ${list.size+1}" }
                val kind = when (mime) {
                    MimeTypes.APPLICATION_PGS -> "PGS"
                    MimeTypes.APPLICATION_VOBSUB -> "VobSub"
                    MimeTypes.APPLICATION_DVBSUBS -> "DVB"
                    MimeTypes.TEXT_SSA -> "ASS"
                    MimeTypes.APPLICATION_SUBRIP -> "SRT"
                    else -> "文本"
                }
                val title = "$name ($kind)"
                val label = if (list.any { it.label == title }) "$title ${list.size+1}" else title
                list.add(Row(g.mediaTrackGroup, i, label, f.selectionFlags and C.SELECTION_FLAG_DEFAULT != 0))
            }
        }
        if (!force && rows == list) return
        rows = list
        picked = -1
        frame++
        revision++
        val tracksJSON = JSONArray()
        for (r in rows) tracksJSON.put(JSONObject().put("label", r.label).put("default", r.default))
        emit(JSONObject().put("tracks", tracksJSON))
    }

    fun select(args: JSONObject) {
        val p = player ?: return
        if (revision != args.optInt("revision")) return
        val index = args.optInt("index", -1)
        val row = rows.getOrNull(index)
        choice = args.getInt("choice")
        frame++
        picked = index
        val params = p.trackSelectionParameters.buildUpon().clearOverridesOfType(C.TRACK_TYPE_TEXT)
            .setTrackTypeDisabled(C.TRACK_TYPE_TEXT, row == null)
        if (row != null) params.setOverrideForType(TrackSelectionOverride(row.group, row.index))
        p.trackSelectionParameters = params.build()
        if (row != null && selected(row)) onCues(p.currentCues)
    }

    private fun selected(row: Row) = player?.currentTracks?.groups?.any {
        it.mediaTrackGroup == row.group && it.isTrackSelected(row.index)
    } == true

    private fun emit(data: JSONObject) {
        PluginHost.emit("moonandroid","boxText",data.put("id",id).put("revision",revision)
            .put("choice",choice).put("serial",++serial))
    }

    override fun onCues(cueGroup: CueGroup) {
        if (!selected(rows.getOrNull(picked) ?: return)) return
        val token = ++frame
        val cues = cueGroup.cues
        val text = cues.mapNotNull { it.text }.joinToString("\n").take(1500)
        emit(JSONObject().put("text", text))
        val cue = cues.firstOrNull { it.bitmap != null } ?: return
        val bitmap = cue.bitmap ?: return
        if (bitmap.width.toLong() * bitmap.height > 2097152) return
        val size = player?.videoSize ?: return
        if (size.width <= 0 || size.height <= 0) return
        // Compression must not stall playback. A newer cue supersedes this one.
        worker.execute {
            if (token != frame) return@execute
            val bytes = runCatching {
                val out = ByteArrayOutputStream()
                if (!bitmap.compress(Bitmap.CompressFormat.PNG, 100, out) || out.size() > 262144) return@execute
                Base64.encodeToString(out.toByteArray(), Base64.NO_WRAP)
            }.getOrNull() ?: return@execute
            main.post {
                if (token == frame) emit(JSONObject().put("image", bytes)
                    .put("width",size.width).put("height",size.height)
                    .put("x", if (cue.position in 0f..1f) cue.position else 0f)
                    .put("y", if (cue.line in 0f..1f) cue.line else 0.8f)
                    .put("scale", if (cue.size in 0.001f..1f) cue.size else 1f))
            }
        }
    }

    companion object {
        private val worker = ThreadPoolExecutor(1, 1, 30, TimeUnit.SECONDS,
            ArrayBlockingQueue(1), ThreadPoolExecutor.DiscardOldestPolicy()).apply {
            allowCoreThreadTimeOut(true)
        }
    }
}
