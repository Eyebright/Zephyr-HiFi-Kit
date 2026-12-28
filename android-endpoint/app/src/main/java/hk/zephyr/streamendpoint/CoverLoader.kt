package hk.zephyr.streamendpoint

import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.os.Handler
import android.os.Looper
import android.util.LruCache
import android.widget.ImageView
import java.io.File
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest
import java.util.concurrent.Executors

/**
 * Minimal artwork loader for the console cover and queue thumbnails: one
 * in-flight fetch per view (tracked via the view tag, so a scrolling list
 * never paints a recycled row with the wrong art), a small memory cache, and a
 * disk cache keyed by the URL so a repeated album costs nothing. Deliberately
 * no third-party image library — covers are served by the same LAN host the
 * terminal already talks to.
 */
object CoverLoader {
    private val main = Handler(Looper.getMainLooper())
    private val io = Executors.newSingleThreadExecutor()
    private val memory = LruCache<String, Bitmap>(6 * 1024 * 1024)

    /** url is absolute (the caller resolved the server-relative cover path
     *  against the server the terminal actually reached). null/empty clears. */
    fun into(view: ImageView, context: Context, url: String?) {
        val key = url ?: ""
        view.tag = key
        if (key.isEmpty()) {
            paint(view, key, null)
            return
        }
        memory.get(key)?.let { hit -> paint(view, key, hit); return }
        val cached = file(context, key)
        if (cached.exists()) {
            io.execute {
                val bmp = BitmapFactory.decodeFile(cached.absolutePath)
                if (bmp != null) memory.put(key, bmp)
                paint(view, key, bmp)
            }
            return
        }
        paint(view, key, null)
        io.execute {
            val bmp = runCatching { download(key) }.getOrNull()
            if (bmp != null) {
                memory.put(key, bmp)
                runCatching {
                    cached.parentFile?.mkdirs()
                    java.io.FileOutputStream(cached).use { bmp.compress(Bitmap.CompressFormat.PNG, 100, it) }
                }
            }
            paint(view, key, bmp)
        }
    }

    /** Rows are recycled, so every write is tag-guarded: a stale fetch lands on
     *  a row that already moved on. Missing artwork and failed fetches paint the
     *  placeholder rather than leaving the previous cover up. */
    private fun paint(view: ImageView, key: String, bmp: Bitmap?) {
        main.post {
            if (view.tag != key) return@post
            if (bmp != null) view.setImageBitmap(bmp) else view.setImageResource(R.drawable.cover_placeholder)
        }
    }

    private fun download(url: String): Bitmap? {
        val conn = (URL(url).openConnection() as HttpURLConnection).apply {
            connectTimeout = 4000
            readTimeout = 6000
        }
        return try {
            if (conn.responseCode != 200) return null
            conn.inputStream.use { BitmapFactory.decodeStream(it) }
        } finally {
            conn.disconnect()
        }
    }

    private fun file(context: Context, url: String): File {
        val sum = MessageDigest.getInstance("SHA-256").digest(url.toByteArray())
        val name = (0 until 8).joinToString("") { "%02x".format(sum[it]) }
        return File(File(context.cacheDir, "covers"), name + ".png")
    }
}
