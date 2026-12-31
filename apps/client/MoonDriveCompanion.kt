package dev.mygo

import android.app.Activity
import android.app.AlertDialog
import android.content.Intent
import android.os.Bundle
import android.view.ViewGroup
import android.view.WindowManager
import android.webkit.*
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.TextView
import androidx.webkit.ProfileStore
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature
import androidx.activity.ComponentActivity
import androidx.activity.result.contract.ActivityResultContracts
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.LifecycleOwner
import java.util.UUID

// A private, explicit component. No JS bridge, shared browser profile,
// arbitrary recipient or cookie export. A pairing lasts for one window only.
internal class MoonDriveCompanion : Activity() {
    companion object {
        private const val PREFIX = "gotube_drive_"
        private var initialized = false
        private val live = mutableSetOf<String>()

        private const val RETRY = Activity.RESULT_FIRST_USER

        fun pair(activity: ComponentActivity, raw: String, allowRetry: Boolean, reply: PluginReply) {
            val provider = MoonDriveTarget.provider(raw) ?: return reply.failure(PluginFailure("Invalid", "Invalid drive"))
            val host = java.net.URI.create(raw).host
            activity.runOnUiThread {
                if (activity.isFinishing || activity.isDestroyed) {
                    reply.success("")
                    return@runOnUiThread
                }
                AlertDialog.Builder(activity)
                    .setTitle("与本机网盘伴侣配对")
                    .setMessage("接收方为本机 GoTube 内置伴侣（" + activity.packageName +
                        "）。\n\n将打开" + provider + "官方网页（" + host +
                        "）。分享链接如含提取码也会一并打开。登录会话只在这次伴侣窗口中使用，不会传给站长、片源插件或其他设备。关闭窗口即解除配对。")
                    .setOnCancelListener { reply.success("") }
                    .setNegativeButton("取消") { _, _ -> reply.success("") }
                    .setPositiveButton("仅本次配对并打开") { _, _ ->
                        if (!activity.isFinishing && !activity.isDestroyed) {
                            lateinit var launcher: androidx.activity.result.ActivityResultLauncher<Intent>
                            val observer = object : DefaultLifecycleObserver {
                                override fun onDestroy(owner: LifecycleOwner) {
                                    launcher.unregister()
                                    reply.success("")
                                }
                            }
                            val key = "drive-" + UUID.randomUUID()
                            launcher = activity.activityResultRegistry.register(key,
                                ActivityResultContracts.StartActivityForResult()) { result ->
                                launcher.unregister()
                                activity.lifecycle.removeObserver(observer)
                                val uri = result.data?.data
                                reply.success(when {
                                    allowRetry && result.resultCode == RETRY -> "retry"
                                    result.resultCode == RESULT_OK && uri?.scheme == "content" &&
                                        uri.authority == activity.packageName + ".gotube.drive" -> uri.toString()
                                    else -> ""
                                })
                            }
                            activity.lifecycle.addObserver(observer)
                            runCatching {
                                launcher.launch(Intent(activity, MoonDriveCompanion::class.java)
                                    .putExtra("target", raw).putExtra("allowRetry", allowRetry))
                            }.onFailure {
                                launcher.unregister()
                                activity.lifecycle.removeObserver(observer)
                                reply.success("")
                            }
                        } else reply.success("")
                    }.show()
            }
        }
    }

