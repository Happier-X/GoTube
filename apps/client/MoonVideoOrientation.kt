package dev.mygo

// Adapted from MyDouyin VideoOrientation.kt (Apache-2.0).
internal data class MoonVideoOrientation(val rotation: Int = 0, val mirror: String = "none") {
    companion object {
        fun restore(rotation: Int, mirror: String?) = MoonVideoOrientation(
            if (rotation in 0..270 && rotation % 90 == 0) rotation else 0,
            if (mirror == "horizontal" || mirror == "vertical") mirror else "none"
        )
    }

    // TextureView starts with the texture stretched to the entire view.
    // Fit in the rotated viewport, then scale the texture before turning it.
    fun fit(w: Int, h: Int, videoW: Int, videoH: Int, pixelRatio: Float): Pair<Float, Float>? {
        if (w <= 0 || h <= 0 || videoW <= 0 || videoH <= 0) return null
        val raw = videoW.toFloat() / videoH
        val aspect = (raw * pixelRatio).takeIf { it.isFinite() && it > 0f } ?: raw
        val swap = rotation == 90 || rotation == 270
        val maxW = (if (swap) h else w).toFloat()
        val maxH = (if (swap) w else h).toFloat()
        return minOf(maxW, maxH * aspect) / w to minOf(maxH, maxW / aspect) / h
    }
}
