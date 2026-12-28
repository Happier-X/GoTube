package com.github.catvod.crawler

import android.content.Context
import java.util.HashMap

/** Minimal CatVod ABI for providers that expect the player to supply Spider. */
// Implementations arrive in a separate DEX, invisible to the APK shrinker.
@androidx.annotation.Keep
abstract class Spider {
    @JvmField protected var context: Context? = null
    @JvmField protected var extend: String = ""
    @JvmField var siteKey: String = ""

    open fun init(context: Context) { this.context = context }
    open fun init(context: Context, ext: String) {
        extend = ext
        init(context)
    }
    open fun searchContent(query: String, quick: Boolean) = ""
    open fun searchContent(query: String, quick: Boolean, page: String) = searchContent(query, quick)
    open fun detailContent(ids: List<String>) = ""
    open fun playerContent(flag: String, id: String, vipFlags: List<String>) = ""
    open fun homeContent(filter: Boolean): String = "{}"
    open fun homeVideoContent(): String = "{}"
    open fun categoryContent(tid: String, pg: String, filter: Boolean, extend: HashMap<String, String>): String =
        categoryContent(tid, pg, filter, extend.toMap())
    open fun categoryContent(tid: String, pg: String, filter: Boolean, extend: Map<String, String>): String = "{}"
    open fun action(action: String): String = ""
    open fun proxy(params: Map<String, String>): Array<out Any>? = proxyLocal(params)
    open fun proxyLocal(params: Map<String, String>): Array<out Any>? = null
    open fun manualVideoCheck(): Boolean = false
    open fun isVideoFormat(url: String): Boolean = false
    open fun destroy() {}
}
