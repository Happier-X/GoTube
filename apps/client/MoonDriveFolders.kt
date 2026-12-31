package dev.mygo

import android.net.Uri
import android.provider.DocumentsContract
import android.provider.DocumentsContract.Document
import androidx.activity.ComponentActivity
import androidx.activity.result.contract.ActivityResultContracts
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.LifecycleOwner
import java.util.UUID
import org.json.JSONArray
import org.json.JSONObject

internal object MoonDriveFolders {
    fun pick(reply: PluginReply) {
        val activity = PluginHost.activity as? ComponentActivity
            ?: return reply.failure(PluginFailure("NoActivity", "No activity"))
        lateinit var launcher: androidx.activity.result.ActivityResultLauncher<Uri?>
        val observer = object : DefaultLifecycleObserver {
            override fun onDestroy(owner: LifecycleOwner) {
                launcher.unregister()
                reply.failure(PluginFailure("Cancelled", "Activity destroyed"))
            }
        }
        fun cleanup() {
            activity.lifecycle.removeObserver(observer)
            launcher.unregister()
        }
        launcher = activity.activityResultRegistry.register("moon-tree-" + UUID.randomUUID(),
            ActivityResultContracts.OpenDocumentTree()) { tree ->
            cleanup()
            // Keep only the temporary grant. Never request persisted permissions.
            val root = runCatching {
                requireNotNull(tree)
                require(tree.scheme == "content" && !tree.authority.isNullOrBlank())
                DocumentsContract.buildDocumentUriUsingTree(tree, DocumentsContract.getTreeDocumentId(tree))
            }.getOrNull()
            reply.success(root?.toString().orEmpty())
        }
        activity.lifecycle.addObserver(observer)
        runCatching { launcher.launch(null) }.onFailure {
            cleanup()
            reply.failure(PluginFailure("Unavailable", "No folder picker"))
        }
    }

    fun list(args: JSONObject, reply: PluginReply) {
        val activity = PluginHost.activity as? ComponentActivity
            ?: return reply.failure(PluginFailure("NoActivity", "No activity"))
        val dir = Uri.parse(args.optString("dir"))
        Thread {
            val signal = android.os.CancellationSignal()
            val handler = android.os.Handler(activity.mainLooper)
            val timeout = Runnable { signal.cancel() }
            handler.postDelayed(timeout, 12000)
            val result = runCatching {
                require(dir.scheme == "content" && DocumentsContract.isTreeUri(dir))
                val children = DocumentsContract.buildChildDocumentsUriUsingTree(dir, DocumentsContract.getDocumentId(dir))
                val columns = arrayOf(Document.COLUMN_DOCUMENT_ID, Document.COLUMN_DISPLAY_NAME, Document.COLUMN_MIME_TYPE)
                val files = JSONArray()
                var partial = false
                var bytes = 0
                requireNotNull(activity.contentResolver.query(children, columns, null, null, null, signal)).use { rows ->
                    var count = 0
                    while (rows.moveToNext()) {
                        signal.throwIfCanceled()
                        if (++count > 2000) { partial = true; break }
                        val mime = rows.getString(2) ?: continue
                        val folder = mime == Document.MIME_TYPE_DIR
                        if (!folder && !mime.startsWith("video/")) continue
                        val name = rows.getString(1)?.take(256) ?: continue
                        val id = rows.getString(0) ?: continue
                        val uri = DocumentsContract.buildDocumentUriUsingTree(dir, id).toString()
                        if (uri.length > 8192) { partial = true; continue }
                        bytes += name.length + uri.length
                        if (bytes > 512000) { partial = true; break }
                        files.put(JSONObject().put("id", uri).put("name", name).put("dir", folder))
                    }
                    if (rows.extras.getBoolean(DocumentsContract.EXTRA_LOADING)) partial = true
                }
                JSONObject().put("items", files).put("partial", partial)
            }
            handler.removeCallbacks(timeout)
            activity.runOnUiThread {
                result.fold({ reply.success(it) }, { reply.failure(PluginFailure("Read", "Cannot list folder")) })
            }
        }.start()
    }
}
