package dev.mygo

import android.content.pm.ActivityInfo
import android.content.res.Configuration
import android.view.ViewTreeObserver
import androidx.activity.ComponentActivity
import androidx.core.app.MultiWindowModeChangedInfo
import androidx.core.app.PictureInPictureModeChangedInfo
import androidx.core.util.Consumer
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat
import androidx.core.view.WindowInsetsControllerCompat
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleOwner

internal class MoonFullscreen {
    private var revision = 0L
    private var session: Session? = null

    fun update(activity: ComponentActivity?, sequence: Long, enabled: Boolean, shape: Int) {
        if (sequence <= revision) return
        revision = sequence
        if (activity != null && session?.activity !== activity) {
            session?.detach()
            if (enabled && !activity.isDestroyed) session = Session(activity).also { it.attach() }
        }
        session?.let {
            it.enabled = enabled
            it.shape = shape
            it.applyWindow()
        }
    }

    private inner class Session(val activity: ComponentActivity) : DefaultLifecycleObserver,
        ViewTreeObserver.OnWindowFocusChangeListener {
        private val decor = activity.window.decorView
        private val controller = WindowCompat.getInsetsController(activity.window, decor)
        private val original = activity.requestedOrientation
        private val behavior = controller.systemBarsBehavior
        private val bars = WindowInsetsCompat.Type.systemBars()
        private var rotated = false
        var enabled = true
        var shape = 0

        // Run after the host's own configuration and insets handling.
        private val refresh = Runnable { if (session === this) applyWindow() }
        private fun schedule() {
            decor.removeCallbacks(refresh)
            decor.post(refresh)
        }
        private val config = Consumer<Configuration> { schedule() }
        private val multi = Consumer<MultiWindowModeChangedInfo> { schedule() }
        private val pip = Consumer<PictureInPictureModeChangedInfo> {
            if (!it.isInPictureInPictureMode) schedule()
        }

        fun attach() {
            decor.viewTreeObserver.addOnWindowFocusChangeListener(this)
            activity.addOnConfigurationChangedListener(config)
            activity.addOnMultiWindowModeChangedListener(multi)
            activity.addOnPictureInPictureModeChangedListener(pip)
            activity.lifecycle.addObserver(this)
        }

        override fun onResume(owner: LifecycleOwner) = schedule()
        override fun onWindowFocusChanged(hasFocus: Boolean) {
            if (hasFocus) schedule()
        }
        override fun onDestroy(owner: LifecycleOwner) = detach()

        fun detach() {
            if (session === this) session = null
            decor.removeCallbacks(refresh)
            decor.viewTreeObserver.takeIf { it.isAlive }?.removeOnWindowFocusChangeListener(this)
            activity.removeOnConfigurationChangedListener(config)
            activity.removeOnMultiWindowModeChangedListener(multi)
            activity.removeOnPictureInPictureModeChangedListener(pip)
            activity.lifecycle.removeObserver(this)
        }

        fun applyWindow() {
            if (activity.isDestroyed || activity.isFinishing) return detach()
            if (activity.isInPictureInPictureMode) return
            if (enabled) {
                if (!activity.lifecycle.currentState.isAtLeast(Lifecycle.State.RESUMED)) return
                controller.systemBarsBehavior = WindowInsetsControllerCompat.BEHAVIOR_SHOW_TRANSIENT_BARS_BY_SWIPE
                controller.hide(bars)
            } else {
                controller.systemBarsBehavior = behavior
                controller.show(bars)
            }
            // Requests in floating windows can trigger a resize/re-host loop.
            if (activity.isInMultiWindowMode) {
                if (!enabled && !rotated) detach()
                return
            }
            val phone = activity.resources.configuration.smallestScreenWidthDp in 1..599
            if (enabled && phone && shape == 0) return
            val landscape = enabled && phone && shape > 0
            if (landscape || rotated) {
                val target = if (landscape) ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE else original
                if (activity.requestedOrientation != target) activity.requestedOrientation = target
                rotated = landscape
            }
            if (!enabled) detach()
        }
    }
}
