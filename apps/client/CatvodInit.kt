package com.github.catvod.spider

import android.app.Application
import android.content.Context

@androidx.annotation.Keep
class Init {
    companion object {
        @Volatile private var app: Application? = null

        @JvmStatic
        fun init(context: Context) {
            val appContext = context.applicationContext
            app = (if (appContext is Application) appContext else context as? Application) ?: app
        }

        @JvmStatic
        fun context(): Application? = app

        @JvmStatic
        fun get(): Application? = app
    }
}

@androidx.annotation.Keep
open class Proxy {
    companion object {
        @JvmStatic
        fun init() { }

        @JvmStatic
        fun getPort(): Int = com.github.catvod.Proxy.getPort()

        @JvmStatic
        fun getUrl(): String = getUrl(true)

        @JvmStatic
        fun getUrl(local: Boolean): String = com.github.catvod.Proxy.getUrl(local)

        @JvmStatic
        fun getProxyUrl(): String = getUrl(true)

        @JvmStatic
        @Throws(Exception::class)
        fun proxy(params: Map<String, String>): Array<Any>? = null
    }
}
