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
