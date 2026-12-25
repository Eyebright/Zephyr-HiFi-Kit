package hk.zephyr.streamendpoint

import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.view.LayoutInflater
import android.view.View
import android.view.ViewGroup
import android.widget.BaseAdapter
import android.widget.ImageView
import android.widget.ListView
import android.widget.TextView
import android.widget.Toast
import androidx.appcompat.app.AppCompatActivity
import org.json.JSONArray
import org.json.JSONObject
import java.util.concurrent.Executors

/**
 * On-device view of the server-side playlist (the old console's queue panel).
 * Reads through the same JNI channel as the transport keys, refreshes while the
 * page is resumed, and starts an entry by index on tap — the source then
 * re-commands the terminal, so the now-playing screen follows by itself.
 */
class QueueActivity : AppCompatActivity() {

    private lateinit var list: ListView
    private lateinit var countText: TextView
    private lateinit var errorText: TextView
    private val io = Executors.newSingleThreadExecutor()
    private val main = Handler(Looper.getMainLooper())
    private val rows = mutableListOf<JSONObject>()
    private lateinit var adapter: QueueAdapter
    private var position = -1
    private var serverUrl = ""
    private var signature = ""
    private var scrolledOnce = false

    private val tick = object : Runnable {
        override fun run() {
            io.execute {
                val q = runCatching { ZatCore.queueState() }.getOrNull()
                val id = runCatching { ZatCore.state()?.optJSONObject("identity") }.getOrNull()
                main.post { if (!isFinishing && !isDestroyed) bind(q, id) }
            }
            main.postDelayed(this, 1500)
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContentView(R.layout.activity_queue)
        list = findViewById(R.id.queue_list)
        countText = findViewById(R.id.queue_count)
        errorText = findViewById(R.id.queue_error)
        adapter = QueueAdapter()
        list.adapter = adapter
        findViewById<View>(R.id.queue_back).setOnClickListener { finish() }
        list.setOnItemClickListener { _, _, index, _ -> jump(index) }
    }

    override fun onResume() {
        super.onResume()
        main.post(tick)
    }

    override fun onPause() {
        super.onPause()
        main.removeCallbacks(tick)
    }

    override fun onDestroy() {
        io.shutdownNow()
        super.onDestroy()
    }

    private fun bind(q: JSONObject?, identity: JSONObject?) {
        if (identity != null) {
            serverUrl = identity.optString("server_url").trimEnd('/')
        }
        val err = q?.optString("error").orEmpty()
        if (q == null || err.isNotEmpty()) {
            errorText.visibility = View.VISIBLE
            errorText.text = if (err.isNotEmpty()) err else getString(R.string.queue_unavailable)
            return
        }
        errorText.visibility = View.GONE
        position = q.optInt("position", -1)
        val tracks = q.optJSONArray("tracks") ?: JSONArray()
        // Rebuild only on content change: a stable list keeps thumbnail bitmaps
        // and any half-performed user scroll untouched between refreshes.
        val sig = position.toString() + "|" + tracks.length() + "|" + (0 until tracks.length())
            .joinToString(",") { tracks.optJSONObject(it)?.optString("track_id") ?: "" }
        if (sig == signature) return
        signature = sig
        rows.clear()
        for (i in 0 until tracks.length()) tracks.optJSONObject(i)?.let { rows += it }
        adapter.notifyDataSetChanged()
        countText.text = getString(R.string.queue_count, rows.size)
        if (rows.isEmpty()) {
            errorText.visibility = View.VISIBLE
            errorText.text = getString(R.string.queue_empty)
        }
        if (!scrolledOnce && position >= 0 && rows.isNotEmpty()) {
            scrolledOnce = true
            list.setSelection(position.coerceAtMost(rows.size - 1))
        }
    }

    private fun jump(index: Int) {
        if (index == position) return
        io.execute {
            val res = runCatching { ZatCore.queueJump(index) }.getOrNull()
            val err = res?.optString("error").orEmpty()
            main.post {
                if (isFinishing || isDestroyed) return@post
                if (err.isNotEmpty()) Toast.makeText(this, err, Toast.LENGTH_SHORT).show()
                else {
                    // Force the next tick to re-read: the current-position marker
                    // must move as soon as the source acknowledges the jump.
                    signature = ""
                }
            }
        }
    }

    private fun coverUrl(t: JSONObject): String? {
        val hash = t.optString("cover_hash")
        return if (hash.isEmpty() || serverUrl.isEmpty()) null else "$serverUrl/api/v1/covers/$hash"
    }

    private fun fmtTime(ms: Int): String {
        if (ms <= 0) return ""
        val total = ms / 1000
        return "%d:%02d".format(total / 60, total % 60)
    }

    private inner class QueueAdapter : BaseAdapter() {
        override fun getCount(): Int = rows.size
        override fun getItem(i: Int): JSONObject = rows[i]
        override fun getItemId(i: Int): Long = i.toLong()

        override fun getView(i: Int, convertView: View?, parent: ViewGroup?): View {
            val v = convertView ?: LayoutInflater.from(this@QueueActivity)
                .inflate(R.layout.row_queue, parent, false)
            val t = rows[i]
            val current = i == position
            val title = v.findViewById<TextView>(R.id.queue_item_title)
            val sub = v.findViewById<TextView>(R.id.queue_item_sub)
            val dur = v.findViewById<TextView>(R.id.queue_item_dur)
            val cover = v.findViewById<ImageView>(R.id.queue_cover)
            title.text = if (current) "▶ " + t.optString("title") else t.optString("title")
            title.setTextColor(if (current) 0xFFF2B84B.toInt() else 0xFFE8ECFF.toInt())
            title.setTypeface(null, if (current) android.graphics.Typeface.BOLD else android.graphics.Typeface.NORMAL)
            val meta = listOf(t.optString("artist"), t.optString("album")).filter { it.isNotEmpty() }.joinToString(" · ")
            val missing = when {
                t.optBoolean("missing") -> getString(R.string.queue_missing)
                !t.optBoolean("decodable", true) -> getString(R.string.queue_undecodable)
                else -> ""
            }
            sub.text = if (missing.isNotEmpty()) "$meta · $missing" else meta
            sub.setTextColor(if (missing.isNotEmpty()) 0xFFFFCF6E.toInt() else 0xFF9AA6D6.toInt())
            dur.text = fmtTime(t.optInt("duration_ms"))
            CoverLoader.into(cover, this@QueueActivity, coverUrl(t))
            return v
        }
    }
}
