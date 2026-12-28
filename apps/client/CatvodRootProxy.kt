package com.github.catvod

@androidx.annotation.Keep
class Proxy {
    companion object {
        @Volatile private var port: Int = -1

        @JvmStatic
        fun set(value: Int) { port = value }

        @JvmStatic
        fun getPort(): Int = port

        @JvmStatic
        fun getUrl(local: Boolean): String = "http://127.0.0.1:" + port + "/proxy"
    }
}