    private var browser: WebView? = null
    private val profile = PREFIX + UUID.randomUUID()

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        window.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
        val raw = intent.getStringExtra("target").orEmpty()
        intent.removeExtra("target")
        val provider = MoonDriveTarget.provider(raw)
        if (provider == null || state != null) {
            finish()
            return
        }
        val layout = LinearLayout(this).apply { orientation = LinearLayout.VERTICAL }
        val status = TextView(this).apply { setPadding(24, 16, 24, 16) }
        val toolbar = LinearLayout(this).apply { orientation = LinearLayout.HORIZONTAL }
        layout.addView(toolbar)
        val retry = intent.getBooleanExtra("allowRetry", false)
        toolbar.addView(Button(this).apply {
            text = if (retry) "取消并关闭" else "关闭并解除本次配对"
            setOnClickListener { finish() }
        }, LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f))
        layout.addView(status)
        val play = Button(this).apply { text = "用 GoTube 播放当前视频" }
        val actions = LinearLayout(this).apply { orientation = LinearLayout.HORIZONTAL }
        layout.addView(actions)
        fun action(label: String, run: () -> Unit) {
            actions.addView(Button(this).apply {
                text = label
                setOnClickListener { run() }
            }, LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f))
        }
        setContentView(layout)
        runCatching {
            if (!initialized) {
                if (android.os.Build.VERSION.SDK_INT >= 28) WebView.setDataDirectorySuffix("gotube_drive")
                else error("separate WebView storage unavailable")
                initialized = true
            }
            check(WebViewFeature.isFeatureSupported(WebViewFeature.MULTI_PROFILE))
            WebView.setWebContentsDebuggingEnabled(false)
            val store = ProfileStore.getInstance()
            for (name in store.allProfileNames) {
                if (name.startsWith(PREFIX) && name !in live) runCatching { store.deleteProfile(name) }
            }
            live.add(profile)
            val web = WebView(this)
            browser = web
            WebViewCompat.setProfile(web, profile)
            WebViewCompat.getProfile(web).cookieManager.setAcceptThirdPartyCookies(web, false)
            web.settings.apply {
                allowFileAccess = false
                allowContentAccess = false
                mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
                javaScriptCanOpenWindowsAutomatically = false
                javaScriptEnabled = true
                domStorageEnabled = true
                setGeolocationEnabled(false)
                mediaPlaybackRequiresUserGesture = true
                cacheMode = WebSettings.LOAD_NO_CACHE
            }
            web.webViewClient = object : WebViewClient() {
                override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
                    if (request.isForMainFrame) status.text = "网页加载失败，请关闭窗口并改用网盘应用"
                }
                override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                    if (!request.isForMainFrame) return request.url.scheme != "https"
                    if (MoonDriveTarget.allows(provider, request.url.toString())) return false
                    status.text = "已阻止离开" + provider + "的跳转"
                    return true
                }
                override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? {
                    if (request.isForMainFrame && !MoonDriveTarget.allows(provider, request.url.toString()))
                        return WebResourceResponse("text/plain", "utf-8", null)
                    return null
                }
                override fun onPageStarted(view: WebView, url: String, icon: android.graphics.Bitmap?) {
                    if (!MoonDriveTarget.allows(provider, url)) {
                        view.stopLoading()
                        finish()
                        return
                    }
                    status.text = "本机伴侣 · " + android.net.Uri.parse(url).host
                }
            }
            // Keep sign-in and the original share in this isolated profile.
            // Never accept a login destination or callback from the feed.
            val home = MoonDriveTarget.home(provider)
            // The page cannot request a retry. Only the native button can
            // return this result, and it carries no URL or authentication data.
            if (retry) toolbar.addView(Button(this).apply {
                text = "完成登录并重试"
                setOnClickListener {
                    if (play.isEnabled && !isFinishing) {
                        setResult(RETRY)
                        finish()
                    }
                }
            }, LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f))
            action("官网登录") { web.loadUrl(home) }
            if (raw != home) {
                action("返回分享") { web.loadUrl(raw) }
            } else {
                action("打开分享") {
                    val input = EditText(this).apply {
                        hint = "粘贴" + provider + "的 HTTPS 分享链接"
                        setSingleLine(true)
                        inputType = android.text.InputType.TYPE_CLASS_TEXT or android.text.InputType.TYPE_TEXT_VARIATION_PASSWORD
                        isSaveEnabled = false
                    }
                    AlertDialog.Builder(this).setTitle("在本次配对中打开分享")
                        .setView(input).setNegativeButton("取消", null)
                        .setPositiveButton("打开") { _, _ ->
                            val target = input.text.toString().trim()
                            if (MoonDriveTarget.isShare(provider, target)) {
                                web.loadUrl(target)
                            } else {
                                status.text = "请使用当前网盘的 /s/ 分享地址，只保留 pwd 或 passcode 参数。"
                            }
                        }.show()
                }
            }
            action("刷新") { web.reload() }
            layout.addView(play)
            fun offer(url: String) {
                if (!MoonDriveTarget.media(provider, url)) {
                    status.text = "请先在网页中播放视频，或选择下载。加密视频和分段网页流请在网页观看。"
                    return
                }
                AlertDialog.Builder(this).setTitle("用 GoTube 播放？")
                    .setMessage("本机伴侣将从 " + java.net.URI.create(url).host +
                        " 读取所选视频。仅向播放器提供本次观看的临时文件，不传递登录信息。")
                    .setNegativeButton("取消", null)
                    .setPositiveButton("播放") { _, _ ->
                        play.isEnabled = false
                        status.text = "正在检查视频是否支持拖动播放"
                        Thread {
                            val uri = runCatching { MoonDriveStream.prepare(applicationContext, provider, url) }.getOrNull()
                            runOnUiThread {
                                if (isDestroyed || isFinishing) {
                                    if (uri != null) MoonDriveStream.revoke(uri)
                                } else if (uri == null) {
                                    play.isEnabled = true
                                    status.text = "当前视频不能直接读取，请继续在网页观看"
                                } else {
                                    setResult(RESULT_OK, Intent().setData(uri))
                                    finish()
                                }
                            }
                        }.start()
                    }.show()
            }
            play.setOnClickListener {
                web.evaluateJavascript("""(function(){const v=Array.from(document.querySelectorAll('video'));
                    const p=v.find(x=>!x.paused)||v[0];return p?p.currentSrc:''})()""") { result ->
                    if (!isFinishing && !isDestroyed) offer(runCatching {
                        org.json.JSONTokener(result).nextValue() as String
                    }.getOrDefault(""))
                }
            }
            web.setDownloadListener { url, _, _, _, _ ->
                if (play.isEnabled) offer(url)
            }
            layout.addView(web, LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, 0, 1f))
            web.loadUrl(raw)
        }.onFailure {
            status.text = "无法创建独立登录窗口，请更新 Android 系统 WebView 或使用网盘应用。"
        }
    }

    override fun onDestroy() {
        browser?.let { web ->
            (web.parent as? ViewGroup)?.removeView(web)
            web.stopLoading()
            web.destroy()
        }
        browser = null
        if (live.remove(profile)) runCatching { ProfileStore.getInstance().deleteProfile(profile) }
        super.onDestroy()
    }
}
