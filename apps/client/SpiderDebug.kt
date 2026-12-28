package com.github.catvod.crawler

@androidx.annotation.Keep
class SpiderDebug {
    companion object {
        @JvmStatic fun log(message: String?) { }
        @JvmStatic fun log(error: Throwable?) { }
        @JvmStatic fun log(value: Any?) { }
        @JvmStatic fun log(tag: String?, message: String?) { }
        @JvmStatic fun log(tag: String?, message: String?, vararg args: Any?) { }
    }
}
