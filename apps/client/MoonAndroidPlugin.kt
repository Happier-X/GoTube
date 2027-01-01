package dev.mygo

import android.app.PictureInPictureParams
import android.content.pm.PackageManager
import android.util.Rational
import androidx.core.app.PictureInPictureModeChangedInfo
import androidx.core.util.Consumer
import android.content.Intent
import android.media.AudioManager
import kotlin.math.roundToInt
import androidx.lifecycle.Lifecycle
import android.provider.Settings
import android.net.Uri
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import androidx.activity.result.contract.ActivityResultContracts
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.LifecycleOwner
import java.util.UUID
import androidx.activity.ComponentActivity
import org.json.JSONObject
import java.util.Calendar

internal class MoonSpiderService : SpiderServiceBase()

private object DongpianKey {
    private const val alias = "GoTube.Dongpian.v1"

    @Synchronized
    fun transform(args: JSONObject): String {
        val seal = args.getBoolean("seal")
        val data = android.util.Base64.decode(args.getString("data"), android.util.Base64.NO_WRAP)
        val store = java.security.KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        val key = store.getKey(alias, null) as? javax.crypto.SecretKey ?: run {
            require(seal)
            val spec = android.security.keystore.KeyGenParameterSpec.Builder(
                alias, android.security.keystore.KeyProperties.PURPOSE_ENCRYPT or
                    android.security.keystore.KeyProperties.PURPOSE_DECRYPT
            ).setBlockModes("GCM").setEncryptionPaddings("NoPadding").setKeySize(256).build()
            javax.crypto.KeyGenerator.getInstance("AES", "AndroidKeyStore").apply { init(spec) }.generateKey()
        }
        val cipher = javax.crypto.Cipher.getInstance("AES/GCM/NoPadding")
        if (seal) {
            cipher.init(javax.crypto.Cipher.ENCRYPT_MODE, key)
            require(cipher.iv.size == 12)
        } else {
            require(data.size > 28)
            cipher.init(javax.crypto.Cipher.DECRYPT_MODE, key, javax.crypto.spec.GCMParameterSpec(128, data, 0, 12))
        }
        cipher.updateAAD(args.getString("profile").toByteArray(Charsets.UTF_8))
        val result = if (seal) cipher.iv + cipher.doFinal(data) else cipher.doFinal(data, 12, data.size - 12)
        return android.util.Base64.encodeToString(result, android.util.Base64.NO_WRAP)
    }
}

class MoonAndroidPlugin : MyGoPlugin {
    private val videos = HashMap<Long, MoonBoxView>()
    init {
        PluginHost.registerView("moonvideo") { context, id, args ->
            MoonBoxView(context, id, args.getString("source"), args.optBoolean("live")).also { videos[id] = it }
        }
    }
    private val rooms = MoonRoomHost()
    private val fullscreen = MoonFullscreen()

