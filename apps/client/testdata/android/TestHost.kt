package dev.mygo

import android.app.Instrumentation
import android.os.Bundle
import android.system.Os
import java.lang.reflect.Proxy
import java.util.TimeZone

// Run the Go test main with the same Paint implementation as the MyGo APK.
// Only the text service is available. No activity, network or app data needed.
object MyGoNative {
    @JvmStatic external fun start(app: android.content.Context?)
}

class TestHost : Instrumentation() {
    override fun onCreate(arguments: Bundle?) {
        val app = targetContext.applicationContext
        HostImpl.app = app
        val dir = app.filesDir
        for (name in listOf("HOME", "TMPDIR", "XDG_CACHE_HOME", "XDG_CONFIG_HOME")) {
            Os.setenv(name, dir.path, true)
        }
        Os.setenv("GOTUBE_SOCKET_TESTS", checkNotNull(arguments?.getString("sockets")), true)
        val render = java.io.File(dir, "render").apply { mkdirs() }
        app.assets.open("fixture.ass").use { input ->
            java.io.File(render, "fixture.ass").outputStream().use { input.copyTo(it) }
        }
        System.loadLibrary("clienttests")
        MyGoNative.start(app)
        start()
    }

    override fun onStart() {
        val log = java.io.File(targetContext.filesDir, "tests.log")
        repeat(200) {
            Thread.sleep(500)
            if (log.exists() && log.readLines().lastOrNull()?.startsWith("GOTUBE_TEST_EXIT ") == true) {
                finish(android.app.Activity.RESULT_OK, Bundle())
                return
            }
        }
        finish(android.app.Activity.RESULT_CANCELED, Bundle())
    }
}

// Text.register uses this directory for temporary font files.
object HostImpl {
    lateinit var app: android.content.Context
}

object Host {
    private val calls = Proxy.newProxyInstance(
        HostCalls::class.java.classLoader, arrayOf(HostCalls::class.java)
    ) { _, method, args ->
        when (method.name) {
            "timeZone" -> TimeZoneReply(TimeZone.getDefault().id)
            "textMetrics" -> Text.metrics(args[0] as TextMetricsCall)
            "measureText" -> Text.measure(args[0] as MeasureTextCall)
            "measureTextRun" -> Text.measureRun(args[0] as MeasureTextRunCall)
            "textAdvances" -> Text.advances(args[0] as TextAdvancesCall)
            "drawText" -> Text.draw(args[0] as DrawTextCall)
            "registerFont" -> Text.register(args[0] as RegisterFontCall)
            else -> error("Unexpected host call: " + method.name)
        }
    } as HostCalls

    @JvmStatic fun call(msg: ByteArray): ByteArray? = dispatchCall(calls, msg)
}
