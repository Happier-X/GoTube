package dev.gotube.guardhost

import android.app.Activity
import android.net.LocalServerSocket
import android.net.LocalSocket
import android.net.Uri
import android.os.Bundle
import android.view.WindowManager
import android.widget.TextView
import com.github.catvod.crawler.Spider
import dalvik.system.DexClassLoader
import org.json.JSONObject
import java.io.File
import java.io.FileOutputStream
import java.io.InputStream
import java.security.MessageDigest
import java.util.concurrent.ArrayBlockingQueue
import java.util.concurrent.ThreadPoolExecutor
import java.util.concurrent.TimeUnit

// Runs only on a dedicated administrator-controlled Android host. No GoTube
// account, session, remote code upload, or arbitrary class name in requests.
class HostActivity : Activity() {
    private val workers = ThreadPoolExecutor(3, 3, 0, TimeUnit.SECONDS, ArrayBlockingQueue(16))
    @Volatile private var listener: LocalServerSocket? = null
    @Volatile private var stopped = false
    private lateinit var status: TextView

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        status = TextView(this).apply { text = "正在校验 Guard 服务…"; setPadding(48, 120, 48, 48) }
        setContentView(status)
        Thread({
            try {
                val runtime = Runtime(this)
                val server = LocalServerSocket("gotube.guard.v1")
                listener = server
                if (stopped) { server.close(); return@Thread }
                runOnUiThread { status.text = "Guard 服务已启动 · ${runtime.count} 个入口\n请保持此窗口在前台" }
                while (!stopped) {
                    val socket = server.accept()
                    try {
                        // adb forward connects as shell or root. Reject ordinary local apps.
                        if (socket.peerCredentials.uid !in setOf(0, 2000)) socket.close()
                        else workers.execute { runCatching { socket.use { serve(it, runtime) } } }
                    } catch (_: Exception) { socket.close() }
                }
            } catch (e: Throwable) {
                if (!stopped) runOnUiThread { status.text = "启动失败 · " + e.javaClass.simpleName }
            } finally { runCatching { listener?.close() } }
        }, "GuardHost").start()
    }

    override fun onDestroy() {
        stopped = true
        runCatching { listener?.close() }
        workers.shutdownNow()
        super.onDestroy()
    }

    private fun serve(socket: LocalSocket, runtime: Runtime) {
        socket.soTimeout = 4000
        val input = socket.inputStream.buffered()
        val target = requestTarget(input) ?: return
        val body = try {
            runtime.invoke(Uri.parse("http://localhost$target"))?.toByteArray()
                ?.takeIf { it.isNotEmpty() && it.size <= 2 * 1024 * 1024 }
        } catch (_: Throwable) { null }
        val result = body ?: "{}".toByteArray()
        val code = if (body == null) "502 Bad Gateway" else "200 OK"
        val header = "HTTP/1.1 $code\r\nConnection: close\r\nCache-Control: no-store\r\n" +
            "Content-Type: application/json\r\nContent-Length: ${result.size}\r\n\r\n"
        socket.outputStream.apply { write(header.toByteArray()); write(result); flush() }
    }

    private fun requestTarget(input: InputStream): String? {
        val text = StringBuilder()
        while (text.length < 32768) {
            val b = input.read()
            if (b < 0) return null
            text.append(b.toChar())
            if (b == 10 && text.endsWith("\r\n\r\n")) {
                val lines = text.toString().split("\r\n")
                if (lines.any { it.startsWith("Origin:", true) }) return null
                val parts = lines.first().split(' ')
                return parts.getOrNull(1)?.takeIf {
                    parts.size == 3 && parts[0] == "GET" && it.startsWith("/") && !it.startsWith("//")
                }
            }
        }
        return null
    }
}

private class Runtime(activity: Activity) {
    private val context = activity.application
    private val config = context.assets.open("sites.json").bufferedReader().use { JSONObject(it.readText()) }
    private val sites = config.getJSONObject("sites")
    val count = sites.length()
    private val loader: DexClassLoader
    private val providers = mutableMapOf<String, Spider>()

    init {
        val bytes = context.assets.open("provider.jar").use { it.readBytes() }
        val digest = MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }
        check(digest == config.getString("sha256"))
        // Android 14+ requires read-only dynamically loaded files. Write through
        // the already-open descriptor after removing write permission.
        val file = File(context.codeCacheDir, "provider.jar")
        if (file.exists()) check(file.delete())
        FileOutputStream(file).use { check(file.setReadOnly()); it.write(bytes) }
        loader = DexClassLoader(file.path, context.codeCacheDir.path, null, context.classLoader)
        Thread.currentThread().contextClassLoader = loader
        val boot = loader.loadClass("com.github.catvod.spider.Init")
        val init = try { boot.getMethod("init", android.content.Context::class.java) }
            catch (_: NoSuchMethodException) { boot.getMethod("init", android.app.Application::class.java) }
        init.invoke(null, context)
    }

    private fun provider(key: String): Spider = synchronized(providers) {
        providers.getOrPut(key) {
            val cfg = sites.getJSONObject(key)
            val name = cfg.getString("spider")
            check(name.matches(Regex("[A-Za-z_][A-Za-z0-9_]{0,90}Guard")))
            loader.loadClass("com.github.catvod.spider.$name").asSubclass(Spider::class.java)
                .getDeclaredConstructor().newInstance().apply {
                    siteKey = cfg.getString("siteKey")
                    init(this@Runtime.context, cfg.getString("ext"))
                }
        }
    }

    fun invoke(uri: Uri): String? {
        val path = uri.pathSegments
        if (path.size != 2 || path[0] != config.getString("token") || !sites.has(path[1])) return null
        val op = uri.getQueryParameter("do")
        if (op !in setOf("home", "category", "search", "detail", "player")) return null
        fun param(name: String, max: Int = 8192) = requireNotNull(uri.getQueryParameter(name)).also {
            require(it.length <= max)
        }
        val page = uri.getQueryParameter("pg") ?: "1"
        require(page.matches(Regex("[1-9][0-9]{0,7}")))
        Thread.currentThread().contextClassLoader = loader
        val spider = provider(path[1])
        return synchronized(spider) {
            when (op) {
                "home" -> spider.homeContent(true)
                "category" -> spider.categoryContent(param("tid"), page, true, hashMapOf())
                "search" -> spider.searchContent(param("key"), false, page)
                "detail" -> spider.detailContent(listOf(param("ids")))
                "player" -> spider.playerContent(param("flag", 512), param("id"), emptyList())
                else -> null
            }
        }
    }
}