    // A single default-network observer per Activity, also across sign-ins.
    // Never send network identifiers, addresses or Wi-Fi names to the client.
    private var networkOwner: ComponentActivity? = null
    private fun canPreloadVideo(caps: NetworkCapabilities?): Boolean =
        caps != null && caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) &&
            !caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN) &&
            !caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) &&
            caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED) &&
            caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED)

    private fun watchVideoNetwork(activity: ComponentActivity) {
        val cm = activity.getSystemService(ConnectivityManager::class.java) ?: return
        fun publish(caps: NetworkCapabilities?) {
            val kind = when {
                caps == null -> "offline"
                caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN) -> "vpn"
                caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) -> "wifi"
                caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) -> "cellular"
                caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET) -> "ethernet"
                else -> "other"
            }
            val memory = activity.getSystemService(android.app.ActivityManager::class.java)
            val state = android.app.ActivityManager.MemoryInfo()
            memory?.getMemoryInfo(state)
            PluginHost.emit("moonandroid", "videoNetwork", JSONObject()
                .put("memoryMB", memory?.memoryClass ?: 0)
                .put("lowMemory", state.lowMemory || memory?.isLowRamDevice == true)
                .put("spiderWorkers", SpiderServiceBase.tuneWorkers(activity))
                .put("kind", kind).put("preload", canPreloadVideo(caps)))
        }
        if (networkOwner !== activity) {
            val callback = object : ConnectivityManager.NetworkCallback() {
                private var current = cm.activeNetwork
                override fun onAvailable(network: Network) {
                    if (networkOwner === activity && current != network) publish(null)
                    current = network
                }
                override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) {
                    if (networkOwner === activity && current == network) publish(caps)
                }
                override fun onLost(network: Network) {
                    if (networkOwner === activity && current == network) {
                        current = null
                        publish(null)
                    }
                }
            }
            cm.registerDefaultNetworkCallback(callback, android.os.Handler(activity.mainLooper))
            networkOwner = activity
            activity.lifecycle.addObserver(object : DefaultLifecycleObserver {
                override fun onDestroy(owner: LifecycleOwner) {
                    if (networkOwner === activity) networkOwner = null
                    cm.unregisterNetworkCallback(callback)
                }
            })
        }
        publish(cm.getNetworkCapabilities(cm.activeNetwork))
    }

    // One visible official player owns the window override. Never write
    // Settings.System or keep a reference to a destroyed Activity.
    private var bufferKey = 0
    private var activeRender = java.lang.ref.WeakReference<MoonRender>(null)
    private var levelOwner = -1L
    private var levelDrag = -1L
    private var levelStart = 0f
    private var restoreLight: (() -> Unit)? = null

    private fun videoLevel(activity: ComponentActivity, args: JSONObject): Int {
        val owner = args.getLong("Owner")
        if (owner < levelOwner) return 0
        if (owner != levelOwner) {
            restoreLight?.invoke()
            levelOwner = owner
            levelDrag = -1
        }
        val kind = args.getString("Kind")
        if (kind.isEmpty()) {
            restoreLight?.invoke()
            levelDrag = -1
            return 0
        }
        check(activity.lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED))
        val drag = args.getLong("Drag")
        val delta = args.getDouble("Delta").toFloat().coerceIn(-1f, 1f)
        if (kind == "音量") {
            val audio = activity.getSystemService(AudioManager::class.java)
            check(!audio.isVolumeFixed)
            val stream = AudioManager.STREAM_MUSIC
            val max = audio.getStreamMaxVolume(stream).coerceAtLeast(1)
            if (drag != levelDrag) levelStart = audio.getStreamVolume(stream).toFloat() / max
            levelDrag = drag
            val value = ((levelStart + delta).coerceIn(0f, 1f) * max).roundToInt()
            if (value != audio.getStreamVolume(stream)) audio.setStreamVolume(stream, value, 0)
            return audio.getStreamVolume(stream) * 100 / max
        }
        val window = activity.window
        val attrs = window.attributes
        if (restoreLight == null) {
            val original = attrs.screenBrightness
            val observer = object : DefaultLifecycleObserver {
                override fun onPause(owner: LifecycleOwner) { restoreLight?.invoke() }
            }
            restoreLight = {
                activity.lifecycle.removeObserver(observer)
                window.attributes = window.attributes.apply { screenBrightness = original }
                restoreLight = null
            }
            activity.lifecycle.addObserver(observer)
        }
        if (drag != levelDrag) {
            levelStart = attrs.screenBrightness.takeIf { it >= 0f }
                ?: (Settings.System.getInt(activity.contentResolver, Settings.System.SCREEN_BRIGHTNESS, 128) / 255f)
        }
        levelDrag = drag
        attrs.screenBrightness = (levelStart + delta).coerceIn(.02f, 1f)
        window.attributes = attrs
        return (attrs.screenBrightness * 100).roundToInt()
    }

    private fun pipAvailable(activity: ComponentActivity): Boolean {
        return activity.packageManager.hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE)
    }

    // Keep observing while Go replaces the decoder or advances an episode.
    private fun enterPip(key: Int): Boolean {
        val activity = PluginHost.activity as? ComponentActivity ?: return false
        if (!pipAvailable(activity) || activity.isInPictureInPictureMode ||
            !activity.lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED)) return false
        val aspect = MoonMediaTracks.videoAspect(activity.window.decorView)
        val params = PictureInPictureParams.Builder().setAspectRatio(Rational(aspect, 1000)).build()
        val observer = object : DefaultLifecycleObserver, Consumer<PictureInPictureModeChangedInfo> {
            var ended = false
            fun finish(stopped: Boolean) {
                if (ended) return
                ended = true
                activity.removeOnPictureInPictureModeChangedListener(this)
                activity.lifecycle.removeObserver(this)
                PluginHost.emit("moonandroid", "pipExit", JSONObject().put("key", key).put("stopped", stopped))
            }
            override fun accept(info: PictureInPictureModeChangedInfo) {
                if (!info.isInPictureInPictureMode) finish(false)
            }
            override fun onStop(owner: LifecycleOwner) = finish(true)
            override fun onDestroy(owner: LifecycleOwner) = finish(true)
        }
        activity.addOnPictureInPictureModeChangedListener(observer)
        activity.lifecycle.addObserver(observer)
        if (runCatching { activity.enterPictureInPictureMode(params) }.getOrDefault(false)) return true
        observer.finish(false)
        return false
    }

    private fun saveVideoFrame(reply: PluginReply) {
        val activity = PluginHost.activity as? ComponentActivity
            ?: return reply.failure(PluginFailure("NoActivity", "No activity"))
        val frame = runCatching { MoonMediaTracks.captureFrame(activity.window.decorView) }
            .getOrNull() ?: return reply.failure(PluginFailure("NoFrame", "No active frame"))
        val key = "moon-frame-" + UUID.randomUUID()
        lateinit var launcher: androidx.activity.result.ActivityResultLauncher<String>
        val observer = object : DefaultLifecycleObserver {
            override fun onDestroy(owner: LifecycleOwner) {
                launcher.unregister()
                frame.recycle()
                reply.failure(PluginFailure("Cancelled", "Activity destroyed"))
            }
        }
        fun detach() {
            activity.lifecycle.removeObserver(observer)
            launcher.unregister()
        }
        launcher = activity.activityResultRegistry.register(key, ActivityResultContracts.CreateDocument("image/png")) { uri ->
            detach()
            if (uri == null || uri.scheme != "content") {
                frame.recycle()
                reply.success(false)
                return@register
            }
            Thread {
                val saved = runCatching {
                    requireNotNull(activity.contentResolver.openOutputStream(uri, "w")).use {
                        check(frame.compress(android.graphics.Bitmap.CompressFormat.PNG, 100, it))
                    }
                }
                frame.recycle()
                activity.runOnUiThread {
                    saved.fold({ reply.success(true) }, { reply.failure(PluginFailure("Write", "Cannot save frame")) })
                }
            }.start()
        }
        activity.lifecycle.addObserver(observer)
        runCatching { launcher.launch("GoTube-" + System.currentTimeMillis() + ".png") }.onFailure {
            detach()
            frame.recycle()
            reply.failure(PluginFailure("Unavailable", "No document picker"))
        }
    }

    private fun pickVideos(reply: PluginReply) {
        val activity = PluginHost.activity as? ComponentActivity
            ?: return reply.failure(PluginFailure("NoActivity", "No activity"))
        lateinit var launcher: androidx.activity.result.ActivityResultLauncher<Array<String>>
        val observer = object : DefaultLifecycleObserver {
            override fun onDestroy(owner: LifecycleOwner) {
                launcher.unregister()
                reply.failure(PluginFailure("Cancelled", "Activity destroyed"))
            }
        }
        fun cleanup() {
            activity.lifecycle.removeObserver(observer)
            launcher.unregister()
        }
        launcher = activity.activityResultRegistry.register("moon-video-" + UUID.randomUUID(),
            ActivityResultContracts.OpenMultipleDocuments()) { uris ->
            cleanup()
            if (uris.size > 50) {
                reply.success(JSONObject().put("overflow", true))
                return@register
            }
            Thread {
                val files = org.json.JSONArray()
                val resolver = activity.contentResolver
                for (uri in uris.distinct()) {
                    if (activity.isDestroyed) return@Thread
                    if (uri.scheme != "content" || uri.authority.isNullOrBlank() || uri.toString().length > 8192) continue
                    if (!runCatching { resolver.getType(uri)?.startsWith("video/") == true }.getOrDefault(false)) continue
                    val column = android.provider.OpenableColumns.DISPLAY_NAME
                    val title = runCatching {
                        resolver.query(uri, arrayOf(column), null, null, null)?.use {
                            if (it.moveToFirst()) it.getString(it.getColumnIndexOrThrow(column)) else null
                        }
                    }.getOrNull()
                    files.put(JSONObject().put("uri", uri.toString()).put("name", title?.take(160).orEmpty()))
                }
                activity.runOnUiThread {
                    reply.success(JSONObject().put("selected", uris.size).put("files", files))
                }
            }.start()
        }
        activity.lifecycle.addObserver(observer)
        runCatching { launcher.launch(arrayOf("video/*")) }.onFailure {
            cleanup()
            reply.failure(PluginFailure("Unavailable", "No document picker"))
        }
    }

    private fun pickSubtitle(reply: PluginReply) {
        val activity = PluginHost.activity as? ComponentActivity
            ?: return reply.failure(PluginFailure("NoActivity", "No activity"))
        val key = "moon-subtitle-" + UUID.randomUUID().toString()
        lateinit var launcher: androidx.activity.result.ActivityResultLauncher<Array<String>>
        val observer = object : DefaultLifecycleObserver {
            override fun onDestroy(owner: LifecycleOwner) {
                launcher.unregister()
                reply.failure(PluginFailure("Cancelled", "Activity destroyed"))
            }
        }
        fun cleanup() {
            activity.lifecycle.removeObserver(observer)
            launcher.unregister()
        }
        launcher = activity.activityResultRegistry.register(key, ActivityResultContracts.OpenDocument()) { uri ->
            cleanup()
            if (uri == null || uri.scheme != "content") {
                reply.success("")
                return@register
            }
            Thread {
                val result = runCatching {
                    val limit = 2 * 1024 * 1024
                    requireNotNull(activity.contentResolver.openInputStream(uri)).use { input ->
                        val data = ByteArray(limit + 1)
                        var size = 0
                        while (size <= limit) {
                            val n = input.read(data, size, data.size - size)
                            if (n <= 0) break
                            size += n
                        }
                        require(size <= limit)
                        // Preserve BOMs, legacy encodings and ZIP bytes. The Go
                        // picker decodes the JSON string directly into []byte.
                        android.util.Base64.encodeToString(data, 0, size, android.util.Base64.NO_WRAP)
                    }
                }
                activity.runOnUiThread {
                    result.fold({ reply.success(it) }, { reply.failure(PluginFailure("Read", "Unreadable subtitle")) })
                }
            }.start()
        }
        activity.lifecycle.addObserver(observer)
        runCatching { launcher.launch(arrayOf("*/*")) }.onFailure {
            cleanup()
            reply.failure(PluginFailure("Unavailable", "No document picker"))
        }
    }

    private fun launchAction(method: String, args: JSONObject, reply: PluginReply) {
        val activity = PluginHost.activity as? ComponentActivity
            ?: return reply.failure(PluginFailure("NoActivity", "No activity"))
        val intent = when (method) {
            "pairDrive" -> {
                val raw = args.optString("url")
                if (MoonDriveTarget.provider(raw) == null)
                    return reply.failure(PluginFailure("Invalid", "Invalid drive target"))
                return MoonDriveCompanion.pair(activity, raw, args.optBoolean("allowRetry", false), reply)
            }
            "siteLogin" -> {
                val base = Uri.parse(args.optString("base"))
                if (base.scheme != "https" || base.host.isNullOrEmpty() || base.userInfo != null ||
                    !base.path.isNullOrEmpty() || base.query != null || base.fragment != null) {
                    return reply.failure(PluginFailure("Invalid", "Invalid login origin"))
                }
                val path = args.optString("path")
                if (path !in setOf("register", "login", "qr-login")) {
                    return reply.failure(PluginFailure("Invalid", "Invalid login path"))
                }
                val target = base.buildUpon().appendPath(path)
                if (path == "qr-login") {
                    val token = args.optString("token")
                    if (token.isBlank()) return reply.failure(PluginFailure("Invalid", "Missing session"))
                    target.appendQueryParameter("token", token)
                }
                Intent(Intent.ACTION_VIEW, target.build()).addCategory(Intent.CATEGORY_BROWSABLE)
            }
            "openLive" -> {
                val url = Uri.parse(args.optString("url"))
                if (url.scheme != "https" || url.host.isNullOrEmpty() || url.userInfo != null) {
                    return reply.failure(PluginFailure("Invalid", "Invalid media URL"))
                }
                val mime = if (args.optBoolean("flv")) "video/x-flv" else "application/x-mpegURL"
                val target = Intent(Intent.ACTION_VIEW).setDataAndType(url, mime)
                Intent.createChooser(target, "选择直播播放器")
            }
            "castSettings" -> Intent(Settings.ACTION_CAST_SETTINGS)
            "telegram", "telegramBind" -> {
                val bot = args.optString("bot")
                val token = args.optString("token")
                if (!bot.matches(Regex("[A-Za-z0-9_]{1,64}")) || token.isBlank()) {
                    return reply.failure(PluginFailure("Invalid", "Invalid Telegram link"))
                }
                val link = Uri.Builder().scheme("https").authority("t.me").appendPath(bot)
                    .appendQueryParameter("start", (if (method == "telegramBind") "bind_" else "login_") + token).build()
                Intent(Intent.ACTION_VIEW, link)
            }
            else -> return reply.failure(PluginFailure("Unknown", "Unknown action"))
        }
        runCatching { activity.startActivity(intent) }
            .onSuccess { reply.success(null) }
            .onFailure { reply.failure(PluginFailure("Unavailable", "No handler")) }
    }

    override fun call(method: String, args: JSONObject, reply: PluginReply) {
        if (method == "boxCommand") {
            val id = args.getLong("id")
            val view = videos[id] ?: return reply.failure(PluginFailure("NoView"))
            val op = args.getString("op")
            if (op == "captureEpisodeFrame") return view.captureEpisodeFrame(reply)
            if (op == "presentEpisodeFrame") {
                view.presentEpisodeFrame(args.optString("value"))
                return reply.success(null)
            }
            if (op == "videoOrientation") return reply.success(view.videoOrientation(args))
            if (op == "dispose") videos.remove(id)
            if (op == "restoreAudio") {
                val tracks = runCatching { view.audioTracks(args) }
                    .getOrElse { return reply.failure(PluginFailure("TrackUnavailable")) }
                return reply.success(tracks)
            }
            view.command(op, args)
            return reply.success(null)
        }
        if (method == "mediaRelay") {
            val raw = args.optString("url", "")
            val hdrs = LinkedHashMap<String, String>()
            val obj = args.optJSONObject("headers")
            obj?.keys()?.forEach { k -> obj.optString(k)?.let { v -> hdrs[k] = v } }
            val wrapped = MoonMediaRelay.register(raw, hdrs, args.optBoolean("adBlock", false))
            if (wrapped != null) reply.success(wrapped) else reply.failure(PluginFailure("Relay", "Relay unavailable"))
            return
        }
        when (method) {
            "seekFrame" -> return MoonSeekFrame.read(args, reply)
            "subtitleAudio" -> return MoonSubtitleAudio.read(args, reply)
            "cancelSubtitleAudio" -> {
                MoonSubtitleAudio.cancel(args.optString("key"))
                return reply.success(true)
            }
            "tvBoxSpiderMedia" -> {
                return reply.success(MoonSpiderStream.active(args.getString("url"), args.optBoolean("revoke")))
            }
            "tvBoxSpider" -> {
                val app = PluginHost.activity?.applicationContext
                    ?: return reply.failure(PluginFailure("NoActivity", "No activity"))
                if (args.optString("op") == "warm") {
                    val cm = app.getSystemService(ConnectivityManager::class.java)
                    if (cm == null || !canPreloadVideo(cm.getNetworkCapabilities(cm.activeNetwork)))
                        return reply.success(JSONObject().put("issue", "busy"))
                }
                SpiderServiceBase.run(app, args) { result, issue ->
                    reply.success(JSONObject().put("data", result ?: "").put("issue", issue)
                        .put("mediaRelay", args.optString("mediaRelay"))
                        .put("workers", SpiderServiceBase.workerLimit()))
                }
                return
            }
            "releaseUpdateDevice", "releaseUpdateValidate", "releaseUpdateInstall" -> {
                callMoonUpdate(method, args, reply)
                return
            }
            "roomMedia" -> {
                rooms.call(args)
                reply.success(null)
                return
            }
            "audioTracks" -> {
                val activity = PluginHost.activity as? ComponentActivity
                    ?: return reply.failure(PluginFailure("NoActivity", "No activity"))
                runCatching { MoonMediaTracks.audioTracks(activity.window.decorView, args) }
                    .onSuccess { reply.success(it) }
                    .onFailure { reply.failure(PluginFailure("NoTracks", "No active audio tracks")) }
                return
            }
            "watchVideoNetwork" -> {
                reply.success(runCatching {
                    watchVideoNetwork(PluginHost.activity as ComponentActivity)
                }.isSuccess)
                return
            }
            "videoWifi" -> {
                reply.success(runCatching {
                    val cm = (PluginHost.activity as ComponentActivity).getSystemService(ConnectivityManager::class.java)
                    canPreloadVideo(cm.getNetworkCapabilities(cm.activeNetwork))
                }.getOrDefault(false))
                return
            }
            "renderVideo" -> {
                reply.success(runCatching {
                    val session = activeRender.get()
                    if (session == null || session.key != args.optInt("key")) false
                    else if (args.optString("kind") == "close") {
                        session.close()
                        true
                    } else session.apply(args)
                }.getOrDefault(false))
                return
            }
            "videoBuffer" -> {
                val key = args.optInt("key")
                if (key > bufferKey) runCatching {
                    val activity = PluginHost.activity as ComponentActivity
                    if (!args.optBoolean("live")) MoonMediaTracks.watchBuffer(activity.window.decorView) { percent ->
                        PluginHost.emit("moonandroid", "videoBuffer", JSONObject().put("key", key).put("percent", percent))
                    }
                    activeRender.get()?.close()
                    activeRender = java.lang.ref.WeakReference(MoonMediaTracks.bindRenderer(activity.window.decorView, key))
                    bufferKey = key
                }
                reply.success(bufferKey == key)
                return
            }
            "videoLevel" -> {
                runCatching { videoLevel(PluginHost.activity as ComponentActivity, args) }
                    .onSuccess { reply.success(it) }
                    .onFailure { reply.failure(PluginFailure("Unavailable", "Level unavailable")) }
                return
            }
            "dongpianKey" -> {
                kotlin.concurrent.thread(name = "DongpianKey") {
                    runCatching { DongpianKey.transform(args) }
                        .onSuccess { reply.success(it) }
                        .onFailure { reply.failure(PluginFailure("Unavailable", "Secure storage unavailable")) }
                }
                return
            }
            "calendarWeekday" -> {
                reply.success(Calendar.getInstance().get(Calendar.DAY_OF_WEEK) - Calendar.SUNDAY)
                return
            }
            "backgroundInbox" -> return MoonInboxJob.call(args, reply)
            "enhanceVideo" -> {
                val strength = args.optInt("strength", 0)
                val activity = PluginHost.activity as? ComponentActivity
                val level = if (activity == null || android.os.Build.VERSION.SDK_INT < 33) -1
                    else runCatching {
                        MoonVideoEffect.apply(MoonMediaTracks.activeVideo(activity.window.decorView), strength)
                    }.getOrDefault(-1)
                reply.success(level)
                return
            }
            "videoFullscreen" -> {
                fullscreen.update(PluginHost.activity as? ComponentActivity, args.getLong("revision"),
                    args.getBoolean("enabled"), args.getInt("shape"))
                return reply.success(true)
            }
            "pipAvailable" -> {
                reply.success(runCatching { pipAvailable(PluginHost.activity as ComponentActivity) }.getOrDefault(false))
                return
            }
            "enterPip" -> {
                reply.success(runCatching { enterPip(args.getInt("key")) }.getOrDefault(false))
                return
            }
            "saveVideoFrame" -> return saveVideoFrame(reply)
            "pickVideos" -> return pickVideos(reply)
            "pickDriveFolder" -> return MoonDriveFolders.pick(reply)
            "listDriveFolder" -> return MoonDriveFolders.list(args, reply)
            "releaseDrive" -> {
                val app = PluginHost.activity?.applicationContext
                val uri = Uri.parse(args.optString("uri"))
                if (app != null && uri.scheme == "content" && uri.authority == app.packageName + ".gotube.drive")
                    Thread { runCatching { app.contentResolver.delete(uri, null, null) } }.start()
                return reply.success(null)
            }
            "pickSubtitle" -> return pickSubtitle(reply)
            "pairDrive", "castSettings", "telegram", "telegramBind", "openLive", "siteLogin" -> return launchAction(method, args, reply)
            else -> return reply.failure(PluginFailure("NoMethod", method))
        }
    }
}
