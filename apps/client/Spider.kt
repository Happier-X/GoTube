package com.github.catvod.crawler

import android.content.Context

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
    open fun destroy() {}
}
