package dev.mygo

import kotlin.math.abs

fun main() {
    check(MoonVideoOrientation.restore(45, "bad") == MoonVideoOrientation())
    check(MoonVideoOrientation.restore(90, null) == MoonVideoOrientation(90))
    check(MoonVideoOrientation.restore(-90, "vertical") == MoonVideoOrientation(0, "vertical"))
    check(MoonVideoOrientation().fit(0, 100, 16, 9, 1f) == null)
    check(MoonVideoOrientation().fit(160, 90, 16, 9, Float.NaN) == (1f to 1f))
    for (degrees in listOf(0, 90, 180, 270)) {
        for (mirror in listOf("none", "horizontal", "vertical")) {
            val picture = MoonVideoOrientation.restore(degrees, mirror)
            check(picture == MoonVideoOrientation(degrees, mirror))
            for ((w, h) in listOf(360 to 800, 800 to 360, 1024 to 768)) {
                for ((vw, vh, sar) in listOf(Triple(16, 9, 1f), Triple(9, 16, 1f), Triple(720, 576, 1.25f))) {
                    val (sx, sy) = picture.fit(w, h, vw, vh, sar)!!
                    val turned = degrees % 180 != 0
                    val width = if (turned) h * sy else w * sx
                    val height = if (turned) w * sx else h * sy
                    check(width <= w + .001f && height <= h + .001f)
                    check(abs(width - w) < .001f || abs(height - h) < .001f)
                    val aspect = vw * sar / vh
                    check(abs(width / height - (if (turned) 1f / aspect else aspect)) < .001f)
                }
            }
        }
    }
}
